package client

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// The rest of Airflow's trigger rules, branching, task groups and setup /
// teardown, as core's automation app takes them.
const (
	RuleAllFailed               = "all_failed"
	RuleAllSkipped              = "all_skipped"
	RuleNoneFailedMinOneSuccess = "none_failed_min_one_success"
	RuleNoneSkipped             = "none_skipped"
	RuleAlways                  = "always"

	// NodeTypeBranch chooses which of the tasks right after it run
	// (Branch), calling nothing.
	NodeTypeBranch = "branch"

	// CompletionSkipped, as Complete's status, skips the task the call was
	// (Airflow's AirflowSkipException).
	CompletionSkipped = "skipped"

	// The comparisons of a branch condition.
	BranchEq     = "=="
	BranchNe     = "!="
	BranchLt     = "<"
	BranchGt     = ">"
	BranchIn     = "in"
	BranchExists = "exists"
)

// triggerRules are the rules a task may name.
var triggerRules = []string{RuleAllSuccess, RuleAllFailed, RuleAllDone, RuleAllSkipped, RuleOneSuccess, RuleOneFailed, RuleNoneFailed, RuleNoneFailedMinOneSuccess, RuleNoneSkipped, RuleAlways}

// Group is a task group with what its first tasks wait for (nodes or
// groups) or a tooltip; core writes the dependencies into the tasks when it
// saves the automation. A node joins a group with InGroup.
type Group struct {
	GroupID      string   `json:"group_id"`
	Tooltip      string   `json:"tooltip,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
}

// Branch is a branch node's choice: the first case whose condition holds
// names the tasks right after it to run; none holding, Default does (none:
// every one is skipped).
type Branch struct {
	Cases   []BranchCase `json:"cases"`
	Default []string     `json:"default,omitempty"`
}

// BranchCase follows Follow when When holds.
type BranchCase struct {
	When   BranchCondition `json:"when"`
	Follow []string        `json:"follow"`
}

// BranchCondition compares Value, a template ("{{fetch.response.env}}"),
// to Literal: == and != a string, number or boolean; < and > a number; in a
// list of them; exists takes none.
type BranchCondition struct {
	Value   string          `json:"value"`
	Op      string          `json:"op"`
	Literal json.RawMessage `json:"literal,omitempty"`
}

// When is the condition value op literal; literal is any JSON value
// (encoded here), nil for exists.
func When(value, op string, literal any) BranchCondition {
	c := BranchCondition{Value: value, Op: op}
	if literal != nil {
		c.Literal, _ = json.Marshal(literal)
	}
	return c
}

// BranchNode is a branch node choosing as b says.
func BranchNode(id, strategy string, b Branch) DAGNode {
	meta, _ := json.Marshal(b)
	return DAGNode{NodeID: id, NodeType: NodeTypeBranch, ExecutionStrategy: strategy, Metadata: meta}
}

// InGroup is n shown in task group g ("etl.extract": extract, in etl).
func (n DAGNode) InGroup(g string) DAGNode {
	n.Group = g
	return n
}

// TeardownOf is n as the teardown of setups: it runs once the tasks before
// it are done and a setup succeeded, even after its work failed, and the
// run's state leaves it out unless FailingTheRun.
func (n DAGNode) TeardownOf(setups ...string) DAGNode {
	n.TeardownFor = setups
	return n
}

// FailingTheRun is the teardown n whose failure fails the run.
func (n DAGNode) FailingTheRun() DAGNode {
	n.OnFailureFailRun = true
	return n
}

var templateRef = regexp.MustCompile(`\{\{\w+(\.\w+)*\}\}`)

var groupID = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

func (b Branch) validate() error {
	if len(b.Cases) == 0 {
		return fmt.Errorf("a branch needs at least one case")
	}
	for i, c := range b.Cases {
		if err := c.When.validate(); err != nil {
			return fmt.Errorf("branch case %d: %w", i+1, err)
		}
	}
	return nil
}

func (w BranchCondition) validate() error {
	if !templateRef.MatchString(w.Value) {
		return fmt.Errorf("when.value %q names nothing to read: write a template, e.g. {{fetch.status}}", w.Value)
	}
	var literal any
	if len(w.Literal) > 0 {
		if err := json.Unmarshal(w.Literal, &literal); err != nil {
			return fmt.Errorf("when.literal is not JSON: %w", err)
		}
	}
	scalar := func(v any) bool {
		switch v.(type) {
		case string, float64, bool:
			return true
		}
		return false
	}
	switch w.Op {
	case BranchExists:
		if len(w.Literal) > 0 {
			return fmt.Errorf("when.op exists takes no literal")
		}
	case BranchEq, BranchNe:
		if !scalar(literal) {
			return fmt.Errorf("when.op %s needs a literal string, number or boolean", w.Op)
		}
	case BranchLt, BranchGt:
		if _, ok := literal.(float64); !ok {
			return fmt.Errorf("when.op %s needs a literal number", w.Op)
		}
	case BranchIn:
		list, ok := literal.([]any)
		if !ok || len(list) == 0 {
			return fmt.Errorf("when.op in needs a literal list of strings, numbers or booleans")
		}
		for _, e := range list {
			if !scalar(e) {
				return fmt.Errorf("when.literal's list holds only strings, numbers and booleans")
			}
		}
	default:
		return fmt.Errorf("when.op must be ==, !=, <, >, in or exists, got %q", w.Op)
	}
	return nil
}

// validateAuthoring checks n's group and teardown settings as core does.
func (n DAGNode) validateAuthoring() error {
	if n.Group != "" && !groupID.MatchString(n.Group) {
		return fmt.Errorf("group %q is not a group ID: names of letters, digits, _ and -, nested with dots", n.Group)
	}
	if n.OnFailureFailRun && len(n.TeardownFor) == 0 {
		return fmt.Errorf("on_failure_fail_run is for a teardown (TeardownOf)")
	}
	if len(n.TeardownFor) > 0 && n.TriggerRule != "" {
		return fmt.Errorf("a teardown takes no trigger_rule: it runs once its upstreams are done and a setup succeeded")
	}
	for _, s := range n.TeardownFor {
		if s == n.NodeID {
			return fmt.Errorf("%s tears itself down", n.NodeID)
		}
	}
	return nil
}
