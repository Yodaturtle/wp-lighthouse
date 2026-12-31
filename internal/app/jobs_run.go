package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/lang"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// Wake nudges the job workers and the polls of sites in pull mode that wait for work.
func (a *App) Wake() {
	a.wake.broadcast()
	a.pull.wake.broadcast()
}

// wakeup wakes every waiting worker at once: a new job with many sites keeps all workers busy
// from the start instead of waking them one after the other.
type wakeup struct {
	mu sync.Mutex
	ch chan struct{}
}

func newWakeup() *wakeup { return &wakeup{ch: make(chan struct{})} }

// wait returns the channel that the next broadcast closes. It is taken before looking for work,
// so a job created in between is not missed.
func (w *wakeup) wait() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ch
}

func (w *wakeup) broadcast() {
	w.mu.Lock()
	close(w.ch)
	w.ch = make(chan struct{})
	w.mu.Unlock()
}

// Parts of jobs worked on at the same time: the setting chooses within 1 and MaxJobWorkers.
const (
	DefaultJobWorkers = 3
	MaxJobWorkers     = 20
)

// JobWorkers returns how many parts of jobs are worked on at the same time.
func (a *App) JobWorkers() int {
	n, err := strconv.Atoi(a.Store.Setting("job_workers", strconv.Itoa(DefaultJobWorkers)))
	if err != nil || n < 1 || n > MaxJobWorkers {
		return DefaultJobWorkers
	}
	return n
}

// SetJobWorkers stores the number of parts worked on at the same time; it applies at once.
func (a *App) SetJobWorkers(n int) error {
	if n < 1 || n > MaxJobWorkers {
		return InvalidP("errors.job_workers_range", lang.Params{"max": MaxJobWorkers})
	}
	if err := a.Store.SetSetting("job_workers", strconv.Itoa(n)); err != nil {
		return err
	}
	a.jobLimit.Store(int32(n))
	a.Wake()
	return nil
}

// jobWorker works on parts of jobs. Every possible worker runs; those beyond the current limit
// wait without taking a part, so a changed limit applies without a restart.
func (a *App) jobWorker(index int) {
	defer a.workers.Done()
	for {
		select {
		case <-a.stop:
			return
		default:
		}
		woken := a.wake.wait()
		if int32(index) >= a.jobLimit.Load() {
			select {
			case <-a.stop:
				return
			case <-woken:
			case <-time.After(5 * time.Second):
			}
			continue
		}
		item, ok := a.Store.ClaimNextItem()
		if !ok {
			select {
			case <-a.stop:
				return
			case <-woken:
			case <-time.After(3 * time.Second):
			}
			continue
		}
		a.active.begin(item.ID)
		if !a.Store.ItemRunning(item.ID) {
			a.active.end(item.ID) // cancelled between taking it and starting
			continue
		}
		status, message := a.runItem(item)
		if cancelled := a.active.end(item.ID); cancelled && status != "ok" {
			status = statusCancelled
			if !strings.HasPrefix(message, cancelNote) {
				message = "@jobs.cancelled_sent"
			}
		}
		if status != statusWaiting {
			a.finishItem(item, status, message)
		}
		a.Wake() // another worker may now pick up the next item of this site
	}
}

// commandResult is the payload of a successful mutating command.
type commandResult struct {
	Message string          `json:"message"`
	Refresh bool            `json:"refresh"`
	Report  json.RawMessage `json:"report"`
}

func (a *App) runItem(item store.JobItem) (status, message string) {
	site, err := a.Store.Site(item.SiteID)
	if err != nil {
		return "failed", lang.Ref("errors.site_gone", nil)
	}
	if item.Command == SettingsApply {
		// Settings of a site of a coupled instance go there directly, field by field.
		args, actor := itemArguments(item)
		return a.runSettings(item, site, args, actor)
	}
	if item.Command == PrivacyFetch && (site.RemoteID != 0 || site.Mode != "pull") {
		_, actor := itemArguments(item)
		ctx, cancel := context.WithTimeout(a.itemContext(item.ID), 2*time.Minute)
		defer cancel()
		n, err := a.FetchPrivacy(ctx, site, actor)
		return a.privacyItemDone(item, site, actor, n, err)
	}
	if item.Command == SiteMove {
		args, actor := itemArguments(item)
		return a.runMove(item, site, args, actor)
	}
	if item.Command == PackCode || item.Command == BackupCreate || item.Command == BackupRestore {
		// Also for a site of a coupled instance: the pieces come through the owning instance.
		args, actor := itemArguments(item)
		if item.Command == BackupCreate {
			return a.runBackup(item, site, args, actor)
		}
		if item.Command == BackupRestore {
			return a.runRestore(item, site, args, actor)
		}
		return a.runPack(item, site, args, actor)
	}
	if site.RemoteID != 0 {
		args, actor := itemArguments(item)
		return a.runRemoteItem(item, site, args, actor)
	}
	args, actor, timeout, problem := a.prepareItem(item, site)
	if problem != "" {
		return "failed", problem
	}
	if item.Command == StagingCreate || item.Command == StagingDelete || item.Command == StagingPublish {
		return a.runStaging(item, site, args, actor)
	}
	if item.Command == SecurityCheck {
		// Not a single command: Lighthouse looks at the site from outside and asks it to check its files.
		ctx, cancel := context.WithTimeout(a.itemContext(item.ID), 4*time.Minute)
		defer cancel()
		message, err := a.SecurityCheckNow(ctx, site, actor)
		if err != nil {
			return a.itemDone(item, site, actor, "failed", err.Error())
		}
		return a.itemDone(item, site, actor, "ok", message)
	}
	ctx, cancel := context.WithTimeout(a.itemContext(item.ID), timeout+10*time.Second)
	defer cancel()
	// The nonce is stored first: a site that queues the command reports the result later under it.
	nonce := keys.RandomToken(16)
	a.Store.SetItemNonce(item.ID, nonce)
	if item.Command == store.FinalReport && a.Store.HasQueuedWork(site.ID) {
		return "ok", lang.Ref("jobs.msg_follows", nil)
	}
	data, err := a.sendCommand(ctx, site, wireCommand(site, item.Command), args, actor, timeout, nonce)
	if err != nil && a.active.cancelled(item.ID) {
		// Ended here; whether the site carries it out all the same shows its answer or the next inventory.
		return a.itemDone(item, site, actor, "failed", "@jobs.cancelled_sent")
	}
	if ce, ok := err.(*CommandError); ok && site.Mode != "pull" && queuedBySite[item.Command] {
		switch {
		case ce.Code == "QUEUED":
			return statusWaiting, ""
		case (ce.Code == "TRANSPORT" || ce.Code == "TIMEOUT") && repo.CompareVersions(site.ConnectorVersion, QueueMinConnector) >= 0:
			// The command may have arrived; a connector with a queue reports the result anyway.
			a.Store.SetSiteError(site.ID, siteErrorText(err))
			return statusWaiting, ""
		}
	}
	return a.completeItem(item, site, actor, data, err)
}

// queuedBySite lists the commands a connector with a queue confirms first and reports later.
var queuedBySite = map[string]bool{"plugin.install": true, "plugin.update": true, "plugin.activate": true, "plugin.deactivate": true, "plugin.delete": true,

	ThemeInstall: true, ThemeActivate: true, ThemeDelete: true, "theme.update": true, "translations.update": true, "core.update": true}

// wireCommand is the command name a site understands for a job item.
func wireCommand(site store.Site, command string) string {
	if command == store.FinalReport || command == SecurityCheck {
		return "report"
	}
	if command == PrivacyFetch {
		return privacyCommand(site)
	}
	return command
}

// SecurityCheck is the job item behind the scan of a site: the site reports its inventory with the
// available updates and checks its files, Lighthouse looks at it from outside and evaluates again.
const SecurityCheck = "security.check"

// changes reports whether planned items change a site, as opposed to only reading from it.
func changes(items []plannedItem) bool {
	for _, it := range items {
		if queuedBySite[it.item.Command] {
			return true
		}
	}
	return false
}

// statusWaiting marks an item whose result the site reports later.
const statusWaiting = "waiting"

// QueueMinConnector is the first connector version that queues commands and reports results itself.
const QueueMinConnector = "0.6.0"

// itemArguments decodes the stored arguments of a job item and separates the actor. What
// Lighthouse notes for itself about a sequence of steps does not go to the site.
func itemArguments(item store.JobItem) (map[string]any, string) {
	args := map[string]any{}
	json.Unmarshal([]byte(item.Args), &args)
	actor, _ := args["_actor"].(string)
	delete(args, "_actor")
	delete(args, chainKey)
	delete(args, fallbackKey)
	return args, actor
}

// prepareItem turns a stored job item into the arguments of the command. A non-empty
// problem means the item cannot run at all.
func (a *App) prepareItem(item store.JobItem, site store.Site) (args map[string]any, actor string, timeout time.Duration, problem string) {
	args, actor = itemArguments(item)
	timeout = 60 * time.Second
	switch item.Command {
	case "plugin.install", "plugin.update", "theme.update", "translations.update", ThemeInstall:
		timeout = 5 * time.Minute
	case "core.update":
		timeout = 10 * time.Minute
	}
	if item.Command == "plugin.activate" {
		// A plugin that was installed by an earlier step is named by its slug; the inventory
		// that step returned says which file that is.
		if slug, _ := args["slug"].(string); slug != "" && args["file"] == nil {
			file := ""
			if installed, err := a.Store.SitePlugins(site.ID); err == nil {
				for _, p := range installed {
					if p.Slug == slug {
						file = p.File
					}
				}
			}
			if file == "" {
				return nil, actor, 0, lang.Ref("jobs.reason_not_installed", nil)
			}
			delete(args, "slug")
			args["file"] = file
		}
	}
	if (item.Command == "plugin.install" || item.Command == ThemeInstall) && args["source"] == "repo" {
		id, _ := args["version_id"].(float64)
		v, err := a.Store.Version(int64(id))
		if err != nil {
			return nil, actor, 0, lang.Ref("jobs.msg_version_removed", nil)
		}
		if a.PluginArchived(v.PluginID) {
			return nil, actor, 0, lang.Ref("jobs.reason_archived", nil)
		}
		if err := VersionAllowedFor(site, v); err != nil {
			return nil, actor, 0, err.Error()
		}
		// The download token is created only now and never stored in the job.
		token := keys.RandomToken(32)
		if err := a.Store.CreateDownloadToken(keys.HashToken(token), site.ID, v.ID, time.Now().Add(15*time.Minute).Unix()); err != nil {
			return nil, actor, 0, lang.Ref("jobs.msg_download_failed", nil)
		}
		delete(args, "version_id")
		args["slug"], args["version"], args["sha256"], args["size"], args["signature"] = v.Slug, v.Version, v.SHA256, v.Size, v.Signature
		args["download_url"] = a.BaseURL() + "/connector/v1/download/" + token
	}
	return args, actor, timeout, ""
}

// oldInstallText matches the result of connectors before 0.28. They said only that the
// plugin had been on the site before, not which version it replaced.
var oldInstallText = regexp.MustCompile(`^Version (\S+) (?:installiert \(vorher vorhanden\)|installed \(previously present\))( und aktiviert| and activated)?\.(.*)$`)

// installMessage says what an installation did when the site only reported that the plugin
// was there before: an update names both versions, the same version is installed again.
// previous is the version the inventory showed before the command. Any other text stays.
func installMessage(text, previous string) string {
	m := oldInstallText.FindStringSubmatch(text)
	if m == nil {
		return text
	}
	p := lang.Params{"from": previous, "to": m[1], "note": m[3]}
	activated := m[2] != ""
	switch {
	case previous != "" && previous != m[1] && activated:
		return lang.Ref("jobs.msg_updated_activated", p)
	case previous != "" && previous != m[1]:
		return lang.Ref("jobs.msg_updated", p)
	case previous == m[1] && activated:
		return lang.Ref("jobs.msg_reinstalled_activated", p)
	case previous == m[1]:
		return lang.Ref("jobs.msg_reinstalled", p)
	case activated:
		return lang.Ref("jobs.msg_replaced_activated", p)
	}
	return lang.Ref("jobs.msg_replaced", p)
}

// installedVersion is the version of a plugin the inventory of a site shows; empty when it
// is not installed there.
func (a *App) installedVersion(siteID, slug string) string {
	plugins, err := a.Store.SitePlugins(siteID)
	if err != nil || slug == "" {
		return ""
	}
	for _, p := range plugins {
		if p.Slug == slug {
			return p.Version
		}
	}
	return ""
}

// completeItem evaluates the answer of a site to a job item.
func (a *App) completeItem(item store.JobItem, site store.Site, actor string, data json.RawMessage, err error) (status, message string) {
	if item.Command == PrivacyFetch {
		// The answer of a site in pull mode: its settings forms.
		n := 0
		if err != nil {
			a.Store.SetPrivacyFetchError(site.ID, err.Error())
		} else {
			n, err = a.storePrivacy(site, data)
		}
		return a.privacyItemDone(item, site, actor, n, err)
	}
	var res commandResult
	previous := ""
	if item.Command == "plugin.install" {
		args, _ := itemArguments(item)
		slug, _ := args["slug"].(string)
		previous = a.installedVersion(site.ID, slug)
	}
	if (item.Command == "report" || item.Command == store.FinalReport || item.Command == SecurityCheck) && err == nil {
		res.Report = data
	} else if len(data) > 0 {
		json.Unmarshal(data, &res)
	}
	if len(res.Report) > 0 {
		if perr := a.ProcessReport(site, res.Report); perr != nil && err == nil {
			err = perr
		}
	}
	if err != nil {
		if ce, ok := err.(*CommandError); ok && (ce.Code == "TRANSPORT" || ce.Code == "UNREACHABLE" || ce.Code == "TIMEOUT" || ce.Code == "NO_SIGNATURE" || ce.Code == "UNAVAILABLE" || ce.Code == "BAD_SIGNATURE") {
			a.Store.SetSiteError(site.ID, siteErrorText(err))
		}
		a.Store.Audit(actor, "", "job.item_failed", site.Name, lang.Pair(item.Label, err.Error()))
		return "failed", err.Error()
	}
	if res.Refresh {
		// The site asked for a separate inventory request (its own code changed during the command).
		if fresh, ferr := a.Store.Site(site.ID); ferr == nil {
			if fresh.Mode == "pull" {
				a.queueReport(fresh, actor)
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
				a.RefreshSite(ctx, fresh, actor)
				cancel()
			}
		}
	}
	if res.Message == "" {
		res.Message = "@common.resolved_done"
	}
	if item.Command == "plugin.install" {
		res.Message = installMessage(res.Message, previous)
	}
	a.Store.Audit(actor, "", "job.item_ok", site.Name, lang.Pair(item.Label, res.Message))
	return "ok", res.Message
}

// RetryJob re-queues the failed items of a job.
func (a *App) RetryJob(id int64, actor, ip string) (int64, error) {
	n, err := a.Store.RequeueFailed(id)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		// The failed steps of a sequence are not repeated on their own: the job is started
		// again and plans what the site still needs.
		if job, jerr := a.Store.Job(id); jerr == nil {
			for _, it := range job.Items {
				if it.Status == "failed" && it.Chained {
					return 0, Invalid("errors.retry_sequence")
				}
			}
		}
	}
	if n > 0 {
		a.Store.Audit(actor, ip, "job.retry", "", lang.Ref("jobs.audit_retry", lang.Params{"id": id, "count": n}))
		a.Wake()
	}
	return n, nil
}

// finishItem stores the result of a job item. A failed step of a sequence ends the sequence:
// the steps after it are not carried out, and the step that makes up for the failed one, if
// it names one, is added to the job.
func (a *App) finishItem(item store.JobItem, status, message string) {
	args := map[string]any{}
	if status == "failed" {
		json.Unmarshal([]byte(item.Args), &args)
	}
	if chain, _ := args[chainKey].(string); chain != "" {
		a.Store.SkipChain(item.JobID, item.SiteID, chain, "@jobs.msg_step_skipped")
		if fb, ok := args[fallbackKey].(map[string]any); ok {
			actor, _ := args["_actor"].(string)
			a.addFallback(item, fb, actor)
		}
	}
	a.Store.FinishItem(item.ID, item.JobID, status, message)
	a.jobFinished(item.JobID)
}

// privacyItemDone finishes a job item that read the privacy reports of a site.
func (a *App) privacyItemDone(item store.JobItem, site store.Site, actor string, n int, err error) (string, string) {
	if err != nil {
		return a.itemDone(item, site, actor, "failed", err.Error())
	}
	message := lang.Ref("jobs.msg_privacy", lang.Params{"count": n})
	if n == 0 {
		message = lang.Ref("jobs.msg_privacy_none", nil)
	}
	return a.itemDone(item, site, actor, "ok", message)
}
