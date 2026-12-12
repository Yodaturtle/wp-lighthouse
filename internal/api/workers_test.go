package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// The number of parts of jobs worked on at the same time is a setting with limits.
func TestJobWorkersSetting(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var settings struct {
		Monitor struct {
			Workers int `json:"workers"`
		} `json:"monitor"`
	}
	h.must("GET", "/api/settings", nil, &settings)
	if settings.Monitor.Workers != 3 {
		t.Fatalf("default: %d", settings.Monitor.Workers)
	}
	h.must("PUT", "/api/settings/monitor", map[string]any{"workers": 8}, nil)
	h.must("GET", "/api/settings", nil, &settings)
	if settings.Monitor.Workers != 8 || h.app.JobWorkers() != 8 {
		t.Fatalf("after saving: %d", settings.Monitor.Workers)
	}
	for _, bad := range []int{0, 21} {
		if status, _ := h.call("PUT", "/api/settings/monitor", map[string]any{"workers": bad}, nil); status != 400 {
			t.Fatalf("workers %d: %d", bad, status)
		}
	}
}

// With a higher number, that many sites are worked on at once: every site of a job gets its
// own worker until the limit is reached, and the workers are woken at once, not one by one.
func TestJobWorkersRunInParallel(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.must("PUT", "/api/settings/monitor", map[string]any{"workers": 6}, nil)
	var mu sync.Mutex
	running, peak := 0, 0
	var ids []string
	for i := 0; i < 8; i++ {
		f := newFakeSite(t)
		id := h.addSite(f, fmt.Sprintf("Seite %d", i), 1, "stable")
		ids = append(ids, id)
		f.onRequest = func(r *http.Request) {
			if !strings.Contains(r.URL.Path, "/command") {
				return
			}
			mu.Lock()
			running++
			if running > peak {
				peak = running
			}
			mu.Unlock()
			time.Sleep(400 * time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
		}
	}
	start := time.Now()
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": ids}, &job)
	for i := 0; i < 100; i++ {
		var j struct {
			Open int `json:"open"`
		}
		h.must("GET", fmt.Sprintf("/api/jobs/%d", job.ID), nil, &j)
		if j.Open == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if peak != 6 {
		t.Fatalf("sites worked on at once: %d, want 6", peak)
	}
	// Eight sites at 0.4 s with six at once: two rounds, not a slow start one by one.
	if took := time.Since(start); took > 2500*time.Millisecond {
		t.Fatalf("job took %v", took)
	}
}
