package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"
)

// AutomationVersion is one saved state of an automation's DAG and trigger:
// each create or edit that changed either made the next one (Version 1, 2,
// …), and a run runs the version it was created on for its whole life.
// DAGConfig and TriggerConfig are set when one version is read (Version),
// as core stores them; Runs counts the runs that run it, in a listing.
type AutomationVersion struct {
	ID            string          `json:"id"`
	AutomationID  string          `json:"automation_id"`
	Version       int             `json:"version"`
	CreatedBy     string          `json:"created_by"`
	CreatedAt     time.Time       `json:"created_at"`
	Runs          int             `json:"runs"`
	DAGConfig     json.RawMessage `json:"dag_config,omitempty"`
	TriggerConfig json.RawMessage `json:"trigger_config,omitempty"`
}

// AutomationVersions is an automation's versions, newest first, and the
// version runs created now run.
type AutomationVersions struct {
	Current  int                 `json:"current"`
	Versions []AutomationVersion `json:"versions"`
}

// VersionFieldChange is one field changed between two versions, its value
// before and after as JSON ("" where it is absent); Execution says whether
// it changes what a run does.
type VersionFieldChange struct {
	Path      string `json:"path"`
	Before    string `json:"before,omitempty"`
	After     string `json:"after,omitempty"`
	Execution bool   `json:"execution"`
}

// VersionNodeChange is one node's changed fields.
type VersionNodeChange struct {
	NodeID string               `json:"node_id"`
	Fields []VersionFieldChange `json:"fields"`
}

// VersionDiff is what changed from version From to version To: the DAG's
// own fields, its nodes added, removed and changed, and the trigger's
// fields. Same says the two run the same.
type VersionDiff struct {
	AutomationID string               `json:"automation_id"`
	From         int                  `json:"from"`
	To           int                  `json:"to"`
	DAG          []VersionFieldChange `json:"dag"`
	NodesAdded   []string             `json:"nodes_added"`
	NodesRemoved []string             `json:"nodes_removed"`
	NodesChanged []VersionNodeChange  `json:"nodes_changed"`
	Trigger      []VersionFieldChange `json:"trigger"`
	Same         bool                 `json:"same"`
}

func automationPath(id string) string {
	return "/apps/automation/api/automations/" + url.PathEscape(id)
}

// Versions lists automationID's versions, newest first.
func (a *AutomationClient) Versions(ctx context.Context, automationID string) (*AutomationVersions, error) {
	var out AutomationVersions
	if err := a.client.do(ctx, "GET", automationPath(automationID)+"/versions", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Version reads automationID's version n with its DAG and trigger: the
// code its runs ran.
func (a *AutomationClient) Version(ctx context.Context, automationID string, n int) (*AutomationVersion, error) {
	var out AutomationVersion
	if err := a.client.do(ctx, "GET", fmt.Sprintf("%s/versions/%d", automationPath(automationID), n), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DiffVersions is what changed from automationID's version from to version
// to.
func (a *AutomationClient) DiffVersions(ctx context.Context, automationID string, from, to int) (*VersionDiff, error) {
	var out VersionDiff
	if err := a.client.do(ctx, "GET", fmt.Sprintf("%s/versions/%d/diff/%d", automationPath(automationID), from, to), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Export writes automationID as a YAML document, at version (0: as it is
// now): what Import reads.
func (a *AutomationClient) Export(ctx context.Context, automationID string, version int) ([]byte, error) {
	path := automationPath(automationID) + "/export"
	if version > 0 {
		path += fmt.Sprintf("?version=%d", version)
	}
	ctx, cancel := bounded(ctx)
	defer cancel()
	return a.client.sendRaw(ctx, "GET", path, "", nil, nil)
}

// Import creates the caller's automation from a YAML document as Export
// writes it, or updates the caller's automation of that name (one left
// unchanged gets no new version), and returns it at its current version.
func (a *AutomationClient) Import(ctx context.Context, document []byte) (*Automation, error) {
	ctx, cancel := bounded(ctx)
	defer cancel()
	var out Automation
	if err := a.client.send(ctx, "POST", "/apps/automation/api/automations/import", "application/yaml", bytes.NewReader(document), &out); err != nil {
		return nil, err
	}
	return &out, nil
}
