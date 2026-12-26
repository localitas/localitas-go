package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	client "github.com/localitas/localitas-go"
)

var errFilesUsage = errors.New("files usage")

const filesUsage = `Usage: localitas files <subcommand>

Subcommands:
  copy <node-id> <folder-id|root> <name> [--replace]
                             Copy a file, or a folder with what is in it, into the folder as <name>;
                             --replace takes over a file or folder of that name there
  upload <file> <folder-id|root> [<name>] [--rename|--replace]
                             Upload a file into the folder (as <name>, else its own name),
                             resumably: a dropped part goes on from where it stopped;
                             a taken name fails unless --rename or --replace
  add <node-id> [<folder-id|root>] [<name>]
                             Add a file or folder shared with you to your own files, as a
                             link in the folder (your root by default)
  quota                      Your storage use and quota
  quota <user-id>            A user's storage use and quota (admin)
  quota <user-id> set <bytes|unlimited|default>
                             Set a user's quota (admin)
`

// filesCommand copies managed files and reads and sets storage quotas, with
// the filesystem's REST API.
func filesCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errFilesUsage
	}
	switch {
	case args[0] == "copy" && (len(args) == 4 || len(args) == 5 && args[4] == "--replace"):
		n, err := c.CopyNode(ctx, args[1], client.CopyTo{ParentID: args[2], Name: args[3], Replace: len(args) == 5})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Copied to %s (%s, %d bytes).\n", n.ID, n.Path, n.Size)
		return nil
	case args[0] == "upload" && len(args) >= 3 && len(args) <= 5:
		return uploadCommand(ctx, c, args[1:], out)
	case args[0] == "add" && len(args) >= 2 && len(args) <= 4:
		parent, name := "root", ""
		if len(args) >= 3 {
			parent = args[2]
		}
		if len(args) == 4 {
			name = args[3]
		}
		n, err := c.AddToMyFiles(ctx, args[1], parent, name)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Added %s as %s (%s).\n", args[1], n.ID, n.Path)
		return nil
	case args[0] == "quota" && len(args) == 1:
		use, err := c.Quota(ctx)
		if err != nil {
			return err
		}
		printStorageUse(out, use)
		return nil
	case args[0] == "quota" && len(args) == 2:
		use, err := c.UserQuota(ctx, args[1])
		if err != nil {
			return err
		}
		printStorageUse(out, use)
		return nil
	case args[0] == "quota" && len(args) == 4 && args[2] == "set":
		var quota *int64
		switch args[3] {
		case "default":
		case "unlimited":
			zero := int64(0)
			quota = &zero
		default:
			n, err := strconv.ParseInt(args[3], 10, 64)
			if err != nil || n <= 0 {
				return fmt.Errorf("%s: the quota is a number of bytes above 0, unlimited or default", args[3])
			}
			quota = &n
		}
		use, err := c.SetUserQuota(ctx, args[1], quota)
		if err != nil {
			return err
		}
		printStorageUse(out, use)
		return nil
	}
	return errFilesUsage
}

// uploadCommand uploads file (args[0]) into folder args[1], as args[2] when
// it is a name, with --rename or --replace for a taken name.
func uploadCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	file, folder := args[0], args[1]
	name := filepath.Base(file)
	var opts client.UploadOptions
	for _, a := range args[2:] {
		switch a {
		case "--rename":
			opts.Conflict = "rename"
		case "--replace":
			opts.Conflict = "replace"
		default:
			if strings.HasPrefix(a, "--") {
				return errFilesUsage
			}
			name = a
		}
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("%s is a folder; upload its files", file)
	}
	n, err := c.UploadFile(ctx, folder, name, f, st.Size(), opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Uploaded %s (%s, %d bytes).\n", n.ID, n.Path, n.Size)
	return nil
}

func printStorageUse(out io.Writer, use *client.StorageUse) {
	quota := "unlimited"
	if use.QuotaBytes > 0 {
		quota = strconv.FormatInt(use.QuotaBytes, 10) + " bytes"
	}
	if !use.QuotaSet {
		quota += " (the default)"
	}
	fmt.Fprintf(out, "Used:  %d bytes\nQuota: %s\n", use.UsedBytes, quota)
}
