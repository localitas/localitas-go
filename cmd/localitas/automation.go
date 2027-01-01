package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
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
  mark <run> <task> success|failed|skipped [--map-index N] [--downstream] [--upstream] [--reason TEXT]
                                     Mark a task (and the tasks after or before it); the run goes on from it;
                                     --map-index marks one instance of a mapped task, else every instance
  clear <run> [TASK...] [--map-index N] [--downstream] [--upstream] [--only-failed] [--past] [--future] [--latest] [--reason TEXT]
                                     Run tasks again (every task when none is named), with their retries;
                                     the run keeps its version, or with --latest runs the automation's current one;
                                     --map-index clears one instance of the one mapped task named
  rerun <run> [--from start|failed]  Run a finished run again as its next try
  versions <automation>              The automation's versions, newest first
  versions <automation> <N>          Version N's code, as YAML
  diff <automation> <A> <B>          What changed from version A to version B
  export <automation> [--version N] [--out FILE]
                                     The automation as a YAML document (its current version, or version N)
  import <FILE|->                    Create your automation from a YAML document, or update yours of its name
  backfill create <automation> --from TIME --to TIME [--reprocess none|failed|completed] [--max-active-runs N] [--reverse] [--conf JSON] [--dry-run]
                                     Run every slot of the schedule in the range (RFC 3339 times) that has no run;
                                     reprocess runs again the failed runs, or every run that ended; --conf sets params;
                                     --dry-run lists the slots it would run and makes nothing
  backfill ls <automation>           An automation's newest backfills and their progress
  backfill show <backfill>           One backfill and its progress
  backfill cancel|pause|unpause <backfill>
                                     Cancel (its runs not started end), pause or unpause a backfill
  webhook enable|rotate <automation> Turn the automation's webhook on, or give it a new secret: prints its URL
                                     and the secret, shown this once. A rotation keeps the old secret accepted
                                     for a while (it says until when); --expire-previous refuses it at once
  webhook disable <automation>       Turn the webhook off: its secrets are deleted
  webhook url <automation>           The URL to post to, and until when a rotated-out secret is still accepted
  assets ls                          Your assets
  assets create <name> [--uri URI] [--kind data|file|folder] [--ref ID]
                                     Make an asset (a file or folder asset names its managed file or folder by ID)
  assets emit <asset> [--data JSON] [--idempotency-key KEY]
                                     Record an update of an asset, keyed by KEY when given
  assets events <asset> [--limit N]  An asset's newest events
  variables ls                       Your variables and the cluster's (templates read them as {{var.<name>}})
  variables set <name> <value> [--description TEXT] [--cluster]
                                     Set a variable of yours, or with --cluster the cluster's (admins);
                                     a secret belongs in the vault, not a variable
  variables rm <name> [--cluster]    Delete a variable of yours, or the cluster's
  approvals ls                       The approvals waiting for your answer, across automations
  approvals respond <run> <task> --chosen OPTION[,OPTION] [--params JSON]
                                     Answer an approval: the options you choose and its form's params
  share <automation> <user> [--level read|write|admin]
                                     Share an automation with a person (default read): read sees it and its runs,
                                     write also runs and edits it, admin also shares and deletes it;
                                     its runs act as its owner, whoever starts them
  share <automation> --group <group> [--level read|write|admin]
                                     Share an automation with a group: everyone in it, for as long as they are
  unshare <automation> <user>        Stop sharing an automation with a person
  unshare <automation> --group <group>
                                     Stop sharing an automation with a group
  shares <automation>                Who an automation is shared with, and at what level
  shared                             The automations other people shared with you
  transfer <automation> <user>       Hand an automation you own to another person: its runs act as them,
                                     its webhook is turned off, and you keep no access unless they share it;
                                     an admin of the cluster transfers anyone's (recorded, its owner told)
  everyone [--away]                  Other people's automations you may read, with their owners: every
                                     person's for an admin of the cluster; --away keeps those whose owner
                                     is disabled or gone
`

// controlFlags are the flags the automation subcommands take, and the
// arguments left.
type controlFlags struct {
	args                                                 []string
	reason, from, out, conf, key, to, reprocess          string
	uri, kind, ref, data                                 string
	limit, version                                       int
	maxActiveRuns                                        *int
	downstream, upstream, onlyFailed, past, futr, latest bool
	reverse                                              bool
	// expirePrevious is --expire-previous: a webhook's rotation refuses the
	// old secret at once.
	expirePrevious bool
	// mapIndex is --map-index, a mapped task's instance; nil when not given.
	mapIndex *int
	// An approval's answer (automation_approvals.go).
	chosen []string
	params string
	// level is --level, a share's; group is --group, the group a share is
	// for (automation_sharing.go).
	level, group string
	// description is --description, a variable's; cluster is --cluster, a
	// cluster variable (automation_variables.go).
	description string
	cluster     bool
	// dryRun is --dry-run: a backfill said, not made.
	dryRun bool
	// away is --away: everyone's automations whose owner is disabled or
	// gone.
	away bool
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
		case "--uri":
			f.uri, err = value()
		case "--kind":
			f.kind, err = value()
		case "--ref":
			f.ref, err = value()
		case "--data":
			f.data, err = value()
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
		case "--expire-previous":
			f.expirePrevious = true
		case "--limit":
			var v string
			if v, err = value(); err == nil {
				if f.limit, err = strconv.Atoi(v); err != nil || f.limit < 1 {
					err = fmt.Errorf("--limit must be a positive number, not %q", v)
				}
			}
		case "--version":
			var v string
			if v, err = value(); err == nil {
				if f.version, err = strconv.Atoi(v); err != nil || f.version < 1 {
					err = fmt.Errorf("--version must be a version number, not %q", v)
				}
			}
		case "--map-index":
			var v string
			if v, err = value(); err == nil {
				var i int
				if i, err = strconv.Atoi(v); err != nil || i < 0 {
					err = fmt.Errorf("--map-index must be an instance's index from 0, not %q", v)
				}
				f.mapIndex = &i
			}
		case "--out":
			f.out, err = value()
		case "--latest":
			f.latest = true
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
		case "--chosen":
			var v string
			if v, err = value(); err == nil {
				f.chosen = append(f.chosen, strings.Split(v, ",")...)
			}
		case "--params":
			if f.params, err = value(); err == nil && !json.Valid([]byte(f.params)) {
				err = fmt.Errorf("--params must be a JSON object, not %q", f.params)
			}
		case "--level":
			f.level, err = value()
		case "--group":
			f.group, err = value()
		case "--description":
			f.description, err = value()
		case "--cluster":
			f.cluster = true
		case "--dry-run":
			f.dryRun = true
		case "--away":
			f.away = true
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
	if args[0] == "assets" {
		return assetsCommand(ctx, c, args[1:], out)
	}
	if args[0] == "variables" {
		return variablesCommand(ctx, c, args[1:], out)
	}
	f, err := parseControlFlags(args[1:])
	if err != nil {
		return err
	}
	switch args[0] {
	case "share", "unshare", "shares", "shared", "transfer", "everyone":
		return sharingCommand(ctx, c.Automation(), args[0], f, out)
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
		run, err := a.SetTaskState(ctx, f.args[0], f.args[1], client.TaskState{State: f.args[2], MapIndex: f.mapIndex, Downstream: f.downstream, Upstream: f.upstream, Reason: f.reason})
		if err != nil {
			return err
		}
		task := f.args[1]
		if f.mapIndex != nil {
			task = fmt.Sprintf("%s[%d]", task, *f.mapIndex)
		}
		fmt.Fprintf(out, "Task %s marked %s; run %s is %s (try %d).\n", task, f.args[2], run.ID, run.Status, run.TryNumber)
		return nil
	case args[0] == "clear" && len(f.args) >= 1:
		res, err := a.Clear(ctx, f.args[0], client.ClearTasks{Tasks: f.args[1:], MapIndex: f.mapIndex, Downstream: f.downstream, Upstream: f.upstream, OnlyFailed: f.onlyFailed,
			Past: f.past, Future: f.futr, Reason: f.reason, RunOnLatest: f.latest})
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
	case args[0] == "versions" && len(f.args) == 1:
		vs, err := a.Versions(ctx, f.args[0])
		if err != nil {
			return err
		}
		for _, v := range vs.Versions {
			current := ""
			if v.Version == vs.Current {
				current = "  (current)"
			}
			fmt.Fprintf(out, "v%-4d %s  by %-24s %d run(s)%s\n", v.Version, v.CreatedAt.UTC().Format(time.RFC3339), v.CreatedBy, v.Runs, current)
		}
		return nil
	case args[0] == "versions" && len(f.args) == 2:
		n, err := strconv.Atoi(f.args[1])
		if err != nil || n < 1 {
			return fmt.Errorf("a version is a number from 1, not %q", f.args[1])
		}
		doc, err := a.Export(ctx, f.args[0], n)
		if err != nil {
			return err
		}
		_, err = out.Write(doc)
		return err
	case args[0] == "diff" && len(f.args) == 3:
		from, err1 := strconv.Atoi(f.args[1])
		to, err2 := strconv.Atoi(f.args[2])
		if err1 != nil || err2 != nil {
			return fmt.Errorf("diff takes two version numbers, not %q and %q", f.args[1], f.args[2])
		}
		d, err := a.DiffVersions(ctx, f.args[0], from, to)
		if err != nil {
			return err
		}
		printDiff(out, d)
		return nil
	case args[0] == "export" && len(f.args) == 1:
		doc, err := a.Export(ctx, f.args[0], f.version)
		if err != nil {
			return err
		}
		if f.out != "" {
			return os.WriteFile(f.out, doc, 0o644)
		}
		_, err = out.Write(doc)
		return err
	case args[0] == "import" && len(f.args) == 1:
		var doc []byte
		var err error
		if f.args[0] == "-" {
			doc, err = io.ReadAll(os.Stdin)
		} else {
			doc, err = os.ReadFile(f.args[0])
		}
		if err != nil {
			return err
		}
		auto, err := a.Import(ctx, doc)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Automation %s (%s) is at version %d.\n", auto.Name, auto.ID, auto.Version)
		return nil
	case args[0] == "backfill" && len(f.args) == 2:
		return backfillCommand(ctx, a, f, out)
	case args[0] == "webhook" && len(f.args) == 2 && (!f.expirePrevious || f.args[0] == "rotate"):
		return webhookCommand(ctx, a, f.args[0], f.args[1], f.expirePrevious, out)
	case args[0] == "approvals" && len(f.args) >= 1:
		return approvalsCommand(ctx, a, f, out)
	}
	return errAutomationUsage
}

// assetsCommand lists, makes and updates the caller's assets.
func assetsCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errAutomationUsage
	}
	f, err := parseControlFlags(args[1:])
	if err != nil {
		return err
	}
	a := c.Automation()
	switch {
	case args[0] == "ls" && len(f.args) == 0:
		assets, err := a.ListAssets(ctx)
		if err != nil {
			return err
		}
		if len(assets) == 0 {
			fmt.Fprintln(out, "No assets.")
		}
		for _, s := range assets {
			fmt.Fprintf(out, "%s  %-6s  %s", s.ID, s.Kind, s.Name)
			if s.RefID != "" {
				fmt.Fprintf(out, "  %s", s.RefID)
			}
			if s.URI != "" {
				fmt.Fprintf(out, "  %s", s.URI)
			}
			fmt.Fprintln(out)
		}
		return nil
	case args[0] == "create" && len(f.args) == 1:
		s, err := a.CreateAsset(ctx, client.NewAsset{Name: f.args[0], URI: f.uri, Kind: f.kind, RefID: f.ref})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Asset %s created: %s\n", s.Name, s.ID)
		return nil
	case args[0] == "emit" && len(f.args) == 1:
		var data any
		if f.data != "" {
			if !json.Valid([]byte(f.data)) {
				return fmt.Errorf("--data is not JSON: %s", f.data)
			}
			data = json.RawMessage(f.data)
		}
		e, err := a.EmitAssetEvent(ctx, f.args[0], data, f.key)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Event %d of asset %s recorded.\n", e.ID, e.AssetID)
		return nil
	case args[0] == "events" && len(f.args) == 1:
		events, err := a.ListAssetEvents(ctx, f.args[0], 0, f.limit)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			fmt.Fprintln(out, "No events.")
		}
		for _, e := range events {
			fmt.Fprintf(out, "%d  %s", e.ID, e.CreatedAt.UTC().Format(time.RFC3339))
			switch {
			case e.RunID != "":
				fmt.Fprintf(out, "  run %s task %s try %d", e.RunID, e.TaskID, e.TryNumber)
			case e.IdempotencyKey != "":
				fmt.Fprintf(out, "  %s", e.IdempotencyKey)
			}
			var data bytes.Buffer
			if json.Compact(&data, e.Data) != nil {
				data.Write(e.Data)
			}
			fmt.Fprintf(out, "  %s\n", data.Bytes())
		}
		return nil
	}
	return errAutomationUsage
}

// webhookCommand turns an automation's webhook on, rotates or disables it,
// or shows its URL. The secret is printed by enable and rotate, the only
// time core shows it; a rotation says until when the old one is kept, or,
// with expirePrevious, refuses it at once.
func webhookCommand(ctx context.Context, a *client.AutomationClient, action, automationID string, expirePrevious bool, out io.Writer) error {
	var made *client.WebhookSecret
	var err error
	switch action {
	case "enable":
		made, err = a.EnableWebhook(ctx, automationID)
	case "rotate":
		if expirePrevious {
			made, err = a.RotateWebhookExpiring(ctx, automationID)
		} else {
			made, err = a.RotateWebhook(ctx, automationID)
		}
	case "disable":
		if err := a.DisableWebhook(ctx, automationID); err != nil {
			return err
		}
		fmt.Fprintf(out, "The webhook of %s is off; requests to it are refused.\n", automationID)
		return nil
	case "url":
		info, err := a.Webhook(ctx, automationID)
		if err != nil {
			return err
		}
		if !info.Enabled {
			fmt.Fprintf(out, "The webhook of %s is off.\n", automationID)
			return nil
		}
		fmt.Fprintln(out, info.URL)
		printPreviousSecret(out, info.PreviousSecretExpiresAt)
		return nil
	default:
		return errAutomationUsage
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "URL:    %s\nSecret: %s\nKeep the secret now: it is not shown again. Sign each request with the header\n%s: t=<unix seconds>,v1=<hex HMAC-SHA256 of \"<t>.<body>\" with the secret>,\nor GitHub's way, %s: sha256=<hex HMAC-SHA256 of the body with the secret>.\nIts runs carry the request: tasks read {{event.body.<field>}} and {{event.headers.<name>}} (x_github_event, …).\n", made.URL, made.Secret, made.SignatureHeader, client.GitHubSignatureHeader)
	if action == "rotate" {
		if made.PreviousSecretExpiresAt == nil {
			fmt.Fprintln(out, "The previous secret is refused from now on.")
		}
		printPreviousSecret(out, made.PreviousSecretExpiresAt)
	}
	return nil
}

// printPreviousSecret says until when a webhook's rotated-out secret is
// still accepted, when it is.
func printPreviousSecret(out io.Writer, until *time.Time) {
	if until != nil {
		fmt.Fprintf(out, "The previous secret is still accepted until %s.\n", until.UTC().Format(time.RFC3339))
	}
}

func printDiff(out io.Writer, d *client.VersionDiff) {
	fmt.Fprintf(out, "v%d -> v%d", d.From, d.To)
	if d.Same {
		fmt.Fprint(out, ": runs the same")
	}
	fmt.Fprintln(out)
	or := func(s string) string {
		if s == "" {
			return "(none)"
		}
		return s
	}
	for _, n := range d.NodesAdded {
		fmt.Fprintf(out, "+ task %s\n", n)
	}
	for _, n := range d.NodesRemoved {
		fmt.Fprintf(out, "- task %s\n", n)
	}
	for _, n := range d.NodesChanged {
		for _, c := range n.Fields {
			fmt.Fprintf(out, "~ task %s %s: %s -> %s\n", n.NodeID, c.Path, or(c.Before), or(c.After))
		}
	}
	for _, c := range d.Trigger {
		fmt.Fprintf(out, "~ trigger %s: %s -> %s\n", c.Path, or(c.Before), or(c.After))
	}
	for _, c := range d.DAG {
		fmt.Fprintf(out, "~ %s (metadata): %s -> %s\n", c.Path, or(c.Before), or(c.After))
	}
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
		if f.dryRun {
			d, err := a.DryRunBackfill(ctx, f.args[1], req)
			if err != nil {
				return err
			}
			printBackfillDryRun(out, d)
			return nil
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
	if len(b.Conf) > 0 {
		var conf bytes.Buffer
		if json.Compact(&conf, b.Conf) != nil {
			conf.Reset()
			conf.Write(b.Conf)
		}
		fmt.Fprintf(out, "  params %s\n", conf.String())
	}
	if p := b.Progress; p != nil {
		fmt.Fprintf(out, "  %d slots: %d runs (%d queued, %d running, %d completed, %d failed), %d left to their runs\n", p.Slots, p.Made, p.Queued, p.Running, p.Completed, p.Failed, p.Skipped)
	}
}

// printBackfillDryRun writes what a backfill would do, a line a slot.
func printBackfillDryRun(out io.Writer, d *client.BackfillDryRun) {
	fmt.Fprintf(out, "Dry run of a backfill of %s, %s to %s, reprocess %s: nothing was made.\n", d.AutomationID, d.From.UTC().Format(time.RFC3339), d.To.UTC().Format(time.RFC3339), d.Reprocess)
	for _, s := range d.Slots {
		fmt.Fprintf(out, "  %s", s.LogicalTime.UTC().Format(time.RFC3339))
		if s.Node != "" {
			fmt.Fprintf(out, "  %s", s.Node)
		}
		if s.Action == client.BackfillDryRunReprocess {
			fmt.Fprintf(out, "  runs %s again\n", s.RunID)
		} else {
			fmt.Fprintln(out, "  a new run")
		}
	}
	fmt.Fprintf(out, "%d slots would run; %d runs of the range are left as they are.\n", d.Total, d.Skipped)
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
	if r.Version > 0 {
		fmt.Fprintf(out, "  runs version %d\n", r.Version)
	}
	// Each task's newest try, a mapped task's instances each as node[index].
	latest := map[string]client.AutomationTask{}
	var order []string
	for _, s := range r.Steps {
		l, ok := latest[s.Key()]
		if !ok {
			order = append(order, s.Key())
		}
		if !ok || s.TryNumber > l.TryNumber {
			latest[s.Key()] = s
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
