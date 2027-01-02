package app

import (
	"encoding/json"
	"strconv"

	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// Comments of the sites: read and changed live on the site, never stored here. Only their number
// by status is kept with the site.

// CommentsMinConnector is the first connector version that manages comments.
const CommentsMinConnector = "1.9.0"

const (
	// defaultCommentsFrom is the number of waiting comments a site is announced from.
	defaultCommentsFrom = 10
	maxCommentsFrom     = 100000
)

// commentsFrom is the number of waiting comments a notification is written from; 0: none.
func (a *App) commentsFrom() int {
	n, err := strconv.Atoi(a.Store.Setting("notify_comments_from", strconv.Itoa(defaultCommentsFrom)))
	if err != nil || n < 0 {
		return defaultCommentsFrom
	}
	return n
}

// commentsWaiting announces a site once its waiting comments reach the chosen number. It speaks
// again only after they had fallen below it.
func (a *App) commentsWaiting(site store.Site, before, after *store.SiteComments) {
	from := a.commentsFrom()
	if from == 0 || after == nil || after.Off || after.Hold < from || (before != nil && !before.Off && before.Hold >= from) {
		return
	}
	p := lang.Params{"site": site.Name, "url": site.URL, "count": after.Hold}
	a.notifySite(EventComments, LevelWarn, site, lang.T("mail_texts.comments_subject", p), lang.T("mail_texts.comments_body", p))
}

// noteComments keeps the numbers a site names with its answer to a command about comments.
func (a *App) noteComments(site store.Site, command string, data json.RawMessage) {
	spec := ManageCommands[command]
	if spec.MinConnector != CommentsMinConnector {
		return
	}
	var res struct {
		Summary *store.SiteComments `json:"summary"`
	}
	if json.Unmarshal(data, &res) == nil && res.Summary != nil {
		a.Store.SetSiteComments(site.ID, res.Summary)
	}
}

// touchesComments reports whether changed settings decide on the comments of a site.
func touchesComments(slug string, values map[string]any) bool {
	key := map[string]string{ConnectorSlug: "feature_comments", "wordpress-core": "default_comment_status"}[slug]
	_, ok := values[key]
	return ok
}

// commentTargets are the changes of comments by the name their command gives them.
var commentTargets = map[string]string{
	"approve": "auditlog.comments_approve", "hold": "auditlog.comments_hold", "spam": "auditlog.comments_spam",
	"trash": "auditlog.comments_trash", "restore": "auditlog.comments_restore", "delete": "auditlog.comments_delete",
}

// commentsSummary describes a change of comments for the log as it was asked for. Neither text
// nor author of a comment appears in it.
func commentsSummary(command string, args map[string]any, id string) string {
	str := func(key string) string {
		v, _ := args[key].(string)
		return v
	}
	switch command {
	case "comments.set":
		ids, _ := args["ids"].([]any)
		return commentsChanged(str("to"), len(ids))
	case "comments.clear":
		return commentsCleared(str("status"), 0)
	case "comments.reply":
		return lang.Ref("auditlog.comments_reply_request", lang.Params{"id": id})
	}
	return lang.Ref("auditlog.comments_save", lang.Params{"id": id})
}

func commentsChanged(to string, count int) string {
	key, ok := commentTargets[to]
	if !ok {
		key = "auditlog.comments_change"
	}
	return lang.Ref(key, lang.Params{"count": count})
}

func commentsCleared(status string, count int) string {
	key := "auditlog.comments_clear_spam"
	if status == "trash" {
		key = "auditlog.comments_clear_trash"
	}
	return lang.Ref(key, lang.Params{"count": count})
}

// commentsResult describes a change of comments with what the site reports it did.
func commentsResult(command string, args map[string]any, data json.RawMessage) string {
	var res struct {
		Done   int    `json:"done"`
		By     string `json:"by"`
		Queued bool   `json:"queued"`
	}
	json.Unmarshal(data, &res)
	to, _ := args["to"].(string)
	status, _ := args["status"].(string)
	id := ""
	if v, ok := args["id"].(float64); ok && v > 0 {
		id = " #" + strconv.FormatInt(int64(v), 10)
	}
	if res.Queued {
		// The site fetches the change with its next poll; what it did stands in the job.
		return commentsSummary(command, args, id)
	}
	switch command {
	case "comments.set":
		return commentsChanged(to, res.Done)
	case "comments.clear":
		return commentsCleared(status, res.Done)
	case "comments.reply":
		return lang.Ref("auditlog.comments_reply", lang.Params{"id": id, "user": clip(reportText(res.By, 80), 80)})
	}
	return commentsSummary(command, args, id)
}
