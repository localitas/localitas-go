package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// webhookCore stands in for core's webhook routes: one webhook that is on
// or off, a secret per enable or rotation.
func webhookCore(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var sent []string
	on, n := false, 0
	var previous *time.Time
	answer := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	made := func(id string) client.WebhookSecret {
		n++
		return client.WebhookSecret{Webhook: client.Webhook{AutomationID: id, Enabled: true, URL: "https://h/apps/automation/hooks/" + id, SignatureHeader: client.WebhookSignatureHeader},
			Secret: "lcwh_secret_" + string(rune('0'+n))}
	}
	mux := http.NewServeMux()
	record := func(r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Method+" "+r.URL.Path)
		mu.Unlock()
	}
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/webhook", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if on {
			answer(w, http.StatusConflict, map[string]string{"error": "the webhook is on already: rotate it for a new secret"})
			return
		}
		on = true
		answer(w, http.StatusCreated, made(r.PathValue("id")))
	})
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/webhook/rotate", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if !on {
			answer(w, http.StatusConflict, map[string]string{"error": "the webhook is off: enable it first"})
			return
		}
		var req struct {
			ExpirePrevious bool `json:"expire_previous"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			answer(w, http.StatusBadRequest, map[string]string{"error": "Invalid request body"})
			return
		}
		previous = nil
		if !req.ExpirePrevious {
			at := time.Date(2026, 12, 30, 10, 0, 1, 0, time.UTC)
			previous = &at
		}
		rotated := made(r.PathValue("id"))
		rotated.PreviousSecretExpiresAt = previous
		answer(w, http.StatusOK, rotated)
	})
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/webhook", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		info := client.Webhook{AutomationID: r.PathValue("id"), Enabled: on, SignatureHeader: client.WebhookSignatureHeader}
		if on {
			info.URL = "https://h/apps/automation/hooks/" + r.PathValue("id")
			info.PreviousSecretExpiresAt = previous
		}
		answer(w, http.StatusOK, info)
	})
	mux.HandleFunc("DELETE /apps/automation/api/automations/{id}/webhook", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		on, previous = false, nil
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
}

// webhook enable and rotate print the URL and the secret, url prints the
// URL alone (never a secret), disable turns it off; what core refuses is
// the command's error.
func TestAutomationCommand_Webhook(t *testing.T) {
	srv, sent := webhookCore(t)
	c := client.New(srv.URL).WithToken("lt_user")
	ctx := context.Background()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := automationCommand(ctx, c, args, &out)
		return out.String(), err
	}
	if out, err := run("webhook", "url", "auto_1"); err != nil || !strings.Contains(out, "is off") {
		t.Fatalf("url of an off webhook: %q %v", out, err)
	}
	if _, err := run("webhook", "rotate", "auto_1"); err == nil || !strings.Contains(err.Error(), "enable it first") {
		t.Fatalf("rotate an off webhook: %v, want core's refusal", err)
	}
	out, err := run("webhook", "enable", "auto_1")
	if err != nil || !strings.Contains(out, "URL:    https://h/apps/automation/hooks/auto_1") || !strings.Contains(out, "Secret: lcwh_secret_1") || !strings.Contains(out, "not shown again") || !strings.Contains(out, "{{event.body.<field>}}") {
		t.Fatalf("enable: %q %v", out, err)
	}
	var apiErr *client.APIError
	if _, err := run("webhook", "enable", "auto_1"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("enable an on webhook: %v, want a 409", err)
	}
	kept := "The previous secret is still accepted until 2026-12-30T10:00:01Z."
	if out, err := run("webhook", "rotate", "auto_1"); err != nil || !strings.Contains(out, "Secret: lcwh_secret_2") || !strings.Contains(out, kept) || !strings.Contains(out, client.GitHubSignatureHeader) {
		t.Fatalf("rotate: %q %v", out, err)
	}
	if out, err := run("webhook", "url", "auto_1"); err != nil || out != "https://h/apps/automation/hooks/auto_1\n"+kept+"\n" {
		t.Fatalf("url inside the rotation's window: %q %v", out, err)
	}
	if out, err := run("webhook", "rotate", "auto_1", "--expire-previous"); err != nil || !strings.Contains(out, "Secret: lcwh_secret_3") || !strings.Contains(out, "refused from now on") || strings.Contains(out, "still accepted") {
		t.Fatalf("rotate --expire-previous: %q %v", out, err)
	}
	if out, err := run("webhook", "url", "auto_1"); err != nil || strings.TrimSpace(out) != "https://h/apps/automation/hooks/auto_1" || strings.Contains(out, "lcwh_") {
		t.Fatalf("url: %q %v", out, err)
	}
	if out, err := run("webhook", "disable", "auto_1"); err != nil || !strings.Contains(out, "is off") {
		t.Fatalf("disable: %q %v", out, err)
	}
	for _, args := range [][]string{{"webhook", "show", "auto_1"}, {"webhook", "enable"}, {"webhook", "enable", "auto_1", "--expire-previous"}, {"webhook", "url", "auto_1", "--expire-previous"}} {
		if _, err := run(args...); !errors.Is(err, errAutomationUsage) {
			t.Fatalf("%v: %v, want the usage", args, err)
		}
	}
	want := "POST /apps/automation/api/automations/auto_1/webhook/rotate"
	if got := sent(); len(got) != 9 || got[1] != want || got[4] != want || got[6] != want {
		t.Fatalf("calls %v", got)
	}
}
