package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// automation variables set, ls and rm against the integration cluster: a
// variable set through one node is listed through the other; set again it
// is changed, not made twice; --cluster sets the cluster's; a secret's name
// is core's 400; rm deletes it, and an unknown name is refused.
func TestAutomationCommand_Variables(t *testing.T) {
	ctx := context.Background()
	c1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	c2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	name := fmt.Sprintf("cli_city_%d", time.Now().UnixNano())
	var out bytes.Buffer
	if err := automationCommand(ctx, c1, []string{"variables", "set", name, "Lyon", "--description", "where"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Variable "+name+" set (user, var_") || !strings.Contains(out.String(), "{{var."+name+"}}") {
		t.Fatalf("set said:\n%s", out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c2, []string{"variables", "set", name, "Nice"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := automationCommand(ctx, c2, []string{"variables", "set", name, "Paris", "--cluster"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "(cluster, var_") {
		t.Fatalf("set --cluster said:\n%s", out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c1, []string{"variables", "ls"}, &out); err != nil {
		t.Fatal(err)
	}
	listed := out.String()
	yours, theirs, _ := strings.Cut(listed, "The cluster's:")
	if strings.Count(yours, name+" = ") != 1 || !strings.Contains(yours, name+" = Nice") || !strings.Contains(theirs, name+" = Paris") {
		t.Fatalf("ls said:\n%s", listed)
	}
	var apiErr *client.APIError
	if err := automationCommand(ctx, c1, []string{"variables", "set", name + "_secret", "x"}, &out); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || !strings.Contains(apiErr.Body, "vault") {
		t.Fatalf("a secret's name: %v, want 400 naming the vault", err)
	}
	for _, args := range [][]string{{"variables", "rm", name}, {"variables", "rm", name, "--cluster"}} {
		out.Reset()
		if err := automationCommand(ctx, c2, args, &out); err != nil || !strings.Contains(out.String(), "Variable "+name+" deleted.") {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
	}
	if err := automationCommand(ctx, c1, []string{"variables", "rm", name}, &out); err == nil || !strings.Contains(err.Error(), "no variable "+name) {
		t.Fatalf("rm of a variable gone: %v", err)
	}
	if err := automationCommand(ctx, c1, []string{"variables", "set", name}, &out); !errors.Is(err, errAutomationUsage) {
		t.Fatalf("set with no value: %v, want usage", err)
	}
}

// automation backfill create --dry-run lists the slots and makes nothing.
func TestAutomationCommand_BackfillDryRun(t *testing.T) {
	ctx := context.Background()
	c1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	c2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newHeldCalls(t)
	close(ep.release)
	name := fmt.Sprintf("cli_dry_run_%d", time.Now().UnixNano())
	work := client.HTTPNode("work", client.StrategyAnyNode, client.HTTPNodeSettings{URL: ep.url + "/work", Method: "POST", MaxRetries: client.Count(0), TimeoutMs: 30000})
	auto, err := c1.Automation().Create(ctx, client.CreateAutomationRequest{Name: name, TriggerType: "periodic", IsEnabled: true,
		TriggerConfig: client.TriggerConfig{Periodic: &client.PeriodicTrigger{Schedule: "0 * * * *", Timezone: "UTC"}},
		DAGConfig:     client.DAGConfig{DAGID: name, Name: name, Nodes: []client.DAGNode{work}}})
	if err != nil {
		t.Fatal(err)
	}
	hour := time.Now().UTC().Truncate(time.Hour)
	from, to := hour.Add(-2*time.Hour).Format(time.RFC3339), hour.Add(-time.Hour).Format(time.RFC3339)
	var out bytes.Buffer
	if err := automationCommand(ctx, c2, []string{"backfill", "create", auto.ID, "--from", from, "--to", to, "--dry-run"}, &out); err != nil {
		t.Fatal(err)
	}
	said := out.String()
	if !strings.Contains(said, "nothing was made") || strings.Count(said, "a new run") != 2 || !strings.Contains(said, "2 slots would run; 0 runs of the range are left") {
		t.Fatalf("the dry run said:\n%s", said)
	}
	if list, err := c1.Automation().ListBackfills(ctx, auto.ID); err != nil || len(list) != 0 {
		t.Fatalf("a dry run made a backfill: %+v %v", list, err)
	}
}
