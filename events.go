package client

import (
	"encoding/json"
	"net/http"
)

// EventSpec is an app's events.json: the listeners core calls when an event
// of their type comes. Core reads it when it registers the app and keeps
// the app's listeners in step with it: a listener the file no longer lists
// is removed.
type EventSpec struct {
	Listeners []EventListener `json:"listeners"`
}

// EventListener is one call core makes to the app when an event comes, with
// the event's data as the call's body. Unset fields take core's defaults
// (method POST, timeout 30s, a debounce of 2 seconds, run on one node).
//
// An event's data is the cluster's, so core calls an app's listener only
// when one of the cluster's roles names it: an admin's role lists the app
// and the listeners that may take it, by name or by tag. A listener no role
// names is registered and shown to the admin, and no event starts it.
type EventListener struct {
	ID string `json:"id"`
	// Name is what the cluster's roles know the listener by, as a cron
	// job's: lowercase letters, digits, "-", "_" and ".", one job or
	// listener of that name per app.
	Name string `json:"name,omitempty"`
	// Tags group listeners and jobs for roles: a role listing tags takes
	// the ones that carry at least one of them.
	Tags []string `json:"tags,omitempty"`
	// EventType is the type of event the listener is called for.
	EventType string `json:"event_type"`
	// Path is the app's own path core calls: a path starting with one "/",
	// never a URL.
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
	Method      string `json:"method,omitempty"`
	// DebounceMs coalesces a burst of the same event into one call after
	// this many milliseconds. Debounce(0) calls on every event; left unset
	// it is core's default.
	DebounceMs *int   `json:"debounce_ms,omitempty"`
	Timeout    string `json:"timeout,omitempty"`
	// ExecutionStrategy is where the listener runs: StrategyRaftLeader (the
	// default), StrategyAnyNode or StrategyAllNodes. A listener names no
	// node, so core refuses StrategyLocalOnly.
	ExecutionStrategy string `json:"execution_strategy,omitempty"`
}

// Debounce is a listener debounce of ms milliseconds; Debounce(0) is none.
func Debounce(ms int) *int { return &ms }

// ServeHTTP serves the spec as the app's events.json. An app with no
// listeners serves an empty list, which core reads as none.
func (s EventSpec) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	if s.Listeners == nil {
		s.Listeners = []EventListener{}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(s); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
