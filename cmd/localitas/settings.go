package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	client "github.com/localitas/localitas-go"
)

var errSettingsUsage = errors.New("settings usage")

const settingsUsage = `Usage: localitas settings <subcommand>

Subcommands:
  list               Every key core declares as a cluster setting: its setting, who set it, what this node runs
  get <key>          One key, its value as JSON
  set <key> <json>   Make <json>, the value of the key's type, what every node runs the key with (admin)
  reset <key>        Remove the key's setting: every node runs it from its own file again (admin)
`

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
	case args[0] == "set" && len(args) == 3:
		if !json.Valid([]byte(args[2])) {
			return fmt.Errorf("%s: the value is not JSON: give the value of the key's type, e.g. '[{\"id\":\"...\",\"role\":\"text\"}]'", args[1])
		}
		s, err := c.SetClusterSetting(ctx, args[1], json.RawMessage(args[2]))
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Set %s for every node.\n", s.Key)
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
