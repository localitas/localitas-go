package client

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// AutomationTask is one try of one task of a run, as core lists a run's
// tries: the task (NodeID, its DAG node), the try's state and number, the
// newest try it may reach, and its error.
type AutomationTask struct {
	ID          string     `json:"id"`
	NodeID      string     `json:"node_id"`
	Status      string     `json:"status"`
	TryNumber   int        `json:"try_number"`
	MaxTries    int        `json:"max_tries"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Error       string     `json:"error,omitempty"`
	ClaimedNode string     `json:"claimed_node,omitempty"`
	// MapIndex is a mapped task instance's index from 0, -1 for any other
	// task (Key names it).
	MapIndex int `json:"map_index"`
}

// The states a run's or a task's mark sets.
const (
	RunStateFailed  = "failed"
	RunStateSuccess = "success"

	TaskStateSuccess = "success"
	TaskStateFailed  = "failed"
	TaskStateSkipped = "skipped"
)

// RerunFrom is where a rerun starts: every task, or the tasks that did not
// succeed and every task after them.
const (
	RerunFromStart  = "start"
	RerunFromFailed = "failed"
)

// ListRuns lists automationID's newest runs, at most limit (core's default
// when zero), after skipping offset.
func (a *AutomationClient) ListRuns(ctx context.Context, automationID string, limit, offset int) ([]AutomationRun, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", fmt.Sprint(limit))
	}
	if offset > 0 {
		q.Set("offset", fmt.Sprint(offset))
	}
	path := "/apps/automation/api/automations/" + url.PathEscape(automationID) + "/runs"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var resp struct {
		Runs []AutomationRun `json:"runs"`
	}
	if err := a.client.do(ctx, "GET", path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Runs, nil
}

// Rerun runs a finished run again as its next try, from RerunFromStart or
// RerunFromFailed. A run still going is refused (409).
func (a *AutomationClient) Rerun(ctx context.Context, runID, from string) (*AutomationRun, error) {
	var run AutomationRun
	body := struct {
		From string `json:"from,omitempty"`
	}{from}
	if err := a.client.do(ctx, "POST", "/apps/automation/api/runs/"+url.PathEscape(runID)+"/rerun", body, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// SetRunState ends a run still going as state (RunStateFailed, to cancel
// it, or RunStateSuccess), for reason: a running task ends in that state
// (its call is given up), a task waiting to start is skipped, and the
// timeline records who did it and why. A finished run is refused (409).
func (a *AutomationClient) SetRunState(ctx context.Context, runID, state, reason string) (*AutomationRun, error) {
	var run AutomationRun
	body := struct {
		State  string `json:"state"`
		Reason string `json:"reason,omitempty"`
	}{state, reason}
	if err := a.client.do(ctx, "POST", "/apps/automation/api/runs/"+url.PathEscape(runID)+"/state", body, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// TaskState is a task's mark: its new state (TaskStateSuccess,
// TaskStateFailed or TaskStateSkipped), whether the tasks after it
// (Downstream) or before it (Upstream) take it too, and why.
type TaskState struct {
	State string `json:"state"`
	// MapIndex marks the one instance of a mapped task (Instance(3)); nil
	// marks every instance.
	MapIndex   *int   `json:"map_index,omitempty"`
	Downstream bool   `json:"downstream,omitempty"`
	Upstream   bool   `json:"upstream,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// SetTaskState marks task of a run as mark says; the run goes on from it,
// or, finished, moves to its new end at the same try. Undoing a success
// while a task after it waits to start is refused (409) unless the
// downstream tasks are marked with it.
func (a *AutomationClient) SetTaskState(ctx context.Context, runID, task string, mark TaskState) (*AutomationRun, error) {
	var run AutomationRun
	path := "/apps/automation/api/runs/" + url.PathEscape(runID) + "/tasks/" + url.PathEscape(task) + "/state"
	if err := a.client.do(ctx, "POST", path, mark, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// ClearTasks is a clear: the tasks (none: every task), with the tasks after
// them (Downstream) or before them (Upstream), only those that failed
// (OnlyFailed), in this run and, with Past or Future, in the automation's
// runs with an earlier or later logical time, within Start and End when
// set; and why. A cleared run keeps the version it ran; RunOnLatest moves
// it onto the automation's current version.
type ClearTasks struct {
	Tasks []string `json:"tasks,omitempty"`
	// MapIndex clears the one instance of the mapped task named alone in
	// Tasks; nil clears every instance (made again from its upstream's list).
	MapIndex    *int       `json:"map_index,omitempty"`
	Downstream  bool       `json:"downstream,omitempty"`
	Upstream    bool       `json:"upstream,omitempty"`
	OnlyFailed  bool       `json:"only_failed,omitempty"`
	Past        bool       `json:"past,omitempty"`
	Future      bool       `json:"future,omitempty"`
	Start       *time.Time `json:"-"`
	End         *time.Time `json:"-"`
	Reason      string     `json:"reason,omitempty"`
	RunOnLatest bool       `json:"run_on_latest,omitempty"`
}

// ClearedRun is what a clear did to one other run of the range.
type ClearedRun struct {
	RunID       string     `json:"run_id"`
	LogicalTime *time.Time `json:"logical_time,omitempty"`
	Cleared     []string   `json:"cleared"`
	Error       string     `json:"error,omitempty"`
}

// ClearResult is a clear's answer: the run as it is now, the tasks cleared
// in it, each other run of the range, and whether the range had more runs
// than one clear takes.
type ClearResult struct {
	Run       AutomationRun `json:"run"`
	Cleared   []string      `json:"cleared"`
	Others    []ClearedRun  `json:"other_runs,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
}

// Clear gives each task req selects its next try, with its retries again:
// a finished run opens as its next try, a run going on runs them as their
// upstreams allow. A task still going is refused (409).
func (a *AutomationClient) Clear(ctx context.Context, runID string, req ClearTasks) (*ClearResult, error) {
	body := struct {
		ClearTasks
		Start string `json:"start,omitempty"`
		End   string `json:"end,omitempty"`
	}{ClearTasks: req}
	if req.Start != nil {
		body.Start = req.Start.UTC().Format(time.RFC3339)
	}
	if req.End != nil {
		body.End = req.End.UTC().Format(time.RFC3339)
	}
	var out ClearResult
	if err := a.client.do(ctx, "POST", "/apps/automation/api/runs/"+url.PathEscape(runID)+"/clear", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
