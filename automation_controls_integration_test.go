package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"
)

// heldEndpoint is an app endpoint an automation calls by URL on this
// machine's LAN address: each call is held until released, and a call its
// caller gives up is reported.
type heldEndpoint struct {
	url     string
	calls   chan struct{}
	gone    chan struct{}
	release chan struct{}
}

func newHeldEndpoint(t *testing.T) *heldEndpoint {
	t.Helper()
	ip := lanIP(t)
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Fatal(err)
	}
	e := &heldEndpoint{calls: make(chan struct{}, 16), gone: make(chan struct{}, 16), release: make(chan struct{})}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.calls <- struct{}{}
		select {
		case <-e.release:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"done":true}`)
		case <-r.Context().Done():
			e.gone <- struct{}{}
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	e.url = "http://" + ln.Addr().String()
	return e
}

// lanIP is this machine's first non-loopback IPv4 address: core refuses a
// loopback URL, which would name whichever node runs the call.
func lanIP(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	t.Fatal("no LAN address for the test's endpoint")
	return ""
}

func awaitSignal(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Minute):
		t.Fatalf("never: %s", what)
	}
}

func taskTry(run *AutomationRun, task string) *AutomationTask {
	var latest *AutomationTask
	for i := range run.Steps {
		s := &run.Steps[i]
		if s.NodeID == task && (latest == nil || s.TryNumber > latest.TryNumber) {
			latest = s
		}
	}
	return latest
}

// The operator controls on the integration cluster: a run held mid-call is
// marked failed through the other node (its call given up, the rest
// skipped), cleared back to success, its task marked failed in place, and
// rerun from failed; each step through the SDK, and the refusals are
// core's answers.
func TestAutomationControls_MarkClearAndRerunThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2 := New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newHeldEndpoint(t)
	name := fmt.Sprintf("sdk_go_controls_%d", time.Now().UnixNano())
	work := HTTPNode("work", StrategyAnyNode, HTTPNodeSettings{URL: ep.url + "/work", Method: "POST", MaxRetries: Count(0), TimeoutMs: 600000})
	after := HTTPNode("after", StrategyAnyNode, HTTPNodeSettings{URL: ep.url + "/after", Method: "POST", MaxRetries: Count(0), TimeoutMs: 30000})
	after.Dependencies = []string{"work"}
	auto, err := n1.Automation().Create(ctx, CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{work, after}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = n1.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})

	run, err := n2.Automation().Trigger(ctx, auto.ID)
	if err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, ep.calls, "work's call")
	marked, err := n2.Automation().SetRunState(ctx, run.ID, RunStateFailed, "stuck")
	if err != nil {
		t.Fatal(err)
	}
	if marked.Status != "failed" || marked.TryNumber != 1 {
		t.Fatalf("marked run %s at try %d (%q)", marked.Status, marked.TryNumber, marked.Error)
	}
	awaitSignal(t, ep.gone, "the held call given up")
	got, err := n1.Automation().GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w, a := taskTry(got, "work"), taskTry(got, "after"); w == nil || w.Status != TaskStateFailed || a == nil || a.Status != TaskStateSkipped {
		t.Fatalf("tasks %+v", got.Steps)
	}
	var apiErr *APIError
	if _, err := n1.Automation().SetRunState(ctx, run.ID, RunStateFailed, ""); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("a finished run marked again: %v", err)
	}
	if _, err := n1.Automation().SetTaskState(ctx, run.ID, "nope", TaskState{State: TaskStateSuccess}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown task marked: %v", err)
	}

	close(ep.release)
	cleared, err := n1.Automation().Clear(ctx, run.ID, ClearTasks{Tasks: []string{"work"}, Downstream: true, Reason: "retry by hand"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cleared.Cleared, []string{"work", "after"}) || cleared.Run.TryNumber != 2 {
		t.Fatalf("cleared %v, run at try %d", cleared.Cleared, cleared.Run.TryNumber)
	}
	done, err := n2.Automation().WaitForRun(ctx, run.ID, WaitOpts{Timeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != "completed" || done.TryNumber != 2 {
		t.Fatalf("cleared run %s at try %d", done.Status, done.TryNumber)
	}

	failed, err := n2.Automation().SetTaskState(ctx, run.ID, "after", TaskState{State: TaskStateFailed, Reason: "bad output"})
	if err != nil {
		t.Fatal(err)
	}
	if failed.Status != "failed" || failed.TryNumber != 2 {
		t.Fatalf("run after its task was marked failed: %s at try %d", failed.Status, failed.TryNumber)
	}
	if _, err := n1.Automation().Rerun(ctx, run.ID, RerunFromFailed); err != nil {
		t.Fatal(err)
	}
	rerun, err := n1.Automation().WaitForRun(ctx, run.ID, WaitOpts{Timeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if rerun.Status != "completed" || rerun.TryNumber != 3 {
		t.Fatalf("rerun %s at try %d", rerun.Status, rerun.TryNumber)
	}
	runs, err := n2.Automation().ListRuns(ctx, auto.ID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != run.ID || runs[0].TryNumber != 3 {
		t.Fatalf("listed %+v", runs)
	}
}
