package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	client "github.com/localitas/localitas-go"
)

var errDBUsage = errors.New("db usage")

const dbUsage = `Usage: localitas db <subcommand>

Subcommands:
  migrations list <db>            A database's migrations: ID, version, applied, rolled back
  migrations rollback <db> <id>   Run migration <id>'s down SQL and record it rolled back (write)

<db> is a database's name or ID; <id> is a migration's ID, as migrations list shows it.
`

// dbCommand lists a data-API database's migrations and rolls one back.
func dbCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) < 3 || args[0] != "migrations" {
		return errDBUsage
	}
	switch {
	case args[1] == "list" && len(args) == 3:
		db, err := resolveDatabase(ctx, c, args[2])
		if err != nil {
			return err
		}
		migrations, err := c.ListDatabaseMigrations(ctx, db.ID)
		if err != nil {
			return err
		}
		for _, m := range migrations {
			printMigration(out, m)
		}
		return nil
	case args[1] == "rollback" && len(args) == 4:
		db, err := resolveDatabase(ctx, c, args[2])
		if err != nil {
			return err
		}
		m, err := c.RollbackDatabaseMigration(ctx, db.ID, args[3])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Rolled back %s of %s.\n", m.Version, db.Name)
		printMigration(out, *m)
		return nil
	}
	return errDBUsage
}

func printMigration(out io.Writer, m client.DatabaseMigration) {
	state := "applied " + time.Unix(m.AppliedAt, 0).UTC().Format(time.RFC3339)
	if m.RolledBackAt != nil {
		state = "rolled back " + time.Unix(*m.RolledBackAt, 0).UTC().Format(time.RFC3339)
	}
	fmt.Fprintf(out, "%s  %s  %s  %s\n", m.ID, m.Version, m.Description, state)
}
