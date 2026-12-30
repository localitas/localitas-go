package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The sharing calls send core what it takes, at the routes it serves, and
// read its answers: the grants, Shared with me with each level, an
// unshare's empty answer and a refusal as an *APIError. A level core does
// not know and a share naming no one are refused before anything is sent.
func TestSharing_CallsCoresRoutes(t *testing.T) {
	var mu sync.Mutex
	sent := map[string]string{}
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			sent[r.Method+" "+r.URL.RequestURI()] = string(raw)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			io.WriteString(w, body)
		}
	}
	const shares = `{"automation_id":"auto_1","owner_id":"alice","shares":[{"user_id":"bob","level":"read","email":"bob@x","name":"Bob","created_by":"alice","created_at":"2026-12-26T10:00:00Z"}]}`
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "auto_system" {
			answer(http.StatusBadRequest, `{"error":"cannot share: the cluster's own automations are not shared"}`)(w, r)
			return
		}
		answer(http.StatusCreated, shares)(w, r)
	})
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/shares", answer(http.StatusOK, shares))
	mux.HandleFunc("DELETE /apps/automation/api/automations/{id}/shares/{user}", answer(http.StatusNoContent, ""))
	mux.HandleFunc("GET /apps/automation/api/automations", answer(http.StatusOK, `{"automations":[{"id":"auto_9","name":"Theirs","owner_id":"carol","access":"write"}],"count":1}`))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a := New(srv.URL).Automation()
	ctx := context.Background()

	got, err := a.Share(ctx, "auto 1", "bob", ShareRead)
	if err != nil || got.OwnerID != "alice" || len(got.Shares) != 1 || got.Shares[0].Name != "Bob" || got.Shares[0].Level != "read" {
		t.Fatalf("share: %+v %v", got, err)
	}
	mu.Lock()
	body := sent["POST /apps/automation/api/automations/auto%201/shares"]
	mu.Unlock()
	if body != `{"user_id":"bob","level":"read"}` {
		t.Fatalf("the share sent %q", body)
	}
	if list, err := a.Shares(ctx, "auto_1"); err != nil || list.Shares[0].CreatedBy != "alice" || list.Shares[0].CreatedAt.IsZero() {
		t.Fatalf("shares: %+v %v", list, err)
	}
	if err := a.Unshare(ctx, "auto_1", "bob/x"); err != nil {
		t.Fatalf("unshare: %v", err)
	}
	mu.Lock()
	_, unshared := sent["DELETE /apps/automation/api/automations/auto_1/shares/bob%2Fx"]
	mu.Unlock()
	if !unshared {
		t.Fatalf("the unshare did not name its person escaped: %v", sent)
	}
	shared, err := a.ListShared(ctx)
	if err != nil || len(shared) != 1 || shared[0].Access != "write" || shared[0].OwnerID != "carol" {
		t.Fatalf("shared with me: %+v %v", shared, err)
	}
	mu.Lock()
	_, asked := sent["GET /apps/automation/api/automations?source=shared"]
	mu.Unlock()
	if !asked {
		t.Fatalf("Shared with me asked %v", sent)
	}

	var apiErr *APIError
	if _, err := a.Share(ctx, "auto_system", "bob", ShareRead); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("a refused share: %v, want a 400 APIError", err)
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(sent)
	}
	before := count()
	if _, err := a.Share(ctx, "auto_1", "bob", "owner"); err == nil || !strings.Contains(err.Error(), "read, write or admin") {
		t.Fatalf("an unknown level: %v", err)
	}
	if _, err := a.Share(ctx, "auto_1", "", ShareRead); err == nil {
		t.Fatal("a share naming no one was sent")
	}
	if count() != before {
		t.Fatal("refused shares reached core")
	}
}

// A group's grant and a transfer send core what it takes at the routes it
// serves: ShareGroup a group_id and no user_id, UnshareGroup the group's
// route, escaped, Transfer the new owner; a refused transfer is an
// *APIError, and one naming no one is not sent.
func TestSharing_GroupsAndTransferCallCoresRoutes(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	record := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			sent = append(sent, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(raw)))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			io.WriteString(w, body)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/shares", record(http.StatusCreated,
		`{"automation_id":"auto_1","owner_id":"alice","shares":[{"group_id":"family","name":"Family","level":"write","created_at":"2026-12-29T10:00:00Z"}]}`))
	mux.HandleFunc("DELETE /apps/automation/api/automations/{id}/shares/groups/{group}", record(http.StatusNoContent, ""))
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/transfer", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "auto_busy" {
			record(http.StatusConflict, `{"error":"cannot transfer now: a run of it is going"}`)(w, r)
			return
		}
		record(http.StatusOK, `{"automation_id":"auto_1","owner_id":"bob","previous_owner_id":"alice"}`)(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a := New(srv.URL).Automation()
	ctx := context.Background()

	got, err := a.ShareGroup(ctx, "auto_1", "family", ShareWrite)
	if err != nil || len(got.Shares) != 1 || got.Shares[0].GroupID != "family" || got.Shares[0].UserID != "" || got.Shares[0].Name != "Family" {
		t.Fatalf("share with a group: %+v %v", got, err)
	}
	if _, err := a.ShareGroup(ctx, "auto_1", "", ShareWrite); err == nil {
		t.Fatal("a group share naming no group was sent")
	}
	if err := a.UnshareGroup(ctx, "auto_1", "fam ily"); err != nil {
		t.Fatalf("unshare the group: %v", err)
	}
	moved, err := a.Transfer(ctx, "auto_1", "bob")
	if err != nil || *moved != (AutomationTransfer{AutomationID: "auto_1", OwnerID: "bob", PreviousOwnerID: "alice"}) {
		t.Fatalf("transfer: %+v %v", moved, err)
	}
	var apiErr *APIError
	if _, err := a.Transfer(ctx, "auto_busy", "bob"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("a refused transfer: %v, want a 409 APIError", err)
	}
	if _, err := a.Transfer(ctx, "auto_1", ""); err == nil {
		t.Fatal("a transfer naming no one was sent")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		`POST /apps/automation/api/automations/auto_1/shares {"group_id":"family","level":"write"}`,
		`DELETE /apps/automation/api/automations/auto_1/shares/groups/fam%20ily`,
		`POST /apps/automation/api/automations/auto_1/transfer {"user_id":"bob"}`,
		`POST /apps/automation/api/automations/auto_busy/transfer {"user_id":"bob"}`,
	}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent:\n%s\nwant:\n%s", strings.Join(sent, "\n"), strings.Join(want, "\n"))
	}
}
