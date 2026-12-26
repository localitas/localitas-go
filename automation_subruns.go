package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Sub-runs, deadlines and callbacks, as core's automation app takes them
// (docs/design/automation-airflow-plus.md, "Sub-runs" and "Deadlines and
// callbacks").
const (
	// NodeTypeRunAutomation starts a run of another automation of the same
	// owner and, waiting, takes its end as its outcome (RunAutomation).
	NodeTypeRunAutomation = "run_automation"

	// The ends of a run AllowedStates and FailedStates name.
	RunEndCompleted = "completed"
	RunEndFailed    = "failed"

	// What a waited run does when its task's run ends first: marked failed
	// (Temporal's TERMINATE, the default) or left to go on (ABANDON).
	OnParentEndTerminate = "terminate"
	OnParentEndAbandon   = "abandon"

	// A deadline's reference: when the run was made, its logical time, when
	// its first task started.
	DeadlineQueuedAt    = "queued_at"
	DeadlineLogicalTime = "logical_time"
	DeadlineStartedAt   = "started_at"
)

const (
	maxDeadlines        = 10
	maxDeadlineInterval = 30 * 24 * time.Hour
)

// RunAutomation is a run_automation node's settings: the automation whose
// run it starts (AutomationID), its Conf (a JSON object of that
// automation's params; strings may be templates, and one that is a single
// template takes the value it names), and, with Wait, the ends of the run
// that let the task succeed (AllowedStates, default completed) or fail it
// (FailedStates, default failed; an end in neither keeps it waiting), how
// long it waits (Timeout, default 7 days) and OnParentEnd.
type RunAutomation struct {
	AutomationID  string          `json:"automation_id"`
	Conf          json.RawMessage `json:"conf,omitempty"`
	Wait          bool            `json:"wait,omitempty"`
	AllowedStates []string        `json:"allowed_states,omitempty"`
	FailedStates  []string        `json:"failed_states,omitempty"`
	OnParentEnd   string          `json:"on_parent_end,omitempty"`
	Timeout       string          `json:"timeout,omitempty"`
}

// RunAutomationNode is a run_automation node starting what r says.
func RunAutomationNode(id, strategy string, r RunAutomation) DAGNode {
	meta, _ := json.Marshal(r)
	return DAGNode{NodeID: id, NodeType: NodeTypeRunAutomation, ExecutionStrategy: strategy, Metadata: meta}
}

// Waiting is r waiting for the run's end.
func (r RunAutomation) Waiting() RunAutomation {
	r.Wait = true
	return r
}

func (r RunAutomation) validate() error {
	if r.AutomationID == "" {
		return errors.New("a run_automation node needs automation_id")
	}
	if len(r.Conf) > 0 {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(r.Conf, &obj); err != nil {
			return fmt.Errorf("a run_automation node's conf must be a JSON object: %w", err)
		}
	}
	if !r.Wait && (len(r.AllowedStates) > 0 || len(r.FailedStates) > 0 || r.OnParentEnd != "" || r.Timeout != "") {
		return errors.New("allowed_states, failed_states, on_parent_end and timeout are for a run_automation node that waits")
	}
	seen := map[string]string{}
	for name, states := range map[string][]string{"allowed_states": r.AllowedStates, "failed_states": r.FailedStates} {
		for _, s := range states {
			if !oneOf(s, RunEndCompleted, RunEndFailed) {
				return fmt.Errorf("%s names %q: a run ends %s or %s", name, s, RunEndCompleted, RunEndFailed)
			}
			if other, ok := seen[s]; ok {
				return fmt.Errorf("%s names %s, as %s does", name, s, other)
			}
			seen[s] = name
		}
	}
	if !oneOf(r.OnParentEnd, "", OnParentEndTerminate, OnParentEndAbandon) {
		return fmt.Errorf("on_parent_end must be %s or %s, got %q", OnParentEndTerminate, OnParentEndAbandon, r.OnParentEnd)
	}
	return checkDuration("run_automation timeout", r.Timeout, time.Nanosecond, 0)
}

// Deadline is when a run not finished yet is late: Reference plus
// Interval ("30m"). Its miss notifies at Notify ("flash" or "pushover")
// and starts AutomationID, of the same owner; one of them at least.
type Deadline struct {
	Reference    string `json:"reference"`
	Interval     string `json:"interval"`
	Notify       string `json:"notify,omitempty"`
	AutomationID string `json:"automation_id,omitempty"`
}

// Callback starts AutomationID when a run, or one of Tasks' tries, ends
// one way (TriggerConfig.OnFailure, OnSuccess, OnRetry).
type Callback struct {
	AutomationID string   `json:"automation_id"`
	Tasks        []string `json:"tasks,omitempty"`
}

// RunParent is the task try whose run_automation started a run.
type RunParent struct {
	RunID  string `json:"run_id"`
	TaskID string `json:"task_id"`
	Try    int    `json:"try"`
}

func validateDeadlinesAndCallbacks(t TriggerConfig, nodes []DAGNode) error {
	if len(t.Deadlines) > maxDeadlines {
		return fmt.Errorf("an automation has at most %d deadlines, got %d", maxDeadlines, len(t.Deadlines))
	}
	seen := map[string]bool{}
	for i, d := range t.Deadlines {
		if !oneOf(d.Reference, DeadlineQueuedAt, DeadlineLogicalTime, DeadlineStartedAt) {
			return fmt.Errorf("deadline %d: reference must be %s, %s or %s, got %q", i+1, DeadlineQueuedAt, DeadlineLogicalTime, DeadlineStartedAt, d.Reference)
		}
		if d.Interval == "" {
			return fmt.Errorf("deadline %d needs interval", i+1)
		}
		if err := checkDuration(fmt.Sprintf("deadline %d interval", i+1), d.Interval, time.Second, maxDeadlineInterval); err != nil {
			return err
		}
		if !oneOf(d.Notify, "", "none", "flash", "pushover") {
			return fmt.Errorf("deadline %d: notify must be flash or pushover, got %q", i+1, d.Notify)
		}
		if !oneOf(d.Notify, "flash", "pushover") && d.AutomationID == "" {
			return fmt.Errorf("deadline %d does nothing when missed: give it notify or automation_id", i+1)
		}
		key := d.Reference + "+" + d.Interval
		if seen[key] {
			return fmt.Errorf("deadline %d: %s %s is given twice", i+1, d.Reference, d.Interval)
		}
		seen[key] = true
	}
	ids := map[string]bool{}
	for _, n := range nodes {
		ids[n.NodeID] = true
	}
	for kind, c := range map[string]*Callback{"on_failure": t.OnFailure, "on_success": t.OnSuccess, "on_retry": t.OnRetry} {
		if c == nil {
			continue
		}
		if c.AutomationID == "" {
			return fmt.Errorf("%s needs automation_id", kind)
		}
		named := map[string]bool{}
		for _, task := range c.Tasks {
			if !ids[task] {
				return fmt.Errorf("%s names task %s, which the DAG does not have", kind, task)
			}
			if named[task] {
				return fmt.Errorf("%s names task %s twice", kind, task)
			}
			named[task] = true
		}
	}
	return nil
}
