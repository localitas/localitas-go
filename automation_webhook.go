package client

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// WebhookSignatureHeader carries an automation webhook request's
// signature.
const WebhookSignatureHeader = "Localitas-Signature"

// Webhook is an automation's webhook as its owner reads it: whether it is
// on and the URL to post to. It never carries the secret.
type Webhook struct {
	AutomationID    string `json:"automation_id"`
	Enabled         bool   `json:"enabled"`
	URL             string `json:"url,omitempty"`
	SignatureHeader string `json:"signature_header"`
}

// WebhookSecret is the answer to enabling or rotating a webhook, the one
// time core shows its secret: keep it where the sender reads it.
type WebhookSecret struct {
	Webhook
	Secret string `json:"secret"`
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

// RotateWebhook gives automationID's webhook a new secret, shown this once;
// requests signed with the old one are refused from now on. One that is
// off is refused (409).
func (a *AutomationClient) RotateWebhook(ctx context.Context, automationID string) (*WebhookSecret, error) {
	var out WebhookSecret
	if err := a.client.do(ctx, "POST", webhookPath(automationID, "/rotate"), nil, &out); err != nil {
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
