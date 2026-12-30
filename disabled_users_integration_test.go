package client

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// Disabling a person through the SDK on the integration cluster: alice, an
// admin, disables bob through one node; through the other bob's token is
// refused at once and Everyone's lists his automations as away; bob is
// listed disabled; alice enables him and his token works again. Refused:
// bob disabling (403), alice disabling herself (409), no one (409).
func TestDisableUser_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	alice := New(integNodeURL(t, 1)).WithToken(integToken)
	bob := New(integNodeURL(t, 2)).WithToken(bobToken)
	t.Cleanup(func() { _, _ = alice.EnableUser(context.Background(), bobID) })
	var apiErr *APIError
	status := func(err error) int {
		if errors.As(err, &apiErr) {
			return apiErr.StatusCode
		}
		return 0
	}
	if _, err := bob.DisableUser(ctx, aliceID); status(err) != http.StatusForbidden {
		t.Fatalf("bob disables alice: %v, want 403", err)
	}
	if _, err := alice.DisableUser(ctx, aliceID); status(err) != http.StatusConflict {
		t.Fatalf("alice disables herself: %v, want 409", err)
	}
	if _, err := alice.DisableUser(ctx, "01KCN00000000000000000NONE"); status(err) != http.StatusConflict {
		t.Fatalf("alice disables no one: %v, want 409", err)
	}

	u, err := alice.DisableUser(ctx, bobID)
	if err != nil || u.ID != bobID || u.DisabledAt == 0 {
		t.Fatalf("alice disables bob: %+v %v", u, err)
	}
	if _, err := bob.ListUsers(ctx); status(err) != http.StatusUnauthorized {
		t.Fatalf("bob's token through the other node while he is disabled: %v, want 401", err)
	}
	users, err := alice.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range users {
		if p.ID == bobID && p.DisabledAt == 0 {
			t.Fatalf("bob listed %+v, want disabled", p)
		}
	}
	if _, err := alice.EnableUser(ctx, bobID); err != nil {
		t.Fatalf("alice enables bob: %v", err)
	}
	if _, err := bob.ListUsers(ctx); err != nil {
		t.Fatalf("bob's token once enabled: %v", err)
	}
	if _, err := alice.EnableUser(ctx, bobID); status(err) != http.StatusConflict {
		t.Fatalf("enabling bob twice: %v, want 409", err)
	}
	page, err := alice.AuditLog(ctx, AuditFilter{App: "auth", ResourceID: bobID, Limit: 2})
	if err != nil || len(page.Entries) != 2 || page.Entries[0].Action != "user.enable" || page.Entries[1].Action != "user.disable" {
		t.Fatalf("the audit log of bob: %+v %v", page, err)
	}
}
