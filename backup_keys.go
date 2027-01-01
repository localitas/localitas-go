package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The cluster's backup keys: the master key the vault keeps, and the key
// slots every backup repository holds (an S3 backup drive's bucket among
// them), each the master key wrapped by a key a person keeps. Admin only.

// BackupKeySlot is a key slot as core shows it: nothing that opens it.
type BackupKeySlot struct {
	ID string `json:"id"`
	// Kind is "recovery" (the emergency kit's key) or "passphrase".
	Kind      string    `json:"kind"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

// BackupKeys is GET /api/cluster/backup/keys.
type BackupKeys struct {
	Slots []BackupKeySlot `json:"slots"`
	// KitIssued is whether an emergency kit was issued: its key is never
	// shown again.
	KitIssued bool `json:"kit_issued"`
}

// BackupKit is an emergency kit. RecoveryKey is shown in the answer that
// issues it and nowhere else: core keeps no copy.
type BackupKit struct {
	RecoveryKey  string        `json:"recovery_key"`
	RepositoryID string        `json:"repository_id"`
	Slot         BackupKeySlot `json:"slot"`
}

// BackupRepositoryWrite is how writing one S3 backup drive's repository,
// with the slots as they are, went; Error is empty when it was written.
type BackupRepositoryWrite struct {
	DriveID  string `json:"drive_id"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Error    string `json:"error,omitempty"`
}

// BackupKitIssued is POST /api/cluster/backup/kit.
type BackupKitIssued struct {
	Kit          BackupKit               `json:"kit"`
	Repositories []BackupRepositoryWrite `json:"repositories"`
}

// BackupKeyAdded is POST /api/cluster/backup/keys.
type BackupKeyAdded struct {
	Slot         BackupKeySlot           `json:"slot"`
	Repositories []BackupRepositoryWrite `json:"repositories"`
}

// BackupRepositoriesWritten is DELETE /api/cluster/backup/keys/{id}.
type BackupRepositoriesWritten struct {
	Repositories []BackupRepositoryWrite `json:"repositories"`
}

// BackupKeys lists the key slots, and whether the kit was issued.
func (c *Client) BackupKeys(ctx context.Context) (*BackupKeys, error) {
	var out BackupKeys
	if err := c.do(ctx, http.MethodGet, "/api/cluster/backup/keys", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// IssueBackupKit issues the emergency kit, whose recovery key is in the
// answer alone. The first kit names no slot; a later one names the
// recovery slot it replaces, which then opens nothing. A second kit that
// names none is refused (409).
func (c *Client) IssueBackupKit(ctx context.Context, replaces string) (*BackupKitIssued, error) {
	var out BackupKitIssued
	body := struct {
		Replaces string `json:"replaces,omitempty"`
	}{Replaces: replaces}
	if err := c.do(ctx, http.MethodPost, "/api/cluster/backup/kit", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AddBackupPassphrase adds a passphrase slot (at least 12 characters).
func (c *Client) AddBackupPassphrase(ctx context.Context, passphrase string) (*BackupKeyAdded, error) {
	var out BackupKeyAdded
	body := struct {
		Passphrase string `json:"passphrase"`
	}{Passphrase: passphrase}
	if err := c.do(ctx, http.MethodPost, "/api/cluster/backup/keys", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RemoveBackupKey removes key slot id from the cluster and every
// repository; the last slot is refused (409).
func (c *Client) RemoveBackupKey(ctx context.Context, id string) (*BackupRepositoriesWritten, error) {
	var out BackupRepositoriesWritten
	if err := c.do(ctx, http.MethodDelete, "/api/cluster/backup/keys/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
