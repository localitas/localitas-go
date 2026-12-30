package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	client "github.com/localitas/localitas-go"
)

// The admin commands call core's routes and print what they answer: users
// list, disable and enable; audit (all, --mine, filters, the next page);
// automation everyone (--away); a wrong number of arguments is the usage.
func TestAdminCommands_CallCoresRoutes(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	record := func(r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/users", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Write([]byte(`{"users":[{"id":"u1","email":"bob@x","name":"Bob","disabled_at":1798500000},{"id":"u2","email":"cy@x","name":"Cy"}]}`))
	})
	mux.HandleFunc("POST /api/users/{id}/{verb}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if r.PathValue("id") == "me" {
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"error":"cannot disable: you cannot disable yourself"}`))
			return
		}
		w.Write([]byte(`{"id":"` + r.PathValue("id") + `","email":"bob@x","name":"Bob"}`))
	})
	mux.HandleFunc("GET /api/audit", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Write([]byte(`{"entries":[{"id":"e2","actor_id":"adam","action":"automation.edit","app":"automation","resource_type":"automation","resource_id":"a1","owner_id":"u1","detail":"PUT /x","created_at":1798500000}],"next":"e2"}`))
	})
	mux.HandleFunc("GET /api/audit/mine", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Write([]byte(`{"entries":[]}`))
	})
	mux.HandleFunc("GET /apps/automation/api/automations", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Write([]byte(`{"automations":[{"id":"auto_1","name":"Nightly","owner_id":"u1","owner":{"id":"u1","name":"Bob","email":"bob@x","state":"disabled"}}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := client.New(srv.URL)
	run := func(cmd func(context.Context, *client.Client, []string, io.Writer) error, args ...string) (string, error) {
		var out bytes.Buffer
		err := cmd(context.Background(), c, args, &out)
		return out.String(), err
	}
	users, audit, auto := usersCommand, auditCommand, automationCommand

	if out, err := run(users, "list"); err != nil || !strings.Contains(out, "u1  Bob <bob@x>  disabled since") || !strings.Contains(out, "u2  Cy <cy@x>  active") {
		t.Fatalf("users list: %q %v", out, err)
	}
	if out, err := run(users, "disable", "u1"); err != nil || !strings.Contains(out, "Disabled u1 <bob@x>") {
		t.Fatalf("users disable: %q %v", out, err)
	}
	if out, err := run(users, "enable", "u1"); err != nil || !strings.Contains(out, "Enabled u1 <bob@x>") {
		t.Fatalf("users enable: %q %v", out, err)
	}
	if _, err := run(users, "disable", "me"); err == nil || !strings.Contains(err.Error(), "yourself") {
		t.Fatalf("users disable me: %v, want core's refusal", err)
	}
	if _, err := run(users, "disable"); !errors.Is(err, errUsersUsage) {
		t.Fatalf("users disable with no one: %v, want the usage", err)
	}
	if out, err := run(audit, "--owner", "u1", "--action", "automation.edit", "--limit", "1"); err != nil || !strings.Contains(out, "adam  automation.edit  automation automation/a1 (owner u1)  PUT /x") || !strings.Contains(out, "More: --before e2") {
		t.Fatalf("audit: %q %v", out, err)
	}
	if out, err := run(audit, "--mine"); err != nil || !strings.Contains(out, "Nothing recorded.") {
		t.Fatalf("audit --mine: %q %v", out, err)
	}
	if _, err := run(audit, "--limit", "0"); err == nil {
		t.Fatal("audit --limit 0 was taken")
	}
	if _, err := run(audit, "stray"); !errors.Is(err, errAuditUsage) {
		t.Fatalf("audit stray: %v, want the usage", err)
	}
	if out, err := run(auto, "everyone", "--away"); err != nil || !strings.Contains(out, "auto_1  Nightly (owner Bob <bob@x>, disabled)") {
		t.Fatalf("automation everyone --away: %q %v", out, err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"GET /api/users", "POST /api/users/u1/disable", "POST /api/users/u1/enable", "POST /api/users/me/disable",
		"GET /api/audit?action=automation.edit&limit=1&owner_id=u1", "GET /api/audit/mine",
		"GET /apps/automation/api/automations?source=everyone&owner=away",
	}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent:\n%s\nwant:\n%s", strings.Join(sent, "\n"), strings.Join(want, "\n"))
	}
}
