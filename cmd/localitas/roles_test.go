package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

// approve --all approves what is pending or changed, and nothing already
// approved, and says what it approved.
func TestRolesApproveAll_ApprovesWhatIsPendingOrChanged(t *testing.T) {
	var approved []string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(client.AppRoleRequests{Requests: []client.AppRoleRequest{
				{App: "money", Request: "sync", Status: "pending"},
				{App: "mail", Request: "sync", Status: "changed"},
				{App: "home", Request: "plugins", Status: "approved"},
			}})
			return
		}
		approved = append(approved, r.URL.Path)
		json.NewEncoder(w).Encode(client.GrantedRole{Name: "x", Level: client.ScopeWrite})
	}))
	defer core.Close()
	var out bytes.Buffer
	if err := rolesCommand(context.Background(), client.New(core.URL).WithToken("lt_admin"), []string{"approve", "--all"}, &out); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/api/app-roles/money/sync/approve", "/api/app-roles/mail/sync/approve"}; !slices.Equal(approved, want) {
		t.Fatalf("approved %v, want %v", approved, want)
	}
	if strings.Count(out.String(), "Approved ") != 2 {
		t.Fatalf("output:\n%s", out.String())
	}
}
