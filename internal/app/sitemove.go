package app

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// SiteMove moves a site to a new address: the site rewrites every reference to its old address,
// and Lighthouse reaches it at the new one afterwards.
const SiteMove = "site.move"

// MoveMinConnector is the first connector that moves a site.
const MoveMinConnector = "0.49.0"

// NewSiteAddress checks a new address for a site: http or https, a host, an optional path.
func NewSiteAddress(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	host := strings.ToLower(u.Host)
	for _, r := range host {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == ':') {
			return "", false
		}
	}
	path := strings.Trim(u.EscapedPath(), "/")
	out := u.Scheme + "://" + host
	if path != "" {
		out += "/" + path
	}
	return out, true
}

// movedEndpoint is the address of the connector once the site lives at the new address.
func movedEndpoint(site store.Site, home string) (string, bool) {
	ep, err := url.Parse(site.Endpoint)
	if err != nil {
		return "", false
	}
	old, err := url.Parse(site.URL)
	if err != nil {
		return "", false
	}
	base := strings.TrimSuffix(old.Path, "/")
	if !strings.HasPrefix(ep.Path, base+"/") && ep.Path != base {
		return "", false
	}
	rest := strings.TrimPrefix(ep.Path, base)
	out := home + rest
	if ep.RawQuery != "" {
		out += "?" + ep.RawQuery
	}
	return out, true
}

// moveAllowed tells why a site cannot be moved from here, or nothing.
func moveAllowed(site store.Site) string {
	switch {
	case site.RemoteID != 0:
		return "@jobs.reason_move_remote"
	case site.Mode == "pull":
		return "@jobs.reason_move_pull"
	case SiteRole(site) == "secondary":
		return "@jobs.reason_move_secondary"
	case repo.CompareVersions(site.ConnectorVersion, MoveMinConnector) < 0:
		return lang.Ref("jobs.reason_connector_min", lang.Params{"version": MoveMinConnector})
	case !SiteHasCap(site, protocol.CapRestore):
		return "@jobs.reason_not_allowed"
	}
	return ""
}

// planMove plans moving one site to a new address.
func (a *App) planMove(req JobRequest, site store.Site, actor string) ([]plannedItem, string) {
	if reason := moveAllowed(site); reason != "" {
		return nil, reason
	}
	home, ok := NewSiteAddress(req.NewURL)
	if !ok {
		return nil, "@jobs.reason_move_address"
	}
	if strings.EqualFold(strings.TrimSuffix(site.URL, "/"), home) {
		return nil, "@jobs.reason_move_same"
	}
	if _, ok := movedEndpoint(site, home); !ok {
		return nil, "@jobs.reason_move_address"
	}
	return []plannedItem{{site: site, level: auth.LevelManage, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: SiteMove,
		Label: lang.Ref("jobs.label_move", lang.Params{"url": home}), Args: itemArgs(actor, map[string]any{"home": home})}}}, ""
}

// itemHome reads the new address out of a planned move.
func itemHome(item store.JobItem) string {
	var args map[string]any
	json.Unmarshal([]byte(item.Args), &args)
	home, _ := args["home"].(string)
	return home
}

// restoreSucceeded tells whether the restore before a move in the same job ended well.
func restoreSucceeded(job store.Job, move store.JobItem) bool {
	found := false
	for _, it := range job.Items {
		if it.ID < move.ID && it.SiteID == move.SiteID && it.Command == BackupRestore {
			found = true
			if it.Status != "ok" {
				return false
			}
		}
	}
	return found
}

type moveStatus struct {
	Status    string `json:"status"`
	Table     int    `json:"table"`
	Tables    int    `json:"tables"`
	Rewritten int    `json:"rewritten"`
	Home      string `json:"home"`
}

// runMove first makes sure the site answers at the new address, signed with its own key, then
// lets it rewrite its addresses and takes the new address over.
func (a *App) runMove(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	audit := func(status, message string) (string, string) {
		action := "job.item_ok"
		if status != "ok" {
			action = "job.item_failed"
		}
		a.Store.Audit(actor, "", action, site.Name, lang.Pair(item.Label, message))
		return status, message
	}
	if reason := moveAllowed(site); reason != "" {
		return audit("failed", reason)
	}
	if after, _ := args["after_restore"].(bool); after {
		// Part of a restore: only when the restore itself went through.
		if job, err := a.Store.Job(item.JobID); err != nil || !restoreSucceeded(job, item) {
			return audit("failed", "@jobs.move_after_failed_restore")
		}
	}
	home, _ := args["home"].(string)
	endpoint, ok := movedEndpoint(site, home)
	if !ok {
		return audit("failed", "@jobs.reason_move_address")
	}
	moved := site
	moved.Endpoint = endpoint
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	// Only the site itself can answer signed with its key: then the new address leads to it.
	if _, err := a.SendCommand(ctx, moved, "ping", nil, actor, 30*time.Second); err != nil {
		return audit("failed", lang.Ref("jobs.move_not_reachable", lang.Params{"url": home, "error": lang.Render(err.Error())}))
	}
	send := func(command string, cargs map[string]any, out any) error {
		var err error
		for attempt := 0; attempt < 5; attempt++ {
			var data json.RawMessage
			data, err = a.SendCommand(ctx, moved, command, cargs, actor, 2*time.Minute)
			if err == nil {
				if json.Unmarshal(data, out) != nil {
					return &CommandError{"BAD_ANSWER", "@command.unexpected"}
				}
				return nil
			}
			ce, ok := err.(*CommandError)
			if !ok || (ce.Code != "TRANSPORT" && ce.Code != "TIMEOUT" && ce.Code != "UNAVAILABLE") || command == "move.start" {
				return err
			}
			select {
			case <-a.stop:
				return &CommandError{"STOPPED", "@command.restarted"}
			case <-time.After(10 * time.Second):
			}
		}
		return err
	}
	var st moveStatus
	if err := send("move.start", map[string]any{"home": home}, &st); err != nil {
		return audit("failed", err.Error())
	}
	for st.Status != "done" {
		select {
		case <-a.stop:
			return audit("failed", "@command.restarted")
		case <-ctx.Done():
			return audit("failed", "@command.timeout")
		default:
		}
		if st.Status != "working" {
			return audit("failed", "@command.unexpected")
		}
		if err := send("move.step", map[string]any{}, &st); err != nil {
			return audit("failed", err.Error())
		}
		a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.move_progress", lang.Params{"done": st.Table, "all": st.Tables})))
	}
	oldURL := site.URL
	if err := a.Store.MoveSite(site.ID, home, endpoint); err != nil {
		return audit("failed", err.Error())
	}
	a.Store.Audit(actor, "", "site.moved", site.Name, lang.Pair(oldURL, home))
	if fresh, err := a.Store.Site(site.ID); err == nil {
		rctx, rcancel := context.WithTimeout(context.Background(), time.Minute)
		a.RefreshSite(rctx, fresh, actor)
		rcancel()
	}
	return audit("ok", lang.Ref("jobs.move_done", lang.Params{"url": home, "rows": st.Rewritten}))
}
