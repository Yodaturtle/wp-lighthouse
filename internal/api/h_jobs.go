package api

import (
	"cmp"
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"slices"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// visibleJob hides items of sites the user may not see.
func (s *Server) visibleJob(c *reqCtx, job store.Job, groupOf map[string]int64) (store.Job, bool) {
	if c.grants.Sysadmin && !c.remote && (!c.grants.Hidden.Any() || len(job.Items) == 0) {
		return job, true
	}
	kept := []store.JobItem{}
	for _, it := range job.Items {
		gid, ok := groupOf[it.SiteID]
		if !ok && c.grants.Sysadmin && !c.remote {
			ok = true // the site is gone; its items stay with the system administrators
		}
		if ok && c.grants.SiteLevel(it.SiteID, gid) >= auth.LevelRead {
			kept = append(kept, it)
		}
	}
	job.Items = kept
	return job, len(kept) > 0
}

// siteGroups maps the sites the caller could see to their site group. For a coupled
// instance the copies of other instances are left out, so their job items stay hidden.
func (s *Server) siteGroups(c *reqCtx) map[string]int64 {
	out := map[string]int64{}
	sites, _ := s.app.Store.Sites()
	for _, site := range sites {
		if c.remote && site.RemoteID != 0 {
			continue
		}
		out[site.ID] = site.GroupID
	}
	return out
}

// runningItem is a part of a running job as the interface shows it next to the affected rows
// and in the live view.
type runningItem struct {
	SiteID     string `json:"site_id"`
	SiteName   string `json:"site_name"`
	Status     string `json:"status"`
	Command    string `json:"command"`
	Target     string `json:"target"` // plugin file, slug or theme the item works on
	Label      string `json:"label"`
	Message    string `json:"message"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	// Closing marks the inventory read at the end of a job; Waiting a queued part that
	// waits for the site to fetch it (pull mode).
	Closing bool `json:"closing,omitempty"`
	Waiting bool `json:"waiting,omitempty"`
	// AnswerUntil: the site has the command; its result is waited for until then.
	AnswerUntil int64 `json:"answer_until,omitempty"`
}

type runningJob struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  int64  `json:"created_at"`
	FinishedAt int64  `json:"finished_at"`
	Total      int    `json:"total"`
	OK         int    `json:"ok"`
	Open       int    `json:"open"`
	Failed     int    `json:"failed"`
	Cancelled  int    `json:"cancelled"`
	// CanCancel: the caller may end this job.
	CanCancel bool          `json:"can_cancel"`
	Items     []runningItem `json:"items"`
}

// liveRecent is how long a finished job stays in the live view.
const liveRecent = 15 * 60

// jobsLive lists the unfinished jobs and those finished in the last minutes, with their parts.
func (s *Server) jobsLive(c *reqCtx) (any, error) {
	running, err := s.runningJobs(c)
	if err != nil {
		return nil, err
	}
	recent := []runningJob{}
	list, err := s.app.Store.JobsFinishedSince(s.app.Clock().Unix()-liveRecent, 10)
	if err != nil {
		return nil, err
	}
	if err := s.app.Store.WithItems(list); err != nil {
		return nil, err
	}
	pull := s.pullSites()
	groupOf := s.siteGroups(c)
	for _, full := range list {
		if job, ok := s.visibleJob(c, full, groupOf); ok {
			recent = append(recent, s.toRunning(c, job, pull, groupOf))
		}
	}
	return map[string]any{"running": running, "recent": recent}, nil
}

// pullSites lists the own sites in pull mode: their parts wait until the site asks for them.
func (s *Server) pullSites() map[string]bool {
	out := map[string]bool{}
	sites, _ := s.app.Store.Sites()
	for _, site := range sites {
		if site.Mode == "pull" && site.RemoteID == 0 {
			out[site.ID] = true
		}
	}
	return out
}

func (s *Server) toRunning(c *reqCtx, job store.Job, pull map[string]bool, groupOf map[string]int64) runningJob {
	rj := runningJob{ID: job.ID, Kind: job.Kind, Title: job.Title, CreatedBy: job.CreatedBy, CreatedAt: job.CreatedAt, FinishedAt: job.FinishedAt,
		Total: job.Total, OK: job.OK, Open: job.Open, Failed: job.Failed, Cancelled: job.Cancelled, CanCancel: job.Open > 0 && s.mayCancel(c, job, groupOf), Items: []runningItem{}}
	for _, it := range job.Items {
		args := map[string]any{}
		json.Unmarshal([]byte(it.Args), &args)
		target := ""
		for _, k := range []string{"file", "slug", "theme"} {
			if v, ok := args[k].(string); ok && v != "" && target == "" {
				target = v
			}
		}
		command := it.Command
		if action, _ := args["action"].(string); command == "remote.job" {
			command = action // carried out by a coupled instance
		}
		until, _ := s.app.AnswerDeadline(it)
		rj.Items = append(rj.Items, runningItem{SiteID: it.SiteID, SiteName: it.SiteName, Status: it.Status, Command: command, Target: target, Label: it.Label, Message: it.Message,
			StartedAt: it.StartedAt, FinishedAt: it.FinishedAt, Closing: it.Command == store.FinalReport, Waiting: it.Status == "queued" && pull[it.SiteID], AnswerUntil: until})
	}
	return rj
}

// jobsRunning lists the unfinished jobs the caller may see. The interface asks for it every
// few seconds, so it is kept small.
func (s *Server) jobsRunning(c *reqCtx) (any, error) {
	return s.runningJobs(c)
}

func (s *Server) runningJobs(c *reqCtx) ([]runningJob, error) {
	open, err := s.app.Store.OpenJobs()
	if err != nil {
		return nil, err
	}
	out := []runningJob{}
	if len(open) == 0 {
		return out, nil
	}
	groupOf := s.siteGroups(c)
	pull := s.pullSites()
	for _, full := range open {
		if job, ok := s.visibleJob(c, full, groupOf); ok {
			out = append(out, s.toRunning(c, job, pull, groupOf))
		}
	}
	return out, nil
}

func (s *Server) jobs(c *reqCtx) (any, error) {
	list, err := s.app.Store.Jobs(200)
	if err != nil {
		return nil, err
	}
	if c.grants.Sysadmin && !c.grants.Hidden.Any() {
		return list, nil
	}
	// Who may see a job follows from the sites of its items; the list itself goes out without them.
	withItems := append([]store.Job(nil), list...)
	if err := s.app.Store.WithItems(withItems); err != nil {
		return nil, err
	}
	groupOf := s.siteGroups(c)
	out := []store.Job{}
	for i, full := range withItems {
		if _, ok := s.visibleJob(c, full, groupOf); ok {
			out = append(out, list[i])
		}
	}
	return out, nil
}

func (s *Server) jobGet(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	job, err := s.app.Store.Job(id)
	if err != nil {
		return nil, err
	}
	groupOf := s.siteGroups(c)
	job, ok := s.visibleJob(c, job, groupOf)
	if !ok {
		return nil, notFound()
	}
	for i := range job.Items {
		job.Items[i].AnswerUntil, _ = s.app.AnswerDeadline(job.Items[i])
	}
	return struct {
		store.Job
		CanCancel bool `json:"can_cancel"`
	}{job, job.Open > 0 && s.mayCancel(c, job, groupOf)}, nil
}

// mayCancel reports whether the caller may end the open parts of a job: that takes the right
// each part took to be started.
func (s *Server) mayCancel(c *reqCtx, job store.Job, groupOf map[string]int64) bool {
	for _, it := range job.Items {
		if it.Command == store.FinalReport || (it.Status != "queued" && it.Status != "running") {
			continue
		}
		gid, known := groupOf[it.SiteID]
		if !known && c.grants.Sysadmin && !c.remote {
			continue // the site is gone; its parts stay with the system administrators
		}
		if !known || c.grants.SiteLevel(it.SiteID, gid) < app.CommandLevel(it.Command, it.Args) {
			return false
		}
	}
	return true
}

// cancelJob ends the open parts of a job, all or only the named ones, and returns how many.
func (s *Server) cancelJob(c *reqCtx, id int64, parts []int64) (int, error) {
	job, err := s.app.Store.Job(id)
	if err != nil {
		return 0, err
	}
	groupOf := s.siteGroups(c)
	job, ok := s.visibleJob(c, job, groupOf)
	if !ok {
		return 0, notFound()
	}
	chosen := map[int64]bool{}
	for _, part := range parts {
		chosen[part] = true
	}
	keep := func(it store.JobItem) bool { return len(chosen) == 0 || chosen[it.ID] }
	check := job
	check.Items = nil
	for _, it := range job.Items {
		if keep(it) {
			check.Items = append(check.Items, it)
		}
	}
	if !s.mayCancel(c, check, groupOf) {
		return 0, forbidden()
	}
	return s.app.CancelItems(job, keep, c.actor(), c.ip, false), nil
}

func (s *Server) jobCancel(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Items []int64 `json:"items"`
	}
	// Without a body the whole job ends; one that cannot be read must not end more than was meant.
	if c.r.ContentLength != 0 {
		if err := c.bind(&in); err != nil {
			return nil, err
		}
	}
	n, err := s.cancelJob(c, id, in.Items)
	return map[string]any{"cancelled": n}, err
}

// maxCancelJobs bounds the jobs ended with one request.
const maxCancelJobs = 500

// jobsCancel ends several jobs. A job the caller may not end stops nothing of the others.
func (s *Server) jobsCancel(c *reqCtx) (any, error) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > maxCancelJobs {
		return nil, app.Invalid("errors.no_job_selected")
	}
	// The newest first: work that waits behind an older job is ended before the older one makes way.
	slices.SortFunc(in.IDs, func(x, y int64) int { return cmp.Compare(y, x) })
	jobs := 0
	var refused error
	for _, id := range in.IDs {
		n, err := s.cancelJob(c, id, nil)
		if err != nil {
			refused = err
		} else if n > 0 {
			jobs++
		}
	}
	if jobs == 0 && refused != nil {
		return nil, refused
	}
	return map[string]any{"cancelled": jobs}, nil
}

func (s *Server) jobCreate(c *reqCtx) (any, error) {
	var req app.JobRequest
	if err := c.bind(&req); err != nil {
		return nil, err
	}
	if c.remote {
		// A coupled instance works with the sites this instance owns, never with copies of a third one.
		own := s.siteGroups(c)
		kept := req.SiteIDs[:0]
		for _, id := range req.SiteIDs {
			if _, ok := own[id]; ok {
				kept = append(kept, id)
			}
		}
		req.SiteIDs = kept
		// The bundles of this instance are put together and used here.
		req.BundleID = 0
		repoInstall := req.Action == "repo.install"
		for _, p := range req.Plugins {
			repoInstall = repoInstall || (req.Action == app.InstallPlugins && p.Source == "repo")
		}
		if repoInstall && !s.app.AcceptsPackagesFrom(*c.token) {
			return nil, app.Fail(http.StatusForbidden, "FORBIDDEN", "errors.access_no_packages")
		}
	}
	// The rights of this instance on its sites belong to system administrators.
	if req.Action == app.SettingsApply && req.Settings != nil && len(req.Settings.Caps) > 0 && (c.remote || !c.grants.Sysadmin) {
		return nil, forbidden()
	}
	// The privacy reports are read for the privacy area, which belongs to system administrators.
	if req.Action == app.PrivacyFetch && (c.remote || !c.grants.Sysadmin) {
		return nil, forbidden()
	}
	// A restore starts from the backup, where the rights on the backed-up site are checked.
	if req.Action == app.BackupRestore {
		return nil, forbidden()
	}
	// Values are saved in the form of the settings interface they were read in.
	if req.Settings != nil {
		req.Settings.API = s.settingsAPI(c, req.Settings.API)
	}
	plan, err := s.app.PlanJob(req, c.actor(), c.grants)
	if err != nil {
		return nil, err
	}
	if plan.Sensitive {
		if err := s.requireStepUp(c); err != nil {
			return nil, err
		}
	}
	id, err := s.app.CreateJob(plan, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "skipped": plan.Skipped}, nil
}

func (s *Server) jobRetry(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	job, err := s.app.Store.Job(id)
	if err != nil {
		return nil, err
	}
	groupOf := s.siteGroups(c)
	for _, it := range job.Items {
		// Repeating a step takes the right its first run took.
		if (it.Status == "failed" || it.Status == "cancelled") && c.grants.SiteLevel(it.SiteID, groupOf[it.SiteID]) < app.CommandLevel(it.Command, it.Args) {
			return nil, forbidden()
		}
	}
	n, err := s.app.RetryJob(id, c.actor(), c.ip)
	return map[string]any{"requeued": n}, err
}

// jobDismiss sets the failed parts of a finished job aside, for example when the cause was
// removed another way and nothing needs repeating.
func (s *Server) jobDismiss(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	job, err := s.app.Store.Job(id)
	if err != nil {
		return nil, err
	}
	if job.Open > 0 {
		return nil, app.Invalid("errors.job_running")
	}
	groupOf := s.siteGroups(c)
	for _, it := range job.Items {
		if it.Status == "failed" && c.grants.SiteLevel(it.SiteID, groupOf[it.SiteID]) < auth.LevelUpdate {
			return nil, forbidden()
		}
	}
	n, err := s.app.Store.DismissFailed(id)
	if err == nil && n > 0 {
		s.app.Store.Audit(c.actor(), c.ip, "job.dismiss", "", lang.Ref("auditlog.job_dismissed", lang.Params{"id": id, "count": n}))
	}
	return map[string]any{"dismissed": n}, err
}

// updatesPending lists the updates the chosen sites are waiting for, for the selection before
// "install all updates". Without sites it covers every site the caller may see.
func (s *Server) updatesPending(c *reqCtx) (any, error) {
	var in struct {
		SiteIDs []string `json:"site_ids"`
	}
	c.bind(&in) // the body is optional
	only := map[string]bool{}
	for _, id := range in.SiteIDs {
		only[id] = true
	}
	all, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	out := []app.PendingUpdate{}
	for _, site := range all {
		if (len(only) > 0 && !only[site.ID]) || !s.visible(c, site) {
			continue
		}
		out = append(out, s.app.PendingUpdates(site, c.grants.On(site))...)
	}
	return map[string]any{"updates": out}, nil
}
