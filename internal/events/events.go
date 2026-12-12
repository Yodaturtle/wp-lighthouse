// Package events tells open browser windows that something changed, so they load the new
// state at once instead of asking every few seconds. A signal carries no data: each window
// reads what it may see through the usual API.
package events

import (
	"errors"
	"sort"
	"sync"
)

// ErrTooMany is returned when the limit of open streams is reached.
var ErrTooMany = errors.New("too many open streams")

// Hub distributes change signals to its subscribers.
type Hub struct {
	mu     sync.Mutex
	subs   map[*Sub]struct{}
	max    int
	closed bool
}

// Sub is one open stream. Signals that arrive while the stream is busy are merged.
type Sub struct {
	ch     chan struct{}
	done   chan struct{}
	mu     sync.Mutex
	topics map[string]bool
}

// New creates a hub with room for at most max streams.
func New(max int) *Hub {
	return &Hub{subs: map[*Sub]struct{}{}, max: max}
}

// Subscribe opens a stream.
func (h *Hub) Subscribe() (*Sub, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errors.New("@errors.stopping")
	}
	if len(h.subs) >= h.max {
		return nil, ErrTooMany
	}
	s := &Sub{ch: make(chan struct{}, 1), done: make(chan struct{}), topics: map[string]bool{}}
	h.subs[s] = struct{}{}
	return s, nil
}

// Unsubscribe closes a stream.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
		close(s.done)
	}
}

// Count returns the number of open streams.
func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Publish signals a change of a topic to every stream. It never blocks.
func (h *Hub) Publish(topic string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		s.mu.Lock()
		s.topics[topic] = true
		s.mu.Unlock()
		select {
		case s.ch <- struct{}{}:
		default: // a signal is already waiting; the topic is merged into it
		}
	}
}

// Close ends every stream and refuses new ones.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for s := range h.subs {
		delete(h.subs, s)
		close(s.done)
	}
}

// Signal fires when something changed.
func (s *Sub) Signal() <-chan struct{} { return s.ch }

// Done fires when the stream was closed by the hub.
func (s *Sub) Done() <-chan struct{} { return s.done }

// Take returns the topics that changed since the last call, sorted.
func (s *Sub) Take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.topics))
	for t := range s.topics {
		out = append(out, t)
	}
	clear(s.topics)
	sort.Strings(out)
	return out
}
