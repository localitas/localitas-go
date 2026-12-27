package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
// runs the automation by webhook; an unsigned one is refused; after a
// rotation the old secret is refused and the new one runs it; disabled,
// nothing does.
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

	rotated, err := n1.Automation().RotateWebhook(ctx, auto.ID)
	if err != nil || rotated.Secret == "" || rotated.Secret == made.Secret {
		t.Fatalf("RotateWebhook: %+v %v", rotated, err)
	}
	if code, out := postSignedWebhook(t, n2url, auto.ID, made.Secret, []byte(`{}`)); code != http.StatusUnauthorized {
		t.Fatalf("the old secret: %d %s, want 401", code, out)
	}
	if code, out := postSignedWebhook(t, n2url, auto.ID, rotated.Secret, []byte(`{}`)); code != http.StatusAccepted {
		t.Fatalf("the new secret: %d %s, want 202", code, out)
	}
	if err := n1.Automation().DisableWebhook(ctx, auto.ID); err != nil {
		t.Fatal(err)
	}
	if code, out := postSignedWebhook(t, n2url, auto.ID, rotated.Secret, []byte(`{}`)); code != http.StatusUnauthorized {
		t.Fatalf("disabled: %d %s, want 401", code, out)
	}
}
