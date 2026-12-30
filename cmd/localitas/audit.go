package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	client "github.com/localitas/localitas-go"
)

var errAuditUsage = errors.New("audit usage")

const auditUsage = `Usage: localitas audit [--mine] [flags]

What admins did to what people keep, and to people, newest first: every
entry for an admin of the cluster; with --mine, what was done to yours.

Flags:
  --mine               Only what was done to your things and to you
  --owner <user>       Whose things (admin)
  --actor <user>       Who did it
  --app <app>          The app the thing is of (automation, auth)
  --resource <id>      The thing
  --action <action>    What was done (automation.edit, user.disable, ...)
  --since <duration>   Only within this long (24h, 30m)
  --limit <n>          The most entries (default 100)
  --before <id>        The page after the one ending at this entry
`

// auditCommand lists the audit log, with the API the Settings page's
// Audit log panel uses.
func auditCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	var f client.AuditFilter
	mine := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--mine" {
			mine = true
			continue
		}
		if !strings.HasPrefix(a, "--") || i+1 >= len(args) {
			return errAuditUsage
		}
		i++
		v := args[i]
		switch a {
		case "--owner":
			f.OwnerID = v
		case "--actor":
			f.ActorID = v
		case "--app":
			f.App = v
		case "--resource":
			f.ResourceID = v
		case "--action":
			f.Action = v
		case "--before":
			f.Before = v
		case "--since":
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return fmt.Errorf("--since is a duration such as 24h, not %q", v)
			}
			f.Since = time.Now().UTC().Add(-d).Unix()
		case "--limit":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fmt.Errorf("--limit must be a positive number, not %q", v)
			}
			f.Limit = n
		default:
			return fmt.Errorf("unknown flag %s", a)
		}
	}
	list := c.AuditLog
	if mine {
		list = c.MyAudit
	}
	page, err := list(ctx, f)
	if err != nil {
		return err
	}
	if len(page.Entries) == 0 {
		fmt.Fprintln(out, "Nothing recorded.")
	}
	for _, e := range page.Entries {
		at := time.Unix(e.CreatedAt, 0).UTC().Format(time.RFC3339)
		line := fmt.Sprintf("%s  %s  %s  %s %s/%s (owner %s)", at, e.ActorID, e.Action, e.App, e.ResourceType, e.ResourceID, e.OwnerID)
		if e.Detail != "" {
			line += "  " + e.Detail
		}
		fmt.Fprintln(out, line)
	}
	if page.Next != "" {
		fmt.Fprintf(out, "More: --before %s\n", page.Next)
	}
	return nil
}
