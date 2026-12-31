package app

import (
	"context"
	"fmt"
	"lighthouse/internal/lang"
	"net/http"
	"strings"
	"time"

	"lighthouse/internal/store"
)

// remoteLogin obtains the one-time backend login from the owning instance.
func (a *App) remoteLogin(ctx context.Context, site store.Site, actor string, req LoginRequest) (string, map[string]string, error) {
	ri, err := a.remoteOf(site)
	if err != nil {
		return "", nil, err
	}
	var res struct {
		URL    string            `json:"url"`
		Token  string            `json:"token"`
		Fields map[string]string `json:"fields"`
	}
	body := map[string]any{"to": req.To}
	if req.Email != "" {
		body["email"] = req.Email
	}
	if req.Embed {
		body["embed"], body["frame_origin"] = true, req.FrameOrigin
	}
	if err := a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/login", body, &res, actor); err != nil {
		return "", nil, err
	}
	fields := map[string]string{}
	for _, k := range []string{"token", "ticket", "signature"} {
		if v := res.Fields[k]; v != "" {
			fields[k] = v
		}
	}
	if len(fields) == 0 && res.Token != "" {
		fields["token"] = res.Token // instances before 0.9
	}
	// The hand-over posts to this address; it has to be the site itself and nothing the other instance made up.
	target, err := parseHTTPURL(res.URL)
	own, err2 := parseHTTPURL(site.URL)
	if err != nil || err2 != nil || target.Host != own.Host || target.Scheme != own.Scheme || len(fields) == 0 {
		return "", nil, FailP(http.StatusBadGateway, "REMOTE", "errors.remote_login_url", lang.Params{"name": ri.Name})
	}
	return res.URL, fields, nil
}

// runRemoteItem executes a job item on a site of a coupled instance: the owning instance
// plans and runs its own job, and its result becomes the result of the item.
func (a *App) runRemoteItem(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	limit := 20 * time.Minute
	if action, _ := args["action"].(string); strings.HasPrefix(action, "staging.") {
		limit = 4 * time.Hour // a copy of a large site takes its time
	}
	ctx, cancel := context.WithTimeout(a.itemContext(item.ID), limit)
	defer cancel()
	finish := func(status, message string) (string, string) { return a.itemDone(item, site, actor, status, message) }
	if item.Command == "report" {
		if err := a.remoteRefresh(ctx, site, actor); err != nil {
			return finish("failed", err.Error())
		}
		return finish("ok", "@remote_texts.inventory_done")
	}
	ri, err := a.remoteOf(site)
	if err != nil {
		return finish("failed", err.Error())
	}
	if args["action"] == "repo.install" {
		// The package goes over first; the other instance signs it with its own key.
		id, _ := args["version_id"].(float64)
		v, err := a.Store.Version(int64(id))
		if err != nil {
			return finish("failed", "@jobs.msg_version_removed")
		}
		remoteID, err := a.sendPackage(ctx, a.packageRemote(ri), v, actor)
		if err != nil {
			return finish("failed", err.Error())
		}
		args["version_id"] = remoteID
	}
	args["site_ids"] = []string{site.RemoteSiteID}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := a.remoteCall(ctx, ri, http.MethodPost, "/jobs", args, &created, actor); err != nil {
		return finish("failed", err.Error())
	}
	defer func() {
		if a.active.cancelled(item.ID) {
			a.cancelRemoteJob(ri, created.ID, actor)
		}
	}()
	var job store.Job
	for {
		if err := a.remoteCall(ctx, ri, http.MethodGet, fmt.Sprintf("/jobs/%d", created.ID), nil, &job, actor); err != nil {
			return finish("failed", lang.Ref("remote_texts.result_unknown", lang.Params{"error": err.Error()}))
		}
		if job.Open == 0 {
			break
		}
		a.Store.SetItemProgress(item.ID, remoteProgress(ri.Name, job))
		select {
		case <-ctx.Done():
			return finish("failed", lang.Ref("remote_texts.timeout", lang.Params{"instance": ri.Name}))
		case <-a.stop:
			return finish("failed", "@command.restarted")
		case <-time.After(2 * time.Second):
		}
	}
	a.syncRemote(ctx, ri, site.RemoteSiteID)
	var failed, done []string
	cancelled := 0
	parts := job.Items[:0:0]
	for _, it := range job.Items {
		// The closing inventory of the other instance is not a result of its own.
		if it.Command != store.FinalReport {
			parts = append(parts, it)
		}
	}
	job.Items = parts
	for _, it := range job.Items {
		line := it.Label + ": " + lang.Render(it.Message)
		if it.Status == "ok" {
			done = append(done, line)
		} else {
			if it.Status == statusCancelled {
				cancelled++
			}
			failed = append(failed, line)
		}
	}
	if cancelled > 0 && cancelled == len(failed) {
		// Ended by somebody at the other instance: not a failure here either.
		a.Store.Audit(actor, "", "job.item_cancelled", site.Name, lang.Pair(item.Label, "@jobs.cancelled_there"))
		return statusCancelled, "@jobs.cancelled_there"
	}
	if len(failed) > 0 {
		return finish("failed", lang.Ref("remote_texts.failed_of", lang.Params{"failed": len(failed), "total": len(job.Items), "lines": truncateText(strings.Join(failed, " · "), 560)}))
	}
	if len(done) == 1 {
		return finish("ok", job.Items[0].Message)
	}
	return finish("ok", lang.Ref("remote_texts.parts_done", lang.Params{"count": len(done), "lines": truncateText(strings.Join(done, " · "), 560)}))
}

// unknownEndpoint reports whether a coupled instance does not know the endpoint that was asked
// for. Instances before the language pack only sent the German message, hence the second test.
func unknownEndpoint(err error) bool {
	e, ok := err.(*Error)
	return ok && e.Code == "NOT_FOUND" && (e.Key == "errors.unknown_endpoint" || strings.Contains(e.Message, "Endpunkt"))
}

// remoteProgress says how far the job of another instance has come, for the live view.
func remoteProgress(instance string, job store.Job) string {
	total, done, running := 0, 0, ""
	for _, it := range job.Items {
		if it.Command == store.FinalReport {
			continue
		}
		total++
		switch it.Status {
		case "queued":
		case "running":
			if running == "" {
				running = it.Label
			}
		default:
			done++
		}
	}
	running = truncateText(running, 200)
	params := lang.Params{"instance": instance, "done": done, "total": total, "running": running}
	switch {
	case total > 1 && running != "":
		return lang.Ref("remote_texts.progress_of_running", params)
	case total > 1:
		return lang.Ref("remote_texts.progress_of", params)
	case running != "":
		return lang.Ref("remote_texts.progress_running", params)
	}
	return lang.Ref("remote_texts.progress", params)
}
