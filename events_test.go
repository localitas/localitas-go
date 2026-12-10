package client

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// An app serves its listeners as events.json: each with the event it
// listens for, the path core calls, and the name and tags the cluster's
// roles match it by.
func TestEventSpec_ServesItsListenersAsEventsJSON(t *testing.T) {
	spec := EventSpec{Listeners: []EventListener{{
		ID:                "money-on-file",
		Name:              "on-file",
		Tags:              []string{"files", "sync"},
		EventType:         "file.created",
		Path:              "/api/on-file",
		Description:       "Reads a new statement",
		Method:            "POST",
		DebounceMs:        Debounce(0),
		Timeout:           "10s",
		ExecutionStrategy: StrategyAnyNode,
	}}}

	rec := httptest.NewRecorder()
	spec.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events.json", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("events.json: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	dec.DisallowUnknownFields()
	var served EventSpec
	if err := dec.Decode(&served); err != nil {
		t.Fatalf("events.json does not decode as an EventSpec: %v", err)
	}
	if len(served.Listeners) != 1 {
		t.Fatalf("served %d listeners, want 1", len(served.Listeners))
	}
	l := served.Listeners[0]
	if l.ID != "money-on-file" || l.Name != "on-file" || !slices.Equal(l.Tags, []string{"files", "sync"}) || l.EventType != "file.created" ||
		l.Path != "/api/on-file" || l.Description != "Reads a new statement" || l.Method != "POST" || l.DebounceMs == nil || *l.DebounceMs != 0 ||
		l.Timeout != "10s" || l.ExecutionStrategy != StrategyAnyNode {
		t.Fatalf("served listener %+v", l)
	}
}

// A listener that sets only what it must sends only that: core gives the
// rest its defaults. No debounce is sent as 0, which core reads as none; a
// debounce left unset is left out, which core reads as its default.
func TestEventSpec_UnsetFieldsAreLeftToCore(t *testing.T) {
	raw, err := json.Marshal(EventSpec{Listeners: []EventListener{{ID: "x", EventType: "file.created", Path: "/api/x"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(raw), `{"listeners":[{"id":"x","event_type":"file.created","path":"/api/x"}]}`; got != want {
		t.Fatalf("a listener naming only what it must is sent as\n %s\nwant\n %s", got, want)
	}
	raw, err = json.Marshal(EventListener{ID: "x", EventType: "file.created", Path: "/api/x", DebounceMs: Debounce(0)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"debounce_ms":0`) {
		t.Fatalf("a listener with no debounce is sent as %s, want debounce_ms 0", raw)
	}
}

// An app with no listeners serves an empty list, never null: core reads an
// empty list as "this app has no listeners now" and removes the ones it
// had.
func TestEventSpec_NoListenersIsAnEmptyList(t *testing.T) {
	rec := httptest.NewRecorder()
	EventSpec{}.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events.json", nil))
	if got := strings.TrimSpace(rec.Body.String()); got != `{"listeners":[]}` {
		t.Fatalf("an app with no listeners serves %s", got)
	}
}
