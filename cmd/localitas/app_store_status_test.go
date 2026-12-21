package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

// app-store status prints each node's instance of each app, ready or not
// with why, and each node that did not answer.
func TestAppStoreStatus_PrintsEachInstanceAndEachSilentNode(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/system/supervision" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"nodes":[
			{"node_id":"node-1","version":2,"instances":[
				{"app":"weather","node_id":"node-1","ready":false,"since":"2026-12-21T10:00:00Z","reason":"health check answered 503 Service Unavailable"},
				{"app":"notes","node_id":"node-1","ready":true,"since":"2026-12-21T09:00:00Z"}]},
			{"node_id":"node-2","version":0,"instances":[],"error":"not answering: connection refused"}]}`))
	}))
	defer core.Close()

	var out bytes.Buffer
	if err := appStoreCommand(context.Background(), client.New(core.URL).WithToken("t"), []string{"status"}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"APP", "weather", "not ready", "health check answered 503", "notes", "ready", "Node not answering: node-2: not answering: connection refused"} {
		if !strings.Contains(got, want) {
			t.Errorf("the status does not show %q:\n%s", want, got)
		}
	}
}

// A core that refuses the request is an error, not an empty table.
func TestAppStoreStatus_ARefusalIsAnError(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
	}))
	defer core.Close()
	var out bytes.Buffer
	if err := appStoreCommand(context.Background(), client.New(core.URL).WithToken("t"), []string{"status"}, strings.NewReader(""), &out); err == nil {
		t.Fatalf("a refused status printed %q and no error", out.String())
	}
}
