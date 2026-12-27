package main

import (
	"context"
	"fmt"
	"io"

	client "github.com/localitas/localitas-go"
)

// sharingCommand shares an automation with a person, stops sharing it,
// lists who it is shared with, and lists what is shared with the caller:
// the API the automation page's Share panel and its Shared with me tab use.
func sharingCommand(ctx context.Context, a *client.AutomationClient, sub string, f controlFlags, out io.Writer) error {
	switch {
	case sub == "share" && len(f.args) == 2:
		level := f.level
		if level == "" {
			level = client.ShareRead
		}
		list, err := a.Share(ctx, f.args[0], f.args[1], level)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Shared %s with %s (%s).\n", list.AutomationID, f.args[1], level)
		return nil
	case sub == "unshare" && len(f.args) == 2:
		if err := a.Unshare(ctx, f.args[0], f.args[1]); err != nil {
			return err
		}
		fmt.Fprintf(out, "No longer shared with %s.\n", f.args[1])
		return nil
	case sub == "shares" && len(f.args) == 1:
		list, err := a.Shares(ctx, f.args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Owner: %s\n", list.OwnerID)
		if len(list.Shares) == 0 {
			fmt.Fprintln(out, "Not shared with anyone.")
		}
		for _, s := range list.Shares {
			who := s.UserID
			if s.Email != "" {
				who += " (" + s.Email + ")"
			}
			fmt.Fprintf(out, "  %s  %s\n", s.Level, who)
		}
		return nil
	case sub == "shared" && len(f.args) == 0:
		autos, err := a.ListShared(ctx)
		if err != nil {
			return err
		}
		if len(autos) == 0 {
			fmt.Fprintln(out, "Nothing is shared with you.")
		}
		for _, auto := range autos {
			fmt.Fprintf(out, "%s  %s  %s (owner %s)\n", auto.ID, auto.Access, auto.Name, auto.OwnerID)
		}
		return nil
	}
	return errAutomationUsage
}
