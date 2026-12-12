package events

import (
	"slices"
	"testing"
	"time"
)

func TestHubMergesSignals(t *testing.T) {
	h := New(2)
	a, err := h.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := h.Subscribe()
	if _, err := h.Subscribe(); err != ErrTooMany {
		t.Fatalf("limit: %v", err)
	}
	// Many signals while nobody reads: one wake-up, every topic once.
	for i := 0; i < 100; i++ {
		h.Publish("jobs")
	}
	h.Publish("sites")
	select {
	case <-a.Signal():
	case <-time.After(time.Second):
		t.Fatal("no signal")
	}
	if got := a.Take(); !slices.Equal(got, []string{"jobs", "sites"}) {
		t.Fatalf("topics: %v", got)
	}
	select {
	case <-a.Signal():
		t.Fatal("second wake-up for merged signals")
	default:
	}
	if got := a.Take(); len(got) != 0 {
		t.Fatalf("topics again: %v", got)
	}
	h.Unsubscribe(b)
	select {
	case <-b.Done():
	default:
		t.Fatal("unsubscribed stream still open")
	}
	h.Unsubscribe(b) // twice does no harm
	if h.Count() != 1 {
		t.Fatalf("count: %d", h.Count())
	}
	h.Close()
	select {
	case <-a.Done():
	default:
		t.Fatal("stream open after close")
	}
	if _, err := h.Subscribe(); err == nil {
		t.Fatal("subscribed after close")
	}
	h.Publish("jobs") // after close: nothing to do, no panic
}
