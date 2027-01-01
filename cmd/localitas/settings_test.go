package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

// settings set sends the value as given, list shows who set each key and
// what the node runs, reset says what it did; a value that is not JSON is
// refused before anything is sent, and a wrong count of arguments is usage.
func TestSettingsCommand_ListSetReset(t *testing.T) {
	var sent []string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		s := client.ClusterSetting{Key: "core.llm.models", Description: "The LLM models", Running: json.RawMessage(`[{"id":"file","role":"text"}]`)}
		if r.Method == http.MethodGet {
			s.Set, s.Value, s.UpdatedByEmail = true, json.RawMessage(`[{"id":"a","role":"text"}]`), "admin@test.com"
			json.NewEncoder(w).Encode(client.ClusterSettings{Settings: []client.ClusterSetting{s}})
			return
		}
		json.NewEncoder(w).Encode(s)
	}))
	defer core.Close()
	c := client.New(core.URL).WithToken("lt_admin")
	ctx := context.Background()

	var out bytes.Buffer
	if err := settingsCommand(ctx, c, []string{"list"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "set by admin@test.com") || !strings.Contains(out.String(), `this node runs: [{"id":"file","role":"text"}]`) {
		t.Fatalf("list:\n%s", out.String())
	}
	out.Reset()
	if err := settingsCommand(ctx, c, []string{"set", "core.llm.models", `[{"id":"a","role":"text"}]`}, &out); err != nil {
		t.Fatal(err)
	}
	if got := sent[len(sent)-1]; got != `PUT /api/cluster/settings/core.llm.models {"value":[{"id":"a","role":"text"}]}` {
		t.Fatalf("set sent %s", got)
	}
	if err := settingsCommand(ctx, c, []string{"reset", "core.llm.models"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Reset core.llm.models") || !strings.HasPrefix(sent[len(sent)-1], "DELETE /api/cluster/settings/core.llm.models") {
		t.Fatalf("reset: %s, sent %v", out.String(), sent)
	}
	calls := len(sent)
	if err := settingsCommand(ctx, c, []string{"set", "core.llm.models", "[{id:a}]"}, &out); err == nil || len(sent) != calls {
		t.Fatalf("a value that is not JSON: %v, sent %v", err, sent[calls:])
	}
	if err := settingsCommand(ctx, c, []string{"set", "core.llm.models"}, &out); !errors.Is(err, errSettingsUsage) {
		t.Fatalf("set without a value: %v", err)
	}
}

// settings set --wait sets the value, then asks the node to answer once it
// runs it and says what it runs; a --wait that is no duration, or a fourth
// argument that is no --wait, is refused before anything is sent.
func TestSettingsCommand_SetWaitsUntilTheNodeRunsIt(t *testing.T) {
	var sent []string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Method+" "+r.URL.Path+" "+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		s := client.ClusterSetting{Key: "core.supervise.check_interval", Running: json.RawMessage(`"10s"`)}
		if r.Method == http.MethodGet && r.URL.Query().Has("running") {
			reached := true
			s.Running, s.Reached = json.RawMessage(`"1h0m0s"`), &reached
		}
		json.NewEncoder(w).Encode(s)
	}))
	defer core.Close()
	c := client.New(core.URL).WithToken("lt_admin")
	ctx := context.Background()

	var out bytes.Buffer
	if err := settingsCommand(ctx, c, []string{"set", "core.supervise.check_interval", `"1h"`, "--wait=5s"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0] != "PUT /api/cluster/settings/core.supervise.check_interval " || !strings.HasPrefix(sent[1], "GET /api/cluster/settings/core.supervise.check_interval running=%221h%22&timeout=") {
		t.Fatalf("set --wait sent %q", sent)
	}
	if !strings.Contains(out.String(), "Set core.supervise.check_interval for every node.") || !strings.Contains(out.String(), `This node runs it: "1h0m0s"`) {
		t.Fatalf("set --wait said:\n%s", out.String())
	}

	sent = nil
	for _, bad := range []string{"--wait=soon", "--wait=0s", "--nope"} {
		err := settingsCommand(ctx, c, []string{"set", "core.supervise.check_interval", `"1h"`, bad}, &out)
		if err == nil || len(sent) != 0 {
			t.Fatalf("set %s: %v, sent %q", bad, err, sent)
		}
		if bad == "--nope" && !errors.Is(err, errSettingsUsage) {
			t.Fatalf("set %s: %v, want usage", bad, err)
		}
	}
}
