package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An app's roles.json is the spec as core reads it, field for field.
func TestRoleSpec_ServesTheRolesJSONCoreReads(t *testing.T) {
	spec := RoleSpec{Roles: []RoleRequest{{Name: "sync", Description: "Nightly sync", Level: ScopeWrite, ActsForUsers: true, Jobs: []string{"sync*"}, Opens: []string{"users", "notify"}}}}
	w := httptest.NewRecorder()
	spec.ServeHTTP(w, httptest.NewRequest("GET", "/roles.json", nil))
	want := `{"roles":[{"name":"sync","description":"Nightly sync","level":"write","acts_for_users":true,"jobs":["sync*"],"opens":["users","notify"]}]}` + "\n"
	if got := w.Body.String(); got != want || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("roles.json:\n got %s\nwant %s", got, want)
	}
}

// An admin lists what the apps ask for and approves one, by the app's name
// and the request's.
func TestRoleRequests_ListAndApprove(t *testing.T) {
	var approved string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/app-roles":
			json.NewEncoder(w).Encode(AppRoleRequests{Requests: []AppRoleRequest{{App: "money", Request: "sync", Status: "pending", Role: GrantedRole{Name: "money-sync", Level: "write", Apps: []string{"money"}}}}})
		case "POST /api/app-roles/money/sync/approve":
			approved = "money/sync"
			json.NewEncoder(w).Encode(GrantedRole{Name: "money-sync", Level: "write", Apps: []string{"money"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL).WithToken("lt_admin")
	list, err := c.ListRoleRequests(context.Background())
	if err != nil || len(list.Requests) != 1 || list.Requests[0].Role.Name != "money-sync" || list.Requests[0].Status != "pending" {
		t.Fatalf("the requests listed = %+v, %v", list, err)
	}
	role, err := c.ApproveRoleRequest(context.Background(), "money", "sync")
	if err != nil || role.Name != "money-sync" || approved != "money/sync" {
		t.Fatalf("approving = %+v, %v (core saw %q)", role, err, approved)
	}
}
