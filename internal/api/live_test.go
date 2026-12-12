package api_test

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// openStream opens the live stream with the harness's session and returns its event names.
func (h *harness) openStream(ctx context.Context) (<-chan string, int) {
	h.t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.srv.URL+"/api/events", nil)
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, resp.StatusCode
	}
	out := make(chan string, 64)
	go func() {
		defer resp.Body.Close()
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		event := ""
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && event != "":
				out <- event + " " + strings.TrimPrefix(line, "data: ")
				event = ""
			}
		}
	}()
	return out, resp.StatusCode
}

func next(t *testing.T, ch <-chan string, within time.Duration) string {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			return "closed"
		}
		return ev
	case <-time.After(within):
		return ""
	}
}

func TestLiveStreamAndView(t *testing.T) {
	h := newHarness(t)
	// Without a session there is no stream.
	if _, status := h.openStream(t.Context()); status != 401 {
		t.Fatalf("stream without a session: %d", status)
	}
	h.setupAndLogin()
	site := newFakeSite(t)
	id := h.addSite(site, "Live", 1, "stable")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events, status := h.openStream(ctx)
	if status != 200 {
		t.Fatalf("stream: %d", status)
	}
	if ev := next(t, events, 2*time.Second); ev != "ready {}" {
		t.Fatalf("first event: %q", ev)
	}
	// Nothing happens, nothing is sent.
	if ev := next(t, events, 700*time.Millisecond); ev != "" {
		t.Fatalf("event without a change: %q", ev)
	}

	// A job with several steps: the window hears about it, bundled into few signals.
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{id}}, &job)
	// A refresh stores a report, so the sites changed as well.
	if ev := next(t, events, 2*time.Second); ev != `changed {"topics":["jobs"]}` && ev != `changed {"topics":["jobs","sites"]}` {
		t.Fatalf("event for the job: %q", ev)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var live struct {
			Running []struct {
				ID int64 `json:"id"`
			} `json:"running"`
			Recent []struct {
				ID         int64 `json:"id"`
				FinishedAt int64 `json:"finished_at"`
				OK         int   `json:"ok"`
				Items      []struct {
					SiteName string `json:"site_name"`
					Status   string `json:"status"`
					Label    string `json:"label"`
				} `json:"items"`
			} `json:"recent"`
		}
		h.must("GET", "/api/jobs/live", nil, &live)
		if len(live.Running) == 0 && len(live.Recent) == 1 {
			r := live.Recent[0]
			if r.ID != job.ID || r.FinishedAt == 0 || len(r.Items) == 0 || r.Items[0].SiteName != "Live" || r.Items[0].Status != "ok" {
				t.Fatalf("finished job in the live view: %+v", r)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job did not finish: %+v", live)
		}
		time.Sleep(100 * time.Millisecond)
	}
	signals := 0
	for next(t, events, 600*time.Millisecond) != "" {
		signals++
	}
	if signals > 4 {
		t.Fatalf("%d signals for one small job", signals)
	}

	// A finished job leaves the live view after a quarter of an hour.
	h.app.SetClock(func() time.Time { return time.Now().Add(16 * time.Minute) })
	var later struct {
		Recent []any `json:"recent"`
	}
	h.must("GET", "/api/jobs/live", nil, &later)
	if len(later.Recent) != 0 {
		t.Fatalf("old job still in the live view: %v", later.Recent)
	}
	h.app.SetClock(time.Now)

	// Signing out ends the stream at the next check; shutting down ends it at once.
	h.must("POST", "/api/logout", map[string]any{}, nil)
	h.app.Events.Close()
	if ev := next(t, events, 2*time.Second); ev != "bye {}" {
		t.Fatalf("event at shutdown: %q", ev)
	}
	if ev := next(t, events, 2*time.Second); ev != "closed" {
		t.Fatalf("stream still open: %q", ev)
	}
}
