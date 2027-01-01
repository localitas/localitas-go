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

// backfilledJob is an hourly automation calling url, deleted after the
// test.
func backfilledJob(t *testing.T, c *Client, prefix, url string) *Automation {
	t.Helper()
	name := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	node := HTTPNode("work", StrategyAnyNode, HTTPNodeSettings{URL: url, Method: "POST", MaxRetries: Count(0), TimeoutMs: 600000})
	auto, err := c.Automation().Create(context.Background(), CreateAutomationRequest{Name: name, TriggerType: "periodic", IsEnabled: true,
		TriggerConfig: TriggerConfig{Periodic: &PeriodicTrigger{Schedule: "0 * * * *", Timezone: "UTC"}},
		DAGConfig:     DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{node}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = c.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})
	return auto
}

// backfillRunsOf are automationID's runs a backfill made (not a slot the
// scheduler reached while the test ran).
func backfillRunsOf(t *testing.T, c *Client, automationID string) []AutomationRun {
	t.Helper()
	all, err := c.Automation().ListRuns(context.Background(), automationID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []AutomationRun
	for _, r := range all {
		if r.TriggeredBy == "backfill" {
			out = append(out, r)
		}
	}
	return out
}

// A backfill's conf through the SDK on the integration cluster: a conf its
// params refuse is a 400 through node 2 and makes nothing; one they take,
// through node 1, is kept on the backfill and stored on each run it makes,
// read through node 2.
func TestAutomationBackfill_ConfThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2 := New(integNodeURL(t, 2)).WithToken(integToken)
	hour := time.Now().UTC().Truncate(time.Hour)
	ran := newHeldEndpoint(t)
	close(ran.release)
	name := fmt.Sprintf("sdk_go_backfill_conf_%d", time.Now().UnixNano())
	most := 30.0
	node := HTTPNode("work", StrategyAnyNode, HTTPNodeSettings{URL: ran.url + "/work", Method: "POST", MaxRetries: Count(0), TimeoutMs: 600000,
		Body: json.RawMessage(`{"city":"{{params.city}}","days":"{{params.days}}"}`)})
	auto, err := n1.Automation().Create(ctx, CreateAutomationRequest{Name: name, TriggerType: "periodic", IsEnabled: true,
		TriggerConfig: TriggerConfig{Periodic: &PeriodicTrigger{Schedule: "0 * * * *", Timezone: "UTC"}},
		DAGConfig: DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{node}, Params: map[string]Param{
			"city": {Type: ParamString, Default: json.RawMessage(`"Paris"`)},
			"days": {Type: ParamInteger, Default: json.RawMessage(`7`), Maximum: &most},
		}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = n1.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})
	from, to := hour.Add(-2*time.Hour), hour.Add(-time.Hour)

	var apiErr *APIError
	if _, err := n2.Automation().CreateBackfill(ctx, auto.ID, BackfillRequest{From: from, To: to, Conf: map[string]int{"days": 99}}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || !strings.Contains(apiErr.Body, "days") {
		t.Fatalf("a conf over the param's maximum: %v, want a 400 naming days", err)
	}
	if listed, err := n1.Automation().ListBackfills(ctx, auto.ID); err != nil || len(listed) != 0 {
		t.Fatalf("a refused conf made backfills: %+v %v", listed, err)
	}

	b, err := n1.Automation().CreateBackfill(ctx, auto.ID, BackfillRequest{From: from, To: to, Conf: map[string]string{"city": "Lyon"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(compact(t, b.Conf)) != `{"city":"Lyon"}` {
		t.Fatalf("the backfill keeps its conf as %s", b.Conf)
	}
	runs := backfillRunsOf(t, n2, auto.ID)
	if len(runs) != 2 {
		t.Fatalf("the backfill's runs: %+v", runs)
	}
	for _, r := range runs {
		done, err := n2.Automation().WaitForRun(ctx, r.ID, WaitOpts{Timeout: 2 * time.Minute})
		if err != nil || done.Status != "completed" || string(compact(t, done.EventData)) != `{"city":"Lyon","days":7}` {
			t.Fatalf("run %s: %+v %v, want completed with the conf over the defaults", r.ID, done, err)
		}
	}
	if got, err := n2.Automation().GetBackfill(ctx, b.ID); err != nil || string(compact(t, got.Conf)) != `{"city":"Lyon"}` {
		t.Fatalf("the backfill read through node 2: %+v %v", got, err)
	}
}

// A backfill through the SDK on the integration cluster: an hourly
// automation's last three hours, backfilled through node 1 one at a time,
// run once each, the progress read through node 2; and a backfill of a
// held endpoint cancelled through node 2 ends its runs not started while
// the one running finishes.
func TestAutomationBackfill_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2 := New(integNodeURL(t, 2)).WithToken(integToken)
	hour := time.Now().UTC().Truncate(time.Hour)
	one := 1

	ran := newHeldEndpoint(t)
	close(ran.release)
	auto := backfilledJob(t, n1, "sdk_go_backfill", ran.url+"/work")
	b, err := n1.Automation().CreateBackfill(ctx, auto.ID, BackfillRequest{From: hour.Add(-3 * time.Hour), To: hour.Add(-time.Hour), MaxActiveRuns: &one, Reverse: true})
	if err != nil {
		t.Fatal(err)
	}
	if b.Progress == nil || b.Progress.Slots != 3 || b.MaxActiveRuns != 1 || !b.Reverse || b.State != "running" {
		t.Fatalf("the backfill made: %+v %+v", b, b.Progress)
	}
	runs := backfillRunsOf(t, n2, auto.ID)
	if len(runs) != 3 {
		t.Fatalf("the backfill's runs: %+v", runs)
	}
	for _, r := range runs {
		done, err := n2.Automation().WaitForRun(ctx, r.ID, WaitOpts{Timeout: 2 * time.Minute})
		if err != nil || done.Status != "completed" || done.TriggeredBy != "backfill" {
			t.Fatalf("run %s: %+v %v", r.ID, done, err)
		}
	}
	got, err := n2.Automation().GetBackfill(ctx, b.ID)
	if err != nil || got.Progress.Completed != 3 || got.Progress.Made != 3 {
		t.Fatalf("the backfill read through node 2: %+v %v", got, err)
	}
	listed, err := n2.Automation().ListBackfills(ctx, auto.ID)
	if err != nil || len(listed) != 1 || listed[0].ID != b.ID {
		t.Fatalf("the automation's backfills: %+v %v", listed, err)
	}

	held := newHeldEndpoint(t)
	cancelled := backfilledJob(t, n1, "sdk_go_backfill_cancel", held.url+"/work")
	cb, err := n1.Automation().CreateBackfill(ctx, cancelled.ID, BackfillRequest{From: hour.Add(-4 * time.Hour), To: hour.Add(-time.Hour), MaxActiveRuns: &one})
	if err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, held.calls, "the first run's call")
	after, err := n2.Automation().CancelBackfill(ctx, cb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != "cancelled" || after.Progress.Failed != 3 {
		t.Fatalf("the cancelled backfill: %+v %+v", after, after.Progress)
	}
	close(held.release)
	runs = backfillRunsOf(t, n2, cancelled.ID)
	completed := 0
	for _, r := range runs {
		done, err := n2.Automation().WaitForRun(ctx, r.ID, WaitOpts{Timeout: 2 * time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if done.Status == "completed" {
			completed++
		}
	}
	if len(runs) != 4 || completed != 1 {
		t.Fatalf("after the cancel %d runs, %d completed; want 4 and the one running", len(runs), completed)
	}
}
