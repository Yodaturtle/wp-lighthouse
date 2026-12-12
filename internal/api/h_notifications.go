package api

import (
	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// visibleNotifications are the notifications an account may see: those of sites and groups it
// has access to and has not hidden. What belongs to neither, or to a site that is gone, is for
// system administrators.
func (s *Server) visibleNotifications(c *reqCtx, siteID string) ([]store.Notification, error) {
	all, err := s.app.Store.Notifications(siteID, app.NotificationLimit)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, n := range all {
		if c.grants.Hidden.Sites[n.SiteID] {
			continue
		}
		if (n.GroupID != 0 && c.grants.Level(n.GroupID) >= auth.LevelRead) || (n.GroupID == 0 && c.grants.Sysadmin) {
			out = append(out, n)
		}
	}
	return out, nil
}

// notifications lists the newest notifications and how many of them the account has not seen.
func (s *Server) notifications(c *reqCtx) (any, error) {
	items, err := s.visibleNotifications(c, c.r.URL.Query().Get("site"))
	if err != nil {
		return nil, err
	}
	seen := s.app.Store.NotificationsSeen(c.user.ID)
	unread := 0
	for _, n := range items {
		if n.ID > seen {
			unread++
		}
	}
	return map[string]any{"items": items, "unread": unread, "seen": seen}, nil
}

// notificationsSeen notes that the account has seen the notifications up to the given one.
func (s *Server) notificationsSeen(c *reqCtx) (any, error) {
	var in struct {
		ID int64 `json:"id"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	items, err := s.visibleNotifications(c, "")
	if err != nil {
		return nil, err
	}
	// Nothing beyond what the account can see is marked.
	if len(items) == 0 || in.ID <= 0 {
		return map[string]any{"ok": true}, nil
	}
	if in.ID > items[0].ID {
		in.ID = items[0].ID
	}
	return map[string]any{"ok": true}, s.app.Store.SetNotificationsSeen(c.user.ID, in.ID)
}
