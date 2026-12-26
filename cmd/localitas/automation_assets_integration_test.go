package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// automation assets create makes an asset through one node, emit records an
// update through the other (once for a key sent twice), events and ls show
// them; a malformed command is refused before anything is sent.
func TestAutomationAssetsCommand_CreateEmitEventsLs(t *testing.T) {
	ctx := context.Background()
	c1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	c2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	name := fmt.Sprintf("cli_asset_%d", time.Now().UnixNano())

	var out bytes.Buffer
	if err := automationCommand(ctx, c1, []string{"assets", "create", name, "--uri", "s3://b/" + name}, &out); err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`Asset ` + name + ` created: (asset_\S+)`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("create said:\n%s", out.String())
	}
	id := m[1]
	t.Cleanup(func() { _ = c1.Automation().DeleteAsset(context.Background(), id) })

	for range 2 {
		out.Reset()
		if err := automationCommand(ctx, c2, []string{"assets", "emit", id, "--data", `{"rows":7}`, "--idempotency-key", name + "-1"}, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "of asset "+id+" recorded") {
			t.Fatalf("emit said:\n%s", out.String())
		}
	}
	out.Reset()
	if err := automationCommand(ctx, c1, []string{"assets", "events", id, "--limit", "5"}, &out); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(out.String()), "\n"); len(lines) != 1 || !strings.Contains(lines[0], name+"-1") || !strings.Contains(lines[0], `{"rows":7}`) {
		t.Fatalf("events:\n%s", out.String())
	}
	out.Reset()
	if err := automationCommand(ctx, c2, []string{"assets", "ls"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), id+"  data    "+name+"  s3://b/"+name) {
		t.Fatalf("ls:\n%s", out.String())
	}
	if err := automationCommand(ctx, c1, []string{"assets", "emit", id, "--data", "{rows"}, &out); err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("emit with data that is no JSON: %v", err)
	}
	for _, args := range [][]string{{"assets"}, {"assets", "create"}, {"assets", "emit"}, {"assets", "explode"}} {
		if err := automationCommand(ctx, c1, args, &out); !errors.Is(err, errAutomationUsage) {
			t.Fatalf("%v: %v, want usage", args, err)
		}
	}
}
