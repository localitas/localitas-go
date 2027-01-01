package client

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// issueReplacing issues a kit, replacing the recovery slot the cluster has
// (a run before, or the CLI's suite at the same moment, issued one): a
// slot another replaced first, or a first kit another issued first, is read
// again.
func issueReplacing(t *testing.T, c *Client) (*BackupKitIssued, string) {
	t.Helper()
	ctx := context.Background()
	var lastErr error
	for range 5 {
		keys, err := c.BackupKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		replaces := ""
		for _, s := range keys.Slots {
			if s.Kind == "recovery" {
				replaces = s.ID
			}
		}
		issued, err := c.IssueBackupKit(ctx, replaces)
		if err == nil {
			return issued, replaces
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || (apiErr.StatusCode != http.StatusNotFound && apiErr.StatusCode != http.StatusConflict) {
			t.Fatalf("issue the kit (replacing %q): %v", replaces, err)
		}
		lastErr = err
	}
	t.Fatalf("issue the kit: another kept replacing it: %v", lastErr)
	return nil, ""
}

// The backup keys through the SDK on the integration cluster: an admin
// issues the emergency kit through one node (replacing the one a run before
// issued, as a lost kit is replaced), and a second kit that names none is
// refused through the other, without the key; the kit's key is in no list.
// A passphrase slot is added and removed; a slot that is not there is not
// found; a user who is not an admin reaches none of it.
func TestBackupKeys_ThroughTheSDK(t *testing.T) {
	ctx := context.Background()
	admin1 := New(integNodeURL(t, 1)).WithToken(integToken)
	admin2 := New(integNodeURL(t, 2)).WithToken(integToken)
	bob := New(integNodeURL(t, 1)).WithToken(bobToken)
	status := func(err error) int {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return apiErr.StatusCode
		}
		return 0
	}

	issued, replaces := issueReplacing(t, admin1)
	key := issued.Kit.RecoveryKey
	if strings.Count(key, "-") != 10 || issued.Kit.Slot.Kind != "recovery" || issued.Kit.RepositoryID == "" {
		t.Fatalf("the kit %+v", issued.Kit)
	}
	if _, err := admin2.IssueBackupKit(ctx, ""); status(err) != http.StatusConflict || strings.Contains(err.Error(), key) {
		t.Fatalf("a second kit through the other node: %v, want 409 without the key", err)
	}
	after, err := admin2.BackupKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range after.Slots {
		if s.ID == replaces {
			t.Fatalf("the replaced slot %s is still listed", replaces)
		}
		found = found || s.ID == issued.Kit.Slot.ID
	}
	if !after.KitIssued || !found {
		t.Fatalf("the keys after the kit: %+v", after)
	}

	added, err := admin2.AddBackupPassphrase(ctx, "a passphrase for the SDK's test")
	if err != nil || added.Slot.Kind != "passphrase" {
		t.Fatalf("add a passphrase: %+v, %v", added, err)
	}
	if _, err := admin1.AddBackupPassphrase(ctx, "too short"); status(err) != http.StatusBadRequest {
		t.Fatalf("a short passphrase: %v, want 400", err)
	}
	if _, err := admin1.RemoveBackupKey(ctx, added.Slot.ID); err != nil {
		t.Fatalf("remove the passphrase: %v", err)
	}
	if _, err := admin1.RemoveBackupKey(ctx, added.Slot.ID); status(err) != http.StatusNotFound {
		t.Fatalf("remove it again: %v, want 404", err)
	}

	if _, err := bob.BackupKeys(ctx); status(err) != http.StatusForbidden {
		t.Fatalf("bob lists the keys: %v, want 403", err)
	}
	if _, err := bob.IssueBackupKit(ctx, issued.Kit.Slot.ID); status(err) != http.StatusForbidden {
		t.Fatalf("bob issues a kit: %v, want 403", err)
	}
}
