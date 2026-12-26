package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Human approval (Airflow 3.1's HITLOperator): an approval task asks its
// assigned users a question and waits, holding no node, for their answer,
// which becomes its output.

// NodeTypeApproval asks people to choose among options and fill a form
// (Approval).
const NodeTypeApproval = "approval"

const maxResponseTimeout = 720 * time.Hour

// Approval is an approval node's question: Subject and Body (templates, as
// a body's), the Options to choose among (Multiple: more than one), Params
// the answer's form, AssignedUsers the user IDs who may answer (none: the
// automation's owner), ResponseTimeout how long it waits (default 7 days)
// and Defaults the options it takes then (none: the task fails).
type Approval struct {
	Subject         string           `json:"subject"`
	Body            string           `json:"body,omitempty"`
	Options         []ApprovalOption `json:"options"`
	Multiple        bool             `json:"multiple,omitempty"`
	Params          map[string]Param `json:"params,omitempty"`
	AssignedUsers   []string         `json:"assigned_users,omitempty"`
	ResponseTimeout string           `json:"response_timeout,omitempty"`
	Defaults        []string         `json:"defaults,omitempty"`
}

// ApprovalOption is one answer and the tasks right after the approval that
// run when it is chosen (nil: it names none; when any option names some,
// the approval branches).
type ApprovalOption struct {
	Label  string   `json:"label"`
	Follow []string `json:"follow"`
}

// Option is the answer label, following follow when any is given.
func Option(label string, follow ...string) ApprovalOption {
	o := ApprovalOption{Label: label}
	if len(follow) > 0 {
		o.Follow = follow
	}
	return o
}

// UnmarshalJSON reads an option written as its label alone or as {label,
// follow}.
func (o *ApprovalOption) UnmarshalJSON(data []byte) error {
	if t := bytes.TrimSpace(data); len(t) > 0 && t[0] == '"' {
		o.Follow = nil
		return json.Unmarshal(t, &o.Label)
	}
	type plain ApprovalOption
	var p plain
	if err := decodeStrict(data, &p); err != nil {
		return fmt.Errorf("an approval option is a label or {label, follow}: %w", err)
	}
	*o = ApprovalOption(p)
	return nil
}

// ApprovalNode is an approval node asking as a says.
func ApprovalNode(id, strategy string, a Approval) DAGNode {
	meta, _ := json.Marshal(a)
	return DAGNode{NodeID: id, NodeType: NodeTypeApproval, ExecutionStrategy: strategy, Metadata: meta}
}

func (a Approval) validate() error {
	if strings.TrimSpace(a.Subject) == "" {
		return errors.New("an approval needs a subject")
	}
	if len(a.Options) == 0 {
		return errors.New("an approval needs options to choose among")
	}
	labels := map[string]bool{}
	for i, o := range a.Options {
		if strings.TrimSpace(o.Label) == "" {
			return fmt.Errorf("approval option %d has no label", i+1)
		}
		if labels[o.Label] {
			return fmt.Errorf("approval option %q is listed twice", o.Label)
		}
		labels[o.Label] = true
	}
	if len(a.Defaults) > 1 && !a.Multiple {
		return errors.New("an approval that is not multiple takes one default")
	}
	for _, d := range a.Defaults {
		if !labels[d] {
			return fmt.Errorf("approval default %q is not one of its options", d)
		}
	}
	seen := map[string]bool{}
	for _, u := range a.AssignedUsers {
		if strings.TrimSpace(u) == "" || seen[u] {
			return fmt.Errorf("an approval's assigned_users are user IDs, each once; got %q", u)
		}
		seen[u] = true
	}
	for name, p := range a.Params {
		if !oneOf(p.Type, ParamString, ParamInteger, ParamNumber, ParamBoolean, ParamArray, ParamObject) {
			return fmt.Errorf("approval param %s: type %q is not one of %s, %s, %s, %s, %s, %s", name, p.Type, ParamString, ParamInteger, ParamNumber, ParamBoolean, ParamArray, ParamObject)
		}
		if len(a.Defaults) > 0 && p.Required && len(p.Default) == 0 {
			return fmt.Errorf("an approval with defaults takes its params' defaults when it times out; param %s is required and has none", name)
		}
	}
	return checkDuration("response_timeout", a.ResponseTimeout, time.Second, maxResponseTimeout)
}

// ApprovalAnswer is an answer to an approval: the options chosen and the
// form's params (a JSON object).
type ApprovalAnswer struct {
	Chosen []string        `json:"chosen"`
	Params json.RawMessage `json:"params,omitempty"`
}

// ApprovalResponse is an answered approval's output: what was chosen, the
// params as filled (defaults included), who answered (none when it timed
// out and took its defaults), when, and the tasks its options follow.
type ApprovalResponse struct {
	Chosen      []string        `json:"chosen"`
	Params      json.RawMessage `json:"params"`
	RespondedBy string          `json:"responded_by"`
	RespondedAt time.Time       `json:"responded_at"`
	TimedOut    bool            `json:"timedout"`
	Follow      []string        `json:"follow"`
}

// ApprovalResult is what an answer did: the approval's try and its output.
type ApprovalResult struct {
	RunID  string           `json:"run_id"`
	TaskID string           `json:"task_id"`
	Try    int              `json:"try"`
	Output ApprovalResponse `json:"output"`
}

// PendingApproval is an approval waiting for your answer.
type PendingApproval struct {
	RunID          string           `json:"run_id"`
	TaskID         string           `json:"task_id"`
	Try            int              `json:"try"`
	AutomationID   string           `json:"automation_id"`
	AutomationName string           `json:"automation_name"`
	Subject        string           `json:"subject"`
	Body           string           `json:"body,omitempty"`
	Options        []ApprovalOption `json:"options"`
	Multiple       bool             `json:"multiple"`
	Params         map[string]Param `json:"params,omitempty"`
	AssignedUsers  []string         `json:"assigned_users"`
	Defaults       []string         `json:"defaults,omitempty"`
	AskedAt        *time.Time       `json:"asked_at,omitempty"`
	Deadline       *time.Time       `json:"deadline,omitempty"`
}

// Respond answers task's approval in runID, through any node. Only a user
// it is assigned to, or the run's owner, may (403); an answer its options
// or form refuse is 400; an approval already answered (the first answer
// wins) or no longer waiting is 409.
func (a *AutomationClient) Respond(ctx context.Context, runID, task string, ans ApprovalAnswer) (*ApprovalResult, error) {
	var out ApprovalResult
	path := "/apps/automation/api/runs/" + url.PathEscape(runID) + "/tasks/" + url.PathEscape(task) + "/respond"
	if err := a.client.do(ctx, "POST", path, ans, &out); err != nil {
		return nil, err
	}
	var compact bytes.Buffer
	if json.Compact(&compact, out.Output.Params) == nil {
		out.Output.Params = compact.Bytes()
	}
	return &out, nil
}

// ListPendingApprovals lists the approvals waiting for your answer, across
// automations, oldest first.
func (a *AutomationClient) ListPendingApprovals(ctx context.Context) ([]PendingApproval, error) {
	var resp struct {
		Approvals []PendingApproval `json:"approvals"`
	}
	if err := a.client.do(ctx, "GET", "/apps/automation/api/approvals", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Approvals, nil
}
