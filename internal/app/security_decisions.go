package app

import (
	"context"
	"errors"
	"fmt"
	"lighthouse/internal/lang"
	"net/http"
	"strings"

	"lighthouse/internal/store"
)

// ScanException leaves a file out of a finding of the file check, on one site or on all.
type ScanException = store.ScanException

// AddScanException records an exception and evaluates the affected sites again.
func (a *App) AddScanException(siteID, key, path, note, actor, ip string) error {
	path = strings.TrimSpace(path)
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 300 {
		return Invalid("errors.reason_too_long")
	}
	if !fileFindings[key] || path == "" || len(path) > 300 {
		return Invalid("errors.finding_no_exceptions")
	}
	key = exceptionKey(key)
	// A folder covers everything below it; the whole tree or a path that climbs out never does.
	if path == "/" || strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.Contains(path, "\\") {
		return Invalid("errors.path_invalid")
	}
	name := "@checks.all_sites"
	if siteID != "" {
		site, err := a.Store.Site(siteID)
		if err != nil {
			return err
		}
		name = site.Name
	}
	if err := a.Store.AddScanException(store.ScanException{SiteID: siteID, Key: key, Path: path, CreatedBy: actor, Note: note}); err != nil {
		return err
	}
	params := lang.Params{"path": path, "check": securityChecks[securityIndex[key]].Title, "note": note}
	detail := lang.Ref("auditlog.exception_added", params)
	if note != "" {
		detail = lang.Ref("auditlog.exception_added_note", params)
	}
	a.Store.Audit(actor, ip, "security.exception", name, detail)
	a.recomputeAfterException(siteID)
	return nil
}

// ExceptionTitle names the check an exception belongs to.
func ExceptionTitle(key string) string {
	if i, ok := securityIndex[key]; ok {
		return securityChecks[i].Title
	}
	return key
}

// RemoteExceptions reads the exceptions that apply to a site of a coupled instance there.
func (a *App) RemoteExceptions(ctx context.Context, site store.Site, actor string) ([]store.ScanException, error) {
	ri, err := a.remoteOf(site)
	if err != nil {
		return nil, err
	}
	var res struct {
		Exceptions []store.ScanException `json:"exceptions"`
	}
	if err := a.remoteCall(ctx, ri, http.MethodGet, "/sites/"+site.RemoteSiteID+"/security/exceptions", nil, &res, actor); err != nil {
		if unknownEndpoint(err) {
			return nil, FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "0.31"})
		}
		return nil, err
	}
	out := []store.ScanException{}
	for i, e := range res.Exceptions {
		if i == 500 {
			break
		}
		// Shown as text only; the ids belong to the other instance.
		out = append(out, store.ScanException{ID: e.ID, SiteID: map[bool]string{true: site.ID, false: ""}[e.SiteID != ""], Key: truncateText(e.Key, 60),
			Path: truncateText(e.Path, 300), CreatedBy: truncateText(e.CreatedBy, 120), CreatedAt: e.CreatedAt, Note: truncateText(e.Note, 300)})
	}
	return out, nil
}

// RemoveRemoteException asks the instance a site belongs to to remove one of the exceptions of the site.
func (a *App) RemoveRemoteException(ctx context.Context, site store.Site, id int64, actor string) error {
	ri, err := a.remoteOf(site)
	if err != nil {
		return err
	}
	if err := a.remoteCall(ctx, ri, http.MethodDelete, fmt.Sprintf("/sites/%s/security/exceptions/%d", site.RemoteSiteID, id), nil, nil, actor); err != nil {
		return err
	}
	a.syncRemote(ctx, ri, site.RemoteSiteID)
	return nil
}

// RemoteSecurity hands a decision or an exception about a site of a coupled instance to that
// instance, which records it as its own, and takes the new state of the site over.
func (a *App) RemoteSecurity(ctx context.Context, site store.Site, path string, body map[string]any, actor string) error {
	ri, err := a.remoteOf(site)
	if err != nil {
		return err
	}
	if err := a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+path, body, nil, actor); err != nil {
		if unknownEndpoint(err) {
			return FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "0.26"})
		}
		return err
	}
	a.syncRemote(ctx, ri, site.RemoteSiteID)
	return nil
}

// ExceptionMatches says whether an exception covers a file: the same path, or a folder (ending
// in a slash) the file lies in.
func ExceptionMatches(set map[string]bool, name string) bool {
	if set[name] {
		return true
	}
	for p := range set {
		if strings.HasSuffix(p, "/") && strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// RemoveScanException deletes an exception.
func (a *App) RemoveScanException(id int64, actor, ip string) error {
	e, err := a.Store.DeleteScanException(id)
	if err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "security.exception_removed", "", lang.Ref("auditlog.exception_removed", lang.Params{"path": e.Path}))
	a.recomputeAfterException(e.SiteID)
	return nil
}

func (a *App) recomputeAfterException(siteID string) {
	if siteID != "" {
		a.RecomputeSecurity(siteID, true)
		return
	}
	sites, _ := a.Store.Sites()
	for _, s := range sites {
		a.RecomputeSecurity(s.ID, true)
	}
}

// Decisions about a finding.
const (
	DecisionAccepted   = "accepted"   // the risk is known and taken
	DecisionIrrelevant = "irrelevant" // does not matter for this site
	DecisionConfirmed  = "confirmed"  // a check by hand that somebody vouches for
	DecisionIntended   = "intended"   // no fault: the site is meant to be like this (a false alarm)
)

// DecideFinding records the decision about a finding of a site; an empty decision opens it
// again. Only checks by hand can be confirmed: what Lighthouse checks itself turns green
// when the cause is gone, not because somebody says so.
func (a *App) DecideFinding(site store.Site, key, decision, note, actor string) error {
	manual := false
	for _, c := range manualChecks {
		manual = manual || c.Key == key
	}
	_, known := securityIndex[key]
	if !known && !manual && !strings.HasPrefix(key, advisoryPrefix) {
		return Invalid("errors.finding_unknown")
	}
	switch decision {
	case "", DecisionAccepted, DecisionIrrelevant:
	case DecisionIntended:
		// A known vulnerability is never meant to be there.
		if strings.HasPrefix(key, advisoryPrefix) {
			return Invalid("errors.vulnerability_not_intended")
		}
	case DecisionConfirmed:
		if !manual {
			return Invalid("errors.confirm_manual_only")
		}
	default:
		return Invalid("errors.decision_unknown")
	}
	if len([]rune(note)) > 300 {
		return Invalid("errors.note_too_long")
	}
	// Opening a finding again also sets aside what another instance decided about it.
	if decision == "" {
		var upTo int64
		for _, e := range reportOf(site).Shared {
			for _, d := range e.Decisions {
				if d.Key == key && d.At > upTo {
					upTo = d.At
				}
			}
		}
		if upTo > 0 {
			a.Store.IgnoreForeign(site.ID, store.ForeignDecision, key, upTo)
		}
	}
	if err := a.Store.DecideFinding(site.ID, key, decision, actor, strings.TrimSpace(note), basisOf(a.findingFiles(site.ID, key))); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Fail(http.StatusNotFound, "NOT_FOUND", "errors.finding_gone")
		}
		return err
	}
	a.RecomputeSecurity(site.ID)
	return nil
}

// AcceptFinding marks a finding of a site as accepted or opens it again.
func (a *App) AcceptFinding(site store.Site, key, note, actor string, accept bool) error {
	decision := ""
	if accept {
		decision = DecisionAccepted
	}
	return a.DecideFinding(site, key, decision, note, actor)
}

// foreignApplies says whether a decision of another instance fits the finding as it stands here:
// the same rules as for an own decision, and for findings about files the same files.
func foreignApplies(fc foreignChoice, f Finding) bool {
	switch fc.Decision {
	case DecisionAccepted, DecisionIrrelevant:
	case DecisionIntended:
		if strings.HasPrefix(f.Key, advisoryPrefix) {
			return false
		}
	case DecisionConfirmed:
		if !f.Manual {
			return false
		}
	default:
		return false
	}
	if fileFindings[f.Key] && (fc.Basis == "" || newFiles(fc.Basis, f.Files)) {
		return false
	}
	return true
}
