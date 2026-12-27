package client

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// The levels an automation is shared at (Airflow's can_read and can_edit
// per DAG; Google Drive's viewer, editor, owner): read sees it, its
// versions and its runs; write also runs, edits, clears and backfills it;
// admin also shares and deletes it. Its owner is admin. A run of a shared
// automation acts as its owner, whoever starts it.
const (
	ShareRead  = "read"
	ShareWrite = "write"
	ShareAdmin = "admin"
)

// AutomationShare is one person an automation is shared with.
type AutomationShare struct {
	UserID    string    `json:"user_id"`
	Level     string    `json:"level"`
	Email     string    `json:"email,omitempty"`
	Name      string    `json:"name,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// AutomationShares is an automation's owner and the people it is shared
// with.
type AutomationShares struct {
	AutomationID string            `json:"automation_id"`
	OwnerID      string            `json:"owner_id"`
	Shares       []AutomationShare `json:"shares"`
}

// Share gives userID level (ShareRead, ShareWrite or ShareAdmin) on
// automationID, replacing a level they had, and answers its grants. It
// takes admin on the automation; the cluster's own automations, the owner
// and unknown people are refused (400).
func (a *AutomationClient) Share(ctx context.Context, automationID, userID, level string) (*AutomationShares, error) {
	switch level {
	case ShareRead, ShareWrite, ShareAdmin:
	default:
		return nil, fmt.Errorf("a share's level is read, write or admin, not %q", level)
	}
	if userID == "" {
		return nil, fmt.Errorf("a share names the person it is for")
	}
	var out AutomationShares
	body := struct {
		UserID string `json:"user_id"`
		Level  string `json:"level"`
	}{userID, level}
	if err := a.client.do(ctx, "POST", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/shares", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Unshare removes userID's grant on automationID; none is no error.
func (a *AutomationClient) Unshare(ctx context.Context, automationID, userID string) error {
	return a.client.do(ctx, "DELETE", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/shares/"+url.PathEscape(userID), nil, nil)
}

// Shares lists automationID's owner and the people it is shared with. It
// takes admin on the automation.
func (a *AutomationClient) Shares(ctx context.Context, automationID string) (*AutomationShares, error) {
	var out AutomationShares
	if err := a.client.do(ctx, "GET", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/shares", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListShared lists the automations other people shared with the caller,
// each with the caller's level on it (Access).
func (a *AutomationClient) ListShared(ctx context.Context) ([]Automation, error) {
	var resp struct {
		Automations []Automation `json:"automations"`
	}
	if err := a.client.do(ctx, "GET", "/apps/automation/api/automations?source=shared", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Automations, nil
}
