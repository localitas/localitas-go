package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// backfillCore stands in for core's backfill routes: it keeps each call's
// method, path and body, and answers each route with its body.
type backfillCore struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
	body  map[string]string
}

func newBackfillCore(t *testing.T) *backfillCore {
	t.Helper()
	c := &backfillCore{body: map[string]string{}}
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			c.mu.Lock()
			key := r.Method + " " + r.URL.Path
			c.calls = append(c.calls, key)
			c.body[key] = string(raw)
			c.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			io.WriteString(w, body)
		}
	}
	const one = `{"id":"backfill_1","automation_id":"auto_1","from":"2026-12-01T00:00:00Z","to":"2026-12-01T09:00:00Z","reprocess":"failed","max_active_runs":2,"reverse":true,"state":"running","progress":{"slots":10,"made":9,"queued":7,"running":2,"skipped":1}}`
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/backfills", answer(http.StatusCreated, one))
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/backfills", answer(http.StatusOK, `[`+one+`]`))
	mux.HandleFunc("GET /apps/automation/api/backfills/{id}", answer(http.StatusOK, one))
	mux.HandleFunc("POST /apps/automation/api/backfills/{id}/cancel", answer(http.StatusConflict, `{"error":"the backfill has completed or was cancelled"}`))
	mux.HandleFunc("POST /apps/automation/api/backfills/{id}/pause", answer(http.StatusOK, `{"id":"backfill_1","state":"paused","is_paused":true}`))
	mux.HandleFunc("POST /apps/automation/api/backfills/{id}/unpause", answer(http.StatusOK, `{"id":"backfill_1","state":"running"}`))
	c.Server = httptest.NewServer(mux)
	t.Cleanup(c.Close)
	return c
}

// The backfill calls send core what it takes, at the routes it serves, and
// read its answers: the backfill with its progress, a list, and a refusal
// as an *APIError.
func TestBackfill_CallsCoresRoutes(t *testing.T) {
	core := newBackfillCore(t)
	a := New(core.URL).Automation()
	ctx := context.Background()
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	two := 2
	b, err := a.CreateBackfill(ctx, "auto 1", BackfillRequest{From: from, To: from.Add(9 * time.Hour), Reprocess: BackfillReprocessFailed, MaxActiveRuns: &two, Reverse: true})
	if err != nil {
		t.Fatal(err)
	}
	if b.ID != "backfill_1" || b.State != "running" || b.Progress == nil || b.Progress.Slots != 10 || b.Progress.Made != 9 || b.Progress.Skipped != 1 || !b.Reverse || b.MaxActiveRuns != 2 {
		t.Fatalf("the backfill read: %+v %+v", b, b.Progress)
	}
	var sent struct {
		From          string `json:"from"`
		To            string `json:"to"`
		Reprocess     string `json:"reprocess"`
		MaxActiveRuns *int   `json:"max_active_runs"`
		Reverse       bool   `json:"reverse"`
	}
	core.mu.Lock()
	raw := core.body["POST /apps/automation/api/automations/auto 1/backfills"]
	core.mu.Unlock()
	if err := json.Unmarshal([]byte(raw), &sent); err != nil {
		t.Fatalf("the body sent %q: %v", raw, err)
	}
	if sent.From != "2026-12-01T00:00:00Z" || sent.To != "2026-12-01T09:00:00Z" || sent.Reprocess != "failed" || sent.MaxActiveRuns == nil || *sent.MaxActiveRuns != 2 || !sent.Reverse {
		t.Fatalf("the body sent: %s", raw)
	}
	var omitted struct {
		MaxActiveRuns *int `json:"max_active_runs"`
	}
	if _, err := a.CreateBackfill(ctx, "auto_1", BackfillRequest{From: from, To: from}); err != nil {
		t.Fatal(err)
	}
	core.mu.Lock()
	raw = core.body["POST /apps/automation/api/automations/auto_1/backfills"]
	core.mu.Unlock()
	if json.Unmarshal([]byte(raw), &omitted) != nil || omitted.MaxActiveRuns != nil {
		t.Fatalf("a request without max_active_runs sent %s: core's default is left to core", raw)
	}

	list, err := a.ListBackfills(ctx, "auto_1")
	if err != nil || len(list) != 1 || list[0].ID != "backfill_1" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if got, err := a.GetBackfill(ctx, "backfill_1"); err != nil || got.Progress.Running != 2 {
		t.Fatalf("get: %+v %v", got, err)
	}
	if got, err := a.PauseBackfill(ctx, "backfill_1"); err != nil || got.State != "paused" || !got.Paused {
		t.Fatalf("pause: %+v %v", got, err)
	}
	if got, err := a.UnpauseBackfill(ctx, "backfill_1"); err != nil || got.State != "running" {
		t.Fatalf("unpause: %+v %v", got, err)
	}
	var apiErr *APIError
	if _, err := a.CancelBackfill(ctx, "backfill_1"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("a refused cancel: %v, want a 409 APIError", err)
	}
}
