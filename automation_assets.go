package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"
)

// Asset is a piece of the caller's data that automations run on (Airflow's
// assets): a task naming it in its DAG node's outlets updates it when it
// succeeds, a producer updates it with EmitAssetEvent, and a file or folder
// asset (Kind AssetKindFile or AssetKindFolder, RefID the managed file or
// folder's ID) is updated by each write of the file, or of a file under the
// folder. An automation of trigger_type asset runs on its updates.
type Asset struct {
	ID        string    `json:"id"`
	OwnerID   string    `json:"owner_id"`
	Name      string    `json:"name"`
	URI       string    `json:"uri,omitempty"`
	Kind      string    `json:"kind"`
	RefID     string    `json:"ref_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// The kinds of asset.
const (
	AssetKindData   = "data"
	AssetKindFile   = "file"
	AssetKindFolder = "folder"
)

// AssetEvent is one update of an asset: a task's (RunID, TaskID,
// TryNumber), or a producer's or a file write's (IdempotencyKey). Data is
// its extra, a JSON object. IDs follow the order the cluster recorded them.
type AssetEvent struct {
	ID             int64           `json:"id"`
	AssetID        string          `json:"asset_id"`
	RunID          string          `json:"run_id,omitempty"`
	TaskID         string          `json:"task_id,omitempty"`
	TryNumber      int             `json:"try_number,omitempty"`
	Data           json.RawMessage `json:"data"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	At             int64           `json:"at"`
}

// AssetUser is an automation producing or consuming an asset; Tasks are
// a producer's tasks naming it.
type AssetUser struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Tasks []string `json:"tasks,omitempty"`
}

// AssetDetail is an asset with its producers and consumers.
type AssetDetail struct {
	Asset
	Producers []AssetUser `json:"producers"`
	Consumers []AssetUser `json:"consumers"`
}

// NewAsset is an asset to create: Kind is AssetKindData when empty.
type NewAsset struct {
	Name  string `json:"name"`
	URI   string `json:"uri,omitempty"`
	Kind  string `json:"kind,omitempty"`
	RefID string `json:"ref_id,omitempty"`
}

// TriggerAsset is the trigger type of an automation that runs on its
// assets' updates (TriggerConfig.Asset).
const TriggerAsset = "asset"

// AssetCondition is an asset trigger's condition: an asset by ID, or all
// (every one updated) or any (one updated) of conditions.
type AssetCondition struct {
	Asset string
	All   []AssetCondition
	Any   []AssetCondition
}

type assetConditionJSON struct {
	All []AssetCondition `json:"all,omitempty"`
	Any []AssetCondition `json:"any,omitempty"`
}

// MarshalJSON writes an asset as its ID, a condition as {"all"|"any": [...]}.
func (c AssetCondition) MarshalJSON() ([]byte, error) {
	if c.Asset != "" {
		return json.Marshal(c.Asset)
	}
	return json.Marshal(assetConditionJSON{All: c.All, Any: c.Any})
}

// UnmarshalJSON reads an asset ID or {"all"|"any": [...]}.
func (c *AssetCondition) UnmarshalJSON(b []byte) error {
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '"' {
		*c = AssetCondition{}
		return json.Unmarshal(t, &c.Asset)
	}
	var o assetConditionJSON
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	*c = AssetCondition{All: o.All, Any: o.Any}
	return nil
}

// Assets are the conditions of each of ids.
func Assets(ids ...string) []AssetCondition {
	out := make([]AssetCondition, len(ids))
	for i, id := range ids {
		out[i] = AssetCondition{Asset: id}
	}
	return out
}

// AssetTrigger runs an automation once All of its conditions hold (every
// asset updated since its last run) or Any does. Batch says whether a run
// takes every pending event (true) or each event runs once (false); unset,
// a run per event when one asset updated alone is enough, else batched.
type AssetTrigger struct {
	All   []AssetCondition `json:"all,omitempty"`
	Any   []AssetCondition `json:"any,omitempty"`
	Batch *bool            `json:"batch,omitempty"`
}

func assetPath(id string) string { return "/apps/automation/api/assets/" + url.PathEscape(id) }

// ListAssets lists the caller's assets.
func (a *AutomationClient) ListAssets(ctx context.Context) ([]Asset, error) {
	var resp struct {
		Assets []Asset `json:"assets"`
	}
	if err := a.client.do(ctx, "GET", "/apps/automation/api/assets", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Assets, nil
}

// CreateAsset creates the caller's asset; a name the caller has is 409.
func (a *AutomationClient) CreateAsset(ctx context.Context, asset NewAsset) (*Asset, error) {
	var out Asset
	if err := a.client.do(ctx, "POST", "/apps/automation/api/assets", asset, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAsset returns the caller's asset id with its producers and consumers.
func (a *AutomationClient) GetAsset(ctx context.Context, id string) (*AssetDetail, error) {
	var out AssetDetail
	if err := a.client.do(ctx, "GET", assetPath(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAsset deletes the caller's asset id and its events; one an
// automation still produces or consumes is refused (409).
func (a *AutomationClient) DeleteAsset(ctx context.Context, id string) error {
	return a.client.do(ctx, "DELETE", assetPath(id), nil, nil)
}

// EmitAssetEvent records an update of the caller's asset id with data (a
// JSON object, nil for none), keyed by idempotencyKey when not empty: the
// same key again returns the event it made, the key with other data is
// refused (409). Automations on the asset run on it.
func (a *AutomationClient) EmitAssetEvent(ctx context.Context, id string, data any, idempotencyKey string) (*AssetEvent, error) {
	body := struct {
		Data any `json:"data,omitempty"`
	}{data}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var headers []string
	if idempotencyKey != "" {
		headers = []string{IdempotencyKeyHeader, idempotencyKey}
	}
	ctx, cancel := bounded(ctx)
	defer cancel()
	var out AssetEvent
	if err := a.client.sendWith(ctx, "POST", assetPath(id)+"/events", "application/json", bytes.NewReader(b), &out, headers); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListAssetEvents lists asset id's events, newest first: at most limit
// (core's default when zero), before the event before (from the newest
// when zero).
func (a *AutomationClient) ListAssetEvents(ctx context.Context, id string, before int64, limit int) ([]AssetEvent, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", fmt.Sprint(limit))
	}
	if before > 0 {
		q.Set("before", fmt.Sprint(before))
	}
	path := assetPath(id) + "/events"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var resp struct {
		Events []AssetEvent `json:"events"`
	}
	if err := a.client.do(ctx, "GET", path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Events, nil
}
