package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// aliceID is the integration cluster's first test user, an admin.
const aliceID = "01KCN0000000000000000000A1"

// An admin of the cluster fixes a person's automation through the SDK, on
// the integration cluster: bob makes one through one node; through the
// other alice, an admin, finds it in Everyone's with bob as its owner,
// opens it under admin control and starts it, the run acting as bob; the
// audit log holds what she did, bob reads it through MyAudit, and bob may
// not read the whole log.
func TestAdminControl_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	alice := New(integNodeURL(t, 2)).WithToken(integToken)
	bob := New(integNodeURL(t, 1)).WithToken(bobToken)
	name := fmt.Sprintf("sdk_go_admin_control_%d", time.Now().UnixNano())
	call := HTTPNode("call", StrategyAnyNode, HTTPNodeSettings{URL: "/apps/automation/api/scheduler", Method: "GET", MaxRetries: Count(0), TimeoutMs: 30000})
	auto, err := bob.Automation().Create(ctx, CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{call}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = bob.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})

	everyone, err := alice.Automation().ListEveryones(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var owner *AutomationOwner
	for _, a := range everyone {
		if a.ID == auto.ID {
			owner = a.Owner
		}
	}
	if owner == nil || owner.ID != bobID || owner.State != OwnerActive {
		t.Fatalf("Everyone's for alice: %+v, want bob's automation with bob active", owner)
	}
	got, err := alice.Automation().Get(ctx, auto.ID)
	if err != nil || !got.AdminControl || got.Access != ShareAdmin || got.OwnerID != bobID {
		t.Fatalf("alice opens bob's automation: %+v %v, want admin under admin control", got, err)
	}
	run, err := alice.Automation().Trigger(ctx, auto.ID)
	if err != nil {
		t.Fatalf("alice starts bob's automation: %v", err)
	}
	done, err := alice.Automation().WaitForRun(ctx, run.ID)
	if err != nil || done.OwnerID != bobID {
		t.Fatalf("alice's run of bob's automation: %+v %v, want it bob's", done, err)
	}

	page, err := alice.AuditLog(ctx, AuditFilter{App: "automation", ResourceID: auto.ID})
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, e := range page.Entries {
		if e.ActorID != aliceID || e.OwnerID != bobID {
			t.Fatalf("an entry of alice's on bob's automation: %+v", e)
		}
		actions[e.Action] = true
	}
	if !actions["automation.view"] || !actions["automation.trigger"] {
		t.Fatalf("the audit log of bob's automation: %+v, want alice's view and start", page.Entries)
	}
	mine, err := bob.MyAudit(ctx, AuditFilter{ResourceID: auto.ID})
	if err != nil || len(mine.Entries) != len(page.Entries) {
		t.Fatalf("bob's own audit: %+v %v, want what alice did to his", mine, err)
	}
	var apiErr *APIError
	if _, err := bob.AuditLog(ctx, AuditFilter{}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("bob reads the whole audit log: %v, want 403", err)
	}
}
