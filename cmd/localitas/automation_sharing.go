package main

import (
	"context"
	"fmt"
	"io"

	client "github.com/localitas/localitas-go"
)

// sharingCommand shares an automation with a person or a group (--group),
// stops sharing it, lists who it is shared with, lists what is shared with
// the caller and hands it to another person: the API the automation page's
// Share panel and its Shared with me tab use.
func sharingCommand(ctx context.Context, a *client.AutomationClient, sub string, f controlFlags, out io.Writer) error {
	level := f.level
	if level == "" {
		level = client.ShareRead
	}
	switch {
	case sub == "share" && len(f.args) == 2 && f.group == "":
		list, err := a.Share(ctx, f.args[0], f.args[1], level)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Shared %s with %s (%s).\n", list.AutomationID, f.args[1], level)
		return nil
	case sub == "share" && len(f.args) == 1 && f.group != "":
		list, err := a.ShareGroup(ctx, f.args[0], f.group, level)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Shared %s with the group %s (%s).\n", list.AutomationID, f.group, level)
		return nil
	case sub == "unshare" && len(f.args) == 2 && f.group == "":
		if err := a.Unshare(ctx, f.args[0], f.args[1]); err != nil {
			return err
		}
		fmt.Fprintf(out, "No longer shared with %s.\n", f.args[1])
		return nil
	case sub == "unshare" && len(f.args) == 1 && f.group != "":
		if err := a.UnshareGroup(ctx, f.args[0], f.group); err != nil {
			return err
		}
		fmt.Fprintf(out, "No longer shared with the group %s.\n", f.group)
		return nil
	case sub == "transfer" && len(f.args) == 2:
		moved, err := a.Transfer(ctx, f.args[0], f.args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s now belongs to %s (it was %s's); its runs act as them and its webhook is off.\n", moved.AutomationID, moved.OwnerID, moved.PreviousOwnerID)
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
			switch {
			case s.GroupID != "" && s.Name != "":
				who = "group " + s.GroupID + " (" + s.Name + ")"
			case s.GroupID != "":
				who = "group " + s.GroupID
			case s.Email != "":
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
	case sub == "everyone" && len(f.args) == 0:
		autos, err := a.ListEveryones(ctx, f.away)
		if err != nil {
			return err
		}
		if len(autos) == 0 {
			fmt.Fprintln(out, "No one else's automations.")
		}
		for _, auto := range autos {
			owner := auto.OwnerID
			if o := auto.Owner; o != nil {
				if o.Name != "" {
					owner = o.Name + " <" + o.Email + ">"
				}
				if o.State != client.OwnerActive {
					owner += ", " + o.State
				}
			}
			fmt.Fprintf(out, "%s  %s (owner %s)\n", auto.ID, auto.Name, owner)
		}
		return nil
	}
	return errAutomationUsage
}
