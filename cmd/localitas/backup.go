package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	client "github.com/localitas/localitas-go"
)

var errBackupUsage = errors.New("backup usage")

const backupUsage = `Usage: localitas backup <subcommand>

The cluster's backup keys (admin). Each key slot opens every S3 backup
drive's copies without the cluster; localitas-core backup restore-s3 reads
them back on any Mac.

Subcommands:
  keys                          The key slots, and whether the emergency kit was issued
  kit [--replaces <slot>]       Issue the emergency kit: its recovery key is printed this once.
                                A later kit names the recovery slot it replaces
  add-passphrase --passphrase-file <file>
                                Add a passphrase slot, the passphrase read from the file
  remove-key <slot>             Remove a key slot; the last one stays
`

// backupCommand reads and changes the cluster's backup keys, with the API
// the Settings page's Backup Keys panel uses.
func backupCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errBackupUsage
	}
	switch {
	case args[0] == "keys" && len(args) == 1:
		keys, err := c.BackupKeys(ctx)
		if err != nil {
			return err
		}
		if keys.KitIssued {
			fmt.Fprintln(out, "The emergency kit was issued.")
		} else {
			fmt.Fprintln(out, "No emergency kit yet: localitas backup kit issues it.")
		}
		for _, s := range keys.Slots {
			fmt.Fprintf(out, "%s  %-10s  made %s\n", s.ID, s.Kind, s.CreatedAt.UTC().Format("2006-01-02 15:04 MST"))
		}
		return nil
	case args[0] == "kit" && (len(args) == 1 || (len(args) == 3 && args[1] == "--replaces")):
		replaces := ""
		if len(args) == 3 {
			replaces = args[2]
		}
		issued, err := c.IssueBackupKit(ctx, replaces)
		if err != nil {
			return err
		}
		printBackupKit(out, issued)
		return nil
	case args[0] == "add-passphrase" && len(args) == 3 && args[1] == "--passphrase-file":
		data, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		added, err := c.AddBackupPassphrase(ctx, strings.TrimRight(string(data), "\r\n"))
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Passphrase slot %s added.\n", added.Slot.ID)
		printRepositoryWrites(out, added.Repositories)
		return nil
	case args[0] == "remove-key" && len(args) == 2:
		written, err := c.RemoveBackupKey(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Key slot %s removed: it opens nothing from now on.\n", args[1])
		printRepositoryWrites(out, written.Repositories)
		return nil
	}
	return errBackupUsage
}

func printBackupKit(out io.Writer, issued *client.BackupKitIssued) {
	fmt.Fprintln(out, "EMERGENCY KIT: write this down or print it now. It is shown this once; Localitas keeps no copy.")
	fmt.Fprintln(out)
	fmt.Fprintf(out, "Recovery key:  %s\n", issued.Kit.RecoveryKey)
	fmt.Fprintf(out, "Repository:    %s (key slot %s)\n", issued.Kit.RepositoryID, issued.Kit.Slot.ID)
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Where the backups are:")
	if len(issued.Repositories) == 0 {
		fmt.Fprintln(out, "  no S3 backup drive yet: each one made from now on holds this key's slot")
	}
	printRepositoryWrites(out, issued.Repositories)
	fmt.Fprintln(out)
	fmt.Fprintln(out, "To read a drive's copies with nothing but its bucket and this key:")
	fmt.Fprintln(out, "  AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... localitas-core backup restore-s3 \\")
	fmt.Fprintln(out, "    --endpoint URL --bucket NAME --prefix PREFIX --recovery-key-file FILE --to FOLDER")
}

func printRepositoryWrites(out io.Writer, writes []client.BackupRepositoryWrite) {
	for _, w := range writes {
		if w.Error != "" {
			fmt.Fprintf(out, "  %s: %s (not written yet: %s)\n", w.Name, w.Location, w.Error)
			continue
		}
		fmt.Fprintf(out, "  %s: %s\n", w.Name, w.Location)
	}
}
