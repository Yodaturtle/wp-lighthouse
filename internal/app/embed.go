package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"net/url"
	"strings"
	"time"

	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// The backend of a site inside a frame of Lighthouse depends on the site, its web server and the
// browser. When a frame stays empty, the diagnosis puts together what the connector noted, what
// the site answers to a plain request, and where Lighthouse is opened from.

// EmbedCheckMinConnector is the first connector that notes what happens with embedded sessions.
const EmbedCheckMinConnector = "0.17.0"

// EmbedCheck is one finding of the diagnosis.
type EmbedCheck struct {
	OK     bool   `json:"ok"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// EmbedDiagnosis is the result of the diagnosis, with the notes of the connector.
type EmbedDiagnosis struct {
	Checks []EmbedCheck `json:"checks"`
	// Log: what the connector noted, newest last.
	Log []EmbedNote `json:"log"`
	// Verdict: the most likely cause in one sentence, empty when nothing points anywhere.
	Verdict string `json:"verdict"`
}

// EmbedNote is one entry the connector noted.
type EmbedNote struct {
	At   int64  `json:"at"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// EmbedDiagnose looks for the reason why the backend of a site does not show in a frame.
// pageOrigin is the address the browser opened Lighthouse with.
// frameBlocked labels the check that found the web server forbidding frames for every page.
const frameBlocked = "@embed_check.frames_blocked"

func (a *App) EmbedDiagnose(ctx context.Context, site store.Site, actor, pageOrigin string) (EmbedDiagnosis, error) {
	out := EmbedDiagnosis{Checks: []EmbedCheck{}, Log: []EmbedNote{}}
	add := func(ok bool, label, detail string) { out.Checks = append(out.Checks, EmbedCheck{ok, label, detail}) }
	if site.RemoteID != 0 {
		return a.remoteEmbedDiagnose(ctx, site, actor)
	}
	if repo.CompareVersions(site.ConnectorVersion, EmbedCheckMinConnector) < 0 {
		return out, InvalidP("errors.diagnosis_connector_too_old", lang.Params{"min": EmbedCheckMinConnector})
	}

	// What the connector knows.
	var diag struct {
		Available bool        `json:"available"`
		Missing   []string    `json:"missing"`
		Origin    string      `json:"origin"`
		Origins   []string    `json:"origins"`
		Header    int         `json:"header_bytes"`
		HeaderAt  int64       `json:"header_at"`
		IsSSL     bool        `json:"is_ssl"`
		Home      string      `json:"home"`
		Log       []EmbedNote `json:"log"`
		Now       int64       `json:"now"`
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	data, err := a.SendCommand(cctx, site, "embed.check", map[string]any{}, actor, 45*time.Second)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(data, &diag); err != nil {
		return out, Invalid("errors.site_unexpected_answer")
	}
	if diag.Log != nil {
		out.Log = diag.Log
		if len(out.Log) > 20 {
			out.Log = out.Log[len(out.Log)-20:]
		}
		for i := range out.Log {
			out.Log[i].Text = truncateText(out.Log[i].Text, 200)
		}
	}
	if diag.Available {
		add(true, "@embed_check.available", "")
	} else {
		add(false, "@embed_check.unavailable", strings.Join(diag.Missing, ", "))
	}
	add(diag.IsSSL, "@embed_check.https", map[bool]string{true: "", false: "@embed_check.https_missing"}[diag.IsSSL])

	// The connector allows exactly the address Lighthouse was coupled with as frame ancestor.
	if po := originOf(pageOrigin); po != "" {
		same := po == strings.TrimRight(diag.Origin, "/")
		// A coupled instance that shows the site is allowed for a while after each sign-in.
		for _, o := range diag.Origins {
			same = same || po == strings.TrimRight(o, "/")
		}
		detail := ""
		if !same {
			detail = lang.Ref("embed_check.origin_differs", lang.Params{"allowed": orDash(diag.Origin), "origin": po})
		}
		add(same, "@embed_check.origin", detail)
	}

	// Headers the web server adds to every answer are beyond the reach of the connector.
	if blocked := a.frameHeaders(ctx, site.URL); blocked != "" {
		add(false, frameBlocked, blocked)
	} else {
		add(true, "@embed_check.frames_allowed", "")
	}

	// The answer to the sign-in carries every cookie of the session; a proxy with a small buffer
	// refuses it with 502.
	tooBig := diag.Header > EmbedHeaderLimit
	if diag.Header > 0 {
		detail := lang.Ref("embed_check.header_size", lang.Params{"bytes": diag.Header})
		if tooBig {
			detail = lang.Ref("embed_check.header_too_big", lang.Params{"bytes": diag.Header})
		}
		add(!tooBig, "@embed_check.header", detail)
	}

	// What happened at the last attempt.
	var login, request int64
	for _, n := range out.Log {
		switch n.Kind {
		case "login":
			login = n.At
		case "request":
			if n.At >= login {
				request = n.At
			}
		}
	}
	switch {
	case !diag.Available:
		out.Verdict = lang.Ref("embed_check.verdict_unavailable", lang.Params{"missing": strings.Join(diag.Missing, ", ")})
	case login == 0:
		out.Verdict = "@embed_check.verdict_no_login"
	case request == 0 && diag.Now-login < 15*60:
		out.Verdict = "@embed_check.verdict_cookies"
	case request > 0:
		out.Verdict = "@embed_check.verdict_browser"
	}
	if tooBig && diag.Available && request == 0 {
		out.Verdict = "@embed_check.verdict_proxy"
	}
	for _, c := range out.Checks {
		if !c.OK && c.Label == frameBlocked {
			out.Verdict = lang.Ref("embed_check.verdict_frames", lang.Params{"headers": c.Detail})
		}
	}
	return out, nil
}

// EmbedHeaderLimit is the size of the headers many proxies accept by default.
const EmbedHeaderLimit = 4096

// remoteEmbedDiagnose asks the instance a site belongs to; only it talks to the site.
func (a *App) remoteEmbedDiagnose(ctx context.Context, site store.Site, actor string) (EmbedDiagnosis, error) {
	out := EmbedDiagnosis{Checks: []EmbedCheck{}, Log: []EmbedNote{}}
	ri, err := a.remoteOf(site)
	if err != nil {
		return out, err
	}
	if ri.RemoteVersion != "" && repo.CompareVersions(ri.RemoteVersion, "0.31.0") < 0 {
		return out, InvalidP("errors.remote_too_old", lang.Params{"name": ri.Name, "version": "0.31"})
	}
	var res EmbedDiagnosis
	if err := a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/embed-check", map[string]any{"origin": originOf(a.BaseURL())}, &res, actor); err != nil {
		return out, err
	}
	// The answer is shown as text only, in bounded amounts.
	for i, c := range res.Checks {
		if i == 12 {
			break
		}
		out.Checks = append(out.Checks, EmbedCheck{c.OK, truncateText(c.Label, 120), truncateText(c.Detail, 300)})
	}
	if len(res.Log) > 20 {
		res.Log = res.Log[len(res.Log)-20:]
	}
	for _, n := range res.Log {
		out.Log = append(out.Log, EmbedNote{n.At, truncateText(n.Kind, 20), truncateText(n.Text, 200)})
	}
	out.Verdict = truncateText(res.Verdict, 400)
	return out, nil
}

// frameHeaders fetches the home page as any visitor and returns what forbids frames there:
// WordPress itself sends nothing of the kind on public pages, so it comes from the web server
// or a plugin.
func (a *App) frameHeaders(ctx context.Context, address string) string {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "Lighthouse")
	resp, err := a.Probe.Do(req)
	if err != nil {
		return ""
	}
	resp.Body.Close()
	var found []string
	if v := strings.TrimSpace(resp.Header.Get("X-Frame-Options")); v != "" {
		found = append(found, "X-Frame-Options: "+truncateText(v, 60))
	}
	for _, policy := range resp.Header.Values("Content-Security-Policy") {
		for _, d := range strings.Split(policy, ";") {
			if d = strings.TrimSpace(d); strings.HasPrefix(strings.ToLower(d), "frame-ancestors") {
				found = append(found, "Content-Security-Policy: "+truncateText(d, 80))
			}
		}
	}
	return strings.Join(found, " · ")
}

// originOf reduces an address to scheme, host and port.
func originOf(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func orDash(s string) string {
	if s == "" {
		return "–"
	}
	return s
}

// LoginRequest describes a sign-in to the backend of a site.
type LoginRequest struct {
	// To: the backend screen to open (see LoginTarget).
	To string
	// Embed: the session is meant for a frame; FrameOrigin names the Lighthouse that frames it
	// when that is not the instance the site is coupled with (a site of a coupled instance).
	Embed       bool
	FrameOrigin string
	// Email: the address of the person; a WordPress account with it is signed in instead of the technical user.
	Email string
}

// OwnLoginMinConnector is the first connector that signs in only the person's own account,
// never the technical user.
const OwnLoginMinConnector = "0.23.0"

// cleanEmail returns a plausible address in lower case, or "".
func cleanEmail(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if len(v) > 200 || strings.Count(v, "@") != 1 || strings.ContainsAny(v, " \t\r\n<>,;\"'") || strings.HasPrefix(v, "@") || strings.HasSuffix(v, "@") {
		return ""
	}
	return v
}
