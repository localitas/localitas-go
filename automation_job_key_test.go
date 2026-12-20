package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A job an app declared is triggered by the key it was declared under, a
// key with a path in it too: it reaches core as one path segment, and the
// job listed carries its own ID beside its key.
func TestTrigger_AJobByTheKeyItWasDeclaredUnder(t *testing.T) {
	var got string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/trigger", func(w http.ResponseWriter, r *http.Request) {
		got = r.PathValue("id")
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"id":"run_1","automation_id":"auto_01J","status":"queued"}`)) //nolint:errcheck
	})
	mux.HandleFunc("GET /apps/automation/api/automations", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"automations":[{"id":"auto_01J","job_key":"cron:notes:/api/sync","name":"notes: sync"}]}`)) //nolint:errcheck
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := New(srv.URL).WithToken("t")

	run, err := c.Automation().Trigger(t.Context(), "cron:notes:/api/sync")
	if err != nil {
		t.Fatal(err)
	}
	if got != "cron:notes:/api/sync" || run.ID != "run_1" {
		t.Fatalf("core was asked for %q and ran %+v, want the job by its key", got, run)
	}
	list, err := c.Automation().List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "auto_01J" || list[0].JobKey != "cron:notes:/api/sync" {
		t.Fatalf("listed %+v, want the job's ID and its key", list)
	}
}
