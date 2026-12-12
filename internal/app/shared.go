package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"lighthouse/internal/lang"
	"regexp"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// Notes shared between the Lighthouse instances of one site.
//
// Every instance leaves on the site what it decided about the findings there, its exceptions
// and its way of checking from outside. The report of the site carries what the other
// instances left; this instance applies those notes as long as it has none of its own. The
// instances never talk to each other, and none changes what another one left: setting a
// foreign note aside only concerns this instance.

// SharedMinConnector is the first connector that keeps the notes of the instances.
const SharedMinConnector = "0.24.0"

// SharedDecision is a decision about one finding as an instance left it on the site.
type SharedDecision struct {
	Key      string `json:"key"`
	Decision string `json:"decision"`
	Note     string `json:"note"`
	By       string `json:"by"`
	At       int64  `json:"at"`
	Basis    string `json:"basis"`
}

// SharedException is an exception of a site as an instance left it there.
type SharedException struct {
	Key  string `json:"key"`
	Path string `json:"path"`
	Note string `json:"note"`
	By   string `json:"by"`
	At   int64  `json:"at"`
}

// SharedEntry is what one other instance left on the site.
type SharedEntry struct {
	Instance   string            `json:"instance"`
	Decisions  []SharedDecision  `json:"decisions"`
	Exceptions []SharedException `json:"exceptions"`
	Probe      string            `json:"probe"`
	At         int64             `json:"at"`
}

var siteUID = regexp.MustCompile(`^[a-f0-9-]{36}$`)

func cleanUID(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if siteUID.MatchString(v) {
		return v
	}
	return ""
}

// foreignChoice is a decision of another instance this instance applies.
type foreignChoice struct {
	SharedDecision
	Instance string
}

// foreignDecisions picks per finding the newest decision of another instance that still holds
// and that this instance did not set aside after it was made.
func foreignDecisions(rep Report, ignores map[string]int64, now time.Time) map[string]foreignChoice {
	out := map[string]foreignChoice{}
	for _, e := range rep.Shared {
		for _, d := range e.Decisions {
			if d.Key == "" || d.Decision == "" {
				continue
			}
			if d.Decision == DecisionConfirmed && now.Sub(time.Unix(d.At, 0)) > ManualValidity {
				continue
			}
			if at, ok := ignores[store.ForeignDecision+"|"+d.Key]; ok && at >= d.At {
				continue
			}
			if old, ok := out[d.Key]; ok && old.At >= d.At {
				continue
			}
			out[d.Key] = foreignChoice{SharedDecision: d, Instance: reportText(e.Instance, 80)}
		}
	}
	return out
}

// ForeignException is an exception another instance left on a site, as this instance shows it.
type ForeignException struct {
	SharedException
	Instance string `json:"instance"`
	Title    string `json:"title"`
	// Ignored: this instance set the exception aside.
	Ignored bool `json:"ignored"`
}

func foreignExceptionKey(key, path string) string { return key + "|" + path }

// foreignExceptions lists the exceptions of the other instances of a site.
func foreignExceptions(rep Report, ignores map[string]int64) []ForeignException {
	var out []ForeignException
	seen := map[string]bool{}
	for _, e := range rep.Shared {
		for _, x := range e.Exceptions {
			if x.Key == "" || x.Path == "" || seen[e.Instance+"|"+x.Key+"|"+x.Path] {
				continue
			}
			seen[e.Instance+"|"+x.Key+"|"+x.Path] = true
			at, ignored := ignores[store.ForeignException+"|"+foreignExceptionKey(x.Key, x.Path)]
			out = append(out, ForeignException{SharedException: x, Instance: reportText(e.Instance, 80), Title: ExceptionTitle(x.Key), Ignored: ignored && at >= x.At})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// foreignProbe returns the newest way of checking from outside another instance chose for the site.
func foreignProbe(rep Report) (mode, instance string) {
	var at int64
	for _, e := range rep.Shared {
		if validProbeMode(e.Probe) && e.At >= at {
			mode, instance, at = e.Probe, reportText(e.Instance, 80), e.At
		}
	}
	return mode, instance
}

func reportOf(site store.Site) Report {
	var rep Report
	if site.Report != "" {
		json.Unmarshal([]byte(site.Report), &rep)
	}
	return rep
}

// ForeignExceptionsOf lists the exceptions the other instances of a site left there.
func (a *App) ForeignExceptionsOf(site store.Site) []ForeignException {
	list := foreignExceptions(reportOf(site), a.Store.ForeignIgnores(site.ID))
	if list == nil {
		return []ForeignException{}
	}
	return list
}

// SetForeignException sets an exception of another instance aside for this instance, or applies it again.
func (a *App) SetForeignException(site store.Site, key, path string, ignore bool, actor, ip string) error {
	found := false
	for _, x := range a.ForeignExceptionsOf(site) {
		found = found || (x.Key == key && x.Path == path)
	}
	if !found {
		return Invalid("errors.exception_missing")
	}
	var err error
	text := lang.Ref("auditlog.foreign_exception_ignored", lang.Params{"path": path})
	if ignore {
		var upTo int64
		for _, x := range a.ForeignExceptionsOf(site) {
			if x.Key == key && x.Path == path && x.At > upTo {
				upTo = x.At
			}
		}
		err = a.Store.IgnoreForeign(site.ID, store.ForeignException, foreignExceptionKey(key, path), upTo)
	} else {
		err = a.Store.UnignoreForeign(site.ID, store.ForeignException, foreignExceptionKey(key, path))
		text = lang.Ref("auditlog.foreign_exception_applied", lang.Params{"path": path})
	}
	if err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "security.exception_foreign", site.Name, text)
	a.recomputeAfterException(site.ID)
	return nil
}

// sharedPayload is what this instance leaves on a site: its own decisions, the exceptions of
// that site and its choice of checking from outside. Decisions taken over from other instances
// are not part of it.
func (a *App) sharedPayload(site store.Site) map[string]any {
	states, _ := a.Store.FindingStates(site.ID)
	decisions := []SharedDecision{}
	for key, st := range states {
		if st.Decision == "" {
			continue
		}
		decisions = append(decisions, SharedDecision{Key: key, Decision: st.Decision, Note: st.Note, By: st.AcceptedBy, At: st.AcceptedAt, Basis: st.Basis})
	}
	sort.Slice(decisions, func(i, j int) bool { return decisions[i].Key < decisions[j].Key })
	exceptions := []SharedException{}
	for _, e := range a.Store.SiteExceptionsList(site.ID) {
		exceptions = append(exceptions, SharedException{Key: e.Key, Path: e.Path, Note: e.Note, By: e.CreatedBy, At: e.CreatedAt})
	}
	probe := ""
	if validProbeMode(site.ProbeMode) {
		probe = site.ProbeMode
	}
	return map[string]any{"decisions": decisions, "exceptions": exceptions, "probe": probe}
}

// shareSecurity leaves the notes of this instance on the site when they changed since the last
// time. It runs in the background; when the site cannot be reached, the next evaluation tries
// again. A change while the site is being told is picked up right after.
func (a *App) shareSecurity(site store.Site) {
	if site.RemoteID != 0 || site.Status != "paired" || repo.CompareVersions(site.ConnectorVersion, SharedMinConnector) < 0 || a.Paused() {
		return
	}
	if _, busy := a.sharing.LoadOrStore(site.ID, true); busy {
		a.sharePending.Store(site.ID, true)
		return
	}
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		for {
			a.sharePending.Delete(site.ID)
			ok := a.shareOnce(site.ID)
			if _, again := a.sharePending.Load(site.ID); ok && again {
				continue
			}
			a.sharing.Delete(site.ID)
			// A change that came in between the last check and now starts another round.
			if _, again := a.sharePending.Load(site.ID); !ok || !again {
				return
			}
			if _, busy := a.sharing.LoadOrStore(site.ID, true); busy {
				return
			}
		}
	}()
}

// shareOnce sends the current notes when they differ from what the site holds; false when the
// site could not be told.
func (a *App) shareOnce(siteID string) bool {
	site, err := a.Store.Site(siteID)
	if err != nil {
		return false
	}
	payload := a.sharedPayload(site)
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	stored := a.Store.Setting("shared_hash:"+site.ID, "")
	if stored == hash {
		return true
	}
	// Nothing noted and nothing left on the site before: there is nothing to tell.
	if stored == "" && len(payload["decisions"].([]SharedDecision)) == 0 && len(payload["exceptions"].([]SharedException)) == 0 && payload["probe"] == "" {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if _, err := a.SendCommand(ctx, site, "security.share", payload, systemActor, 10*time.Minute); err != nil {
		return false
	}
	a.Store.SetSetting("shared_hash:"+site.ID, hash)
	return true
}

// ResetSiteSecurity evaluates a site as if it were new: the decisions and exceptions of this
// instance are gone, the notes of other instances are set aside, and a full scan follows. The
// protective switches stay as they are; they are settings on the site.
func (a *App) ResetSiteSecurity(ctx context.Context, site store.Site, actor, ip string) (string, error) {
	if site.RemoteID != 0 {
		if err := a.RemoteSecurity(ctx, site, "/security/reset", map[string]any{}, actor); err != nil {
			return "", err
		}
		return lang.Ref("checks.reset_remote", lang.Params{"instance": site.RemoteName}), nil
	}
	decisions, exceptions, err := a.Store.ResetSiteSecurity(site.ID)
	if err != nil {
		return "", err
	}
	rep := reportOf(site)
	set := 0
	for _, e := range rep.Shared {
		for _, d := range e.Decisions {
			a.Store.IgnoreForeign(site.ID, store.ForeignDecision, d.Key, d.At)
			set++
		}
		for _, x := range e.Exceptions {
			a.Store.IgnoreForeign(site.ID, store.ForeignException, foreignExceptionKey(x.Key, x.Path), x.At)
			set++
		}
	}
	counts := lang.Params{"decisions": lang.Ref("checks.n_decisions", lang.Params{"count": decisions}), "exceptions": lang.Ref("checks.n_exceptions", lang.Params{"count": exceptions}), "foreign": lang.Ref("checks.n_foreign", lang.Params{"count": set})}
	text := lang.Ref("auditlog.security_reset", counts)
	if set > 0 {
		text = lang.Ref("auditlog.security_reset_foreign", counts)
	}
	a.Store.Audit(actor, ip, "security.reset", site.Name, text)
	a.RecomputeSecurity(site.ID)
	if fresh, err := a.Store.Site(site.ID); err == nil {
		site = fresh
	}
	msg, err := a.SecurityCheckNow(ctx, site, actor)
	if err != nil {
		return lang.Ref("checks.reset_scan_failed", lang.Params{"error": err.Error()}), nil
	}
	return lang.Ref("checks.reset_done", lang.Params{"message": msg}), nil
}

// siteErrorText is what is kept as the last error of a site. A refusal that the interface
// shows as a state of its own is kept as a reference, whatever language the site answers in.
func siteErrorText(err error) string {
	var ce *CommandError
	if errors.As(err, &ce) && ce.Code == "NOT_APPROVED" {
		return "@command.not_approved"
	}
	return err.Error()
}
