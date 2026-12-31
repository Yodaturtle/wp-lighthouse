package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// statusCancelled marks a part of a job that somebody ended before it was through.
const statusCancelled = "cancelled"

// cancelNote starts every text about a cancelled part.
const cancelNote = "@jobs.cancelled"

// activeItems are the parts a worker of this process is busy with. A running part that is not
// in here waits for the site to report its result.
type activeItems struct {
	mu sync.Mutex
	m  map[int64]*activeItem
}

type activeItem struct {
	ctx       context.Context
	stop      context.CancelFunc
	cancelled bool
}

func newActiveItems() *activeItems { return &activeItems{m: map[int64]*activeItem{}} }

func (l *activeItems) begin(id int64) {
	ctx, stop := context.WithCancel(context.Background())
	l.mu.Lock()
	l.m[id] = &activeItem{ctx: ctx, stop: stop}
	l.mu.Unlock()
}

// end removes a part and reports whether it was cancelled.
func (l *activeItems) end(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	it := l.m[id]
	if it == nil {
		return false
	}
	delete(l.m, id)
	it.stop()
	return it.cancelled
}

// cancel ends the work on a part. It reports false when no worker is busy with it.
func (l *activeItems) cancel(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	it := l.m[id]
	if it == nil {
		return false
	}
	it.cancelled = true
	it.stop()
	return true
}

func (l *activeItems) cancelled(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m[id] != nil && l.m[id].cancelled
}

func (l *activeItems) has(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m[id] != nil
}

// itemContext is the context of the work on a part: it ends when the part is cancelled.
func (a *App) itemContext(id int64) context.Context {
	a.active.mu.Lock()
	defer a.active.mu.Unlock()
	if it := a.active.m[id]; it != nil {
		return it.ctx
	}
	return context.Background()
}

// itemDone notes the result of a part in the log. A part that was cancelled says so instead of
// the error the interruption caused; what was finished all the same keeps its result.
func (a *App) itemDone(item store.JobItem, site store.Site, actor, status, message string) (string, string) {
	action := "job.item_ok"
	if status != "ok" {
		action = "job.item_failed"
		if a.active.cancelled(item.ID) {
			action, status = "job.item_cancelled", statusCancelled
			if !strings.HasPrefix(message, cancelNote) {
				message = "@jobs.cancelled_work"
			}
		}
	}
	a.Store.Audit(actor, "", action, site.Name, lang.Pair(item.Label, message))
	return status, message
}

// AnswerDeadline returns until when the result of a running part is waited for, and whether it
// waits for its site at all: a part a worker is busy with does not.
func (a *App) AnswerDeadline(item store.JobItem) (int64, bool) {
	if item.Status != "running" || a.active.has(item.ID) {
		return 0, false
	}
	return item.StartedAt + int64(pullAnswerLifetime/time.Second), true
}

// CancelItems ends the open parts of a job that keep accepts and returns how many. Parts that
// wait are not carried out any more; the work on a running one stops as soon as its current
// request ends. A command a site already has cannot be called back: its result, should it still
// come, replaces the note. When halted, no step that makes up for a cancelled one is added.
func (a *App) CancelItems(job store.Job, keep func(store.JobItem) bool, actor, ip string, halted bool) int {
	open := func(it store.JobItem) bool { return it.Status == "queued" || it.Status == "running" }
	chosen := map[int64]bool{}
	rest := map[string]bool{} // sites with parts that go on
	for _, it := range job.Items {
		if it.Command == store.FinalReport || !open(it) {
			continue
		}
		if keep(it) {
			chosen[it.ID] = true
		} else {
			rest[it.SiteID] = true
		}
	}
	touched := map[string]bool{}
	for _, it := range job.Items {
		touched[it.SiteID] = touched[it.SiteID] || chosen[it.ID]
	}
	for _, it := range job.Items {
		// The closing inventory of a site goes with the last of its parts, or alone when chosen.
		if it.Command == store.FinalReport && open(it) && !rest[it.SiteID] && (touched[it.SiteID] || keep(it)) {
			chosen[it.ID] = true
		}
	}
	if len(chosen) == 0 {
		return 0
	}
	note := func(text string) string {
		if halted {
			return "@jobs.cancelled_halted"
		}
		return text
	}
	if !halted {
		a.makeUp(job, chosen)
	}
	n := 0
	// First what waits, so that no worker takes it up while the running parts end.
	for _, it := range job.Items {
		if chosen[it.ID] && it.Status == "queued" && a.Store.EndItem(it.ID, it.JobID, "queued", statusCancelled, note("@jobs.cancelled_queued")) {
			n++
			chosen[it.ID] = false
		}
	}
	for _, it := range job.Items {
		if !chosen[it.ID] {
			continue
		}
		if a.active.cancel(it.ID) {
			a.Store.SetItemProgress(it.ID, note("@jobs.cancelled_pending"))
			n++
			continue
		}
		if a.Store.EndItem(it.ID, it.JobID, "running", statusCancelled, note("@jobs.cancelled_sent")) {
			n++
		}
		a.active.cancel(it.ID) // a worker that took it up in this moment
	}
	if n > 0 {
		a.Store.Audit(actor, ip, "job.cancel", "", lang.Ref("auditlog.job_cancelled", lang.Params{"id": job.ID, "count": n}))
		a.jobFinished(job.ID)
		a.Wake()
	}
	return n
}

// makeUp adds the step that makes up for a cancelled sequence: a plugin that was switched off
// for its successor is switched on again when the successor did not get that far.
func (a *App) makeUp(job store.Job, chosen map[int64]bool) {
	type sequence struct {
		began    bool
		item     store.JobItem
		fallback map[string]any
		actor    string
	}
	found := map[string]*sequence{}
	for _, it := range job.Items {
		args := map[string]any{}
		json.Unmarshal([]byte(it.Args), &args)
		chain, _ := args[chainKey].(string)
		if chain == "" {
			continue
		}
		key := it.SiteID + "/" + chain
		if found[key] == nil {
			found[key] = &sequence{}
		}
		if it.Command == "plugin.deactivate" && (it.Status == "running" || it.Status == "ok") {
			found[key].began = true
		}
		if fb, ok := args[fallbackKey].(map[string]any); ok && chosen[it.ID] {
			found[key].item, found[key].fallback = it, fb
			found[key].actor, _ = args["_actor"].(string)
		}
	}
	for _, s := range found {
		if s.began && s.fallback != nil {
			a.addFallback(s.item, s.fallback, s.actor)
		}
	}
}

// addFallback adds the step that makes up for a failed or cancelled one to its job.
func (a *App) addFallback(item store.JobItem, fallback map[string]any, actor string) {
	command, _ := fallback["command"].(string)
	label, _ := fallback["label"].(string)
	args, _ := fallback["args"].(map[string]any)
	if command != "" && args != nil {
		a.Store.AddJobItem(item.JobID, store.JobItem{SiteID: item.SiteID, SiteName: item.SiteName, Command: command, Label: label, Args: itemArgs(actor, args)})
	}
}

// CancelAll ends every open job, as part of the emergency stop.
func (a *App) CancelAll(actor, ip string) int {
	jobs, err := a.Store.OpenJobs()
	if err != nil {
		return 0
	}
	n := 0
	// The newest first, so that nothing waiting starts while the older ones end.
	for _, job := range slices.Backward(jobs) {
		if a.CancelItems(job, func(store.JobItem) bool { return true }, actor, ip, true) > 0 {
			n++
		}
	}
	return n
}

// tidySite lets a site drop what an unfinished backup or restore left there. The request has a
// time of its own: the work it belongs to may have been cancelled.
func (a *App) tidySite(site store.Site, command, actor string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	a.SiteCodeCommand(ctx, site, command, map[string]any{}, actor)
}

// cancelRemoteJob passes the end of a part on to the instance that carries it out. An older
// instance does not know how; its job then runs to its end there.
func (a *App) cancelRemoteJob(ri store.RemoteInstance, id int64, actor string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a.remoteCall(ctx, ri, http.MethodPost, fmt.Sprintf(remoteCancelPath, id), map[string]any{}, nil, actor)
}

// remoteCancelPath is the endpoint of a coupled instance that ends a job; it is used even while
// the commands of this instance are halted.
const remoteCancelPath = "/jobs/%d/cancel"

// onceAtATime lists the commands that are not queued a second time while the same one is open.
var onceAtATime = map[string]bool{"plugin.install": true, "plugin.update": true, "theme.update": true, ThemeInstall: true,
	"translations.update": true, "core.update": true, BackupCreate: true}

// workKey names what an item does on its site, whoever asked for it; empty when the same work
// may well be queued twice.
func workKey(it store.JobItem) string {
	if strings.Contains(it.Args, `"`+chainKey+`"`) {
		return ""
	}
	args := map[string]any{}
	json.Unmarshal([]byte(it.Args), &args)
	command := it.Command
	if command == "remote.job" {
		command, _ = args["action"].(string)
		if command != "repo.install" && command != "wporg.install" && command != "update.all" && !onceAtATime[command] {
			return ""
		}
	} else if !onceAtATime[command] {
		return ""
	}
	delete(args, "_actor")
	raw, _ := json.Marshal(args) // the keys of a map come out in order
	return it.SiteID + " " + it.Command + " " + string(raw)
}

// dropOpenWork takes the parts out of a plan that an open job already does on the same site.
func (a *App) dropOpenWork(plan *JobPlan) {
	open, err := a.Store.OpenJobs()
	if err != nil || len(open) == 0 {
		return
	}
	busy := map[string]int64{}
	for _, job := range open {
		for _, it := range job.Items {
			if key := workKey(it); key != "" && (it.Status == "queued" || it.Status == "running") {
				busy[key] = job.ID
			}
		}
	}
	kept := make([]plannedItem, 0, len(plan.items))
	stays := map[string]bool{}
	for _, p := range plan.items {
		if id := busy[workKey(p.item)]; id != 0 {
			plan.Skipped = append(plan.Skipped, lang.Ref("jobs.skipped", lang.Params{"site": p.site.Name,
				"reason": lang.Ref("jobs.reason_already_open", lang.Params{"label": p.item.Label, "id": id})}))
			continue
		}
		stays[p.site.ID] = true
		kept = append(kept, p)
	}
	if len(kept) == len(plan.items) {
		return
	}
	closing := make([]plannedItem, 0, len(plan.closing))
	for _, p := range plan.closing {
		if stays[p.site.ID] {
			closing = append(closing, p)
		}
	}
	plan.items, plan.closing = kept, closing
}

// nothingLeft is the answer when every part of a plan is already on its way or not possible.
func nothingLeft(plan *JobPlan) error {
	if len(plan.Skipped) > 0 {
		return InvalidP("errors.nothing_to_do_because", lang.Params{"reason": plan.Skipped[0]})
	}
	return Invalid("errors.nothing_to_do")
}
