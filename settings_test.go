package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An admin lists the cluster settings, sets one with the JSON of its type,
// reads it back and resets it, each at the key's own path.
func TestClusterSettings_ListSetGetReset(t *testing.T) {
	var sent string
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		set := ClusterSetting{Key: "core.llm.models", Running: json.RawMessage(`[]`)}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/cluster/settings":
			json.NewEncoder(w).Encode(ClusterSettings{Settings: []ClusterSetting{set}})
			return
		case "PUT /api/cluster/settings/core.llm.models":
			sent = string(body)
			set.Set, set.Value, set.UpdatedBy = true, json.RawMessage(`[{"id":"a","role":"text"}]`), "user-1"
		case "GET /api/cluster/settings/core.llm.models":
			set.Set = true
		case "DELETE /api/cluster/settings/core.llm.models":
		default:
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(set)
	}))
	defer srv.Close()
	c := New(srv.URL).WithToken("lt_admin")
	ctx := context.Background()

	list, err := c.ClusterSettings(ctx)
	if err != nil || len(list.Settings) != 1 || list.Settings[0].Key != "core.llm.models" {
		t.Fatalf("listed %+v, %v", list, err)
	}
	set, err := c.SetClusterSetting(ctx, "core.llm.models", json.RawMessage(`[{"id":"a","role":"text"}]`))
	if err != nil || !set.Set || set.UpdatedBy != "user-1" || sent != `{"value":[{"id":"a","role":"text"}]}` {
		t.Fatalf("set %+v, %v; sent %s", set, err, sent)
	}
	got, err := c.ClusterSetting(ctx, "core.llm.models")
	if err != nil || !got.Set {
		t.Fatalf("read %+v, %v", got, err)
	}
	reset, err := c.ResetClusterSetting(ctx, "core.llm.models")
	if err != nil || reset.Set {
		t.Fatalf("reset %+v, %v", reset, err)
	}
	if len(calls) != 4 {
		t.Fatalf("calls %v", calls)
	}
}
