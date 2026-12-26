package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// db migrations list shows a migration applied, rollback runs its down SQL
// and says so, list then shows it rolled back; a wrong count of arguments
// is usage.
func TestDBCommand_MigrationsListAndRollback(t *testing.T) {
	ctx := context.Background()
	c := client.New(integNodeURL(t, 2)).WithToken(integToken)
	db, err := c.CreateDatabase(ctx, fmt.Sprintf("cli_rollback_%d", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.DeleteDatabase(context.Background(), db.ID) })
	m, err := client.New(integNodeURL(t, 1)).WithToken(integToken).ApplyDatabaseMigration(ctx, db.ID, "20261224-000000-000", "notes", "CREATE TABLE IF NOT EXISTS notes (body TEXT)", "DROP TABLE notes")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := dbCommand(ctx, c, []string{"migrations", "list", db.Name}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), m.ID+"  20261224-000000-000  notes  applied ") {
		t.Fatalf("list printed %q", out.String())
	}
	out.Reset()
	if err := dbCommand(ctx, c, []string{"migrations", "rollback", db.ID, m.ID}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "Rolled back 20261224-000000-000 of "+db.Name+".\n") || !strings.Contains(out.String(), "rolled back 20") {
		t.Fatalf("rollback printed %q", out.String())
	}
	out.Reset()
	if err := dbCommand(ctx, c, []string{"migrations", "list", db.ID}, &out); err != nil || !strings.Contains(out.String(), "  notes  rolled back ") {
		t.Fatalf("list after the rollback printed %q, %v", out.String(), err)
	}
	if err := dbCommand(ctx, c, []string{"migrations", "rollback", db.ID}, &out); !errors.Is(err, errDBUsage) {
		t.Fatalf("rollback with no ID = %v, want usage", err)
	}
}

// db export writes a database through one node to a file, db import makes
// it a new database through the other under the name asked, or the file's.
func TestDBCommand_ExportAndImport(t *testing.T) {
	ctx := context.Background()
	node1 := client.New(integNodeURL(t, 1)).WithToken(integToken)
	node2 := client.New(integNodeURL(t, 2)).WithToken(integToken)
	db, err := node1.CreateDatabase(ctx, fmt.Sprintf("cli_export_%d", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node1.DeleteDatabase(context.Background(), db.ID) })
	if _, err := node1.SQLExec(ctx, db.ID, "CREATE TABLE kv (k TEXT PRIMARY KEY, v INTEGER) WITHOUT ROWID"); err != nil {
		t.Fatal(err)
	}
	if _, err := node1.SQLExec(ctx, db.ID, "INSERT INTO kv VALUES ('a', 1), ('b', 2)"); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "kv-copy.sqlitedb")
	var out bytes.Buffer
	if err := dbCommand(ctx, node2, []string{"export", db.Name, "-o", file}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "Exported "+db.Name+" to "+file+" (") {
		t.Fatalf("export printed %q", out.String())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) != 0 {
		t.Fatalf("export left %v beside its file", left)
	}
	for _, args := range [][]string{{"import", file, "--name", fmt.Sprintf("cli_named_%d", time.Now().UnixNano())}, {"import", file}} {
		out.Reset()
		if err := dbCommand(ctx, node1, args, &out); err != nil {
			t.Fatal(err)
		}
		rest, ok := strings.CutPrefix(out.String(), "Imported "+file+" as ")
		name, id, cut := strings.Cut(rest, " (")
		id = strings.TrimSuffix(id, ").\n")
		if !ok || !cut || !strings.HasPrefix(id, "db_") {
			t.Fatalf("import printed %q", out.String())
		}
		t.Cleanup(func() { _ = node1.DeleteDatabase(context.Background(), id) })
		if len(args) == 2 && name != "kv-copy" {
			t.Fatalf("an import without --name is named %q, want the file's, kv-copy", name)
		}
		res, err := node2.SQLQuery(ctx, id, "SELECT k, v FROM kv ORDER BY k")
		if err != nil || len(res.Rows) != 2 || res.Rows[1][1].String() != "2" {
			t.Fatalf("%v: the imported database reads %+v (%v) through node 2", args, res, err)
		}
	}
	if err := dbCommand(ctx, node1, []string{"export", db.Name, "-o"}, &out); !errors.Is(err, errDBUsage) {
		t.Fatalf("export with -o and no file = %v, want usage", err)
	}
	if err := dbCommand(ctx, node1, []string{"import", file, "--name"}, &out); !errors.Is(err, errDBUsage) {
		t.Fatalf("import with --name and no name = %v, want usage", err)
	}
}
