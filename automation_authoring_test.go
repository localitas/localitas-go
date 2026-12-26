package client

import (
	"encoding/json"
	"strings"
	"testing"
)

func authoringRequest() CreateAutomationRequest {
	call := func(id, path string) DAGNode {
		return HTTPNode(id, StrategyAnyNode, HTTPNodeSettings{App: &AppCall{App: "ops", Path: path, Protocol: AppProtocolHTTP}})
	}
	return CreateAutomationRequest{
		Name:        "deploy",
		TriggerType: "manual",
		IsEnabled:   true,
		DAGConfig: DAGConfig{
			DAGID: "deploy",
			Name:  "deploy",
			Nodes: []DAGNode{
				call("create", "/cluster"),
				call("fetch", "/status").InGroup("etl.extract").WithTask(Task{Dependencies: []string{"create"}}),
				BranchNode("pick", StrategyAnyNode, Branch{
					Cases:   []BranchCase{{When: When("{{fetch.response.env}}", BranchEq, "prod"), Follow: []string{"deploy"}}, {When: When("{{fetch.response.n}}", BranchIn, []int{1, 2}), Follow: []string{}}},
					Default: []string{"skip"},
				}).WithTask(Task{Dependencies: []string{"fetch"}}),
				call("deploy", "/deploy").WithTask(Task{Dependencies: []string{"pick"}}),
				call("skip", "/skip").WithTask(Task{Dependencies: []string{"pick"}}),
				call("join", "/join").WithTask(Task{Dependencies: []string{"deploy", "skip"}, TriggerRule: RuleNoneFailedMinOneSuccess}),
				call("delete", "/cluster").WithTask(Task{Dependencies: []string{"join"}}).TeardownOf("create").FailingTheRun(),
			},
			Groups: []Group{{GroupID: "etl", Tooltip: "the pipeline"}},
		},
	}
}

// The authoring settings go on the wire as core reads them: group,
// teardown_for, on_failure_fail_run, the new trigger rules, a branch's
// metadata and the DAG's groups.
func TestAuthoring_WireShape(t *testing.T) {
	req := authoringRequest()
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(req.DAGConfig)
	if err != nil {
		t.Fatal(err)
	}
	got := canonicalJSON(t, b)
	for _, want := range []string{
		`"group":"etl.extract"`,
		`"teardown_for":["create"]`,
		`"on_failure_fail_run":true`,
		`"trigger_rule":"none_failed_min_one_success"`,
		`"node_type":"branch"`,
		`"metadata":{"cases":[{"follow":["deploy"],"when":{"literal":"prod","op":"==","value":"{{fetch.response.env}}"}},{"follow":[],"when":{"literal":[1,2],"op":"in","value":"{{fetch.response.n}}"}}],"default":["skip"]}`,
		`"groups":[{"group_id":"etl","tooltip":"the pipeline"}]`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("wire shape lacks %s:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"on_failure_fail_run":false`) || strings.Count(got, `"group":`) != 1 {
		t.Errorf("unset authoring fields are sent: %s", got)
	}
}

func TestAuthoring_ValidateRefusesWhatCoreWould(t *testing.T) {
	pick := func(c BranchCondition) DAGNode {
		return BranchNode("pick", StrategyAnyNode, Branch{Cases: []BranchCase{{When: c}}})
	}
	bad := map[string]func(*CreateAutomationRequest){
		"rule":                  func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[5].TriggerRule = "one_done_maybe" },
		"group id":              func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[1] = r.DAGConfig.Nodes[1].InGroup("etl..x") },
		"fail run off teardown": func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[0] = r.DAGConfig.Nodes[0].FailingTheRun() },
		"teardown rule":         func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[6].TriggerRule = RuleAllDone },
		"teardown of itself":    func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[6] = r.DAGConfig.Nodes[6].TeardownOf("delete") },
		"no cases":              func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = BranchNode("pick", StrategyAnyNode, Branch{}) },
		"no template":           func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = pick(When("prod", BranchEq, "prod")) },
		"op":                    func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = pick(When("{{a.b}}", "~", "x")) },
		"lt string":             func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = pick(When("{{a.b}}", BranchLt, "10")) },
		"in empty":              func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = pick(When("{{a.b}}", BranchIn, []string{})) },
		"exists literal":        func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = pick(When("{{a.b}}", BranchExists, "x")) },
		"eq list":               func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = pick(When("{{a.b}}", BranchEq, []int{1})) },
		"unknown key": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[2].Metadata = json.RawMessage(`{"cases":[{"when":{"value":"{{a.b}}","op":"exists"},"follow":[]}],"otherwise":[]}`)
		},
	}
	for name, spoil := range bad {
		req := authoringRequest()
		spoil(&req)
		if err := req.Validate(); err == nil {
			t.Errorf("%s: Validate accepted it", name)
		}
	}
	if c := When("{{a.b}}", BranchExists, nil); c.Literal != nil {
		t.Fatalf("exists carries a literal: %s", c.Literal)
	}
}
