package client

import (
	"encoding/json"
	"strings"
	"testing"
)

// An approval node is checked before it is sent, as core checks it: a
// subject, options each once, defaults among them (one unless multiple,
// with params it can fill alone), user IDs each once, a response timeout
// within bounds; options decode from labels too.
func TestApprovalNode_IsCheckedBeforeItIsSent(t *testing.T) {
	two := []ApprovalOption{Option("Ship", "deploy"), Option("Hold")}
	req := func(a Approval) CreateAutomationRequest {
		return CreateAutomationRequest{Name: "a", TriggerType: "manual", DAGConfig: DAGConfig{DAGID: "a", Name: "a", Nodes: []DAGNode{ApprovalNode("approve", StrategyAnyNode, a)}}}
	}
	if err := req(Approval{Subject: "Go?", Options: two, Defaults: []string{"Hold"}, ResponseTimeout: "24h"}).Validate(); err != nil {
		t.Fatalf("a valid approval: %v", err)
	}
	cases := map[string]struct {
		a    Approval
		want string
	}{
		"no subject":          {Approval{Options: two}, "subject"},
		"no options":          {Approval{Subject: "Go?"}, "options"},
		"a label twice":       {Approval{Subject: "Go?", Options: []ApprovalOption{Option("A"), Option("A")}}, "twice"},
		"a default not there": {Approval{Subject: "Go?", Options: two, Defaults: []string{"Maybe"}}, "not one of its options"},
		"two defaults":        {Approval{Subject: "Go?", Options: two, Defaults: []string{"Ship", "Hold"}}, "one default"},
		"a user twice":        {Approval{Subject: "Go?", Options: two, AssignedUsers: []string{"u", "u"}}, "each once"},
		"a timeout too short": {Approval{Subject: "Go?", Options: two, ResponseTimeout: "1ms"}, "response_timeout"},
		"a bad param type":    {Approval{Subject: "Go?", Options: two, Params: map[string]Param{"why": {Type: "text"}}}, "approval param why"},
		"defaults, required":  {Approval{Subject: "Go?", Options: two, Defaults: []string{"Hold"}, Params: map[string]Param{"why": {Type: ParamString, Required: true}}}, "required"},
	}
	for name, c := range cases {
		if err := req(c.a).Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	var a Approval
	if err := json.Unmarshal([]byte(`{"subject":"Go?","options":["Ship",{"label":"Hold","follow":["wait"]}]}`), &a); err != nil {
		t.Fatal(err)
	}
	if a.Options[0].Label != "Ship" || a.Options[0].Follow != nil || a.Options[1].Follow[0] != "wait" {
		t.Fatalf("options %+v", a.Options)
	}
	if err := json.Unmarshal([]byte(`{"subject":"Go?","options":[{"label":"Hold","goto":"x"}]}`), &a); err == nil {
		t.Fatal("an option key core does not have was taken")
	}
}
