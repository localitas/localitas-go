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
	"sync"
	"testing"

	client "github.com/localitas/localitas-go"
)

// The share commands call core's sharing routes and print what they
// answer: share (read unless --level says otherwise), shares, unshare and
// shared; a wrong number of arguments is the usage.
func TestSharingCommand_ShareSharesUnshareShared(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	record := func(r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(b)))
		mu.Unlock()
	}
	list := client.AutomationShares{AutomationID: "auto_1", OwnerID: "alice", Shares: []client.AutomationShare{{UserID: "bob", Level: "write", Email: "bob@x"}}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("DELETE /apps/automation/api/automations/{id}/shares/{user}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /apps/automation/api/automations", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Write([]byte(`{"automations":[{"id":"auto_9","name":"Theirs","owner_id":"carol","access":"read"}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := client.New(srv.URL)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := automationCommand(context.Background(), c, args, &out)
		return out.String(), err
	}

	if out, err := run("share", "auto_1", "bob"); err != nil || !strings.Contains(out, "Shared auto_1 with bob (read)") {
		t.Fatalf("share: %q %v", out, err)
	}
	if out, err := run("share", "auto_1", "bob", "--level", "write"); err != nil || !strings.Contains(out, "(write)") {
		t.Fatalf("share --level write: %q %v", out, err)
	}
	if out, err := run("shares", "auto_1"); err != nil || !strings.Contains(out, "Owner: alice") || !strings.Contains(out, "write  bob (bob@x)") {
		t.Fatalf("shares: %q %v", out, err)
	}
	if out, err := run("unshare", "auto_1", "bob"); err != nil || !strings.Contains(out, "No longer shared with bob") {
		t.Fatalf("unshare: %q %v", out, err)
	}
	if out, err := run("shared"); err != nil || !strings.Contains(out, "auto_9  read  Theirs (owner carol)") {
		t.Fatalf("shared: %q %v", out, err)
	}
	if _, err := run("share", "auto_1"); !errors.Is(err, errAutomationUsage) {
		t.Fatalf("share with no person: %v, want the usage", err)
	}
	if _, err := run("share", "auto_1", "bob", "--level", "owner"); err == nil || !strings.Contains(err.Error(), "read, write or admin") {
		t.Fatalf("an unknown level: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		`POST /apps/automation/api/automations/auto_1/shares {"user_id":"bob","level":"read"}`,
		`POST /apps/automation/api/automations/auto_1/shares {"user_id":"bob","level":"write"}`,
		`GET /apps/automation/api/automations/auto_1/shares`,
		`DELETE /apps/automation/api/automations/auto_1/shares/bob`,
		`GET /apps/automation/api/automations?source=shared`,
	}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent:\n%s\nwant:\n%s", strings.Join(sent, "\n"), strings.Join(want, "\n"))
	}
}

// share --group and unshare --group call the group's routes, shares names
// a group's grant by its name, and transfer hands the automation over and
// says to whom; a transfer naming no one, and a share naming a person and
// a group, are the usage.
func TestSharingCommand_GroupsAndTransfer(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	record := func(r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(b)))
		mu.Unlock()
	}
	list := client.AutomationShares{AutomationID: "auto_1", OwnerID: "alice", Shares: []client.AutomationShare{{GroupID: "family", Name: "Family", Level: "write"}}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("DELETE /apps/automation/api/automations/{id}/shares/groups/{group}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/transfer", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		json.NewEncoder(w).Encode(client.AutomationTransfer{AutomationID: r.PathValue("id"), OwnerID: "bob", PreviousOwnerID: "alice"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := client.New(srv.URL)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := automationCommand(context.Background(), c, args, &out)
		return out.String(), err
	}

	if out, err := run("share", "auto_1", "--group", "family", "--level", "write"); err != nil || !strings.Contains(out, "Shared auto_1 with the group family (write)") {
		t.Fatalf("share --group: %q %v", out, err)
	}
	if out, err := run("shares", "auto_1"); err != nil || !strings.Contains(out, "write  group family (Family)") {
		t.Fatalf("shares: %q %v", out, err)
	}
	if out, err := run("unshare", "auto_1", "--group", "family"); err != nil || !strings.Contains(out, "No longer shared with the group family") {
		t.Fatalf("unshare --group: %q %v", out, err)
	}
	if out, err := run("transfer", "auto_1", "bob"); err != nil || !strings.Contains(out, "auto_1 now belongs to bob (it was alice's)") {
		t.Fatalf("transfer: %q %v", out, err)
	}
	for _, args := range [][]string{{"transfer", "auto_1"}, {"share", "auto_1", "bob", "--group", "family"}, {"unshare", "auto_1", "bob", "--group", "family"}} {
		if _, err := run(args...); !errors.Is(err, errAutomationUsage) {
			t.Fatalf("%v: %v, want the usage", args, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		`POST /apps/automation/api/automations/auto_1/shares {"group_id":"family","level":"write"}`,
		`GET /apps/automation/api/automations/auto_1/shares`,
		`DELETE /apps/automation/api/automations/auto_1/shares/groups/family`,
		`POST /apps/automation/api/automations/auto_1/transfer {"user_id":"bob"}`,
	}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent:\n%s\nwant:\n%s", strings.Join(sent, "\n"), strings.Join(want, "\n"))
	}
}
