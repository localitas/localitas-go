package client

import (
	"encoding/json"
	"strings"
	"testing"
)

func subrunsRequest() CreateAutomationRequest {
	kid := RunAutomationNode("kid", StrategyAnyNode, RunAutomation{AutomationID: "auto_child", Conf: json.RawMessage(`{"city":"{{prep.response.city}}"}`), AllowedStates: []string{RunEndCompleted}, OnParentEnd: OnParentEndAbandon, Timeout: "2h"}.Waiting())
	kid.Dependencies = []string{"prep"}
	return CreateAutomationRequest{
		Name:        "parent",
		TriggerType: "manual",
		DAGConfig: DAGConfig{Name: "parent", Nodes: []DAGNode{
			HTTPNode("prep", StrategyAnyNode, HTTPNodeSettings{URL: "/apps/weather/api/prep"}),
			kid,
		}},
		TriggerConfig: TriggerConfig{
			Deadlines: []Deadline{{Reference: DeadlineQueuedAt, Interval: "30m", Notify: "flash"}, {Reference: DeadlineStartedAt, Interval: "2h", AutomationID: "auto_alert"}},
			OnFailure: &Callback{AutomationID: "auto_alert"},
			OnRetry:   &Callback{AutomationID: "auto_alert", Tasks: []string{"prep"}},
		},
	}
}

// The request carries the node's settings and the trigger's deadlines and
// callbacks as core reads them.
func TestRunAutomationNode_EncodesAsCoreReadsIt(t *testing.T) {
	r := subrunsRequest()
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"node_type":"run_automation"`,
		`"metadata":{"automation_id":"auto_child","conf":{"city":"{{prep.response.city}}"},"wait":true,"allowed_states":["completed"],"on_parent_end":"abandon","timeout":"2h"}`,
		`"deadlines":[{"reference":"queued_at","interval":"30m","notify":"flash"},{"reference":"started_at","interval":"2h","automation_id":"auto_alert"}]`,
		`"on_failure":{"automation_id":"auto_alert"}`,
		`"on_retry":{"automation_id":"auto_alert","tasks":["prep"]}`,
	} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("the request lacks %s:\n%s", want, b)
		}
	}
	var run AutomationRun
	if err := json.Unmarshal([]byte(`{"id":"run_2","parent":{"run_id":"run_1","task_id":"kid","try":2}}`), &run); err != nil || run.Parent == nil || *run.Parent != (RunParent{RunID: "run_1", TaskID: "kid", Try: 2}) {
		t.Fatalf("parent %+v %v", run.Parent, err)
	}
}

// What core refuses, refused here.
func TestRunAutomationNode_ValidateRefusesWhatCoreRefuses(t *testing.T) {
	for name, change := range map[string]func(r *CreateAutomationRequest){
		"no automation": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = RunAutomationNode("kid", StrategyAnyNode, RunAutomation{})
		},
		"conf array": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = RunAutomationNode("kid", StrategyAnyNode, RunAutomation{AutomationID: "a", Conf: json.RawMessage(`[1]`)})
		},
		"states without wait": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = RunAutomationNode("kid", StrategyAnyNode, RunAutomation{AutomationID: "a", FailedStates: []string{RunEndFailed}})
		},
		"state in both": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = RunAutomationNode("kid", StrategyAnyNode, RunAutomation{AutomationID: "a", Wait: true, AllowedStates: []string{RunEndFailed}, FailedStates: []string{RunEndFailed}})
		},
		"unknown state": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = RunAutomationNode("kid", StrategyAnyNode, RunAutomation{AutomationID: "a", Wait: true, AllowedStates: []string{"success"}})
		},
		"policy": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = RunAutomationNode("kid", StrategyAnyNode, RunAutomation{AutomationID: "a", Wait: true, OnParentEnd: "request_cancel"})
		},
		"unknown metadata key": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1].Metadata = json.RawMessage(`{"automation_id":"a","nope":1}`)
		},
		"deadline reference": func(r *CreateAutomationRequest) { r.TriggerConfig.Deadlines[0].Reference = "fixed" },
		"deadline interval":  func(r *CreateAutomationRequest) { r.TriggerConfig.Deadlines[0].Interval = "10ms" },
		"deadline action": func(r *CreateAutomationRequest) {
			r.TriggerConfig.Deadlines[0].Notify = ""
		},
		"deadline twice": func(r *CreateAutomationRequest) {
			r.TriggerConfig.Deadlines = append(r.TriggerConfig.Deadlines, r.TriggerConfig.Deadlines[0])
		},
		"callback target": func(r *CreateAutomationRequest) { r.TriggerConfig.OnFailure = &Callback{} },
		"callback task":   func(r *CreateAutomationRequest) { r.TriggerConfig.OnRetry.Tasks = []string{"ghost"} },
	} {
		r := subrunsRequest()
		change(&r)
		if err := r.Validate(); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}
