package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mappingRequest() CreateAutomationRequest {
	call := func(id, path string) DAGNode {
		return HTTPNode(id, StrategyAnyNode, HTTPNodeSettings{App: &AppCall{App: "ops", Path: path, Protocol: AppProtocolHTTP}})
	}
	return CreateAutomationRequest{
		Name:        "fan out",
		TriggerType: "manual",
		IsEnabled:   true,
		DAGConfig: DAGConfig{
			DAGID: "fan",
			Name:  "fan",
			Nodes: []DAGNode{
				call("fetch", "/items"),
				call("process", "/items/{{map.item.id}}?i={{map.index}}").WithTask(Task{Dependencies: []string{"fetch"}, PriorityWeight: Count(3), WeightRule: WeightRuleUpstream}).MappedOver("{{fetch.response.items}}"),
				call("report", "/report").WithTask(Task{Dependencies: []string{"process"}}).WeighedBy(WeightRuleAbsolute),
			},
		},
	}
}

// expand and weight_rule go on the wire as core reads them.
func TestMapping_WireShape(t *testing.T) {
	req := mappingRequest()
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(req.DAGConfig)
	if err != nil {
		t.Fatal(err)
	}
	got := canonicalJSON(t, b)
	for _, want := range []string{`"expand":{"over":"{{fetch.response.items}}"}`, `"weight_rule":"upstream"`, `"weight_rule":"absolute"`, `"priority_weight":3`} {
		if !strings.Contains(got, want) {
			t.Errorf("wire shape lacks %s:\n%s", want, got)
		}
	}
	if strings.Count(got, `"expand"`) != 1 || strings.Count(got, `"weight_rule"`) != 2 {
		t.Errorf("unset mapping fields are sent: %s", got)
	}
}

func TestMapping_ValidateRefusesWhatCoreWould(t *testing.T) {
	bad := map[string]func(*CreateAutomationRequest){
		"over no template": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = r.DAGConfig.Nodes[1].MappedOver("fetch.items")
		},
		"over not upstream": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1] = r.DAGConfig.Nodes[1].MappedOver("{{report.items}}")
		},
		"map off a mapping": func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2].Metadata = r.DAGConfig.Nodes[1].Metadata },
		"unknown map field": func(r *CreateAutomationRequest) {
			r.DAGConfig.Nodes[1].Metadata = json.RawMessage(`{"url":"/x/{{map.key}}"}`)
		},
		"weight rule":        func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[2] = r.DAGConfig.Nodes[2].WeighedBy("heaviest") },
		"node named map":     func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[0].NodeID = "map" },
		"mapped branch":      func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[1].NodeType = NodeTypeBranch },
		"mapped teardown of": func(r *CreateAutomationRequest) { r.DAGConfig.Nodes[1] = r.DAGConfig.Nodes[1].TeardownOf("fetch") },
	}
	for name, spoil := range bad {
		req := mappingRequest()
		spoil(&req)
		if err := req.Validate(); err == nil {
			t.Errorf("%s: Validate accepted it", name)
		}
	}
}

// A mapped task's instances are keyed node[index]; a mark and a clear of one
// instance send its map_index, of every instance none.
func TestMapping_InstancesAreMarkedAndClearedByMapIndex(t *testing.T) {
	if got := (AutomationTask{NodeID: "process", MapIndex: 3}).Key(); got != "process[3]" {
		t.Fatalf("an instance's key %q", got)
	}
	if got := (AutomationTask{NodeID: "fetch", MapIndex: -1}).Key(); got != "fetch" {
		t.Fatalf("a task's key %q", got)
	}
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/clear") {
			io.WriteString(w, `{"run":{"id":"run_1"},"cleared":["process[2]"]}`)
			return
		}
		io.WriteString(w, `{"id":"run_1","status":"running","steps":[{"node_id":"process","map_index":2,"status":"success","try_number":1}]}`)
	}))
	defer srv.Close()
	a := New(srv.URL).WithToken("token").Automation()
	ctx := context.Background()
	run, err := a.SetTaskState(ctx, "run_1", "process", TaskState{State: TaskStateSuccess, MapIndex: Instance(2)})
	if err != nil || len(run.Steps) != 1 || run.Steps[0].Key() != "process[2]" {
		t.Fatalf("mark: %+v %v", run, err)
	}
	if _, err := a.SetTaskState(ctx, "run_1", "process", TaskState{State: TaskStateFailed}); err != nil {
		t.Fatal(err)
	}
	res, err := a.Clear(ctx, "run_1", ClearTasks{Tasks: []string{"process"}, MapIndex: Instance(2)})
	if err != nil || strings.Join(res.Cleared, ",") != "process[2]" {
		t.Fatalf("clear: %+v %v", res, err)
	}
	want := []string{
		`/apps/automation/api/runs/run_1/tasks/process/state {"state":"success","map_index":2}`,
		`/apps/automation/api/runs/run_1/tasks/process/state {"state":"failed"}`,
		`/apps/automation/api/runs/run_1/clear {"tasks":["process"],"map_index":2}`,
	}
	if strings.Join(bodies, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent\n%s\nwant\n%s", strings.Join(bodies, "\n"), strings.Join(want, "\n"))
	}
}
