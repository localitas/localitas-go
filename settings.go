package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// ClusterSetting is a key core declares as a cluster setting: one value
// every node runs it with, replicated through Raft, which wins over each
// node's config-core.yaml until it is reset. Value is the JSON of the
// key's type, field names as in config-core.yaml.
type ClusterSetting struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	// Set is whether the key is a cluster setting now; when it is not,
	// every node runs it from its own file.
	Set            bool            `json:"set"`
	Value          json.RawMessage `json:"value,omitempty"`
	UpdatedBy      string          `json:"updated_by,omitempty"`
	UpdatedByEmail string          `json:"updated_by_email,omitempty"`
	UpdatedAt      *time.Time      `json:"updated_at,omitempty"`
	// Running is the value the node answering runs the key with.
	Running json.RawMessage `json:"running"`
	// Reached answers AwaitClusterSetting: whether the node runs the key
	// with the value asked for.
	Reached *bool `json:"reached,omitempty"`
}

// ClusterSettings is GET /api/cluster/settings.
type ClusterSettings struct {
	Settings []ClusterSetting `json:"settings"`
}

// setClusterSetting is PUT /api/cluster/settings/{key}.
type setClusterSetting struct {
	Value json.RawMessage `json:"value"`
}

func clusterSettingPath(key string) string {
	return "/api/cluster/settings/" + url.PathEscape(key)
}

// ClusterSettings lists every key core declares, each with its setting and
// what the node answering runs.
func (c *Client) ClusterSettings(ctx context.Context) (*ClusterSettings, error) {
	var out ClusterSettings
	if err := c.do(ctx, http.MethodGet, "/api/cluster/settings", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ClusterSetting reads one declared key; 404 for a key core does not
// declare.
func (c *Client) ClusterSetting(ctx context.Context, key string) (*ClusterSetting, error) {
	var out ClusterSetting
	if err := c.do(ctx, http.MethodGet, clusterSettingPath(key), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// settingWaitHold is how long core holds one wait for a setting before
// answering that its node does not run the value yet: under core's 30 s
// write timeout, as a wait for a run.
const settingWaitHold = 25 * time.Second

// AwaitClusterSetting returns key once the node answering runs it with
// running, the JSON of the key's type, without polling: it asks core's long
// poll (GET /api/cluster/settings/{key}?running=&timeout=), which answers as
// soon as the node applies a change that makes it run the value, and asks
// again each time core's hold passes, until the node runs it or ctx ends.
// A set is answered once the cluster committed it; each node runs it once
// it applied it. The value is compared as the node runs it: "1h" is the
// "1h0m0s" it reports. An undeclared key is a 404, a value the key refuses
// a 400. While core is not ready it waits for core as WaitForRun does.
func (c *Client) AwaitClusterSetting(ctx context.Context, key string, running json.RawMessage) (*ClusterSetting, error) {
	for {
		hold := settingWaitHold
		if deadline, ok := ctx.Deadline(); ok {
			hold = min(hold, time.Until(deadline))
		}
		if hold <= 0 {
			return nil, fmt.Errorf("wait for %s to run %s: %w", key, running, context.DeadlineExceeded)
		}
		var out ClusterSetting
		path := clusterSettingPath(key) + "?" + url.Values{"running": {string(running)}, "timeout": {hold.String()}}.Encode()
		err := c.do(ctx, http.MethodGet, path, nil, &out)
		switch {
		case err == nil && out.Reached != nil && *out.Reached:
			return &out, nil
		case err == nil && out.Reached == nil:
			return nil, fmt.Errorf("wait for %s to run %s: core answered no reached: it does not wait for settings", key, running)
		case err == nil:
		case ctx.Err() != nil:
			return nil, fmt.Errorf("wait for %s to run %s: %w", key, running, ctx.Err())
		case notReady(err):
			if err := c.waitToAskAgain(ctx, err); err != nil {
				return nil, fmt.Errorf("wait for %s to run %s: %w", key, running, err)
			}
		default:
			return nil, err
		}
	}
}

// SetClusterSetting makes value, the JSON of the key's type, what every
// node runs key with. Admins only; a key core does not declare, or a
// value its type refuses, is refused (400) and nothing changes.
func (c *Client) SetClusterSetting(ctx context.Context, key string, value json.RawMessage) (*ClusterSetting, error) {
	var out ClusterSetting
	if err := c.do(ctx, http.MethodPut, clusterSettingPath(key), setClusterSetting{Value: value}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ResetClusterSetting removes key's setting: every node runs it from its
// own file again. Admins only.
func (c *Client) ResetClusterSetting(ctx context.Context, key string) (*ClusterSetting, error) {
	var out ClusterSetting
	if err := c.do(ctx, http.MethodDelete, clusterSettingPath(key), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
