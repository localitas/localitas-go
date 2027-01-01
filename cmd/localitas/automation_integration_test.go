package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// heldCalls is an endpoint on this machine's LAN address an automation
// calls: each call is held until released; a call given up by its caller is
// reported.
type heldCalls struct {
	url     string
	calls   chan struct{}
	gone    chan struct{}
	release chan struct{}
}

func newHeldCalls(t *testing.T) *heldCalls {
	t.Helper()
	var ip string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() && ip == "" {
			ip = n.IP.String()
		}
	}
	if ip == "" {
		t.Fatal("no LAN address: core refuses a loopback URL")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Fatal(err)
	}
	h := &heldCalls{calls: make(chan struct{}, 16), gone: make(chan struct{}, 16), release: make(chan struct{})}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.calls <- struct{}{}
		select {
		case <-h.release:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{}`)
		case <-r.Context().Done():
			h.gone <- struct{}{}
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	h.url = "http://" + ln.Addr().String()
	return h
}

func waitFor(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Minute):
		t.Fatalf("never: %s", what)
	}
}

// automation cancel ends a held run through the other node and says so;
// runs lists it; run shows its tasks; clear runs it again; mark marks a
// task; rerun reruns it; a wrong count of arguments or an unknown flag is
// refused before anything is sent.
func TestAutomationCommand_CancelClearMarkRerun(t *testing.T) {
	ctx := context.Background()
	c1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	c2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newHeldCalls(t)
	name := fmt.Sprintf("cli_controls_%d", time.Now().UnixNano())
	work := client.HTTPNode("work", client.StrategyAnyNode, client.HTTPNodeSettings{URL: ep.url + "/work", Method: "POST", MaxRetries: client.Count(0), TimeoutMs: 600000})
	auto, err := c1.Automation().Create(ctx, client.CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: client.DAGConfig{DAGID: name, Name: name, Nodes: []client.DAGNode{work}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := c1.Automation().Trigger(ctx, auto.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, ep.calls, "work's call")

	var out bytes.Buffer
	if err := automationCommand(ctx, c2, []string{"cancel", run.ID, "--reason", "wrong input"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Run "+run.ID+" marked failed: run marked failed by ") || !strings.Contains(out.String(), ": wrong input") {
		t.Fatalf("cancel said:\n%s", out.String())
	}
	waitFor(t, ep.gone, "the held call given up")

	out.Reset()
	if err := automationCommand(ctx, c1, []string{"runs", auto.ID, "--limit", "5"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), run.ID+"  failed") {
		t.Fatalf("runs:\n%s", out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c1, []string{"run", run.ID}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "work") || !strings.Contains(out.String(), "failed") || !strings.Contains(out.String(), "try 1/1") {
		t.Fatalf("run:\n%s", out.String())
	}

	close(ep.release)
	out.Reset()
	if err := automationCommand(ctx, c2, []string{"clear", run.ID, "work"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Cleared work in run "+run.ID+" (try 2)") {
		t.Fatalf("clear said:\n%s", out.String())
	}
	if done, err := c1.Automation().WaitForRun(ctx, run.ID, client.WaitOpts{Timeout: 2 * time.Minute}); err != nil || done.Status != "completed" {
		t.Fatalf("cleared run: %+v %v", done, err)
	}
	out.Reset()
	if err := automationCommand(ctx, c1, []string{"mark", run.ID, "work", "failed", "--reason", "bad"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Task work marked failed; run "+run.ID+" is failed (try 2)") {
		t.Fatalf("mark said:\n%s", out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c1, []string{"rerun", run.ID, "--from", "failed"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "is running again (try 3)") {
		t.Fatalf("rerun said:\n%s", out.String())
	}
	if done, err := c2.Automation().WaitForRun(ctx, run.ID, client.WaitOpts{Timeout: 2 * time.Minute}); err != nil || done.Status != "completed" || done.TryNumber != 3 {
		t.Fatalf("rerun run: %+v %v", done, err)
	}
	var apiErr *client.APIError
	if err := automationCommand(ctx, c1, []string{"cancel", run.ID}, &out); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("a finished run cancelled: %v", err)
	}
	for _, args := range [][]string{{"cancel"}, {"mark", run.ID}, {"runs"}, {"explode"}} {
		if err := automationCommand(ctx, c1, args, &out); !errors.Is(err, errAutomationUsage) {
			t.Fatalf("%v: %v, want usage", args, err)
		}
	}
	if err := automationCommand(ctx, c1, []string{"clear", run.ID, "--sideways"}, &out); err == nil || !strings.Contains(err.Error(), "unknown flag --sideways") {
		t.Fatalf("an unknown flag: %v", err)
	}
	if err := automationCommand(ctx, c1, []string{"runs", auto.ID, "--limit", "zero"}, &out); err == nil {
		t.Fatal("a limit that is no number was sent")
	}
}

// automation backfill create makes a backfill of an hourly automation's last
// four hours, one at a time, through one node; ls lists it with its
// progress and show reads it through the other; pause, unpause and cancel
// control it, the cancel ending the runs not started while the one held
// finishes; a create without its times is refused before anything is sent.
func TestAutomationCommand_Backfill(t *testing.T) {
	ctx := context.Background()
	c1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	c2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newHeldCalls(t)
	name := fmt.Sprintf("cli_backfill_%d", time.Now().UnixNano())
	work := client.HTTPNode("work", client.StrategyAnyNode, client.HTTPNodeSettings{URL: ep.url + "/work", Method: "POST", MaxRetries: client.Count(0), TimeoutMs: 600000})
	auto, err := c1.Automation().Create(ctx, client.CreateAutomationRequest{Name: name, TriggerType: "periodic", IsEnabled: true,
		TriggerConfig: client.TriggerConfig{Periodic: &client.PeriodicTrigger{Schedule: "0 * * * *", Timezone: "UTC"}},
		DAGConfig:     client.DAGConfig{DAGID: name, Name: name, Nodes: []client.DAGNode{work}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(ep.release) })
	hour := time.Now().UTC().Truncate(time.Hour)
	var out bytes.Buffer
	if err := automationCommand(ctx, c1, []string{"backfill", "create", auto.ID, "--from", hour.Add(-4 * time.Hour).Format(time.RFC3339), "--to", hour.Add(-time.Hour).Format(time.RFC3339),
		"--reprocess", "failed", "--max-active-runs", "1", "--reverse"}, &out); err != nil {
		t.Fatal(err)
	}
	line := out.String()
	id, _, _ := strings.Cut(line, " ")
	if !strings.HasPrefix(id, "backfill_") || !strings.Contains(line, "running") || !strings.Contains(line, "reprocess failed  max 1 at once  newest first") || !strings.Contains(line, "4 slots: 4 runs") {
		t.Fatalf("create said:\n%s", line)
	}
	waitFor(t, ep.calls, "the first run's call")

	for _, step := range []struct{ args, want string }{
		{"ls " + auto.ID, id + "  running"},
		{"show " + id, "4 slots: 4 runs"},
		{"pause " + id, id + "  paused"},
		{"unpause " + id, id + "  running"},
		{"cancel " + id, "3 failed"},
	} {
		out.Reset()
		if err := automationCommand(ctx, c2, append([]string{"backfill"}, strings.Fields(step.args)...), &out); err != nil {
			t.Fatalf("backfill %s: %v", step.args, err)
		}
		if !strings.Contains(out.String(), step.want) {
			t.Fatalf("backfill %s said:\n%s\nwant %q", step.args, out.String(), step.want)
		}
	}
	if err := automationCommand(ctx, c1, []string{"backfill", "create", auto.ID}, &out); err == nil || !strings.Contains(err.Error(), "RFC 3339") {
		t.Fatalf("a create without its times: %v", err)
	}
	if err := automationCommand(ctx, c1, []string{"backfill", "create", auto.ID, "--max-active-runs", "-1"}, &out); err == nil {
		t.Fatal("a negative max-active-runs was sent")
	}
}

// automation backfill create --conf gives the backfill's runs params: a
// conf the automation's params refuse is core's 400, through one node; one
// they take is printed with the backfill, and show prints it through the
// other node; each run of it stores the conf over the defaults.
func TestAutomationCommand_BackfillConf(t *testing.T) {
	ctx := context.Background()
	c1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	c2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newHeldCalls(t)
	close(ep.release)
	name := fmt.Sprintf("cli_backfill_conf_%d", time.Now().UnixNano())
	work := client.HTTPNode("work", client.StrategyAnyNode, client.HTTPNodeSettings{URL: ep.url + "/work", Method: "POST", MaxRetries: client.Count(0), TimeoutMs: 600000,
		Body: json.RawMessage(`{"city":"{{params.city}}"}`)})
	auto, err := c1.Automation().Create(ctx, client.CreateAutomationRequest{Name: name, TriggerType: "periodic", IsEnabled: true,
		TriggerConfig: client.TriggerConfig{Periodic: &client.PeriodicTrigger{Schedule: "0 * * * *", Timezone: "UTC"}},
		DAGConfig: client.DAGConfig{DAGID: name, Name: name, Nodes: []client.DAGNode{work}, Params: map[string]client.Param{
			"city": {Type: client.ParamString, Default: json.RawMessage(`"Paris"`)},
			"days": {Type: client.ParamInteger, Default: json.RawMessage(`7`)},
		}}})
	if err != nil {
		t.Fatal(err)
	}
	hour := time.Now().UTC().Truncate(time.Hour)
	create := func(c *client.Client, conf string, out *bytes.Buffer) error {
		return automationCommand(ctx, c, []string{"backfill", "create", auto.ID, "--from", hour.Add(-2 * time.Hour).Format(time.RFC3339), "--to", hour.Add(-time.Hour).Format(time.RFC3339), "--conf", conf}, out)
	}
	var out bytes.Buffer
	var apiErr *client.APIError
	if err := create(c2, `{"town":"Lyon"}`, &out); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || !strings.Contains(apiErr.Body, "town") {
		t.Fatalf("a conf with an undeclared param: %v, want core's 400 naming it", err)
	}
	out.Reset()
	if err := create(c1, `{"city": "Lyon"}`, &out); err != nil {
		t.Fatal(err)
	}
	id, _, _ := strings.Cut(out.String(), " ")
	if !strings.HasPrefix(id, "backfill_") || !strings.Contains(out.String(), `params {"city":"Lyon"}`) {
		t.Fatalf("create said:\n%s", out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c2, []string{"backfill", "show", id}, &out); err != nil || !strings.Contains(out.String(), `params {"city":"Lyon"}`) {
		t.Fatalf("show said %v:\n%s", err, out.String())
	}
	runs, err := c2.Automation().ListRuns(ctx, auto.ID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	made := 0
	for _, r := range runs {
		if r.TriggeredBy != "backfill" {
			continue
		}
		made++
		done, err := c2.Automation().WaitForRun(ctx, r.ID, client.WaitOpts{Timeout: 2 * time.Minute})
		var params bytes.Buffer
		if err != nil || done.Status != "completed" || json.Compact(&params, done.EventData) != nil || params.String() != `{"city":"Lyon","days":7}` {
			t.Fatalf("run %s: %+v %v, want completed with the conf over the defaults", r.ID, done, err)
		}
	}
	if made != 2 {
		t.Fatalf("the backfill made %d runs, want 2", made)
	}
}
