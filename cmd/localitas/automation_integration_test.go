package main

import (
	"bytes"
	"context"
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
