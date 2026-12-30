package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	client "github.com/localitas/localitas-go"
)

var errUsersUsage = errors.New("users usage")

const usersUsage = `Usage: localitas users <subcommand>

Subcommands:
  list               The cluster's people, each disabled or not
  disable <user>     Disable a person (admin): they sign in through no door, their sessions
                     end, their tokens are refused and their automations do not run
  enable <user>      Enable a disabled person again (admin): they sign in again and their
                     automations that were on run again
`

// usersCommand lists the cluster's people and disables or enables one,
// with the API the Settings page's Account panel uses.
func usersCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		users, err := c.ListUsers(ctx)
		if err != nil {
			return err
		}
		for _, u := range users {
			state := "active"
			if u.DisabledAt != 0 {
				state = "disabled since " + time.Unix(u.DisabledAt, 0).UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(out, "%s  %s <%s>  %s\n", u.ID, u.Name, u.Email, state)
		}
		return nil
	case len(args) == 2 && args[0] == "disable":
		u, err := c.DisableUser(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Disabled %s <%s>: their sessions ended, their tokens are refused and their automations do not run.\n", u.ID, u.Email)
		return nil
	case len(args) == 2 && args[0] == "enable":
		u, err := c.EnableUser(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Enabled %s <%s>: they sign in again and their automations run again.\n", u.ID, u.Email)
		return nil
	}
	return errUsersUsage
}
