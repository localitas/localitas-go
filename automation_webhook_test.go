package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The signature is the one core checks and the help's openssl recipe
// makes: HMAC-SHA256 of "<t>.<body>" with the secret, hex.
func TestWebhookSignature_IsTheHelpsRecipe(t *testing.T) {
	got := WebhookSignature("lcwh_test", time.Unix(1798765432, 0), []byte(`{"city":"Lyon","days":3}`))
	if want := "t=1798765432,v1=953614cab58cf32236ea28c508535d75100e55eff30186a2cbe3854faf7c4c0c"; got != want {
		t.Fatalf("WebhookSignature = %s, want %s", got, want)
	}
	if WebhookSignature("lcwh_other", time.Unix(1798765432, 0), []byte(`{"city":"Lyon","days":3}`)) == got {
		t.Fatal("another secret signs the same")
	}
	req := httptest.NewRequest("POST", "/apps/automation/hooks/auto_1", strings.NewReader(`{}`))
	before := time.Now().Unix()
	SignWebhook(req, "lcwh_test", []byte(`{}`))
	h := req.Header.Get(WebhookSignatureHeader)
	if !strings.HasPrefix(h, "t=") || !strings.Contains(h, ",v1=") || req.Header.Get("Authorization") != "" {
		t.Fatalf("signed header %q", h)
	}
	var ts int64
	for _, part := range strings.Split(h, ",") {
		if v, ok := strings.CutPrefix(part, "t="); ok {
			for _, c := range v {
				ts = ts*10 + int64(c-'0')
			}
		}
	}
	if ts < before || ts > time.Now().Unix() {
		t.Fatalf("signed at %d, want now", ts)
	}
}

// GitHubWebhookSignature is GitHub's: their docs' test values
// (docs.github.com, "Validating webhook deliveries") sign as they say.
func TestGitHubWebhookSignature_IsGitHubs(t *testing.T) {
	got := GitHubWebhookSignature("It's a Secret to Everybody", []byte("Hello, World!"))
	if want := "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"; got != want {
		t.Fatalf("GitHubWebhookSignature = %s, want %s", got, want)
	}
	if GitHubWebhookSignature("It's a Secret to Everybody", []byte("Hello, World?")) == got {
		t.Fatal("another body signs the same")
	}
}

// WebhookPayloadOf reads the request a webhook's run carries, and nothing
// from a run anything else started.
func TestWebhookPayloadOf_ReadsAWebhookRunsRequest(t *testing.T) {
	run := &AutomationRun{TriggeredBy: "webhook", EventData: json.RawMessage(`{"body":{"ref":"refs/heads/main"},"headers":{"x_github_event":"push"}}`)}
	p, ok := WebhookPayloadOf(run)
	if !ok || string(p.Body) != `{"ref":"refs/heads/main"}` || p.Headers["x_github_event"] != "push" {
		t.Fatalf("WebhookPayloadOf = %+v %v", p, ok)
	}
	for _, other := range []*AutomationRun{
		nil,
		{TriggeredBy: "manual", EventData: run.EventData},
		{TriggeredBy: "webhook", EventData: json.RawMessage(`{"city":"Lyon"}`)},
		{TriggeredBy: "webhook"},
	} {
		if p, ok := WebhookPayloadOf(other); ok {
			t.Fatalf("WebhookPayloadOf(%+v) = %+v, want none", other, p)
		}
	}
}

// RotateWebhook sends expire_previous false and reads until when the old
// secret is kept; RotateWebhookExpiring sends it true; a refusal is an
// *APIError.
func TestRotateWebhook_SendsWhetherTheOldSecretExpires(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/webhook/rotate", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.PathValue("id") == "off" {
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"error":"the webhook is off: enable it first"}`)
			return
		}
		if strings.Contains(string(b), `"expire_previous":true`) {
			io.WriteString(w, `{"automation_id":"auto_1","enabled":true,"signature_header":"Localitas-Signature","secret":"lcwh_three"}`)
			return
		}
		io.WriteString(w, `{"automation_id":"auto_1","enabled":true,"signature_header":"Localitas-Signature","previous_secret_expires_at":"2026-12-30T10:00:01Z","secret":"lcwh_two"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a := New(srv.URL).Automation()
	ctx := context.Background()

	kept, err := a.RotateWebhook(ctx, "auto_1")
	if err != nil || kept.Secret != "lcwh_two" || kept.PreviousSecretExpiresAt == nil || !kept.PreviousSecretExpiresAt.Equal(time.Date(2026, 12, 30, 10, 0, 1, 0, time.UTC)) {
		t.Fatalf("RotateWebhook: %+v %v", kept, err)
	}
	expired, err := a.RotateWebhookExpiring(ctx, "auto_1")
	if err != nil || expired.Secret != "lcwh_three" || expired.PreviousSecretExpiresAt != nil {
		t.Fatalf("RotateWebhookExpiring: %+v %v", expired, err)
	}
	var apiErr *APIError
	if _, err := a.RotateWebhookExpiring(ctx, "off"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("RotateWebhookExpiring of an off webhook: %v, want a 409 *APIError", err)
	}
	if want := `{"expire_previous":false}|{"expire_previous":true}|{"expire_previous":true}`; strings.Join(bodies, "|") != want {
		t.Fatalf("rotation bodies %v, want %s", bodies, want)
	}
}

// The webhook calls reach core's routes and read its answers: the secret
// from enable and rotate, the webhook without one, a refusal as an
// *APIError.
func TestWebhook_CallsCoresRoutes(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			mu.Lock()
			calls = append(calls, r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			io.WriteString(w, body)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/webhook", answer(http.StatusCreated, `{"automation_id":"auto_1","enabled":true,"url":"https://h/apps/automation/hooks/auto_1","signature_header":"Localitas-Signature","secret":"lcwh_one"}`))
	mux.HandleFunc("POST /apps/automation/api/automations/{id}/webhook/rotate", answer(http.StatusConflict, `{"error":"the webhook is off: enable it first"}`))
	mux.HandleFunc("GET /apps/automation/api/automations/{id}/webhook", answer(http.StatusOK, `{"automation_id":"auto_1","enabled":true,"url":"https://h/apps/automation/hooks/auto_1","signature_header":"Localitas-Signature"}`))
	mux.HandleFunc("DELETE /apps/automation/api/automations/{id}/webhook", answer(http.StatusNoContent, ``))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a := New(srv.URL).Automation()
	ctx := context.Background()

	made, err := a.EnableWebhook(ctx, "auto_1")
	if err != nil || made.Secret != "lcwh_one" || !made.Enabled || made.URL != "https://h/apps/automation/hooks/auto_1" {
		t.Fatalf("EnableWebhook: %+v %v", made, err)
	}
	var apiErr *APIError
	if _, err := a.RotateWebhook(ctx, "auto_1"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("RotateWebhook of an off webhook: %v, want a 409 *APIError", err)
	}
	info, err := a.Webhook(ctx, "auto_1")
	if err != nil || !info.Enabled || info.SignatureHeader != WebhookSignatureHeader {
		t.Fatalf("Webhook: %+v %v", info, err)
	}
	if err := a.DisableWebhook(ctx, "auto_1"); err != nil {
		t.Fatalf("DisableWebhook: %v", err)
	}
	want := []string{
		"POST /apps/automation/api/automations/auto_1/webhook",
		"POST /apps/automation/api/automations/auto_1/webhook/rotate",
		"GET /apps/automation/api/automations/auto_1/webhook",
		"DELETE /apps/automation/api/automations/auto_1/webhook",
	}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls %v, want %v", calls, want)
	}
}
