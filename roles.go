package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// RoleSpec is an app's roles.json: the roles its jobs need, which it asks
// the cluster's admin for. Asking grants nothing: an admin approves each
// role (Settings › Admin › Roles, or ApproveRoleRequest), which saves it as
// a role taken by this app alone, named <app>-<name>. A role here never
// names a person's credential or folder (vault:, files:): the person
// shares those with Localitas and an admin names them in a role.
type RoleSpec struct {
	Roles []RoleRequest `json:"roles"`
}

// RoleRequest is one role an app asks for: a role's fields but for its
// apps, which are the app asking.
type RoleRequest struct {
	// Name is what the app calls the role: lowercase letters, digits, "-"
	// and "_".
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Level is the most a job taking it may do: ScopeRead, ScopeWrite or
	// ScopeAdmin.
	Level Scope `json:"level"`
	// ActsForUsers lets its jobs work for the app's people, never above a
	// person's own level.
	ActsForUsers bool `json:"acts_for_users,omitempty"`
	// Jobs and Tags narrow it to the app's jobs of those names (patterns
	// with * and ?) or tags; none: every job and the app's own calls.
	Jobs []string `json:"jobs,omitempty"`
	Tags []string `json:"tags,omitempty"`
	// Opens is what it opens beyond the app's own things: "users",
	// "notify", "cache:<name>", "database:<name>", "app:<name>".
	Opens []string `json:"opens,omitempty"`
}

// ServeHTTP serves the spec as the app's roles.json.
func (s RoleSpec) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(s); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// GrantedRole is a role as core saves and shows it.
type GrantedRole struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Level        Scope    `json:"level"`
	ActsForUsers bool     `json:"acts_for_users,omitempty"`
	Apps         []string `json:"apps"`
	Jobs         []string `json:"jobs,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	Opens        []string `json:"opens,omitempty"`
}

// AppRoleRequest is one role an app asks for, as core lists it: the role
// approving it saves, and its status: pending (no such role), approved
// (the role is what the app asks) or changed (the app now asks for another
// than was approved).
type AppRoleRequest struct {
	App     string      `json:"app"`
	Request string      `json:"request"`
	Role    GrantedRole `json:"role"`
	Status  string      `json:"status"`
}

// AppRoleProblem is an app whose roles.json could not be read or breaks a
// rule.
type AppRoleProblem struct {
	App   string `json:"app"`
	Error string `json:"error"`
}

// AppRoleRequests is what the cluster's apps ask for (GET /api/app-roles).
type AppRoleRequests struct {
	Requests []AppRoleRequest `json:"requests"`
	Problems []AppRoleProblem `json:"problems"`
}

// ListRoleRequests is what every app asks for and where each stands, read
// from the apps now. Admins only.
func (c *Client) ListRoleRequests(ctx context.Context) (*AppRoleRequests, error) {
	var out AppRoleRequests
	if err := c.do(ctx, http.MethodGet, "/api/app-roles", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ApproveRoleRequest approves the role app asks for as name, as the app
// asks it now, and returns the role saved. Admins only.
func (c *Client) ApproveRoleRequest(ctx context.Context, app, name string) (*GrantedRole, error) {
	var out GrantedRole
	if err := c.do(ctx, http.MethodPost, "/api/app-roles/"+url.PathEscape(app)+"/"+url.PathEscape(name)+"/approve", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
