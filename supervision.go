package client

import (
	"context"
	"net/http"
	"time"
)

// ReadinessChange is one change of an app instance's readiness, with why.
type ReadinessChange struct {
	At     time.Time `json:"at"`
	Ready  bool      `json:"ready"`
	Reason string    `json:"reason"`
}

// AppInstanceHealth is one node's instance of an app as core supervises
// it: whether requests go to it, since when, and why not.
type AppInstanceHealth struct {
	App          string            `json:"app"`
	NodeID       string            `json:"node_id"`
	Ready        bool              `json:"ready"`
	Since        time.Time         `json:"since"`
	Reason       string            `json:"reason,omitempty"`
	FailedChecks int               `json:"failed_checks"`
	FailedCalls  int               `json:"failed_calls"`
	History      []ReadinessChange `json:"history"`
}

// NodeSupervision is one node's app instances, as that node checks them;
// Error says why a node did not answer.
type NodeSupervision struct {
	NodeID    string              `json:"node_id"`
	Version   uint64              `json:"version"`
	Instances []AppInstanceHealth `json:"instances"`
	Error     string              `json:"error,omitempty"`
}

// Supervision is every node's app instances.
type Supervision struct {
	Nodes []NodeSupervision `json:"nodes"`
}

// Supervision reads whether each node's app instances are ready
// (GET /api/system/supervision): each node checks its own, and the node
// asked gathers them.
func (c *Client) Supervision(ctx context.Context) (*Supervision, error) {
	var out Supervision
	if err := c.do(ctx, http.MethodGet, "/api/system/supervision", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
