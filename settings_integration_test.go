package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

// A value set through node 1 is awaited on node 2, which answers once it
// runs it, compared as it runs it ("47m" is the "47m0s" it reports); a
// value no one sets is waited for until the caller's deadline; an
// undeclared key is a 404 and a value the key refuses a 400, at once.
func TestAwaitClusterSetting_ThroughTheOtherNodeOnceItRunsTheValue(t *testing.T) {
	ctx := context.Background()
	node1 := New(integNodeURL(t, 1)).WithToken(integToken)
	node2 := New(integNodeURL(t, 2)).WithToken(integToken)
	const key = "core.supervise.not_ready_alarm"
	before, err := node2.ClusterSetting(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if string(before.Running) == `"47m0s"` {
		t.Fatalf("node 2 already runs %s 47m", key)
	}
	t.Cleanup(func() {
		if _, err := node1.ResetClusterSetting(ctx, key); err != nil {
			t.Errorf("reset %s: %v", key, err)
			return
		}
		for _, n := range []*Client{node1, node2} {
			waitCtx, cancel := context.WithTimeout(ctx, time.Minute)
			if _, err := n.AwaitClusterSetting(waitCtx, key, before.Running); err != nil {
				t.Errorf("after the reset: %v", err)
			}
			cancel()
		}
	})

	short, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	start := time.Now()
	_, err = node2.AwaitClusterSetting(short, key, json.RawMessage(`"47m"`))
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) < 600*time.Millisecond {
		t.Fatalf("awaited 47m, which no one set, for 700ms: %v after %s", err, time.Since(start))
	}

	if _, err := node1.SetClusterSetting(ctx, key, json.RawMessage(`"47m"`)); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	got, err := node2.AwaitClusterSetting(waitCtx, key, json.RawMessage(`"47m"`))
	if err != nil || got.Reached == nil || !*got.Reached || string(got.Running) != `"47m0s"` || !got.Set {
		t.Fatalf("awaited 47m on node 2: %+v %v", got, err)
	}

	for _, c := range []struct {
		key, value string
		status     int
	}{
		{"core.nope", `1`, http.StatusNotFound},
		{key, `"10ms"`, http.StatusBadRequest},
		{key, `17`, http.StatusBadRequest},
	} {
		start := time.Now()
		_, err := node2.AwaitClusterSetting(waitCtx, c.key, json.RawMessage(c.value))
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != c.status || time.Since(start) > 5*time.Second {
			t.Errorf("awaited %s %s: %v after %s, want %d at once", c.key, c.value, err, time.Since(start), c.status)
		}
	}
}
