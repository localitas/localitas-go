package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	client "github.com/localitas/localitas-go"
)

var errDBUsage = errors.New("db usage")

const dbUsage = `Usage: localitas db <subcommand>

Subcommands:
  migrations list <db>            A database's migrations: ID, version, applied, rolled back
  migrations rollback <db> <id>   Run migration <id>'s down SQL and record it rolled back (write)
  export <db> [-o <file>]         The whole database as a SQLite file, to <file> (default <name>.sqlitedb; - for stdout)
  import <file> [--name <name>]   A SQLite file as a new database (write); its name defaults to the file's

<db> is a database's name or ID; <id> is a migration's ID, as migrations list shows it.
`

// dbCommand lists a data-API database's migrations and rolls one back, and
// exports and imports a whole database.
func dbCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) >= 2 && args[0] == "export" {
		return dbExport(ctx, c, args[1:], out)
	}
	if len(args) >= 2 && args[0] == "import" {
		return dbImport(ctx, c, args[1:], out)
	}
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

// dbExport writes a database to a file: export <db> [-o <file>].
func dbExport(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	ref, dest := args[0], ""
	switch {
	case len(args) == 3 && args[1] == "-o":
		dest = args[2]
	case len(args) != 1:
		return errDBUsage
	}
	db, err := resolveDatabase(ctx, c, ref)
	if err != nil {
		return err
	}
	if dest == "-" {
		_, err := c.ExportDatabase(ctx, db.ID, out)
		return err
	}
	if dest == "" {
		dest = db.Name + ".sqlitedb"
	}
	// Written beside its name and renamed once whole: an export cut off
	// leaves no file that looks like a database.
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := c.ExportDatabase(ctx, db.ID, tmp)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return err
	}
	fmt.Fprintf(out, "Exported %s to %s (%d bytes).\n", db.Name, dest, n)
	return nil
}

// dbImport makes a new database from a file: import <file> [--name <name>].
func dbImport(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	path, name := args[0], ""
	switch {
	case len(args) == 3 && args[1] == "--name":
		name = args[2]
	case len(args) != 1:
		return errDBUsage
	}
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	db, err := c.ImportDatabase(ctx, name, f)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Imported %s as %s (%s).\n", path, db.Name, db.ID)
	return nil
}

func printMigration(out io.Writer, m client.DatabaseMigration) {
	state := "applied " + time.Unix(m.AppliedAt, 0).UTC().Format(time.RFC3339)
	if m.RolledBackAt != nil {
		state = "rolled back " + time.Unix(*m.RolledBackAt, 0).UTC().Format(time.RFC3339)
	}
	fmt.Fprintf(out, "%s  %s  %s  %s\n", m.ID, m.Version, m.Description, state)
}
