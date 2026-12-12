package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/events"
)

// Settings of the live stream. Signals are bundled for a moment, so a job with many parts
// wakes a window a few times a second at most; the ping keeps proxies from closing the
// connection and notices a session that ended.
var (
	eventsDebounce = 300 * time.Millisecond
	eventsPing     = 25 * time.Second
)

// eventsStream tells the window about changes as server-sent events. It carries only the name
// of what changed ("jobs"); the window then reads the new state through the usual API, which
// applies the caller's rights. While nothing happens, the stream costs an open connection.
func (s *Server) eventsStream(c *reqCtx) (any, error) {
	stream := http.NewResponseController(c.w)
	sub, err := s.app.Events.Subscribe()
	if errors.Is(err, events.ErrTooMany) {
		return nil, app.Fail(http.StatusServiceUnavailable, "TOO_MANY", "errors.too_many_windows")
	}
	if err != nil {
		return nil, app.Fail(http.StatusServiceUnavailable, "STOPPING", err.Error())
	}
	defer s.app.Events.Unsubscribe(sub)
	// The stream lives longer than a normal request.
	stream.SetWriteDeadline(time.Time{})
	h := c.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no") // nginx passes the events on at once
	h.Set("Connection", "keep-alive")
	c.w.WriteHeader(http.StatusOK)
	// The window waits this long before it reconnects after a lost connection.
	write := func(text string) bool {
		if _, err := c.w.Write([]byte(text)); err != nil {
			return false
		}
		return stream.Flush() == nil
	}
	if !write("retry: 5000\nevent: ready\ndata: {}\n\n") {
		return nil, errHandled
	}
	ping := time.NewTicker(eventsPing)
	defer ping.Stop()
	ctx := c.r.Context()
	for {
		select {
		case <-ctx.Done():
			return nil, errHandled
		case <-sub.Done():
			write("event: bye\ndata: {}\n\n")
			return nil, errHandled
		case <-ping.C:
			if !s.sessionAlive(c) {
				write("event: signedout\ndata: {}\n\n")
				return nil, errHandled
			}
			if !write(": ping\n\n") {
				return nil, errHandled
			}
		case <-sub.Signal():
			select {
			case <-time.After(eventsDebounce):
			case <-ctx.Done():
				return nil, errHandled
			}
			// Signals that came in meanwhile are part of this one.
			select {
			case <-sub.Signal():
			default:
			}
			topics := sub.Take()
			if len(topics) == 0 {
				continue
			}
			if !write("event: changed\ndata: {\"topics\":[\"" + strings.Join(topics, "\",\"") + "\"]}\n\n") {
				return nil, errHandled
			}
		}
	}
}

// sessionAlive checks that the session of a stream still exists, without extending it.
func (s *Server) sessionAlive(c *reqCtx) bool {
	if !s.app.Store.SessionAlive(c.sess.Ref) {
		return false
	}
	user, err := s.app.Store.User(c.user.ID)
	return err == nil && !user.Disabled
}
