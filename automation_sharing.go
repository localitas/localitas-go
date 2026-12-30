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

// AutomationShare is one person (UserID) or group (GroupID) an automation
// is shared with; Name is the person's or the group's.
type AutomationShare struct {
	UserID    string    `json:"user_id,omitempty"`
	GroupID   string    `json:"group_id,omitempty"`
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

// shareRequest is POST /automations/{id}/shares: a person or a group, and
// a level.
type shareRequest struct {
	UserID  string `json:"user_id,omitempty"`
	GroupID string `json:"group_id,omitempty"`
	Level   string `json:"level"`
}

func (a *AutomationClient) share(ctx context.Context, automationID string, req shareRequest) (*AutomationShares, error) {
	switch req.Level {
	case ShareRead, ShareWrite, ShareAdmin:
	default:
		return nil, fmt.Errorf("a share's level is read, write or admin, not %q", req.Level)
	}
	if req.UserID == "" && req.GroupID == "" {
		return nil, fmt.Errorf("a share names the person or group it is for")
	}
	var out AutomationShares
	if err := a.client.do(ctx, "POST", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/shares", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Share gives userID level (ShareRead, ShareWrite or ShareAdmin) on
// automationID, replacing a level they had, and answers its grants. It
// takes admin on the automation; the cluster's own automations, the owner
// and unknown people are refused (400).
func (a *AutomationClient) Share(ctx context.Context, automationID, userID, level string) (*AutomationShares, error) {
	return a.share(ctx, automationID, shareRequest{UserID: userID, Level: level})
}

// ShareGroup gives the group groupID level on automationID: everyone in
// it, however deep, for as long as they are in it. A person's own grant
// and their groups' add up (the strongest is theirs). Unknown groups are
// refused (400).
func (a *AutomationClient) ShareGroup(ctx context.Context, automationID, groupID, level string) (*AutomationShares, error) {
	return a.share(ctx, automationID, shareRequest{GroupID: groupID, Level: level})
}

// Unshare removes userID's grant on automationID; none is no error.
func (a *AutomationClient) Unshare(ctx context.Context, automationID, userID string) error {
	return a.client.do(ctx, "DELETE", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/shares/"+url.PathEscape(userID), nil, nil)
}

// UnshareGroup removes the group groupID's grant on automationID; none is
// no error.
func (a *AutomationClient) UnshareGroup(ctx context.Context, automationID, groupID string) error {
	return a.client.do(ctx, "DELETE", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/shares/groups/"+url.PathEscape(groupID), nil, nil)
}

// AutomationTransfer is who owns an automation after a transfer.
type AutomationTransfer struct {
	AutomationID    string `json:"automation_id"`
	OwnerID         string `json:"owner_id"`
	PreviousOwnerID string `json:"previous_owner_id"`
}

// Transfer hands automationID to userID, who owns it from then on: its
// runs act as them, its grants stay, its webhook is turned off, and its
// previous owner keeps no access unless a grant gives it. Its owner
// transfers it, or an admin of the cluster (recorded in the audit log, its
// owner told); anyone else is refused (403). Refused too are a person
// whose account makes no automations or who could not save it (400), and a
// transfer while a run or backfill of it goes or onto a name the new owner
// has (409).
func (a *AutomationClient) Transfer(ctx context.Context, automationID, userID string) (*AutomationTransfer, error) {
	if userID == "" {
		return nil, fmt.Errorf("a transfer names the person it goes to")
	}
	var out AutomationTransfer
	body := struct {
		UserID string `json:"user_id"`
	}{userID}
	if err := a.client.do(ctx, "POST", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/transfer", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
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

// Get reads automationID with the caller's level on it (Access) and, for
// an admin of the cluster on another person's, AdminControl.
func (a *AutomationClient) Get(ctx context.Context, automationID string) (*Automation, error) {
	var out Automation
	if err := a.client.do(ctx, "GET", "/apps/automation/api/automations/"+url.PathEscape(automationID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListEveryones lists other people's automations the caller may read, each
// with its Owner: every person's for an admin of the cluster (who may open
// and fix them, recorded and their owners told), what is shared with
// anyone else. awayOnly keeps those whose owner is disabled or gone, for an
// admin to transfer or delete.
func (a *AutomationClient) ListEveryones(ctx context.Context, awayOnly bool) ([]Automation, error) {
	path := "/apps/automation/api/automations?source=everyone"
	if awayOnly {
		path += "&owner=away"
	}
	var resp struct {
		Automations []Automation `json:"automations"`
	}
	if err := a.client.do(ctx, "GET", path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Automations, nil
}
