package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	client "github.com/localitas/localitas-go"
)

var errAutomationUsage = errors.New("automation usage")

const automationUsage = `Usage: localitas automation <subcommand>

Subcommands:
  trigger <automation> [--conf JSON] [--idempotency-key KEY] [--reason TEXT]
                                     Run an automation now; --conf sets some of its params ('{"city":"Lyon"}'),
                                     --idempotency-key makes a trigger sent again return the run it made
  runs <automation> [--limit N]      An automation's newest runs (by ID, or an app job's key)
  run <run>                          One run and its tasks' newest tries
  cancel <run> [--reason TEXT]       Mark a run still going failed: its running task stops, the rest is skipped
  mark <run> failed|success [--reason TEXT]
                                     End a run still going in that state
  mark <run> <task> success|failed|skipped [--downstream] [--upstream] [--reason TEXT]
                                     Mark a task (and the tasks after or before it); the run goes on from it
  clear <run> [TASK...] [--downstream] [--upstream] [--only-failed] [--past] [--future] [--reason TEXT]
                                     Run tasks again (every task when none is named), with their retries
  rerun <run> [--from start|failed]  Run a finished run again as its next try
  backfill create <automation> --from TIME --to TIME [--reprocess none|failed|completed] [--max-active-runs N] [--reverse] [--conf JSON]
                                     Run every slot of the schedule in the range (RFC 3339 times) that has no run;
                                     reprocess runs again the failed runs, or every run that ended; --conf sets params
  backfill ls <automation>           An automation's newest backfills and their progress
  backfill show <backfill>           One backfill and its progress
  backfill cancel|pause|unpause <backfill>
                                     Cancel (its runs not started end), pause or unpause a backfill
`

// controlFlags are the flags the automation subcommands take, and the
// arguments left.
type controlFlags struct {
	args                                         []string
	reason, from, conf, key, to, reprocess       string
	limit                                        int
	maxActiveRuns                                *int
	downstream, upstream, onlyFailed, past, futr bool
	reverse                                      bool
}

func parseControlFlags(args []string) (controlFlags, error) {
	var f controlFlags
	for i := 0; i < len(args); i++ {
		a := args[i]
		value := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var err error
		switch a {
		case "--reason":
			f.reason, err = value()
		case "--from":
			f.from, err = value()
		case "--conf":
			if f.conf, err = value(); err == nil && !json.Valid([]byte(f.conf)) {
				err = fmt.Errorf("--conf must be a JSON object, not %q", f.conf)
			}
		case "--idempotency-key":
			f.key, err = value()
		case "--to":
			f.to, err = value()
		case "--reprocess":
			f.reprocess, err = value()
		case "--max-active-runs":
			var v string
			if v, err = value(); err == nil {
				n, convErr := strconv.Atoi(v)
				if convErr != nil || n < 0 {
					err = fmt.Errorf("--max-active-runs must be 0 or more, not %q", v)
				}
				f.maxActiveRuns = &n
			}
		case "--reverse":
			f.reverse = true
		case "--limit":
			var v string
			if v, err = value(); err == nil {
				if f.limit, err = strconv.Atoi(v); err != nil || f.limit < 1 {
					err = fmt.Errorf("--limit must be a positive number, not %q", v)
				}
			}
		case "--downstream":
			f.downstream = true
		case "--upstream":
			f.upstream = true
		case "--only-failed":
			f.onlyFailed = true
		case "--past":
			f.past = true
		case "--future":
			f.futr = true
		default:
			if strings.HasPrefix(a, "--") {
				return f, fmt.Errorf("unknown flag %s", a)
			}
			f.args = append(f.args, a)
		}
		if err != nil {
			return f, err
		}
	}
	return f, nil
}

// automationCommand runs and controls automations' runs, with the API the
// run detail's controls use.
func automationCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errAutomationUsage
	}
	f, err := parseControlFlags(args[1:])
	if err != nil {
		return err
	}
	a := c.Automation()
	switch {
	case args[0] == "trigger" && len(f.args) == 1:
		opts := client.TriggerOptions{IdempotencyKey: f.key, TriggerInfo: f.reason}
		if f.conf != "" {
			opts.Conf = json.RawMessage(f.conf)
		}
		run, err := a.TriggerWithOptions(ctx, f.args[0], opts)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Run %s started (%s)", run.ID, run.Status)
		if len(run.EventData) > 0 {
			var params bytes.Buffer
			if json.Compact(&params, run.EventData) == nil {
				fmt.Fprintf(out, " with params %s", params.String())
			}
		}
		fmt.Fprintln(out, ".")
		return nil
	case args[0] == "runs" && len(f.args) == 1:
		runs, err := a.ListRuns(ctx, f.args[0], f.limit, 0)
		if err != nil {
			return err
		}
		if len(runs) == 0 {
			fmt.Fprintln(out, "No runs.")
		}
		for _, r := range runs {
			printRunLine(out, r)
		}
		return nil
	case args[0] == "run" && len(f.args) == 1:
		run, err := a.GetRun(ctx, f.args[0])
		if err != nil {
			return err
		}
		printRun(out, run)
		return nil
	case args[0] == "cancel" && len(f.args) == 1:
		run, err := a.SetRunState(ctx, f.args[0], client.RunStateFailed, f.reason)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Run %s marked failed: %s\n", run.ID, run.Error)
		return nil
	case args[0] == "mark" && len(f.args) == 2:
		run, err := a.SetRunState(ctx, f.args[0], f.args[1], f.reason)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Run %s is %s.\n", run.ID, run.Status)
		return nil
	case args[0] == "mark" && len(f.args) == 3:
		run, err := a.SetTaskState(ctx, f.args[0], f.args[1], client.TaskState{State: f.args[2], Downstream: f.downstream, Upstream: f.upstream, Reason: f.reason})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Task %s marked %s; run %s is %s (try %d).\n", f.args[1], f.args[2], run.ID, run.Status, run.TryNumber)
		return nil
	case args[0] == "clear" && len(f.args) >= 1:
		res, err := a.Clear(ctx, f.args[0], client.ClearTasks{Tasks: f.args[1:], Downstream: f.downstream, Upstream: f.upstream, OnlyFailed: f.onlyFailed,
			Past: f.past, Future: f.futr, Reason: f.reason})
		if err != nil {
			return err
		}
		if len(res.Cleared) == 0 {
			fmt.Fprintf(out, "Nothing to clear in run %s.\n", res.Run.ID)
		} else {
			fmt.Fprintf(out, "Cleared %s in run %s (try %d).\n", strings.Join(res.Cleared, ", "), res.Run.ID, res.Run.TryNumber)
		}
		for _, o := range res.Others {
			switch {
			case o.Error != "":
				fmt.Fprintf(out, "  %s: not cleared: %s\n", o.RunID, o.Error)
			case len(o.Cleared) == 0:
				fmt.Fprintf(out, "  %s: nothing to clear\n", o.RunID)
			default:
				fmt.Fprintf(out, "  %s: cleared %s\n", o.RunID, strings.Join(o.Cleared, ", "))
			}
		}
		if res.Truncated {
			fmt.Fprintln(out, "  The range has more runs than one clear takes; clear again from the last one.")
		}
		return nil
	case args[0] == "rerun" && len(f.args) == 1:
		run, err := a.Rerun(ctx, f.args[0], f.from)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Run %s is running again (try %d).\n", run.ID, run.TryNumber)
		return nil
	case args[0] == "backfill" && len(f.args) == 2:
		return backfillCommand(ctx, a, f, out)
	}
	return errAutomationUsage
}

// backfillCommand makes, lists, shows and controls backfills.
func backfillCommand(ctx context.Context, a *client.AutomationClient, f controlFlags, out io.Writer) error {
	var b *client.Backfill
	var err error
	switch f.args[0] {
	case "create":
		from, ferr := time.Parse(time.RFC3339, f.from)
		to, terr := time.Parse(time.RFC3339, f.to)
		if ferr != nil || terr != nil {
			return fmt.Errorf("--from and --to must be RFC 3339 times (2026-12-01T00:00:00Z)")
		}
		req := client.BackfillRequest{From: from, To: to, Reprocess: f.reprocess, MaxActiveRuns: f.maxActiveRuns, Reverse: f.reverse}
		if f.conf != "" {
			req.Conf = json.RawMessage(f.conf)
		}
		b, err = a.CreateBackfill(ctx, f.args[1], req)
	case "ls":
		list, err := a.ListBackfills(ctx, f.args[1])
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "No backfills.")
		}
		for i := range list {
			printBackfill(out, &list[i])
		}
		return nil
	case "show":
		b, err = a.GetBackfill(ctx, f.args[1])
	case "cancel":
		b, err = a.CancelBackfill(ctx, f.args[1])
	case "pause":
		b, err = a.PauseBackfill(ctx, f.args[1])
	case "unpause":
		b, err = a.UnpauseBackfill(ctx, f.args[1])
	default:
		return errAutomationUsage
	}
	if err != nil {
		return err
	}
	printBackfill(out, b)
	return nil
}

func printBackfill(out io.Writer, b *client.Backfill) {
	fmt.Fprintf(out, "%s  %-9s  %s to %s  reprocess %s  max %d at once", b.ID, b.State, b.From.UTC().Format(time.RFC3339), b.To.UTC().Format(time.RFC3339), b.Reprocess, b.MaxActiveRuns)
	if b.Reverse {
		fmt.Fprint(out, "  newest first")
	}
	fmt.Fprintln(out)
	if p := b.Progress; p != nil {
		fmt.Fprintf(out, "  %d slots: %d runs (%d queued, %d running, %d completed, %d failed), %d left to their runs\n", p.Slots, p.Made, p.Queued, p.Running, p.Completed, p.Failed, p.Skipped)
	}
}

func printRunLine(out io.Writer, r client.AutomationRun) {
	started := "-"
	if r.StartedAt != nil {
		started = r.StartedAt.UTC().Format(time.RFC3339)
	}
	fmt.Fprintf(out, "%s  %-9s  try %d  %-9s  %s", r.ID, r.Status, r.TryNumber, r.TriggeredBy, started)
	if r.Error != "" {
		fmt.Fprintf(out, "  %s", r.Error)
	}
	fmt.Fprintln(out)
}

func printRun(out io.Writer, r *client.AutomationRun) {
	printRunLine(out, *r)
	latest := map[string]client.AutomationTask{}
	var order []string
	for _, s := range r.Steps {
		l, ok := latest[s.NodeID]
		if !ok {
			order = append(order, s.NodeID)
		}
		if !ok || s.TryNumber > l.TryNumber {
			latest[s.NodeID] = s
		}
	}
	for _, id := range order {
		s := latest[id]
		fmt.Fprintf(out, "  %-20s %-15s try %d/%d", id, s.Status, s.TryNumber, s.MaxTries)
		if s.Error != "" {
			fmt.Fprintf(out, "  %s", s.Error)
		}
		fmt.Fprintln(out)
	}
}
