package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

type AutomationClient struct {
	client *Client
}

func (c *Client) Automation() *AutomationClient {
	return &AutomationClient{client: c}
}

type AutomationRun struct {
	ID           string `json:"id"`
	AutomationID string `json:"automation_id"`
	Status       string `json:"status"`
	TriggeredBy  string `json:"triggered_by"`
	// OwnerID is whom the run acts as: its automation's owner when it was
	// made, whoever started it.
	OwnerID     string     `json:"owner_id,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	DurationMs  int64      `json:"duration_ms,omitempty"`
	Error       string     `json:"error,omitempty"`
	// Result is the run's result, any JSON value; nil when it has none.
	Result json.RawMessage `json:"result,omitempty"`
	// CompletionChannel is the automations cache channel core hints this
	// run's end on, once and best-effort: its owner's own channel, which
	// only they read. WaitForRun does not depend on the hint.
	CompletionChannel string `json:"completion_channel,omitempty"`
	// TryNumber counts the run's tries (a rerun or a clear of a finished run
	// is its next); LogicalTime is the slot or moment it stands for.
	TryNumber   int        `json:"try_number,omitempty"`
	LogicalTime *time.Time `json:"logical_time,omitempty"`
	// EventData is the data of the event that started the run, for a run
	// its webhook started the request (a WebhookPayload), or, for any other
	// run, its params resolved (the defaults with its conf over them).
	EventData json.RawMessage `json:"event_data,omitempty"`
	// Steps are every try of every task, as GetRun reads them.
	Steps []AutomationTask `json:"steps,omitempty"`
	// VersionID is the automation's version the run runs for its whole life
	// (Version its number, as GetRun reads it); empty for a run made before
	// versions, which runs the latest.
	VersionID string `json:"version_id,omitempty"`
	Version   int    `json:"version,omitempty"`
	// Parent is the task try whose run_automation started the run; nil for
	// any other run.
	Parent *RunParent `json:"parent,omitempty"`
}

type Automation struct {
	ID string `json:"id"`
	// JobKey is the key a job was declared under (its app's cron.json or
	// events.json); empty for a person's own automation. Trigger takes it
	// in place of the ID.
	JobKey string `json:"job_key,omitempty"`
	// AppID is the app whose cron.json or events.json declared the job, by
	// its internal ID, core's own apps too; empty for a person's own
	// automation. App is that app's name when it registered the job, for
	// display.
	AppID       string `json:"app_id,omitempty"`
	App         string `json:"app,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	TriggerType string `json:"trigger_type,omitempty"`
	IsEnabled   bool   `json:"is_enabled,omitempty"`
	// NodeID is the node a local_only automation runs on.
	NodeID string `json:"node_id,omitempty"`
	// InactiveSince is when the job's app stopped listing it, nil while it
	// lists it: an inactive job keeps its runs and does not run until its
	// app lists it again or an admin deletes it.
	InactiveSince *time.Time `json:"inactive_since,omitempty"`
	// Version is its current version (VersionID its ID): what a run created
	// now runs (Versions).
	Version   int    `json:"version,omitempty"`
	VersionID string `json:"version_id,omitempty"`
	// OwnerID is its owner; Access is the caller's level on it (read,
	// write or admin) where core answers it: Get, ListShared.
	OwnerID string `json:"owner_id,omitempty"`
	Access  string `json:"access,omitempty"`
	// AdminControl is set when the caller's level is an admin of the
	// cluster's on another person's automation: what they open and change
	// is recorded in the audit log and its owner told (Get).
	AdminControl bool `json:"admin_control,omitempty"`
	// Owner is who owns it, as ListEveryones answers it.
	Owner *AutomationOwner `json:"owner,omitempty"`
}

// The states an automation's owner is in (AutomationOwner.State).
const (
	OwnerActive   = "active"
	OwnerDisabled = "disabled"
	OwnerGone     = "gone"
)

// AutomationOwner is an automation's owner as ListEveryones answers it:
// their ID, name and email while they are a person of the cluster, and
// their state: OwnerActive, OwnerDisabled (an admin disabled them; their
// automations do not run) or OwnerGone (no such person any more).
type AutomationOwner struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
	State string `json:"state"`
}

func (a *AutomationClient) List(ctx context.Context) ([]Automation, error) {
	var resp struct {
		Automations []Automation `json:"automations"`
	}
	if err := a.client.do(ctx, "GET", "/apps/automation/api/automations", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Automations, nil
}

// Create stores the automation req describes (or replaces the caller's
// automation of that name), after checking it as core will (Validate).
func (a *AutomationClient) Create(ctx context.Context, req CreateAutomationRequest) (*Automation, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	var out Automation
	if err := a.client.do(ctx, "POST", "/apps/automation/api/automations", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Trigger runs the automation automationID names now: its ID, or, for a
// job an app declared, the key it was declared under. Its params take
// their defaults.
func (a *AutomationClient) Trigger(ctx context.Context, automationID string) (*AutomationRun, error) {
	return a.TriggerWithOptions(ctx, automationID, TriggerOptions{})
}

// TriggerOptions are what a run asked for by hand is given. Conf sets some
// of the automation's params (a JSON object: a struct of yours, or
// json.RawMessage); core checks it against them and refuses it (a 400
// *APIError naming what is wrong) or stores the params with their defaults
// under it, as the run's EventData. IdempotencyKey names the run: the same
// trigger sent again makes no second run and returns the run the key made;
// the key with another conf is a 409 *APIError. TriggerInfo says why.
type TriggerOptions struct {
	Conf           any
	IdempotencyKey string
	TriggerInfo    string
}

// triggerRequest is a trigger's body.
type triggerRequest struct {
	TriggerInfo string `json:"trigger_info,omitempty"`
	Conf        any    `json:"conf,omitempty"`
}

// TriggerWithOptions runs the automation automationID names now with opts.
func (a *AutomationClient) TriggerWithOptions(ctx context.Context, automationID string, opts TriggerOptions) (*AutomationRun, error) {
	var header http.Header
	if opts.IdempotencyKey != "" {
		header = http.Header{IdempotencyKeyHeader: {opts.IdempotencyKey}}
	}
	var body any
	if opts.Conf != nil || opts.TriggerInfo != "" {
		body = triggerRequest{TriggerInfo: opts.TriggerInfo, Conf: opts.Conf}
	}
	var run AutomationRun
	err := a.client.doWithHeader(ctx, "POST", fmt.Sprintf("/apps/automation/api/automations/%s/trigger", url.PathEscape(automationID)), header, body, &run)
	if err != nil {
		return nil, err
	}
	return &run, nil
}

func (a *AutomationClient) GetRun(ctx context.Context, runID string) (*AutomationRun, error) {
	var run AutomationRun
	err := a.client.do(ctx, "GET", fmt.Sprintf("/apps/automation/api/runs/%s", runID), nil, &run)
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// runOutcome is what a run's completion carries.
type runOutcome struct {
	Status         string          `json:"status"`
	Result         json.RawMessage `json:"result,omitempty"`
	Error          string          `json:"error"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
}

// IdempotencyKeyHeader names one write across all its attempts. On a write
// to core (WithIdempotencyKey), core applies it at most once: the same write
// sent again is answered with its first answer (Idempotent-Replayed: true),
// 409 while the first still runs, 422 for the key with another write; a key
// is kept for core.idempotency.ttl (24h). On core's call to an app it names
// the try core calls for: "<run>/<task>/<try>", the same on every attempt
// of that call.
const IdempotencyKeyHeader = "Idempotency-Key"

// AsyncCall is the automation call an app answers asynchronously: its run,
// and the Idempotency-Key naming the task's try, when core sent one.
type AsyncCall struct {
	RunID          string
	IdempotencyKey string
}

// AsyncCallFrom is the automation call r is, from its headers; RunID is
// empty when r is not one.
func AsyncCallFrom(r *http.Request) AsyncCall {
	return AsyncCall{RunID: r.Header.Get(AutomationRunIDHeader), IdempotencyKey: r.Header.Get(IdempotencyKeyHeader)}
}

// PublishResult completes run runID with status ("completed" when empty,
// "failed", or CompletionSkipped to skip the task the call was),
// the work's encoded result (any JSON value: object, list, string, number;
// nil for none) and, for a failure, its error. It names no try: prefer
// Complete with the AsyncCall, which core restricts to the try it called.
func (a *AutomationClient) PublishResult(ctx context.Context, runID string, status string, result json.RawMessage, errMsg string) error {
	return a.Complete(ctx, AsyncCall{RunID: runID}, status, result, errMsg)
}

// Complete completes call as PublishResult does, echoing its
// Idempotency-Key, so core ends that try and refuses the completion (409)
// once the try no longer waits for it: a zombie's late result is not
// recorded.
func (a *AutomationClient) Complete(ctx context.Context, call AsyncCall, status string, result json.RawMessage, errMsg string) error {
	if status == "" {
		status = "completed"
	}
	return a.client.do(ctx, "POST", "/apps/automation/api/runs/"+url.PathEscape(call.RunID)+"/complete",
		runOutcome{Status: status, Result: result, Error: errMsg, IdempotencyKey: call.IdempotencyKey}, nil)
}

// WaitOpts bounds WaitForRun.
type WaitOpts struct {
	// Timeout is how long to wait for the run; an hour when zero.
	Timeout time.Duration
}

// runWaitHold is how long core holds one wait for a run before answering
// that it has not finished: under core's 30 s write timeout, which would
// cut a longer one.
const runWaitHold = 25 * time.Second

// runWait is core's answer to GET /runs/{id}/wait: the run as core last
// read it, and whether it has finished (completed or failed).
type runWait struct {
	Finished bool          `json:"finished"`
	Run      AutomationRun `json:"run"`
}

// WaitForRun returns the run once it has finished, without polling it.
//
// It asks core's wait for the run, a long poll any node answers from the
// committed run: at once when the run has finished, else as soon as a
// commit ends it, or after core's hold that it has not, when it asks
// again. It depends on nothing being published: a node that records the
// run's end and dies before telling anyone still leaves the end committed.
// A core that cannot answer yet (503, or its process not there) is waited
// for (WaitReady) and asked again; a ready node's 503 (its store cannot take
// the call now) after its Retry-After, within the timeout. A run that does
// not exist, or is not the caller's, is core's answer as an *APIError.
func (a *AutomationClient) WaitForRun(ctx context.Context, runID string, opts ...WaitOpts) (*AutomationRun, error) {
	timeout := time.Hour
	if len(opts) > 0 && opts[0].Timeout > 0 {
		timeout = opts[0].Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		hold := runWaitHold
		if deadline, ok := ctx.Deadline(); ok {
			hold = min(hold, time.Until(deadline))
		}
		if hold <= 0 {
			return nil, fmt.Errorf("wait for run %s: %w", runID, context.DeadlineExceeded)
		}
		var ans runWait
		path := "/apps/automation/api/runs/" + url.PathEscape(runID) + "/wait?" + url.Values{"timeout": {hold.String()}}.Encode()
		err := a.client.do(ctx, http.MethodGet, path, nil, &ans)
		switch {
		case err == nil && ans.Finished:
			return &ans.Run, nil
		case err == nil:
		case ctx.Err() != nil:
			return nil, fmt.Errorf("wait for run %s: %w", runID, ctx.Err())
		case notReady(err):
			if err := a.client.waitToAskAgain(ctx, err); err != nil {
				return nil, fmt.Errorf("wait for run %s: %w", runID, err)
			}
		default:
			return nil, err
		}
	}
}
