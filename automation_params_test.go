package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TriggerWithOptions sends the conf as the body's conf and the key as the
// Idempotency-Key header; Trigger sends neither, and no body.
func TestTriggerWithOptions_SendsTheConfAndTheKey(t *testing.T) {
	type seen struct {
		path, key, contentType, body string
	}
	var mu sync.Mutex
	var calls []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, seen{r.URL.EscapedPath(), r.Header.Get(IdempotencyKeyHeader), r.Header.Get("Content-Type"), string(b)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run_1","status":"queued","event_data":{"city":"Lyon","days":7}}`)
	}))
	defer srv.Close()
	c := New(srv.URL).WithToken("t")
	type conf struct {
		City string `json:"city"`
	}
	run, err := c.Automation().TriggerWithOptions(context.Background(), "auto/1", TriggerOptions{Conf: conf{City: "Lyon"}, IdempotencyKey: "order-7", TriggerInfo: "by hand"})
	if err != nil {
		t.Fatal(err)
	}
	if run.ID != "run_1" || string(compact(t, run.EventData)) != `{"city":"Lyon","days":7}` {
		t.Fatalf("run %+v", run)
	}
	if _, err := c.Automation().TriggerWithOptions(context.Background(), "a2", TriggerOptions{Conf: json.RawMessage(`{"days":3}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Automation().Trigger(context.Background(), "a3"); err != nil {
		t.Fatal(err)
	}
	want := []seen{
		{"/apps/automation/api/automations/auto%2F1/trigger", "order-7", "application/json", `{"trigger_info":"by hand","conf":{"city":"Lyon"}}`},
		{"/apps/automation/api/automations/a2/trigger", "", "application/json", `{"conf":{"days":3}}`},
		{"/apps/automation/api/automations/a3/trigger", "", "", ""},
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != len(want) {
		t.Fatalf("calls %+v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call %d: %+v, want %+v", i+1, calls[i], want[i])
		}
	}
}

func compact(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Validate refuses what core refuses of the new settings before anything
// is sent.
func TestValidate_ParamsAndTimeouts(t *testing.T) {
	node := func(mod func(*DAGNode)) CreateAutomationRequest {
		n := HTTPNode("a", StrategyAnyNode, HTTPNodeSettings{URL: "/apps/x/api/y", Method: "POST"})
		mod(&n)
		return CreateAutomationRequest{Name: "x", TriggerType: "manual", DAGConfig: DAGConfig{Nodes: []DAGNode{n}}}
	}
	cases := map[string]struct {
		req  CreateAutomationRequest
		want string
	}{
		"reserved node":   {node(func(n *DAGNode) { n.NodeID = "params" }), `node_id "params" is reserved`},
		"backoff":         {node(func(n *DAGNode) { n.RetryExponentialBackoff = 0.5 }), "retry_exponential_backoff must be 0 or from 1 to 10"},
		"max retry delay": {node(func(n *DAGNode) { n.MaxRetryDelay = "48h" }), "max_retry_delay 48h is out of range"},
		"timeout":         {node(func(n *DAGNode) { n.ExecutionTimeout = "soon" }), `execution_timeout "soon" is not a duration`},
	}
	tc := node(func(*DAGNode) {})
	tc.TriggerConfig.MaxActiveTasks = 1001
	cases["max_active_tasks"] = struct {
		req  CreateAutomationRequest
		want string
	}{tc, "max_active_tasks must be 0 to 1000"}
	dr := node(func(*DAGNode) {})
	dr.TriggerConfig.DagrunTimeout = "1ms"
	cases["dagrun_timeout"] = struct {
		req  CreateAutomationRequest
		want string
	}{dr, "dagrun_timeout 1ms is out of range"}
	pt := node(func(*DAGNode) {})
	pt.DAGConfig.Params = map[string]Param{"when": {Type: "date"}}
	cases["param type"] = struct {
		req  CreateAutomationRequest
		want string
	}{pt, `param when: type "date" is not one of`}
	pn := node(func(*DAGNode) {})
	pn.DAGConfig.Params = map[string]Param{"has-dash": {Type: ParamString}}
	cases["param name"] = struct {
		req  CreateAutomationRequest
		want string
	}{pn, `param "has-dash"`}
	for name, c := range cases {
		if err := c.req.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v, want %q", name, err, c.want)
		}
	}
	good := node(func(n *DAGNode) {
		*n = n.WithTask(Task{Retries: Count(3), RetryDelay: "10s", RetryExponentialBackoff: 2, MaxRetryDelay: "5m", ExecutionTimeout: "90s"})
	})
	good.TriggerConfig = TriggerConfig{MaxActiveTasks: 4, DagrunTimeout: "2h"}
	good.DAGConfig.Params = map[string]Param{"city": {Type: ParamString, Default: json.RawMessage(`"Paris"`)}}
	if err := good.Validate(); err != nil {
		t.Fatalf("good settings refused: %v", err)
	}
	b, err := json.Marshal(good.DAGConfig.Nodes[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"retry_exponential_backoff":2`, `"max_retry_delay":"5m"`, `"execution_timeout":"90s"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("the node encodes as %s, lacking %s", b, want)
		}
	}
}

// bodyEndpoint is an app endpoint on this machine's LAN address that
// answers at once and keeps each call's body.
type bodyEndpoint struct {
	url    string
	mu     sync.Mutex
	bodies []string
	calls  chan struct{}
}

func newBodyEndpoint(t *testing.T) *bodyEndpoint {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(lanIP(t), "0"))
	if err != nil {
		t.Fatal(err)
	}
	e := &bodyEndpoint{calls: make(chan struct{}, 16)}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		e.bodies = append(e.bodies, string(b))
		e.mu.Unlock()
		e.calls <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	e.url = "http://" + ln.Addr().String()
	return e
}

func (e *bodyEndpoint) sent() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.bodies...)
}

// On the integration cluster: a trigger with a conf and a key through one
// node, sent again through the other, makes one run whose task receives the
// rendered params; the key with another conf, and a conf the params refuse,
// are core's 409 and 400.
func TestAutomationParams_TriggerWithConfAndKeyThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2 := New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newBodyEndpoint(t)
	name := fmt.Sprintf("sdk_go_params_%d", time.Now().UnixNano())
	min, max := 1.0, 30.0
	step := HTTPNode("forecast", StrategyAnyNode, HTTPNodeSettings{URL: ep.url + "/forecast", Method: "POST", MaxRetries: Count(0), TimeoutMs: 30000,
		Body: json.RawMessage(`{"city":"{{params.city}}","days":"{{params.days}}","by":"{{run.triggered_by}}"}`)})
	auto, err := n1.Automation().Create(ctx, CreateAutomationRequest{Name: name, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{step}, Params: map[string]Param{
			"city": {Type: ParamString, Default: json.RawMessage(`"Paris"`)},
			"days": {Type: ParamInteger, Default: json.RawMessage(`7`), Minimum: &min, Maximum: &max},
		}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = n1.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+auto.ID, nil, nil)
	})
	key := name + "-key"
	run, err := n1.Automation().TriggerWithOptions(ctx, auto.ID, TriggerOptions{Conf: json.RawMessage(`{"city":"Lyon"}`), IdempotencyKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if string(compact(t, run.EventData)) != `{"city":"Lyon","days":7}` {
		t.Fatalf("the run stores %s", run.EventData)
	}
	again, err := n2.Automation().TriggerWithOptions(ctx, auto.ID, TriggerOptions{Conf: json.RawMessage(`{"city":"Lyon"}`), IdempotencyKey: key})
	if err != nil || again.ID != run.ID {
		t.Fatalf("the same trigger again through the other node: %+v %v, want run %s", again, err, run.ID)
	}
	var apiErr *APIError
	if _, err := n2.Automation().TriggerWithOptions(ctx, auto.ID, TriggerOptions{Conf: json.RawMessage(`{"city":"Nice"}`), IdempotencyKey: key}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("the key with another conf: %v, want 409", err)
	}
	if _, err := n1.Automation().TriggerWithOptions(ctx, auto.ID, TriggerOptions{Conf: json.RawMessage(`{"days":99}`)}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || !strings.Contains(apiErr.Body, "over maximum 30") {
		t.Fatalf("a conf over a bound: %v, want 400", err)
	}
	done, err := n2.Automation().WaitForRun(ctx, run.ID, WaitOpts{Timeout: 2 * time.Minute})
	if err != nil || done.Status != "completed" {
		t.Fatalf("run: %+v %v", done, err)
	}
	if sent := ep.sent(); len(sent) != 1 || sent[0] != `{"city":"Lyon","days":"7","by":"manual"}` {
		t.Fatalf("the task received %v", sent)
	}
}
