package client

import (
	"fmt"
	"regexp"
	"slices"
)

// Dynamic task mapping (Airflow's expand()) and priority weight rules, as
// core's automation app runs them: a task MappedOver "{{fetch.response.items}}"
// becomes one instance per item of that list in its upstream's output, each
// with {{map.index}} and {{map.item}}; a task after it reads the list of
// their outputs. An instance is named task[index] (AutomationTask.Key), and
// marked or cleared alone with a MapIndex.

// Expand is what a mapped task maps over: one template naming a direct
// upstream and a path into its output.
type Expand struct {
	Over string `json:"over"`
}

// The weight rules (Airflow's): the weight a task waits for its pool with
// is its PriorityWeight plus every later task's (downstream, core's
// default), every earlier task's (upstream), or its own (absolute).
const (
	WeightRuleDownstream = "downstream"
	WeightRuleUpstream   = "upstream"
	WeightRuleAbsolute   = "absolute"
)

var overPattern = regexp.MustCompile(`^\{\{(\w+)((?:\.\w+)*)\}\}$`)

var mapRefPattern = regexp.MustCompile(`\{\{map\.(\w+)`)

// MappedOver is n mapped over the list over names, "{{fetch.response.items}}":
// fetch must be one of its dependencies.
func (n DAGNode) MappedOver(over string) DAGNode {
	n.Expand = &Expand{Over: over}
	return n
}

// WeighedBy is n waiting with the weight rule says (WeightRuleDownstream,
// WeightRuleUpstream or WeightRuleAbsolute).
func (n DAGNode) WeighedBy(rule string) DAGNode {
	n.WeightRule = rule
	return n
}

// validateMapping checks n's mapping and weight rule as core does.
func (n DAGNode) validateMapping() error {
	if !oneOf(n.WeightRule, "", WeightRuleDownstream, WeightRuleUpstream, WeightRuleAbsolute) {
		return fmt.Errorf("weight_rule must be %s, %s or %s; got %q", WeightRuleDownstream, WeightRuleUpstream, WeightRuleAbsolute, n.WeightRule)
	}
	refs := mapRefPattern.FindAllStringSubmatch(string(n.Metadata), -1)
	if n.Expand == nil {
		if len(refs) > 0 {
			return fmt.Errorf("reads {{map.%s}} but is not mapped (MappedOver)", refs[0][1])
		}
		return nil
	}
	m := overPattern.FindStringSubmatch(n.Expand.Over)
	if m == nil {
		return fmt.Errorf("expand.over must be one template naming an upstream and a path into its output, as {{fetch.items}}; got %q", n.Expand.Over)
	}
	if !slices.Contains(n.Dependencies, m[1]) {
		return fmt.Errorf("expand.over reads %s, which is not a direct upstream of it (list it in its dependencies)", m[1])
	}
	if n.NodeType == NodeTypeBranch || n.NodeType == NodeTypeSensor {
		return fmt.Errorf("a %s cannot be mapped", n.NodeType)
	}
	if len(n.TeardownFor) > 0 {
		return fmt.Errorf("a teardown cannot be mapped")
	}
	for _, r := range refs {
		if r[1] != "index" && r[1] != "item" {
			return fmt.Errorf("{{map.%s}} is no map field; a mapped task reads {{map.index}} and {{map.item}}", r[1])
		}
	}
	return nil
}

// Key names the task try's task in its run: its node ID, or node[index]
// for a mapped instance.
func (t AutomationTask) Key() string {
	if t.MapIndex < 0 {
		return t.NodeID
	}
	return fmt.Sprintf("%s[%d]", t.NodeID, t.MapIndex)
}

// Instance is a MapIndex naming instance i of a mapped task.
func Instance(i int) *int { return &i }
