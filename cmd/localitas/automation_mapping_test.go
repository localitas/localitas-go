package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

// The CLI shows a mapped task's instances as task[index] in a run's
// tasks, and marks or clears one instance with --map-index.
func TestAutomationCommand_MappedInstances(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/clear"):
			io.WriteString(w, `{"run":{"id":"run_1","status":"running","try_number":2},"cleared":["process[1]"]}`)
		default:
			io.WriteString(w, `{"id":"run_1","status":"running","try_number":1,"steps":[
				{"node_id":"fetch","map_index":-1,"status":"success","try_number":1,"max_tries":1},
				{"node_id":"process","map_index":0,"status":"success","try_number":1,"max_tries":2},
				{"node_id":"process","map_index":1,"status":"up_for_retry","try_number":1,"max_tries":2,"error":"boom"},
				{"node_id":"process","map_index":1,"status":"running","try_number":2,"max_tries":2}]}`)
		}
	}))
	defer srv.Close()
	c := client.New(srv.URL).WithToken("t")
	ctx := context.Background()
	var out bytes.Buffer
	if err := automationCommand(ctx, c, []string{"run", "run_1"}, &out); err != nil {
		t.Fatal(err)
	}
	lines := map[string]string{}
	for _, l := range strings.Split(out.String(), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			lines[f[0]] = strings.Join(f, " ")
		}
	}
	for key, want := range map[string]string{"fetch": "fetch success try 1/1", "process[0]": "process[0] success try 1/2", "process[1]": "process[1] running try 2/2"} {
		if lines[key] != want {
			t.Fatalf("run output's %s line is %q, want %q:\n%s", key, lines[key], want, out.String())
		}
	}
	if strings.Count(out.String(), "process[1]") != 1 {
		t.Fatalf("instance 1 shown more than once (its newest try only):\n%s", out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c, []string{"mark", "run_1", "process", "success", "--map-index", "1"}, &out); err != nil || !strings.Contains(out.String(), "Task process[1] marked success") {
		t.Fatalf("mark: %v %s", err, out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c, []string{"clear", "run_1", "process", "--map-index", "1", "--downstream"}, &out); err != nil || !strings.Contains(out.String(), "Cleared process[1] in run run_1 (try 2)") {
		t.Fatalf("clear: %v %s", err, out.String())
	}
	want := []string{
		`GET /apps/automation/api/runs/run_1 `,
		`POST /apps/automation/api/runs/run_1/tasks/process/state {"state":"success","map_index":1}`,
		`POST /apps/automation/api/runs/run_1/clear {"tasks":["process"],"map_index":1,"downstream":true}`,
	}
	if got := strings.Join(sent, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("sent\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	for _, bad := range []string{"-1", "x"} {
		if err := automationCommand(ctx, c, []string{"clear", "run_1", "process", "--map-index", bad}, &out); err == nil || !strings.Contains(err.Error(), "--map-index must be an instance's index from 0") {
			t.Fatalf("--map-index %s: %v", bad, err)
		}
	}
}
