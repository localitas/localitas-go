package client

import (
	"context"
	"encoding/json"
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
