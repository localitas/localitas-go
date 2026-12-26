package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// An asset made through one node is updated through the other: a producer's
// event keyed by its Idempotency-Key is recorded once however often it is
// sent, and runs the asset's consumer; a task naming the asset in its
// outlets updates it when it succeeds; an asset in use is not deleted.
func TestAutomationAssets_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	n1 := New(integNodeURL(t, 1)).WithToken(integToken)
	n2 := New(integNodeURL(t, 2)).WithToken(integToken)
	ep := newHeldEndpoint(t)
	close(ep.release)
	suffix := time.Now().UnixNano()

	asset, err := n1.Automation().CreateAsset(ctx, NewAsset{Name: fmt.Sprintf("sdk_go_orders_%d", suffix), URI: "s3://warehouse/orders"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n1.Automation().DeleteAsset(context.Background(), asset.ID) })
	if asset.Kind != AssetKindData || asset.ID == "" {
		t.Fatalf("created %+v", asset)
	}
	var apiErr *APIError
	if _, err := n2.Automation().CreateAsset(ctx, NewAsset{Name: asset.Name}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("the same name again: %v, want 409", err)
	}

	name := fmt.Sprintf("sdk_go_consumer_%d", suffix)
	call := HTTPNode("call", StrategyAnyNode, HTTPNodeSettings{URL: ep.url + "/consume", Method: "POST", MaxRetries: Count(0), TimeoutMs: 30000})
	consumer, err := n1.Automation().Create(ctx, CreateAutomationRequest{Name: name, TriggerType: TriggerAsset, IsEnabled: true,
		TriggerConfig: TriggerConfig{Asset: &AssetTrigger{Any: Assets(asset.ID)}},
		DAGConfig:     DAGConfig{DAGID: name, Name: name, Nodes: []DAGNode{call}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = n1.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+consumer.ID, nil, nil)
	})

	key := fmt.Sprintf("load-%d", suffix)
	first, err := n2.Automation().EmitAssetEvent(ctx, asset.ID, map[string]int{"rows": 1200}, key)
	if err != nil {
		t.Fatal(err)
	}
	again, err := n1.Automation().EmitAssetEvent(ctx, asset.ID, map[string]int{"rows": 1200}, key)
	if err != nil || again.ID != first.ID {
		t.Fatalf("the key sent again: %+v %v, want event %d", again, err, first.ID)
	}
	if _, err := n1.Automation().EmitAssetEvent(ctx, asset.ID, map[string]int{"rows": 1}, key); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("the key with other data: %v, want 409", err)
	}
	awaitSignal(t, ep.calls, "the consumer's call")
	runs, err := n2.Automation().ListRuns(ctx, consumer.ID, 10, 0)
	if err != nil || len(runs) != 1 {
		t.Fatalf("the consumer's runs: %+v %v, want one", runs, err)
	}
	done, err := n2.Automation().WaitForRun(ctx, runs[0].ID, WaitOpts{Timeout: 2 * time.Minute})
	if err != nil || done.Status != "completed" || done.TriggeredBy != "event" {
		t.Fatalf("the consumer's run: %+v %v", done, err)
	}

	producerName := fmt.Sprintf("sdk_go_producer_%d", suffix)
	load := HTTPNode("load", StrategyAnyNode, HTTPNodeSettings{URL: ep.url + "/load", Method: "POST", MaxRetries: Count(0), TimeoutMs: 30000})
	load.Outlets = []string{asset.ID}
	producer, err := n1.Automation().Create(ctx, CreateAutomationRequest{Name: producerName, TriggerType: "manual", IsEnabled: true,
		DAGConfig: DAGConfig{DAGID: producerName, Name: producerName, Nodes: []DAGNode{load}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = n1.do(context.Background(), "DELETE", "/apps/automation/api/automations/"+producer.ID, nil, nil)
	})
	run, err := n2.Automation().Trigger(ctx, producer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := n1.Automation().WaitForRun(ctx, run.ID, WaitOpts{Timeout: 2 * time.Minute}); err != nil || got.Status != "completed" {
		t.Fatalf("the producer's run: %+v %v", got, err)
	}
	events, err := n2.Automation().ListAssetEvents(ctx, asset.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].RunID != run.ID || events[0].TaskID != "load" || events[1].ID != first.ID || events[1].IdempotencyKey != key {
		t.Fatalf("the asset's events %+v, want the producer's then the keyed one", events)
	}
	var data struct {
		Rows int `json:"rows"`
	}
	if err := json.Unmarshal(events[1].Data, &data); err != nil || data.Rows != 1200 {
		t.Fatalf("the keyed event's data %s", events[1].Data)
	}
	awaitSignal(t, ep.calls, "the consumer's call for the producer's update")

	detail, err := n2.Automation().GetAsset(ctx, asset.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Producers) != 1 || detail.Producers[0].ID != producer.ID || len(detail.Consumers) != 1 || detail.Consumers[0].ID != consumer.ID {
		t.Fatalf("the asset's producers %+v and consumers %+v", detail.Producers, detail.Consumers)
	}
	if err := n1.Automation().DeleteAsset(ctx, asset.ID); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("deleting an asset in use: %v, want 409", err)
	}
	list, err := n2.Automation().ListAssets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range list {
		found = found || a.ID == asset.ID
	}
	if !found {
		t.Fatalf("ListAssets does not list %s", asset.ID)
	}
}
