package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// cliBobToken is the integration cluster's seeded write token of bob (core
// seeds/006_integ_api_token_bob.sql).
const cliBobToken = "lt_integ_b0b2222222222222222222222222222222222222222222222222222222222222"

// automation approvals ls lists, for bob, the approval alice's run asks of
// him once he is told of it; approvals respond answers it with his choice
// and form, through the other node, and the run completes; an answer
// without --chosen, and an approvals subcommand of no kind, are refused
// before anything is sent.
func TestAutomationCommand_Approvals(t *testing.T) {
	ctx := context.Background()
	alice := client.New(integNodeURL(t, 1)).WithToken(integToken)
	bob := client.New(integNodeURL(t, 2)).WithToken(cliBobToken)
	name := fmt.Sprintf("cli_approval_%d", time.Now().UnixNano())
	auto, err := alice.Automation().Create(ctx, client.CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: client.DAGConfig{DAGID: name, Name: name, Nodes: []client.DAGNode{client.ApprovalNode("approve", client.StrategyAnyNode, client.Approval{
			Subject: "Ship it?", Options: []client.ApprovalOption{client.Option("Ship"), client.Option("Hold")},
			Params: map[string]client.Param{"reason": {Type: client.ParamString}}, AssignedUsers: []string{bobID}})}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		alice.Do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})

	const cache = "localitas_global_notifications"
	channel := "user:" + bobID
	noted, err := bob.Cache(cache).PubSub(channel, client.PubSubOpts{}).LastSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	told := make(chan string, 16)
	ps := client.NewPubSubWS(strings.Replace(integNodeURL(t, 2), "http", "ws", 1)+"/apps/cache/ws/"+cache, cliBobToken)
	t.Cleanup(ps.Close)
	ps.Watch(channel, noted, func(msg client.PubSubMessage) {
		var hint struct {
			Type   string `json:"type"`
			ItemID string `json:"item_id"`
		}
		if json.Unmarshal([]byte(msg.Value), &hint) == nil && hint.Type == "approval" {
			told <- hint.ItemID
		}
	})
	run, err := alice.Automation().Trigger(ctx, auto.ID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Minute)
	for heard := ""; heard != run.ID; {
		select {
		case heard = <-told:
		case <-deadline:
			t.Fatal("bob was never told the approval waits for him")
		}
	}

	var out bytes.Buffer
	if err := automationCommand(ctx, bob, []string{"approvals", "ls"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), run.ID+" approve  "+name+": Ship it?") || !strings.Contains(out.String(), "choose one of Ship, Hold; params reason") {
		t.Fatalf("approvals ls:\n%s", out.String())
	}
	if err := automationCommand(ctx, bob, []string{"approvals", "respond", run.ID, "approve"}, &out); err == nil || !strings.Contains(err.Error(), "--chosen") {
		t.Fatalf("an answer without --chosen: %v", err)
	}
	if err := automationCommand(ctx, bob, []string{"approvals", "approve"}, &out); err != errAutomationUsage {
		t.Fatalf("approvals approve: %v, want usage", err)
	}
	out.Reset()
	if err := automationCommand(ctx, bob, []string{"approvals", "respond", run.ID, "approve", "--chosen", "Hold", "--params", `{"reason":"cli says wait"}`}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "Answered approve of run " + run.ID + " (try 1): Hold with {\"reason\":\"cli says wait\"}.\n"; out.String() != want {
		t.Fatalf("approvals respond: %q, want %q", out.String(), want)
	}
	done, err := alice.Automation().WaitForRun(ctx, run.ID, client.WaitOpts{Timeout: 2 * time.Minute})
	if err != nil || done.Status != "completed" {
		t.Fatalf("run %+v %v", done, err)
	}
}
