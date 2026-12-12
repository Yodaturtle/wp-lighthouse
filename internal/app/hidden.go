package app

import (
	"encoding/json"
	"strings"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// GroupAudience lists the accounts with access to a group that can get mail: enabled, with an
// address. Central accounts count with the rights of their last sign-in.
func (a *App) GroupAudience(groupID int64) []store.User {
	users, err := a.Store.Users()
	if err != nil {
		return nil
	}
	linked := a.Store.LinkGrants()
	out := []store.User{}
	for _, u := range users {
		if u.Disabled || strings.TrimSpace(u.Email) == "" {
			continue
		}
		var g auth.Grants
		if u.Kind == "local" {
			g = auth.LocalGrants(u.Rights)
		} else if raw := linked[u.ID]; raw != "" {
			json.Unmarshal([]byte(raw), &g)
		} else {
			continue
		}
		if g.Level(groupID) >= auth.LevelRead {
			out = append(out, u)
		}
	}
	return out
}

// TellHidden tells the accounts with access to a group, apart from the one that acted, that a
// group or one of its sites was hidden or shown again for that account.
func (a *App) TellHidden(actor store.User, kind, name string, groupID int64, groupName string, hidden bool) {
	who := actor.DisplayName
	if who == "" {
		who = actor.Username
	}
	what := lang.T("hidden.mail_group", lang.Params{"name": name})
	if kind == store.HiddenSite {
		what = lang.T("hidden.mail_site", lang.Params{"name": name, "group": groupName})
	}
	key, subjectKey, bodyKey := "shown", "hidden.mail_subject_shown", "hidden.mail_body_shown"
	if hidden {
		key, subjectKey, bodyKey = "hidden", "hidden.mail_subject_hidden", "hidden.mail_body_hidden"
	}
	subject := lang.T(subjectKey, lang.Params{"user": who, "what": what})
	body := lang.T(bodyKey, lang.Params{"user": who, "what": what, "time": lang.DateTime(a.Clock().In(time.Local))})
	var to []string
	for _, u := range a.GroupAudience(groupID) {
		if u.ID != actor.ID {
			to = append(to, u.Email)
		}
	}
	if len(to) > 0 {
		a.Mail(MailContext{Trigger: "account." + key, Actor: actor.Username, Ref: name}, to, subject, body)
	}
}
