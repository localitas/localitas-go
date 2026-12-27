package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Sharing through the SDK on the integration cluster: alice shares her
// automation with bob at read through one node; through the other bob
// lists it shared with him and is refused a trigger; given write, his
// trigger runs, as alice's run; the grant removed, nothing is shared with
// him.
func TestAutomationSharing_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	alice := New(integNodeURL(t, 1)).WithToken(integToken)
	bob := New(integNodeURL(t, 2)).WithToken(bobToken)
	name := fmt.Sprintf("sdk_go_shared_%d", time.Now().UnixNano())
	call := HTTPNode("call", StrategyAnyNode, HTTPNodeSettings{URL: "/apps/automation/api/scheduler", Method: "GET", MaxRetries: Count(0), TimeoutMs: 30000})
	auto, err := alice.Automation().Create(ctx, CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{call}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = alice.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})

	if _, err := alice.Automation().Share(ctx, auto.ID, bobID, ShareRead); err != nil {
		t.Fatal(err)
	}
	shared, err := bob.Automation().ListShared(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := ""
	for _, s := range shared {
		if s.ID == auto.ID {
			found = s.Access
		}
	}
	if found != ShareRead {
		t.Fatalf("shared with bob: %+v, want %s at read", shared, auto.ID)
	}
	var apiErr *APIError
	if _, err := bob.Automation().Trigger(ctx, auto.ID); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("bob (read) triggers: %v, want 403", err)
	}

	if _, err := alice.Automation().Share(ctx, auto.ID, bobID, ShareWrite); err != nil {
		t.Fatal(err)
	}
	run, err := bob.Automation().Trigger(ctx, auto.ID)
	if err != nil {
		t.Fatalf("bob (write) triggers: %v", err)
	}
	done, err := bob.Automation().WaitForRun(ctx, run.ID)
	if err != nil || done.Status != "completed" {
		t.Fatalf("bob's run: %+v %v", done, err)
	}
	list, err := alice.Automation().Shares(ctx, auto.ID)
	if err != nil || len(list.Shares) != 1 || list.Shares[0].UserID != bobID || list.Shares[0].Level != ShareWrite {
		t.Fatalf("alice's grants: %+v %v", list, err)
	}
	if _, err := bob.Automation().Shares(ctx, auto.ID); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("bob (write) reads the grants: %v, want 403", err)
	}

	if err := alice.Automation().Unshare(ctx, auto.ID, bobID); err != nil {
		t.Fatal(err)
	}
	shared, err = bob.Automation().ListShared(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range shared {
		if s.ID == auto.ID {
			t.Fatalf("still shared with bob after the unshare: %+v", s)
		}
	}
}
