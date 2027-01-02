package app

import (
	"fmt"
	"lighthouse/internal/lang"
	"strings"

	"lighthouse/internal/store"
)

// Notification events that can be switched on and off.
const (
	EventJobFailed = "job_failed"
	EventAuto      = "auto"
	EventReach     = "reach"
	EventFindings  = "findings"
	EventComments  = "comments"
	EventAdvisory  = "advisory" // has its own switch in the settings of the advisories
)

// jobFinished sends the notification of a completed job exactly once.
func (a *App) jobFinished(jobID int64) {
	if !a.Store.ClaimJobNotification(jobID) {
		return
	}
	job, err := a.Store.Job(jobID)
	if err != nil {
		return
	}
	event := ""
	switch {
	case job.Kind == "auto.update" && a.NotifySettings().Auto:
		event = EventAuto
	case job.Failed > 0:
		event = EventJobFailed
	}
	if event == "" {
		return
	}
	subject := lang.Render(job.Title)
	if job.Failed > 0 {
		subject = lang.T("mail_texts.job_failed_subject", lang.Params{"title": job.Title})
	}
	level := LevelInfo
	if job.Failed > 0 {
		level = LevelError
	}
	groupOf := map[string]int64{}
	if sites, err := a.Store.Sites(); err == nil {
		for _, site := range sites {
			groupOf[site.ID] = site.GroupID
		}
	}
	// A job about the sites of one group belongs to that group: its members see it under the bell.
	var group int64
	for i, it := range job.Items {
		if gid := groupOf[it.SiteID]; i == 0 || gid == group {
			group = gid
		} else {
			group = 0
			break
		}
	}
	all := func(string, int64) bool { return true }
	a.announce(Note{Event: event, Level: level, Subject: subject, Body: jobSummary(job, all, groupOf), Group: group,
		Text: func(keep Keep, scoped bool) (string, bool) {
			for _, it := range job.Items {
				// A failure is told to those who hear about a failed part.
				if keep(it.SiteID, groupOf[it.SiteID]) && (event != EventJobFailed || it.Status == "failed") {
					return jobSummary(job, keep, groupOf), true
				}
			}
			return "", len(job.Items) == 0 && !scoped
		}})
}

// jobSummary describes a job with the parts on the sites a recipient may hear about.
func jobSummary(job store.Job, keep Keep, groupOf map[string]int64) string {
	ok, failed := job.OK, job.Failed
	for _, it := range job.Items {
		if !keep(it.SiteID, groupOf[it.SiteID]) {
			// Some parts are left out: the counts cover only the parts that are told.
			ok, failed = 0, 0
			for _, it := range job.Items {
				if keep(it.SiteID, groupOf[it.SiteID]) {
					switch it.Status {
					case "ok":
						ok++
					case "failed":
						failed++
					}
				}
			}
			break
		}
	}
	var b strings.Builder
	b.WriteString(lang.T("mail_texts.job_head", lang.Params{"id": job.ID, "title": job.Title, "actor": job.CreatedBy, "ok": ok, "failed": failed}) + "\n")
	section := func(title, status string) {
		first := true
		for _, it := range job.Items {
			if it.Status != status || !keep(it.SiteID, groupOf[it.SiteID]) {
				continue
			}
			if first {
				b.WriteString("\n" + lang.T(title, nil) + "\n")
				first = false
			}
			fmt.Fprintf(&b, "- %s – %s: %s\n", it.SiteName, lang.Render(it.Label), lang.Render(it.Message))
		}
	}
	section("mail_texts.job_section_failed", "failed")
	section("mail_texts.job_section_ok", "ok")
	return b.String()
}
