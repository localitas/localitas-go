package client

import (
	"context"
	"encoding/json"
	"net/url"
	"time"
)

// What a backfill does with a slot that has a run (Airflow's
// reprocess_behavior): leave it, run it again when it failed, or run it again
// whenever it ended.
const (
	BackfillReprocessNone      = "none"
	BackfillReprocessFailed    = "failed"
	BackfillReprocessCompleted = "completed"
)

// BackfillRequest asks core to backfill a range of a periodic automation's
// schedule: every slot from From to To (both included; To not in the
// future) that has no run gets one, as the scheduler would have made it.
// Reprocess runs again the failed runs of the range, or every one that
// ended. MaxActiveRuns bounds how many of its runs run at once, beside the
// automation's own max_active_runs (nil: core's default, 10; 0: no bound of
// its own); Reverse runs the newest slot first. Conf sets some of the
// automation's params for every run of the backfill (Airflow's
// dag_run_conf), checked against them as a trigger's conf is (a 400
// *APIError naming what is wrong): any value that marshals to a JSON
// object. Each run the backfill makes and each run it reprocesses stores
// them; with no Conf its new runs take the defaults and the runs it
// reprocesses keep their own.
type BackfillRequest struct {
	From          time.Time `json:"from"`
	To            time.Time `json:"to"`
	Reprocess     string    `json:"reprocess,omitempty"`
	MaxActiveRuns *int      `json:"max_active_runs,omitempty"`
	Reverse       bool      `json:"reverse,omitempty"`
	Conf          any       `json:"conf,omitempty"`
}

// Backfill is a backfill as core keeps it. State is running, paused,
// cancelled or completed.
type Backfill struct {
	ID            string            `json:"id"`
	AutomationID  string            `json:"automation_id"`
	OwnerID       string            `json:"owner_id"`
	From          time.Time         `json:"from"`
	To            time.Time         `json:"to"`
	Reprocess     string            `json:"reprocess"`
	MaxActiveRuns int               `json:"max_active_runs"`
	Reverse       bool              `json:"reverse"`
	Conf          json.RawMessage   `json:"conf,omitempty"`
	Paused        bool              `json:"is_paused"`
	CreatedBy     string            `json:"created_by"`
	CreatedAt     time.Time         `json:"created_at"`
	CancelledAt   *time.Time        `json:"cancelled_at,omitempty"`
	CompletedAt   *time.Time        `json:"completed_at,omitempty"`
	State         string            `json:"state"`
	Progress      *BackfillProgress `json:"progress,omitempty"`
}

// BackfillProgress is how far a backfill is: the slots of its range, the
// runs it has (made, or reprocessed) by status, those done (completed or
// failed), and the slots it left to the run they had.
type BackfillProgress struct {
	Slots     int `json:"slots"`
	Made      int `json:"made"`
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Done      int `json:"done"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Skipped   int `json:"skipped"`
}

// CreateBackfill backfills a range of automationID's schedule (by ID, or an
// app job's key), through any node. A range that is not one, or has more
// slots than core takes (core.apps.automation.backfill_max_slots), is
// refused (400); so is a second backfill while one of the automation's is
// open (409).
func (a *AutomationClient) CreateBackfill(ctx context.Context, automationID string, req BackfillRequest) (*Backfill, error) {
	var b Backfill
	if err := a.client.do(ctx, "POST", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/backfills", req, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// The actions of a backfill dry run's slot: a new run, or a run its
// reprocess runs again.
const (
	BackfillDryRunCreate    = "create"
	BackfillDryRunReprocess = "reprocess"
)

// BackfillDryRunSlot is one slot a backfill would act on: its logical time,
// the node its run belongs to (a job every node runs), and Action; RunID is
// the run a reprocess would run again.
type BackfillDryRunSlot struct {
	LogicalTime time.Time `json:"logical_time"`
	Node        string    `json:"node,omitempty"`
	Action      string    `json:"action"`
	RunID       string    `json:"run_id,omitempty"`
}

// BackfillDryRun is what a backfill would do (Airflow's backfill dry run):
// Slots in the order its runs would be made, Total of them, and Skipped,
// the runs of its range it would leave as they are.
type BackfillDryRun struct {
	AutomationID string               `json:"automation_id"`
	From         time.Time            `json:"from"`
	To           time.Time            `json:"to"`
	Reprocess    string               `json:"reprocess"`
	Reverse      bool                 `json:"reverse"`
	Slots        []BackfillDryRunSlot `json:"slots"`
	Total        int                  `json:"total"`
	Skipped      int                  `json:"skipped"`
}

// DryRunBackfill says what CreateBackfill would do with req, making
// nothing; it refuses what a backfill refuses (but a backfill already open).
func (a *AutomationClient) DryRunBackfill(ctx context.Context, automationID string, req BackfillRequest) (*BackfillDryRun, error) {
	var d BackfillDryRun
	if err := a.client.do(ctx, "POST", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/backfills/dry_run", req, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// ListBackfills lists automationID's newest backfills, with their progress.
func (a *AutomationClient) ListBackfills(ctx context.Context, automationID string) ([]Backfill, error) {
	var out []Backfill
	if err := a.client.do(ctx, "GET", "/apps/automation/api/automations/"+url.PathEscape(automationID)+"/backfills", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetBackfill reads a backfill and its progress.
func (a *AutomationClient) GetBackfill(ctx context.Context, id string) (*Backfill, error) {
	return a.backfillCall(ctx, "GET", id, "")
}

// CancelBackfill cancels a backfill: no run of it starts after; each not
// started ends, marked failed; each started finishes. One completed is
// refused (409).
func (a *AutomationClient) CancelBackfill(ctx context.Context, id string) (*Backfill, error) {
	return a.backfillCall(ctx, "POST", id, "/cancel")
}

// PauseBackfill pauses a backfill: no run of it starts until it is
// unpaused; its runs started finish.
func (a *AutomationClient) PauseBackfill(ctx context.Context, id string) (*Backfill, error) {
	return a.backfillCall(ctx, "POST", id, "/pause")
}

// UnpauseBackfill lets a paused backfill's runs start again.
func (a *AutomationClient) UnpauseBackfill(ctx context.Context, id string) (*Backfill, error) {
	return a.backfillCall(ctx, "POST", id, "/unpause")
}

func (a *AutomationClient) backfillCall(ctx context.Context, method, id, action string) (*Backfill, error) {
	var b Backfill
	if err := a.client.do(ctx, method, "/apps/automation/api/backfills/"+url.PathEscape(id)+action, nil, &b); err != nil {
		return nil, err
	}
	return &b, nil
}
