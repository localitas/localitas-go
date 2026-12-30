package client

import (
	"context"
	"net/url"
	"strconv"
)

// AuditEntry is one entry of the cluster's audit log: a person (ActorID)
// doing Action to a thing of App's (ResourceType, ResourceID) that OwnerID
// keeps, or to the person OwnerID (an admin fixing someone's automation,
// disabling someone). Detail says more; CreatedAt is Unix seconds.
type AuditEntry struct {
	ID           string `json:"id"`
	ActorID      string `json:"actor_id"`
	Action       string `json:"action"`
	App          string `json:"app"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	OwnerID      string `json:"owner_id"`
	Detail       string `json:"detail,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

// AuditFilter narrows an audit log listing; each field set must match.
// Since is Unix seconds; Before is the Next of the page before; Limit is
// the most entries (core's default 100, at most 1000).
type AuditFilter struct {
	ActorID      string
	OwnerID      string
	App          string
	ResourceType string
	ResourceID   string
	Action       string
	Since        int64
	Before       string
	Limit        int
}

// AuditPage is one page of the audit log, newest first; Next is the
// Before of the next page, "" on the last.
type AuditPage struct {
	Entries []AuditEntry `json:"entries"`
	Next    string       `json:"next,omitempty"`
}

func (f AuditFilter) query() string {
	q := url.Values{}
	for k, v := range map[string]string{"actor_id": f.ActorID, "owner_id": f.OwnerID, "app": f.App, "resource_type": f.ResourceType,
		"resource_id": f.ResourceID, "action": f.Action, "before": f.Before} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if f.Since > 0 {
		q.Set("since", strconv.FormatInt(f.Since, 10))
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// AuditLog lists the cluster's audit log, as f narrows it: admin only
// (403 otherwise).
func (c *Client) AuditLog(ctx context.Context, f AuditFilter) (*AuditPage, error) {
	var out AuditPage
	if err := c.do(ctx, "GET", "/api/audit"+f.query(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MyAudit lists what was done to the caller's things and to the caller, as
// f narrows it (its OwnerID is the caller's whatever it says).
func (c *Client) MyAudit(ctx context.Context, f AuditFilter) (*AuditPage, error) {
	var out AuditPage
	if err := c.do(ctx, "GET", "/api/audit/mine"+f.query(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
