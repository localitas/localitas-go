package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

const exported = "name: Nightly\ntrigger_type: manual\ndag_config:\n  nodes:\n    - node_id: fetch\n      node_type: http-api\n"

// versionsCore stands in for core's automation versions routes, keeping
// what each call sent.
type versionsCore struct {
	*httptest.Server
	mu   sync.Mutex
	sent []string
}

func newVersionsCore(t *testing.T) *versionsCore {
	t.Helper()
	f := &versionsCore{}
	mux := http.NewServeMux()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/versions", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		json.NewEncoder(w).Encode(client.AutomationVersions{Current: 2, Versions: []client.AutomationVersion{
			{ID: "ver_2", AutomationID: r.PathValue("id"), Version: 2, CreatedBy: "user_a", CreatedAt: at, Runs: 3},
			{ID: "ver_1", AutomationID: r.PathValue("id"), Version: 1, CreatedBy: "user_a", CreatedAt: at.Add(-time.Hour), Runs: 0},
		}})
	})
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/versions/{a}/diff/{b}", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		json.NewEncoder(w).Encode(client.VersionDiff{From: 1, To: 2, NodesAdded: []string{"store"}, NodesRemoved: []string{"old"},
			NodesChanged: []client.VersionNodeChange{{NodeID: "fetch", Fields: []client.VersionFieldChange{{Path: "metadata.url", Before: `"/a"`, After: `"/b"`, Execution: true}}}},
			Trigger:      []client.VersionFieldChange{{Path: "retries", After: "2", Execution: true}}})
	})
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		if r.PathValue("id") == "missing" {
			http.Error(w, `{"error":"Automation not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		io.WriteString(w, exported)
	})
	mux.HandleFunc("POST /apps/automation/api/automations/import", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(client.Automation{ID: "auto_1", Name: "Nightly", Version: 1, VersionID: "ver_1"})
	})
	mux.HandleFunc("POST /apps/automation/api/runs/{id}/clear", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		json.NewEncoder(w).Encode(client.ClearResult{Run: client.AutomationRun{ID: r.PathValue("id"), TryNumber: 2, Version: 2}, Cleared: []string{"fetch"}})
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func (f *versionsCore) record(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	line := r.Method + " " + r.URL.RequestURI()
	if len(body) > 0 {
		line += " " + r.Header.Get("Content-Type") + " " + string(body)
	}
	f.sent = append(f.sent, line)
}

func (f *versionsCore) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[len(f.sent)-1]
}

// versions lists them with the current one marked, versions N prints its
// YAML, diff names each change, export writes the document (to a file with
// --out), import sends the file's bytes as YAML, clear --latest asks to run
// on the latest version; what core refuses is its error.
func TestAutomationCommand_VersionsExportImport(t *testing.T) {
	core := newVersionsCore(t)
	c := client.New(core.URL).WithToken("lt_user")
	ctx := context.Background()
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := automationCommand(ctx, c, args, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}

	out := run("versions", "auto_1")
	if !strings.Contains(out, "v2    2026-12-26T10:00:00Z  by user_a") || !strings.Contains(out, "3 run(s)  (current)") || !strings.Contains(out, "v1    2026-12-26T09:00:00Z") || strings.Count(out, "(current)") != 1 {
		t.Fatalf("versions:\n%s", out)
	}
	if out := run("versions", "auto_1", "1"); out != exported || core.last() != "GET /apps/automation/api/automations/auto_1/export?version=1" {
		t.Fatalf("versions N sent %s, printed:\n%s", core.last(), out)
	}
	out = run("diff", "auto_1", "1", "2")
	for _, want := range []string{"v1 -> v2\n", "+ task store\n", "- task old\n", `~ task fetch metadata.url: "/a" -> "/b"`, "~ trigger retries: (none) -> 2\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff lacks %q:\n%s", want, out)
		}
	}
	if core.last() != "GET /apps/automation/api/automations/auto_1/versions/1/diff/2" {
		t.Fatalf("diff sent %s", core.last())
	}

	if out := run("export", "auto_1"); out != exported || core.last() != "GET /apps/automation/api/automations/auto_1/export" {
		t.Fatalf("export sent %s, printed:\n%s", core.last(), out)
	}
	file := filepath.Join(t.TempDir(), "nightly.yaml")
	if out := run("export", "auto_1", "--version", "2", "--out", file); out != "" {
		t.Fatalf("export --out printed %q", out)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != exported || core.last() != "GET /apps/automation/api/automations/auto_1/export?version=2" {
		t.Fatalf("export --out wrote %q (%v), sent %s", b, err, core.last())
	}

	if out := run("import", file); out != "Automation Nightly (auto_1) is at version 1.\n" {
		t.Fatalf("import printed %q", out)
	}
	if got := core.last(); got != "POST /apps/automation/api/automations/import application/yaml "+exported {
		t.Fatalf("import sent %q", got)
	}

	run("clear", "run_1", "fetch", "--latest")
	var body struct {
		Tasks       []string `json:"tasks"`
		RunOnLatest bool     `json:"run_on_latest"`
	}
	sent := core.last()
	if err := json.Unmarshal([]byte(sent[strings.Index(sent, "{"):]), &body); err != nil || !body.RunOnLatest || strings.Join(body.Tasks, ",") != "fetch" {
		t.Fatalf("clear --latest sent %s", sent)
	}

	var apiErr *client.APIError
	if err := automationCommand(ctx, c, []string{"export", "missing"}, io.Discard); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("export of a missing automation: %v", err)
	}
	for _, args := range [][]string{{"versions", "auto_1", "zero"}, {"diff", "auto_1", "a", "2"}, {"export", "auto_1", "--version", "0"}, {"import", filepath.Join(t.TempDir(), "none.yaml")}} {
		if err := automationCommand(ctx, c, args, io.Discard); err == nil || errors.Is(err, errAutomationUsage) {
			t.Fatalf("%v: %v, want its error", args, err)
		}
	}
	for _, args := range [][]string{{"versions"}, {"diff", "auto_1", "1"}, {"import"}} {
		if err := automationCommand(ctx, c, args, io.Discard); !errors.Is(err, errAutomationUsage) {
			t.Fatalf("%v: %v, want usage", args, err)
		}
	}
}
