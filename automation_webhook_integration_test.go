package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// postSignedWebhook posts body to automationID's webhook through base,
// with no token, signed by secret ("" sends it unsigned).
func postSignedWebhook(t *testing.T, base, automationID, secret string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/apps/automation/hooks/"+url.PathEscape(automationID), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		SignWebhook(req, secret, body)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// A webhook through the SDK on the integration cluster: enabled through
// node 1, a request signed with SignWebhook through node 2 with no token
// runs the automation by webhook, and so does one signed GitHub's way; an
// unsigned one is refused; after a rotation both secrets run it and the
// webhook says until when the old one is kept; after a rotation expiring
// the old secret only the newest does; disabled, nothing does.
func TestAutomationWebhook_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2url := integNodeURL(t, 2)
	ran := newHeldEndpoint(t)
	close(ran.release)
	name := fmt.Sprintf("sdk_go_webhook_%d", time.Now().UnixNano())
	node := HTTPNode("work", StrategyAnyNode, HTTPNodeSettings{URL: ran.url + "/work", Method: "POST", MaxRetries: Count(0), TimeoutMs: 30000})
	auto, err := n1.Automation().Create(ctx, CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{node}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = n1.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})

	made, err := n1.Automation().EnableWebhook(ctx, auto.ID)
	if err != nil || made.Secret == "" || !made.Enabled {
		t.Fatalf("EnableWebhook: %+v %v", made, err)
	}
	if info, err := n1.Automation().Webhook(ctx, auto.ID); err != nil || !info.Enabled || info.URL != made.URL {
		t.Fatalf("Webhook: %+v %v", info, err)
	}
	if code, out := postSignedWebhook(t, n2url, auto.ID, "", []byte(`{}`)); code != http.StatusUnauthorized {
		t.Fatalf("unsigned: %d %s, want 401", code, out)
	}
	code, out := postSignedWebhook(t, n2url, auto.ID, made.Secret, []byte(`{}`))
	var accepted WebhookRun
	if code != http.StatusAccepted || json.Unmarshal(out, &accepted) != nil || accepted.RunID == "" {
		t.Fatalf("signed: %d %s, want 202 with a run", code, out)
	}
	run, err := n1.Automation().WaitForRun(ctx, accepted.RunID)
	if err != nil || run.Status != "completed" || run.TriggeredBy != "webhook" {
		t.Fatalf("the webhook's run: %+v %v, want completed by webhook", run, err)
	}

	if p, ok := WebhookPayloadOf(run); !ok || string(p.Body) != `{}` || p.Headers["content_type"] != "application/json" {
		t.Fatalf("the webhook's run carries %s, want the request", run.EventData)
	}
	push := []byte(`{"ref":"refs/heads/main","repository":{"full_name":"octo/hello"},"commits":[],"pusher":{"name":"octo"}}`)
	code, out = postGitHubWebhook(t, n2url, auto.ID, made.Secret, push)
	var pushed WebhookRun
	if code != http.StatusAccepted || json.Unmarshal(out, &pushed) != nil {
		t.Fatalf("a push signed GitHub's way: %d %s, want 202", code, out)
	}
	pushRun, err := n1.Automation().WaitForRun(ctx, pushed.RunID)
	p, ok := WebhookPayloadOf(pushRun)
	var body bytes.Buffer
	if ok {
		ok = json.Compact(&body, p.Body) == nil
	}
	if err != nil || !ok || body.String() != string(push) || p.Headers["x_github_event"] != "push" || p.Headers["x_github_delivery"] != "sdk-go-delivery" {
		t.Fatalf("the push's run: %+v %v, want its body and GitHub's headers", pushRun, err)
	}
	if _, signed := p.Headers["x_hub_signature_256"]; signed || strings.Contains(string(pushRun.EventData), made.Secret) {
		t.Fatalf("a signature reached the run: %s", pushRun.EventData)
	}
	if code, out := postGitHubWebhook(t, n2url, auto.ID, made.Secret+"x", []byte(`{}`)); code != http.StatusUnauthorized {
		t.Fatalf("signed GitHub's way with another secret: %d %s, want 401", code, out)
	}

	rotatedAt := time.Now().Truncate(time.Second)
	rotated, err := n1.Automation().RotateWebhook(ctx, auto.ID)
	if err != nil || rotated.Secret == "" || rotated.Secret == made.Secret || rotated.PreviousSecretExpiresAt == nil || rotated.PreviousSecretExpiresAt.Before(rotatedAt.Add(24*time.Hour)) {
		t.Fatalf("RotateWebhook: %+v %v, want a new secret and the old one kept 24h", rotated, err)
	}
	if info, err := n1.Automation().Webhook(ctx, auto.ID); err != nil || info.PreviousSecretExpiresAt == nil || !info.PreviousSecretExpiresAt.Equal(*rotated.PreviousSecretExpiresAt) {
		t.Fatalf("Webhook after a rotation: %+v %v, want the previous secret's expiry", info, err)
	}
	taken := func(code int) bool { return code == http.StatusAccepted || code == http.StatusOK }
	if code, out := postSignedWebhook(t, n2url, auto.ID, made.Secret, []byte(`{}`)); !taken(code) {
		t.Fatalf("the old secret inside the window: %d %s, want it taken", code, out)
	}
	if code, out := postSignedWebhook(t, n2url, auto.ID, rotated.Secret, []byte(`{}`)); !taken(code) {
		t.Fatalf("the new secret: %d %s, want it taken", code, out)
	}
	expired, err := n1.Automation().RotateWebhookExpiring(ctx, auto.ID)
	if err != nil || expired.Secret == "" || expired.PreviousSecretExpiresAt != nil {
		t.Fatalf("RotateWebhookExpiring: %+v %v, want a new secret and no previous one", expired, err)
	}
	for _, old := range []string{made.Secret, rotated.Secret} {
		if code, out := postSignedWebhook(t, n2url, auto.ID, old, []byte(`{}`)); code != http.StatusUnauthorized {
			t.Fatalf("an old secret after RotateWebhookExpiring: %d %s, want 401", code, out)
		}
	}
	if code, out := postSignedWebhook(t, n2url, auto.ID, expired.Secret, []byte(`{}`)); code != http.StatusAccepted {
		t.Fatalf("the newest secret: %d %s, want 202", code, out)
	}
	if err := n1.Automation().DisableWebhook(ctx, auto.ID); err != nil {
		t.Fatal(err)
	}
	if code, out := postSignedWebhook(t, n2url, auto.ID, expired.Secret, []byte(`{}`)); code != http.StatusUnauthorized {
		t.Fatalf("disabled: %d %s, want 401", code, out)
	}
}

// postGitHubWebhook posts body to automationID's webhook through base,
// with no token, signed by secret as GitHub signs.
func postGitHubWebhook(t *testing.T, base, automationID, secret string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/apps/automation/hooks/"+url.PathEscape(automationID), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(GitHubSignatureHeader, GitHubWebhookSignature(secret, body))
	req.Header.Set("X-GitHub-Event", "push")
	req.Header.Set("X-GitHub-Delivery", "sdk-go-delivery")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}
