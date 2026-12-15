package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	client "github.com/localitas/localitas-go"
)

var errRolesUsage = errors.New("roles usage")

const rolesUsage = `Usage: localitas roles <subcommand>

Subcommands:
  requests              What the apps ask for in their roles.json, and where each stands
  approve <app> <name>  Approve the role app asks for as name: saved as a role for that app alone
`

// rolesCommand lists what the apps ask for, and approves it, with the same
// API the Settings page's Roles panel uses.
func rolesCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errRolesUsage
	}
	switch args[0] {
	case "requests":
		return rolesRequests(ctx, c, out)
	case "approve":
		if len(args) != 3 {
			return errRolesUsage
		}
		role, err := c.ApproveRoleRequest(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Approved %s for %s: %s, opens %s\n", role.Name, args[1], role.Level, listed(role.Opens, "only its own things"))
		return nil
	}
	return errRolesUsage
}

func listed(items []string, none string) string {
	if len(items) == 0 {
		return none
	}
	return strings.Join(items, ", ")
}

func rolesRequests(ctx context.Context, c *client.Client, out io.Writer) error {
	list, err := c.ListRoleRequests(ctx)
	if err != nil {
		return err
	}
	if len(list.Requests) == 0 && len(list.Problems) == 0 {
		fmt.Fprintln(out, "No app asks for a role.")
		return nil
	}
	for _, r := range list.Requests {
		fmt.Fprintf(out, "%-9s %s asks for %s (%s): jobs %s; opens %s\n", r.Status, r.App, r.Request, r.Role.Level,
			listed(r.Role.Jobs, "every job"), listed(r.Role.Opens, "only its own things"))
	}
	for _, p := range list.Problems {
		fmt.Fprintf(out, "problem   %s: %s\n", p.App, p.Error)
	}
	return nil
}
