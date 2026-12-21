package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A job an app declared is listed with the app it belongs to, by the app's
// internal ID, beside the name the app had when it registered the job.
func TestList_AJobCarriesItsAppsID(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /apps/automation/api/automations", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"automations":[{"id":"auto_01J","job_key":"cron:app_01kcn0000000000000000000a1:/api/sync","app_id":"app_01kcn0000000000000000000a1","app":"notes","name":"notes: sync"}]}`)) //nolint:errcheck
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	list, err := New(srv.URL).WithToken("t").Automation().List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].AppID != "app_01kcn0000000000000000000a1" || list[0].App != "notes" {
		t.Fatalf("listed %+v, want the job's app by its ID and its name", list)
	}
}
