package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	client "github.com/localitas/localitas-go"
)

// approvalsCommand lists the approvals waiting for the caller and answers
// one.
func approvalsCommand(ctx context.Context, a *client.AutomationClient, f controlFlags, out io.Writer) error {
	switch {
	case f.args[0] == "ls" && len(f.args) == 1:
		list, err := a.ListPendingApprovals(ctx)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "Nothing waits for you.")
		}
		for _, p := range list {
			printPendingApproval(out, p)
		}
		return nil
	case f.args[0] == "respond" && len(f.args) == 3:
		if len(f.chosen) == 0 {
			return fmt.Errorf("respond needs --chosen: the option you choose")
		}
		ans := client.ApprovalAnswer{Chosen: f.chosen}
		if f.params != "" {
			ans.Params = json.RawMessage(f.params)
		}
		res, err := a.Respond(ctx, f.args[1], f.args[2], ans)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Answered %s of run %s (try %d): %s", res.TaskID, res.RunID, res.Try, strings.Join(res.Output.Chosen, ", "))
		if len(res.Output.Params) > 0 && string(res.Output.Params) != "{}" {
			fmt.Fprintf(out, " with %s", res.Output.Params)
		}
		fmt.Fprintln(out, ".")
		return nil
	}
	return errAutomationUsage
}

func printPendingApproval(out io.Writer, p client.PendingApproval) {
	labels := make([]string, len(p.Options))
	for i, o := range p.Options {
		labels[i] = o.Label
	}
	choose := "choose one of"
	if p.Multiple {
		choose = "choose any of"
	}
	fmt.Fprintf(out, "%s %s  %s: %s\n", p.RunID, p.TaskID, p.AutomationName, p.Subject)
	if p.Body != "" {
		fmt.Fprintf(out, "  %s\n", p.Body)
	}
	fmt.Fprintf(out, "  %s %s", choose, strings.Join(labels, ", "))
	if len(p.Params) > 0 {
		names := make([]string, 0, len(p.Params))
		for name := range p.Params {
			names = append(names, name)
		}
		sort.Strings(names)
		fmt.Fprintf(out, "; params %s", strings.Join(names, ", "))
	}
	if p.Deadline != nil {
		fmt.Fprintf(out, "; answer by %s", p.Deadline.UTC().Format(time.RFC3339))
		if len(p.Defaults) > 0 {
			fmt.Fprintf(out, ", else %s", strings.Join(p.Defaults, ", "))
		}
	}
	fmt.Fprintln(out)
}
