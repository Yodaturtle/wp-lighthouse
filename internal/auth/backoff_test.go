package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBackoffGrowsAndForgets(t *testing.T) {
	now := time.Unix(1700000000, 0)
	b := NewBackoff(3, 30*time.Second, 15*time.Minute, time.Hour)
	b.Now = func() time.Time { return now }
	for i := 1; i <= 3; i++ {
		if w := b.Fail("user:admin"); w != 0 {
			t.Fatalf("failure %d waits %s, the first three are free", i, w)
		}
	}
	if w := b.Wait("user:admin"); w != 0 {
		t.Fatalf("waiting %s before the limit", w)
	}
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, w := range want {
		if got := b.Fail("user:admin"); got != w {
			t.Fatalf("failure %d waits %s, want %s", i+4, got, w)
		}
		if got := b.Wait("user:admin"); got != w {
			t.Fatalf("wait %s, want %s", got, w)
		}
		now = now.Add(w - time.Second)
		if got := b.Wait("user:admin"); got != time.Second {
			t.Fatalf("one second before the end: %s", got)
		}
		now = now.Add(time.Second)
		if got := b.Wait("user:admin"); got != 0 {
			t.Fatalf("still waiting %s after the wait", got)
		}
	}
	if b.Wait("user:other") != 0 || b.Wait("ip:203.0.113.5") != 0 {
		t.Fatal("another key waits as well")
	}
	// Within the hour after the last failure the next one waits the full time again; after
	// it the count starts over.
	now = now.Add(44 * time.Minute)
	if got := b.Fail("user:admin"); got != 15*time.Minute {
		t.Fatalf("59 minutes after the last failure: %s", got)
	}
	now = now.Add(61 * time.Minute)
	if got := b.Fail("user:admin"); got != 0 {
		t.Fatalf("after more than an hour without failure: %s", got)
	}
	b.Fail("user:admin")
	b.Fail("user:admin")
	if b.Fail("user:admin") == 0 {
		t.Fatal("fourth failure is free")
	}
	b.Reset("user:admin")
	if b.Wait("user:admin") != 0 || b.Fail("user:admin") != 0 {
		t.Fatal("reset keeps the failures")
	}
}

func TestBackoffKeyAndBound(t *testing.T) {
	if BackoffKey("user", "  Admin ") != "user:admin" {
		t.Fatal("name is not normalised")
	}
	if k := BackoffKey("user", strings.Repeat("x", 5000)); len(k) != len("user:")+128 {
		t.Fatalf("key of %d bytes", len(k))
	}
	now := time.Unix(1700000000, 0)
	b := NewBackoff(1, time.Minute, time.Hour, time.Hour)
	b.Now = func() time.Time { return now }
	b.Fail("ip:198.51.100.7")
	b.Fail("ip:198.51.100.7") // waiting
	for i := 0; i < backoffKeys+500; i++ {
		b.Fail(fmt.Sprintf("user:%d", i))
	}
	if len(b.entries) > backoffKeys {
		t.Fatalf("%d keys kept", len(b.entries))
	}
	if b.Wait("ip:198.51.100.7") == 0 {
		t.Fatal("a waiting key was dropped to make room")
	}
}
