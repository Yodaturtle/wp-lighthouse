package app

import (
	"context"
	"encoding/json"
	"fmt"
	"lighthouse/internal/lang"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// A staging copy is built and removed by the connector in steps of a few seconds each; Lighthouse
// drives the steps and reports the progress. The copy lives next to the site on the same webspace,
// in a sub folder or in an empty web root of its own, and uses the same database with its own
// table prefix.

// StagingRequest describes where a copy is built.
type StagingRequest struct {
	// Mode is "subdir" (a sub folder of the site, Name) or "path" (an empty folder Dir served at URL).
	Mode string `json:"mode"`
	Name string `json:"name,omitempty"`
	Dir  string `json:"dir,omitempty"`
	URL  string `json:"url,omitempty"`
	// Rebuild removes an existing copy first.
	Rebuild bool `json:"rebuild,omitempty"`
	// Scope says what "staging.publish" transfers to the site: "files" or "all".
	Scope string `json:"scope,omitempty"`
}

// Job item commands of the staging copy.
const (
	StagingCreate  = "staging.create"
	StagingDelete  = "staging.delete"
	StagingPublish = "staging.publish"
)

// StagingMinConnector is the first connector that builds staging copies.
const StagingMinConnector = "0.17.0"

// StagingPublishMinConnector is the first connector that transfers a copy back to its site.
const StagingPublishMinConnector = "1.7.0"

// stagingPublishAllowed says why the copy of a site cannot be transferred to it, or "": there has
// to be a finished copy, and a backup of the site has to be possible, as one is made first.
func stagingPublishAllowed(site store.Site, scope string) string {
	if reason := stagingAllowed(site); reason != "" {
		return reason
	}
	if repo.CompareVersions(site.ConnectorVersion, StagingPublishMinConnector) < 0 {
		return lang.Ref("jobs.reason_connector_min", lang.Params{"version": StagingPublishMinConnector})
	}
	if scope != "files" && scope != "all" {
		return "@jobs.reason_publish_scope"
	}
	var rep struct {
		Staging struct {
			Current *struct {
				Status string `json:"status"`
			} `json:"current"`
		} `json:"staging"`
	}
	if json.Unmarshal([]byte(site.Report), &rep) != nil || rep.Staging.Current == nil || rep.Staging.Current.Status != "ready" {
		return "@jobs.reason_no_ready_copy"
	}
	if reason := backupAllowed(site); reason != "" {
		return lang.Ref("jobs.reason_publish_backup", lang.Params{"reason": reason})
	}
	return ""
}

// publishLabel names the transfer of a copy to its site.
func publishLabel(scope string) string {
	if scope == "all" {
		return lang.Ref("jobs.label_staging_publish_all", nil)
	}
	return lang.Ref("jobs.label_staging_publish_files", nil)
}

var (
	stagingName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	windowsDrive = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// check validates the request as far as Lighthouse can; the connector checks the folder and the address itself.
func (r *StagingRequest) check() string {
	switch r.Mode {
	case "subdir":
		r.Name = strings.ToLower(strings.TrimSpace(r.Name))
		if !stagingName.MatchString(r.Name) || r.Name == "wp-admin" || r.Name == "wp-content" || r.Name == "wp-includes" {
			return "@jobs.reason_subdir_name"
		}
		r.Dir, r.URL = "", ""
	case "path":
		r.Dir = strings.TrimSpace(r.Dir)
		if !strings.HasPrefix(r.Dir, "/") && !windowsDrive.MatchString(r.Dir) || strings.Contains(r.Dir, "..") || len(r.Dir) > 500 {
			return "@jobs.reason_full_path"
		}
		r.Dir = path.Clean(strings.ReplaceAll(r.Dir, "\\", "/"))
		u, err := url.Parse(strings.TrimSpace(r.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "@jobs.reason_copy_url"
		}
		r.URL = strings.TrimRight(u.String(), "/")
		r.Name = ""
	default:
		return "@jobs.reason_copy_target"
	}
	return ""
}

func (r StagingRequest) args() map[string]any {
	out := map[string]any{"mode": r.Mode}
	if r.Mode == "subdir" {
		out["name"] = r.Name
	} else {
		out["dir"], out["url"] = r.Dir, r.URL
	}
	return out
}

// stagingAllowed says why a site cannot have a copy built or removed, or "".
func stagingAllowed(site store.Site) string {
	switch {
	case !SiteHasCap(site, protocol.CapStaging):
		return "@jobs.reason_not_allowed"
	case repo.CompareVersions(site.ConnectorVersion, StagingMinConnector) < 0:
		return lang.Ref("jobs.reason_connector_min", lang.Params{"version": StagingMinConnector})
	case site.Mode == "pull":
		return "@jobs.reason_not_in_pull"
	}
	return ""
}

// stagingProgress is the answer of the connector to every staging command.
type stagingProgress struct {
	Status  string `json:"status"` // none, building, ready, deleting, failed
	Percent int    `json:"percent"`
	Message string `json:"message"`
}

// runStaging builds or removes the copy of a site, step by step.
func (a *App) runStaging(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	defer cancel()
	finish := func(status, message string) (string, string) {
		action := "job.item_ok"
		if status != "ok" {
			action = "job.item_failed"
		}
		a.Store.Audit(actor, "", action, site.Name, lang.Pair(item.Label, message))
		// Whatever happened, the site reports the state of its copy.
		if fresh, err := a.Store.Site(site.ID); err == nil {
			rctx, rcancel := context.WithTimeout(context.Background(), 70*time.Second)
			a.RefreshSite(rctx, fresh, actor)
			rcancel()
		}
		return status, message
	}
	send := func(command string, cargs map[string]any) (stagingProgress, error) {
		var p stagingProgress
		var err error
		// A step that got lost on the way is simply asked for again: every step continues where the last one ended.
		for attempt := 0; attempt < 5; attempt++ {
			var data json.RawMessage
			cctx, ccancel := context.WithTimeout(ctx, 2*time.Minute)
			data, err = a.sendCommand(cctx, site, command, cargs, actor, 90*time.Second, keys.RandomToken(16))
			ccancel()
			if err == nil {
				if jerr := json.Unmarshal(data, &p); jerr != nil || p.Status == "" {
					return p, &CommandError{"BAD_ANSWER", "@command.unexpected"}
				}
				return p, nil
			}
			ce, ok := err.(*CommandError)
			if !ok || (ce.Code != "TRANSPORT" && ce.Code != "TIMEOUT" && ce.Code != "UNAVAILABLE") || command != "staging.step" {
				return p, err
			}
			select {
			case <-a.stop:
				return p, &CommandError{"STOPPED", "@command.restarted"}
			case <-time.After(5 * time.Second):
			}
		}
		return p, err
	}
	// drive asks for steps until the copy reaches one of the wanted states.
	drive := func(p stagingProgress, until string) (stagingProgress, error) {
		for p.Status != until && p.Status != "failed" {
			a.Store.SetItemProgress(item.ID, fmt.Sprintf("%d %% · %s", p.Percent, p.Message))
			select {
			case <-a.stop:
				return p, &CommandError{"STOPPED", "@command.restarted_staging"}
			case <-ctx.Done():
				return p, &CommandError{"TIMEOUT", "@command.staging_timeout"}
			default:
			}
			var err error
			if p, err = send("staging.step", map[string]any{}); err != nil {
				return p, err
			}
		}
		return p, nil
	}
	// drivePublish asks for steps while the copy is transferred; it ends with "ready" again.
	drivePublish := func(p stagingProgress) (stagingProgress, error) {
		for p.Status == "publishing" {
			a.Store.SetItemProgress(item.ID, fmt.Sprintf("%d %% · %s", p.Percent, p.Message))
			select {
			case <-a.stop:
				return p, &CommandError{"STOPPED", "@command.restarted_staging"}
			case <-ctx.Done():
				return p, &CommandError{"TIMEOUT", "@command.staging_timeout"}
			default:
			}
			var err error
			if p, err = send("staging.step", map[string]any{}); err != nil {
				return p, err
			}
		}
		return p, nil
	}
	remove := func() error {
		p, err := send("staging.delete", map[string]any{})
		if err != nil {
			return err
		}
		if p, err = drive(p, "none"); err != nil {
			return err
		}
		if p.Status == "failed" {
			return &CommandError{"FAILED", p.Message}
		}
		return nil
	}

	if item.Command == StagingDelete {
		if err := remove(); err != nil {
			return finish("failed", err.Error())
		}
		return finish("ok", "@command.staging_deleted")
	}
	if item.Command == StagingPublish {
		scope, _ := args["scope"].(string)
		if scope != "files" && scope != "all" {
			return finish("failed", "@jobs.reason_publish_scope")
		}
		// The site as it is now is kept first; without that backup nothing is transferred.
		a.Store.SetItemProgress(item.ID, lang.Ref("command.publish_backup", nil))
		if status, message := a.runBackup(item, site, map[string]any{}, actor); status != "ok" {
			return finish("failed", lang.Ref("command.publish_backup_failed", lang.Params{"reason": message}))
		}
		p, err := send("staging.publish", map[string]any{"scope": scope})
		if err != nil {
			return finish("failed", err.Error())
		}
		if p, err = drivePublish(p); err != nil {
			return finish("failed", err.Error())
		}
		if p.Status == "failed" {
			return finish("failed", p.Message)
		}
		return finish("ok", p.Message)
	}
	var req StagingRequest
	raw, _ := json.Marshal(args["staging"])
	json.Unmarshal(raw, &req)
	if problem := req.check(); problem != "" {
		return finish("failed", lang.Ref("jobs.invalid_request", lang.Params{"reason": problem}))
	}
	if req.Rebuild {
		if err := remove(); err != nil {
			return finish("failed", err.Error())
		}
	}
	p, err := send("staging.start", req.args())
	if err != nil {
		return finish("failed", err.Error())
	}
	if p, err = drive(p, "ready"); err != nil {
		return finish("failed", err.Error())
	}
	if p.Status == "failed" {
		return finish("failed", p.Message)
	}
	return finish("ok", p.Message)
}
