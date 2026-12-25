package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
