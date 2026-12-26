package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func integDatabase(t *testing.T, c *Client, prefix string) string {
	t.Helper()
	db, err := c.CreateDatabase(context.Background(), fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.DeleteDatabase(context.Background(), db.ID) })
	return db.ID
}

// A read with a staleness bound written through one node is answered
// through the other with the same rows.
func TestSQLQueryWith_AReadWithinItsStalenessAnswers(t *testing.T) {
	ctx := context.Background()
	writer := New(integNodeURL(t, 1)).WithToken(integToken)
	reader := New(integNodeURL(t, 2)).WithToken(integToken)
	dbID := integDatabase(t, writer, "sdk_go_stale")
	if _, err := writer.SQLExec(ctx, dbID, "CREATE TABLE IF NOT EXISTS kv (k TEXT, v INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.SQLExec(ctx, dbID, "INSERT INTO kv (k, v) VALUES (?, ?)", "a", 1); err != nil {
		t.Fatal(err)
	}
	res, err := reader.SQLQueryWith(ctx, dbID, SQLQueryOpts{MaxStaleness: time.Hour}, "SELECT k, v FROM kv")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 || res.Rows[0][0].String() != "a" {
		t.Fatalf("SQLQueryWith answered %+v, want the row a", res.Rows)
	}
}

// A migration rolled back through the other node runs its down SQL once:
// its table is gone, a second rollback runs nothing and answers the same
// record, applying the version again keeps its ID, and a migration with no
// down SQL is refused 409.
func TestRollbackDatabaseMigration_RunsTheDownSQLOnce(t *testing.T) {
	ctx := context.Background()
	node1 := New(integNodeURL(t, 1)).WithToken(integToken)
	node2 := New(integNodeURL(t, 2)).WithToken(integToken)
	dbID := integDatabase(t, node1, "sdk_go_rollback")
	m, err := node1.ApplyDatabaseMigration(ctx, dbID, "20261224-000000-000", "notes", "CREATE TABLE IF NOT EXISTS notes (body TEXT)", "DROP TABLE notes")
	if err != nil {
		t.Fatal(err)
	}

	back, err := node2.RollbackDatabaseMigration(ctx, dbID, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != m.ID || back.RolledBackAt == nil {
		t.Fatalf("rollback answered %+v, want %s marked rolled back", back, m.ID)
	}
	res, err := node1.SQLQuery(ctx, dbID, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'notes'")
	if err != nil || res.Rows[0][0].String() != "0" {
		t.Fatalf("after the rollback the table count is %+v (%v), want 0", res, err)
	}
	again, err := node1.RollbackDatabaseMigration(ctx, dbID, m.ID)
	if err != nil || again.ID != m.ID || again.RolledBackAt == nil || *again.RolledBackAt != *back.RolledBackAt {
		t.Fatalf("a second rollback answered %+v, %v; want the same record", again, err)
	}

	reapplied, err := node2.ApplyDatabaseMigration(ctx, dbID, "20261224-000000-000", "notes", "CREATE TABLE IF NOT EXISTS notes (body TEXT)", "DROP TABLE notes")
	if err != nil || reapplied.ID != m.ID || reapplied.RolledBackAt != nil {
		t.Fatalf("applied again: %+v, %v; want the same ID, not rolled back", reapplied, err)
	}
	if _, err := node1.SQLExec(ctx, dbID, "INSERT INTO notes (body) VALUES ('back')"); err != nil {
		t.Fatalf("the table is not back: %v", err)
	}

	noDown, err := node1.ApplyDatabaseMigration(ctx, dbID, "20261224-000001-000", "more", "CREATE TABLE IF NOT EXISTS more (x)", "")
	if err != nil {
		t.Fatal(err)
	}
	var apiErr *APIError
	if _, err := node2.RollbackDatabaseMigration(ctx, dbID, noDown.ID); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("rollback without down SQL: %v, want 409", err)
	}
}

// A database exported through one node is a SQLite file of its rows alone,
// and imported through the other it is a new database with the same rows,
// blob and rowids; a file that is no database is refused 400.
func TestExportImportDatabase_ThroughBothNodes(t *testing.T) {
	ctx := context.Background()
	node1 := New(integNodeURL(t, 1)).WithToken(integToken)
	node2 := New(integNodeURL(t, 2)).WithToken(integToken)
	dbID := integDatabase(t, node1, "sdk_go_export")
	for _, s := range []string{
		"CREATE TABLE notes (body TEXT, photo BLOB)",
		"INSERT INTO notes (rowid, body, photo) VALUES (3, 'three', x'00ff'), (8, 'eight', NULL)",
	} {
		if _, err := node1.SQLExec(ctx, dbID, s); err != nil {
			t.Fatal(err)
		}
	}
	var file bytes.Buffer
	n, err := node2.ExportDatabase(ctx, dbID, &file)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(file.Len()) || !bytes.HasPrefix(file.Bytes(), []byte("SQLite format 3\x00")) {
		t.Fatalf("export wrote %d bytes, %d read, starting %q", n, file.Len(), file.Bytes()[:min(16, file.Len())])
	}
	imported, err := node1.ImportDatabase(ctx, fmt.Sprintf("sdk_go_imported_%d", time.Now().UnixNano()), &file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node1.DeleteDatabase(context.Background(), imported.ID) })
	res, err := node2.SQLQuery(ctx, imported.ID, "SELECT rowid, body, hex(photo) FROM notes ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 || res.Rows[0][0].String() != "3" || res.Rows[0][2].String() != "00FF" || res.Rows[1][1].String() != "eight" {
		t.Fatalf("the imported database reads %+v through node 2", res.Rows)
	}
	var apiErr *APIError
	if _, err := node2.ImportDatabase(ctx, "not_a_database", strings.NewReader("not a database")); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("import of a file that is no database: %v, want 400", err)
	}
	if _, err := node2.ExportDatabase(ctx, "db_01NOSUCHDATABASE00000000", io.Discard); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("export of no database: %v, want 404", err)
	}
}
