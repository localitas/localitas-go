package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// backup keys lists the slots without any key; a passphrase slot is added
// from a file through one node and removed through the other; a wrong
// count of arguments is usage. (The SDK's own suite issues the kit on the
// integration cluster; both suites run at once, so this one leaves the
// kit's slot alone.)
func TestBackupCommand_KeysAndPassphrase(t *testing.T) {
	ctx := context.Background()
	c := client.New(integNodeURL(t, 1)).WithToken(integToken)
	other := client.New(integNodeURL(t, 2)).WithToken(integToken)

	file := filepath.Join(t.TempDir(), "passphrase.txt")
	if err := os.WriteFile(file, []byte("a passphrase for the CLI's test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := backupCommand(ctx, c, []string{"add-passphrase", "--passphrase-file", file}, &out); err != nil {
		t.Fatal(err)
	}
	added := regexp.MustCompile(`Passphrase slot (\S+) added`).FindStringSubmatch(out.String())
	if added == nil {
		t.Fatalf("add-passphrase printed:\n%s", out.String())
	}
	out.Reset()
	if err := backupCommand(ctx, other, []string{"keys"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), added[1]+"  passphrase") || strings.Contains(out.String(), "a passphrase for the CLI") {
		t.Fatalf("keys:\n%s", out.String())
	}
	// A second passphrase, so the first is not the cluster's last slot
	// (the last one stays).
	out.Reset()
	if err := backupCommand(ctx, c, []string{"add-passphrase", "--passphrase-file", file}, &out); err != nil {
		t.Fatal(err)
	}
	second := regexp.MustCompile(`Passphrase slot (\S+) added`).FindStringSubmatch(out.String())
	if second == nil {
		t.Fatalf("add-passphrase printed:\n%s", out.String())
	}
	out.Reset()
	if err := backupCommand(ctx, other, []string{"remove-key", added[1]}, &out); err != nil || !strings.Contains(out.String(), "opens nothing from now on") {
		t.Fatalf("remove-key: %v\n%s", err, out.String())
	}
	if err := backupCommand(ctx, c, []string{"remove-key", added[1]}, &out); err == nil {
		t.Fatal("removing the slot again was taken")
	}
	keys, err := c.BackupKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = backupCommand(ctx, c, []string{"remove-key", second[1]}, &out)
	if len(keys.Slots) == 1 {
		if err == nil || !strings.Contains(err.Error(), "last key slot") {
			t.Fatalf("removing the cluster's last slot: %v", err)
		}
	} else if err != nil {
		t.Fatalf("remove the second passphrase: %v", err)
	}
	for _, bad := range [][]string{{}, {"kit", "--replaces"}, {"kit", "extra"}, {"add-passphrase", file}, {"remove-key"}, {"keys", "extra"}} {
		if err := backupCommand(ctx, c, bad, &out); !errors.Is(err, errBackupUsage) {
			t.Errorf("backup %v: %v, want usage", bad, err)
		}
	}
}

// The kit is printed with its key, the warning that it is shown once, where
// each drive's backups are (and which were not written yet) and how to read
// them back.
func TestPrintBackupKit(t *testing.T) {
	var out bytes.Buffer
	printBackupKit(&out, &client.BackupKitIssued{
		Kit: client.BackupKit{RecoveryKey: "AAAAA-BBBBB", RepositoryID: "repo-1", Slot: client.BackupKeySlot{ID: "slot-1", Kind: "recovery", CreatedAt: time.Now().UTC()}},
		Repositories: []client.BackupRepositoryWrite{
			{DriveID: "d1", Name: "Offsite", Location: "s3://b/p/localitas-backup"},
			{DriveID: "d2", Name: "Other", Location: "s3://c/localitas-backup", Error: "unreachable"},
		},
	})
	for _, want := range []string{"shown this once", "Recovery key:  AAAAA-BBBBB", "repo-1 (key slot slot-1)", "Offsite: s3://b/p/localitas-backup", "(not written yet: unreachable)", "localitas-core backup restore-s3"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the kit lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	printBackupKit(&out, &client.BackupKitIssued{Kit: client.BackupKit{RecoveryKey: "K"}})
	if !strings.Contains(out.String(), "no S3 backup drive yet") {
		t.Fatalf("a kit with no drive:\n%s", out.String())
	}
}
