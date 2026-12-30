package client

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// WebhookSignatureHeader carries an automation webhook request's
// signature.
const WebhookSignatureHeader = "Localitas-Signature"

// GitHubSignatureHeader carries a webhook request's signature in GitHub's
// format, which core also takes.
const GitHubSignatureHeader = "X-Hub-Signature-256"

// Webhook is an automation's webhook as its owner reads it: whether it is
// on, the URL to post to, and until when the secret a rotation replaced is
// still accepted. It never carries a secret.
type Webhook struct {
	AutomationID            string     `json:"automation_id"`
	Enabled                 bool       `json:"enabled"`
	URL                     string     `json:"url,omitempty"`
	SignatureHeader         string     `json:"signature_header"`
	PreviousSecretExpiresAt *time.Time `json:"previous_secret_expires_at,omitempty"`
}

// WebhookSecret is the answer to enabling or rotating a webhook, the one
// time core shows its secret: keep it where the sender reads it.
type WebhookSecret struct {
	Webhook
	Secret string `json:"secret"`
}

// WebhookPayload is what a run its webhook started carries as its
// EventData, and its tasks read as {{event.body.<field>}} and
// {{event.headers.<name>}}: the request's JSON body (null when empty) and
// the headers that say what the delivery is, keyed in lower case with - as
// _ (content_type, idempotency_key, x_github_event, x_github_delivery,
// x_gitlab_event, webhook_id, …). No signature, token or cookie header is
// ever in it. Its params are their defaults.
type WebhookPayload struct {
	Body    json.RawMessage   `json:"body"`
	Headers map[string]string `json:"headers"`
}

// WebhookPayloadOf is the request run carries when its webhook started it;
// false for any other run.
func WebhookPayloadOf(run *AutomationRun) (WebhookPayload, bool) {
	var p WebhookPayload
	if run == nil || run.TriggeredBy != "webhook" || json.Unmarshal(run.EventData, &p) != nil || p.Headers == nil {
		return WebhookPayload{}, false
	}
	return p, true
}

// WebhookRun answers a webhook request that started, or had started, a
// run.
type WebhookRun struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
}

func webhookPath(automationID, suffix string) string {
	return "/apps/automation/api/automations/" + url.PathEscape(automationID) + "/webhook" + suffix
}

// EnableWebhook turns automationID's webhook on (yours, with write scope)
// and returns its URL and secret, shown this once. One already on is
// refused (409): rotate it.
func (a *AutomationClient) EnableWebhook(ctx context.Context, automationID string) (*WebhookSecret, error) {
	var out WebhookSecret
	if err := a.client.do(ctx, "POST", webhookPath(automationID, ""), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// rotateWebhookRequest is a rotation's body.
type rotateWebhookRequest struct {
	ExpirePrevious bool `json:"expire_previous"`
}

// RotateWebhook gives automationID's webhook a new secret, shown this once;
// requests signed with the old one are still accepted until the answer's
// PreviousSecretExpiresAt (core.apps.automation.webhook_rotation_overlap),
// so senders can move to the new one. One that is off is refused (409).
func (a *AutomationClient) RotateWebhook(ctx context.Context, automationID string) (*WebhookSecret, error) {
	return a.rotateWebhook(ctx, automationID, false)
}

// RotateWebhookExpiring gives automationID's webhook a new secret, shown
// this once, and refuses the old one from now on: for a secret that leaked.
func (a *AutomationClient) RotateWebhookExpiring(ctx context.Context, automationID string) (*WebhookSecret, error) {
	return a.rotateWebhook(ctx, automationID, true)
}

func (a *AutomationClient) rotateWebhook(ctx context.Context, automationID string, expirePrevious bool) (*WebhookSecret, error) {
	var out WebhookSecret
	if err := a.client.do(ctx, "POST", webhookPath(automationID, "/rotate"), rotateWebhookRequest{ExpirePrevious: expirePrevious}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DisableWebhook turns automationID's webhook off: its secret is deleted
// and every request to its URL is refused.
func (a *AutomationClient) DisableWebhook(ctx context.Context, automationID string) error {
	return a.client.do(ctx, "DELETE", webhookPath(automationID, ""), nil, nil)
}

// Webhook reads automationID's webhook: whether it is on, and its URL.
func (a *AutomationClient) Webhook(ctx context.Context, automationID string) (*Webhook, error) {
	var out Webhook
	if err := a.client.do(ctx, "GET", webhookPath(automationID, ""), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WebhookSignature is the Localitas-Signature header value of body sent at
// at with secret: t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>">.
// Sign the exact bytes sent.
func WebhookSignature(secret string, at time.Time, body []byte) string {
	t := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(t))
	mac.Write([]byte("."))
	mac.Write(body)
	return "t=" + t + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

// SignWebhook signs req, whose body is body, with secret now: it sets the
// Localitas-Signature header. Any http.Client may then send it; it needs
// no token.
func SignWebhook(req *http.Request, secret string, body []byte) {
	req.Header.Set(WebhookSignatureHeader, WebhookSignature(secret, time.Now(), body))
}

// GitHubWebhookSignature is the X-Hub-Signature-256 value GitHub sends for
// body signed with secret: sha256=<hex HMAC-SHA256 of the body>. It has no
// timestamp, so core keys its run by the signature alone.
func GitHubWebhookSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}
