package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A job its app no longer lists is listed with when it went inactive.
func TestList_AnInactiveJobSaysSinceWhen(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /apps/automation/api/automations", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"automations":[{"id":"auto_01J","job_key":"notes-sync","app":"notes","name":"notes: sync","inactive_since":"2026-12-21T16:00:00Z"}]}`)) //nolint:errcheck
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	list, err := New(srv.URL).WithToken("t").Automation().List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	if len(list) != 1 || list[0].InactiveSince == nil || !list[0].InactiveSince.Equal(want) {
		t.Fatalf("listed %+v, want the job inactive since %v", list, want)
	}
}
