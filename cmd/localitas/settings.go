package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	client "github.com/localitas/localitas-go"
)

var errSettingsUsage = errors.New("settings usage")

const settingsUsage = `Usage: localitas settings <subcommand>

Subcommands:
  list               Every key core declares as a cluster setting: its setting, who set it, what this node runs
  get <key>          One key, its value as JSON
  set <key> <json> [--wait[=<duration>]]
                     Make <json>, the value of the key's type, what every node runs the key with (admin);
                     with --wait, return once this node runs it (at most 1m, or <duration>)
  reset <key>        Remove the key's setting: every node runs it from its own file again (admin)
`

// settingsWaitDefault is how long set --wait waits for the node to run the
// value when no duration is given.
const settingsWaitDefault = time.Minute

// parseSettingsWait reads set's --wait or --wait=<duration>: how long to
// wait for this node to run the value, 0 for no wait.
func parseSettingsWait(arg string) (time.Duration, error) {
	if arg == "--wait" {
		return settingsWaitDefault, nil
	}
	v, ok := strings.CutPrefix(arg, "--wait=")
	if !ok {
		return 0, errSettingsUsage
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("--wait=%s: give how long to wait, e.g. --wait=2m", v)
	}
	return d, nil
}

// settingsCommand reads and changes the cluster settings, with the same API
// the Settings page's Cluster Settings panel uses.
func settingsCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errSettingsUsage
	}
	switch {
	case args[0] == "list" && len(args) == 1:
		list, err := c.ClusterSettings(ctx)
		if err != nil {
			return err
		}
		for i, s := range list.Settings {
			if i > 0 {
				fmt.Fprintln(out)
			}
			printSetting(out, s)
		}
		return nil
	case args[0] == "get" && len(args) == 2:
		s, err := c.ClusterSetting(ctx, args[1])
		if err != nil {
			return err
		}
		printSetting(out, *s)
		return nil
	case args[0] == "set" && (len(args) == 3 || len(args) == 4):
		var wait time.Duration
		if len(args) == 4 {
			var err error
			if wait, err = parseSettingsWait(args[3]); err != nil {
				return err
			}
		}
		if !json.Valid([]byte(args[2])) {
			return fmt.Errorf("%s: the value is not JSON: give the value of the key's type, e.g. '[{\"id\":\"...\",\"role\":\"text\"}]'", args[1])
		}
		value := json.RawMessage(args[2])
		s, err := c.SetClusterSetting(ctx, args[1], value)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Set %s for every node.\n", s.Key)
		if wait == 0 {
			return nil
		}
		waitCtx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		ran, err := c.AwaitClusterSetting(waitCtx, s.Key, value)
		if err != nil {
			return fmt.Errorf("%s is set, but this node did not run it within %s: %w", s.Key, wait, err)
		}
		fmt.Fprintf(out, "This node runs it: %s\n", compact(ran.Running))
		return nil
	case args[0] == "reset" && len(args) == 2:
		s, err := c.ResetClusterSetting(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Reset %s: every node runs it from its own file again.\n", s.Key)
		return nil
	}
	return errSettingsUsage
}

func printSetting(out io.Writer, s client.ClusterSetting) {
	fmt.Fprintf(out, "%s\n  %s\n", s.Key, s.Description)
	if !s.Set {
		fmt.Fprintln(out, "  not set: each node runs its own file's value")
	} else {
		by := s.UpdatedByEmail
		if by == "" {
			by = s.UpdatedBy
		}
		if by == "" {
			by = "the system"
		}
		at := ""
		if s.UpdatedAt != nil {
			at = " at " + s.UpdatedAt.Format(time.RFC3339)
		}
		fmt.Fprintf(out, "  set by %s%s: %s\n", by, at, compact(s.Value))
	}
	fmt.Fprintf(out, "  this node runs: %s\n", compact(s.Running))
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return string(raw)
	}
	return b.String()
}
