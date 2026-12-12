package auth

import (
	"strings"
	"sync"
	"time"
)

// Backoff makes failed sign-ins wait: a few failures are free, every further one doubles
// the wait up to a ceiling. It is kept per key, so the caller can count an account and an
// address separately. The state lives in memory; a restart starts over.
type Backoff struct {
	mu      sync.Mutex
	entries map[string]*backoffEntry
	free    int
	base    time.Duration
	ceiling time.Duration
	forget  time.Duration
	// Now is the clock; tests replace it.
	Now func() time.Time
}

type backoffEntry struct {
	failures int
	last     time.Time
	until    time.Time
}

// backoffKeys bounds the memory under attempts with ever new names or addresses.
const backoffKeys = 20000

// NewBackoff allows free failures without a wait; the next one waits base, then twice as
// long each time up to ceiling. A key without a new failure for forget starts over.
func NewBackoff(free int, base, ceiling, forget time.Duration) *Backoff {
	return &Backoff{entries: map[string]*backoffEntry{}, free: free, base: base, ceiling: ceiling, forget: forget, Now: time.Now}
}

// BackoffKey turns a user name or address into a key of bounded length.
func BackoffKey(kind, value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) > 128 {
		value = value[:128]
	}
	return kind + ":" + value
}

// Wait returns how long the key still has to wait; zero means an attempt may be made.
func (b *Backoff) Wait(key string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entries[key]
	if e == nil {
		return 0
	}
	now := b.Now()
	if now.Sub(e.last) > b.forget && !now.Before(e.until) {
		delete(b.entries, key)
		return 0
	}
	if now.Before(e.until) {
		return e.until.Sub(now)
	}
	return 0
}

// Fail records a failed attempt and returns the wait that is in force from now on.
func (b *Backoff) Fail(key string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.Now()
	e := b.entries[key]
	if e != nil && now.Sub(e.last) > b.forget && !now.Before(e.until) {
		e = nil
	}
	if e == nil {
		if len(b.entries) >= backoffKeys {
			b.prune(now)
		}
		e = &backoffEntry{}
		b.entries[key] = e
	}
	e.failures++
	e.last = now
	wait := b.delay(e.failures)
	if wait > 0 {
		e.until = now.Add(wait)
	}
	return wait
}

// delay is the wait after the given number of failures.
func (b *Backoff) delay(failures int) time.Duration {
	over := failures - b.free
	if over <= 0 {
		return 0
	}
	wait := b.base
	for i := 1; i < over && wait < b.ceiling; i++ {
		wait *= 2
	}
	return min(wait, b.ceiling)
}

// Reset forgets the failures of a key, for example after a successful sign-in.
func (b *Backoff) Reset(key string) {
	b.mu.Lock()
	delete(b.entries, key)
	b.mu.Unlock()
}

// prune drops what has run out and, if that is not enough, the keys that are not waiting.
func (b *Backoff) prune(now time.Time) {
	for k, e := range b.entries {
		if now.Sub(e.last) > b.forget && !now.Before(e.until) {
			delete(b.entries, k)
		}
	}
	if len(b.entries) < backoffKeys {
		return
	}
	for k, e := range b.entries {
		if !now.Before(e.until) {
			delete(b.entries, k)
		}
	}
}
