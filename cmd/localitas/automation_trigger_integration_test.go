package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// automation trigger --conf --idempotency-key starts a run with the params,
// and sent again with the key says the same run; a conf the params refuse
// is core's 400; a --conf that is no JSON is refused before anything is
// sent.
func TestAutomationCommand_TriggerWithConf(t *testing.T) {
	ctx := context.Background()
	c1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	c2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newHeldCalls(t)
	close(ep.release)
	name := fmt.Sprintf("cli_params_%d", time.Now().UnixNano())
	work := client.HTTPNode("work", client.StrategyAnyNode, client.HTTPNodeSettings{URL: ep.url + "/work", Method: "POST", MaxRetries: client.Count(0), TimeoutMs: 30000,
		Body: json.RawMessage(`{"city":"{{params.city}}"}`)})
	max := 30.0
	auto, err := c1.Automation().Create(ctx, client.CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: client.DAGConfig{DAGID: name, Name: name, Nodes: []client.DAGNode{work}, Params: map[string]client.Param{
			"city": {Type: client.ParamString, Default: json.RawMessage(`"Paris"`)},
			"days": {Type: client.ParamInteger, Default: json.RawMessage(`7`), Maximum: &max},
		}}})
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := automationCommand(ctx, c2, []string{"trigger", auto.ID, "--conf", `{"city":"Lyon"}`, "--idempotency-key", name, "--reason", "by hand"}, &out); err != nil {
		t.Fatal(err)
	}
	first := out.String()
	if !strings.HasPrefix(first, "Run run_") || !strings.Contains(first, `with params {"city":"Lyon","days":7}.`) {
		t.Fatalf("trigger said:\n%s", first)
	}
	runID := strings.Fields(first)[1]
	out.Reset()
	if err := automationCommand(ctx, c1, []string{"trigger", auto.ID, "--conf", `{"city":"Lyon"}`, "--idempotency-key", name}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "Run "+runID+" started") {
		t.Fatalf("the same trigger again said:\n%s\nwant run %s", out.String(), runID)
	}
	if done, err := c1.Automation().WaitForRun(ctx, runID, client.WaitOpts{Timeout: 2 * time.Minute}); err != nil || done.Status != "completed" {
		t.Fatalf("run: %+v %v", done, err)
	}
	var apiErr *client.APIError
	if err := automationCommand(ctx, c1, []string{"trigger", auto.ID, "--conf", `{"days":99}`}, &out); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("a conf over a bound: %v, want 400", err)
	}
	if err := automationCommand(ctx, c1, []string{"trigger", auto.ID, "--conf", `{city}`}, &out); err == nil || !strings.Contains(err.Error(), "--conf must be a JSON object") {
		t.Fatalf("a --conf that is no JSON: %v", err)
	}
	if err := automationCommand(ctx, c1, []string{"trigger"}, &out); !errors.Is(err, errAutomationUsage) {
		t.Fatalf("trigger with no automation: %v, want usage", err)
	}
}
