package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// approvalJob is alice's automation of one approval assigned to bob,
// asking for a reason, deleted after the test.
func approvalJob(t *testing.T, c *Client, a Approval) *Automation {
	t.Helper()
	name := fmt.Sprintf("sdk_go_approval_%d", time.Now().UnixNano())
	auto, err := c.Automation().Create(context.Background(), CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{ApprovalNode("approve", StrategyAnyNode, a)}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = c.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})
	return auto
}

// approvalsTold watches userID's notification channel through nodeURL with
// token from now on, passing the run of each "waiting for you" it hears.
func approvalsTold(t *testing.T, nodeURL, token, userID string) <-chan string {
	t.Helper()
	const cache = "localitas_global_notifications"
	channel := "user:" + userID
	c := New(nodeURL).WithToken(token)
	noted, err := c.Cache(cache).PubSub(channel, PubSubOpts{}).LastSeq(context.Background())
	if err != nil {
		t.Fatalf("note %s: %v", channel, err)
	}
	told := make(chan string, 16)
	ps := NewPubSubWS(strings.Replace(nodeURL, "http", "ws", 1)+"/apps/cache/ws/"+cache, token)
	t.Cleanup(ps.Close)
	ps.Watch(channel, noted, func(msg PubSubMessage) {
		var hint struct {
			Type   string `json:"type"`
			ItemID string `json:"item_id"`
		}
		if json.Unmarshal([]byte(msg.Value), &hint) == nil && hint.Type == "approval" {
			told <- hint.ItemID
		}
	})
	return told
}

// pendingRun is bob's approval of runID, listed through c once he was told
// it waits for him (told).
func pendingRun(t *testing.T, c *Client, told <-chan string, runID string) PendingApproval {
	t.Helper()
	deadline := time.After(2 * time.Minute)
	for {
		select {
		case id := <-told:
			if id != runID {
				continue
			}
		case <-deadline:
			t.Fatalf("bob was never told run %s's approval waits for him", runID)
		}
		list, err := c.Automation().ListPendingApprovals(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			if p.RunID == runID {
				return p
			}
		}
		t.Fatalf("bob was told of run %s's approval but it is not listed: %+v", runID, list)
	}
}

// An approval through the SDK on the integration cluster: alice's
// automation asks bob, triggered through node 1; bob lists it through
// node 2, a wrong answer is refused, his answer completes the run, and a
// second answer is 409. Alice does not see it as waiting for her.
func TestAutomationApproval_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	alice := New(integNodeURL(t, 1)).WithToken(integToken)
	bob := New(integNodeURL(t, 2)).WithToken(bobToken)
	minLen := 3
	auto := approvalJob(t, alice, Approval{Subject: "Ship it?", Body: "Asked by {{run.id}}.", Options: []ApprovalOption{Option("Ship"), Option("Hold")},
		Params: map[string]Param{"reason": {Type: ParamString, MinLength: &minLen, Required: true}}, AssignedUsers: []string{bobID}})
	told := approvalsTold(t, integNodeURL(t, 2), bobToken, bobID)
	run, err := alice.Automation().Trigger(ctx, auto.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := pendingRun(t, bob, told, run.ID)
	if p.TaskID != "approve" || p.Subject != "Ship it?" || p.Body != "Asked by "+run.ID+"." || len(p.Options) != 2 || p.Deadline == nil {
		t.Fatalf("bob's pending approval %+v", p)
	}
	mine, err := alice.Automation().ListPendingApprovals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range mine {
		if m.RunID == run.ID {
			t.Fatal("alice is listed bob's approval")
		}
	}
	_, err = bob.Automation().Respond(ctx, run.ID, "approve", ApprovalAnswer{Chosen: []string{"Maybe"}, Params: json.RawMessage(`{"reason":"why not"}`)})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("an option it does not have: %v, want 400", err)
	}
	res, err := bob.Automation().Respond(ctx, run.ID, "approve", ApprovalAnswer{Chosen: []string{"Hold"}, Params: json.RawMessage(`{"reason":"wait for QA"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output.RespondedBy != bobID || res.Output.TimedOut || len(res.Output.Chosen) != 1 || res.Output.Chosen[0] != "Hold" || string(res.Output.Params) != `{"reason":"wait for QA"}` {
		t.Fatalf("the answer %+v", res.Output)
	}
	done, err := alice.Automation().WaitForRun(ctx, run.ID, WaitOpts{Timeout: 2 * time.Minute})
	if err != nil || done.Status != "completed" {
		t.Fatalf("run %+v %v", done, err)
	}
	_, err = bob.Automation().Respond(ctx, run.ID, "approve", ApprovalAnswer{Chosen: []string{"Ship"}, Params: json.RawMessage(`{"reason":"again"}`)})
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("a second answer: %v, want 409", err)
	}
}
