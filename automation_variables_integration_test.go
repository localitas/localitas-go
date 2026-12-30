package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Variables through the SDK on the integration cluster: a variable set
// through node 1 is listed through node 2, a cluster variable an admin
// sets beside it; a name taken is 409 and a secret's name 400; a run's
// task reads the owner's over the cluster's, rendered with each one's
// type kept (a param that is a number stays one); a change reaches the
// next run; a deleted one leaves the cluster's.
func TestAutomationVariables_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2 := New(integNodeURL(t, 2)).WithToken(integToken)
	suffix := time.Now().UnixNano()
	name := fmt.Sprintf("sdk_go_city_%d", suffix)

	cluster, err := n1.Automation().CreateClusterVariable(ctx, SetVariable{Name: name, Value: "Paris"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n1.Automation().DeleteClusterVariable(context.Background(), cluster.ID) })
	mine, err := n1.Automation().CreateVariable(ctx, SetVariable{Name: name, Value: "Lyon", Description: "where"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n1.Automation().DeleteVariable(context.Background(), mine.ID) })
	if mine.Scope != VariableScopeUser || cluster.Scope != VariableScopeCluster {
		t.Fatalf("scopes %s and %s", mine.Scope, cluster.Scope)
	}
	list, err := n2.Automation().ListVariables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, v := range list.Variables {
		found["user:"+v.Name] = v.Value
	}
	for _, v := range list.Cluster {
		found["cluster:"+v.Name] = v.Value
	}
	if found["user:"+name] != "Lyon" || found["cluster:"+name] != "Paris" {
		t.Fatalf("listed through node 2: %+v", list)
	}
	got, err := n2.Automation().GetVariable(ctx, mine.ID)
	if err != nil || got.Value != "Lyon" || got.Description != "where" {
		t.Fatalf("read through node 2: %+v %v", got, err)
	}
	var apiErr *APIError
	if _, err := n2.Automation().CreateVariable(ctx, SetVariable{Name: name, Value: "x"}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("a name taken: %v, want 409", err)
	}
	if _, err := n1.Automation().CreateVariable(ctx, SetVariable{Name: fmt.Sprintf("sdk_go_password_%d", suffix), Value: "x"}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("a secret's name: %v, want 400", err)
	}

	ep := newBodyEndpoint(t)
	autoName := fmt.Sprintf("sdk_go_vars_%d", suffix)
	call := HTTPNode("call", StrategyAnyNode, HTTPNodeSettings{URL: ep.url + "/call", Method: "POST", MaxRetries: Count(0), TimeoutMs: 30000,
		Body: json.RawMessage(`{"city":"{{var.` + name + `}}","days":"{{params.days}}","text":"{{params.days}} days"}`)})
	auto, err := n1.Automation().Create(ctx, CreateAutomationRequest{Name: autoName, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: autoName, Name: autoName, Nodes: []DAGNode{call}, Params: map[string]Param{"days": {Type: "integer", Default: json.RawMessage(`7`)}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = n1.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})
	runOnce := func(want string) {
		t.Helper()
		run, err := n2.Automation().Trigger(ctx, auto.ID)
		if err != nil {
			t.Fatal(err)
		}
		done, err := n1.Automation().WaitForRun(ctx, run.ID, WaitOpts{Timeout: 2 * time.Minute})
		if err != nil || done.Status != "completed" {
			t.Fatalf("run %s: %+v %v", run.ID, done, err)
		}
		sent := ep.sent()
		if len(sent) == 0 || compactJSON(t, sent[len(sent)-1]) != want {
			t.Fatalf("the task sent %v, want last %s", sent, want)
		}
	}
	runOnce(`{"city":"Lyon","days":7,"text":"7 days"}`)
	if _, err := n2.Automation().UpdateVariable(ctx, mine.ID, SetVariable{Name: name, Value: "Nice"}); err != nil {
		t.Fatal(err)
	}
	runOnce(`{"city":"Nice","days":7,"text":"7 days"}`)
	if err := n2.Automation().DeleteVariable(ctx, mine.ID); err != nil {
		t.Fatal(err)
	}
	runOnce(`{"city":"Paris","days":7,"text":"7 days"}`)
}

// A backfill's dry run through the SDK lists the slots a backfill would
// make and makes none; the backfill then made makes those.
func TestAutomationBackfillDryRun_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2 := New(integNodeURL(t, 2)).WithToken(integToken)
	hour := time.Now().UTC().Truncate(time.Hour)
	ep := newBodyEndpoint(t)
	auto := backfilledJob(t, n1, "sdk_go_dry_run", ep.url+"/work")
	req := BackfillRequest{From: hour.Add(-3 * time.Hour), To: hour.Add(-time.Hour), Reverse: true}
	d, err := n2.Automation().DryRunBackfill(ctx, auto.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if d.Total != 3 || len(d.Slots) != 3 || d.Skipped != 0 || !d.Slots[0].LogicalTime.Equal(hour.Add(-time.Hour)) || d.Slots[0].Action != BackfillDryRunCreate {
		t.Fatalf("the dry run: %+v", d)
	}
	if runs := backfillRunsOf(t, n1, auto.ID); len(runs) != 0 {
		t.Fatalf("a dry run made runs: %+v", runs)
	}
	if list, err := n1.Automation().ListBackfills(ctx, auto.ID); err != nil || len(list) != 0 {
		t.Fatalf("a dry run made a backfill: %+v %v", list, err)
	}
	b, err := n1.Automation().CreateBackfill(ctx, auto.ID, req)
	if err != nil || b.Progress == nil || b.Progress.Made != d.Total {
		t.Fatalf("the backfill made %+v %v, the dry run said %d", b, err, d.Total)
	}
	again, err := n2.Automation().DryRunBackfill(ctx, auto.ID, req)
	if err != nil || again.Total != 0 || again.Skipped != 3 {
		t.Fatalf("a dry run after the backfill: %+v %v, want nothing to do", again, err)
	}
}

func compactJSON(t *testing.T, s string) string {
	t.Helper()
	var v json.RawMessage
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("not JSON: %s", s)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
