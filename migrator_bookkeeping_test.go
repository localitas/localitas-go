package client

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// ulidMillis is the instant a ULID was made at, in Unix milliseconds, or
// false when s is not a ULID.
func ulidMillis(s string) (int64, bool) {
	if len(s) != 26 {
		return 0, false
	}
	var ms int64
	for i, c := range s {
		v := strings.IndexRune(crockford, c)
		if v < 0 {
			return 0, false
		}
		if i < 10 {
			ms = ms<<5 | int64(v)
		}
	}
	return ms, true
}

type migrationRecord struct {
	version, id, name string
	createdAt         int64
}

func migrationRecords(t *testing.T, path string) []migrationRecord {
	t.Helper()
	rows, err := openMigratorDB(t, path).Query("SELECT version, id, name, created_at FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []migrationRecord
	for rows.Next() {
		var r migrationRecord
		if err := rows.Scan(&r.version, &r.id, &r.name, &r.createdAt); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A database whose migrations were recorded before records had IDs is
// brought to the new shape by a migration, recorded like any other: every
// record keeps its version and name, is made when it was applied, with a
// ULID of that moment, and no migration runs again.
func TestMigrator_UpgradesAnOldBookkeepingTableThroughAMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlitedb")
	db := openMigratorDB(t, path)
	for _, s := range []string{
		`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`,
		`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT, color TEXT)`,
		`INSERT INTO items (name) VALUES ('default')`,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES ('20260101-000000-000', 'tables', 1767225601), ('20260102-000000-000', 'seed', 1767312002), ('20260103-000000-000', 'column', 1767398403)`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	m, err := NewMigrator(db, migrationsFS(seedMigrations), "app")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	if got := queryString(t, db, "SELECT name FROM pragma_table_info('schema_migrations') ORDER BY cid"); got != "version,id,name,created_at" {
		t.Fatalf("schema_migrations columns = %q", got)
	}
	if got := queryString(t, db, "SELECT name FROM items"); got != "default" {
		t.Fatalf("items = %q: a migration ran again", got)
	}
	want := map[string]migrationRecord{
		"20260101-000000-000": {name: "tables", createdAt: 1767225601},
		"20260102-000000-000": {name: "seed", createdAt: 1767312002},
		"20260103-000000-000": {name: "column", createdAt: 1767398403},
	}
	records := migrationRecords(t, path)
	if len(records) != 4 || records[0].version != "00000000-000000-000" || records[0].name != "schema_migrations_ids" {
		t.Fatalf("records = %+v, want the bookkeeping migration and the three the database had", records)
	}
	ids := map[string]bool{}
	for _, r := range records {
		ms, ok := ulidMillis(r.id)
		if !ok {
			t.Fatalf("%s: id %q is not a ULID", r.version, r.id)
		}
		ids[r.id] = true
		w, old := want[r.version]
		if !old {
			continue
		}
		if r.name != w.name || r.createdAt != w.createdAt || ms != w.createdAt*1000 {
			t.Fatalf("%s = %+v (id of %d ms), want %q made at %d with an id of that moment", r.version, r, ms, w.name, w.createdAt)
		}
	}
	if len(ids) != len(records) {
		t.Fatalf("records share IDs: %+v", records)
	}

	if err := m.Run(context.Background()); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if again := migrationRecords(t, path); len(again) != len(records) || again[0] != records[0] || again[3] != records[3] {
		t.Fatalf("a second run changed the records:\nbefore %+v\nafter  %+v", records, again)
	}
}

// A new database gets the new shape through the same migration, applied
// first, and every record has a ULID of the moment it was made.
func TestMigrator_ANewDatabaseGetsTheNewShapeThroughTheMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlitedb")
	db := openMigratorDB(t, path)
	m, err := NewMigrator(db, migrationsFS(seedMigrations), "app")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := queryString(t, db, "SELECT name FROM pragma_table_info('schema_migrations') ORDER BY cid"); got != "version,id,name,created_at" {
		t.Fatalf("schema_migrations columns = %q", got)
	}
	records := migrationRecords(t, path)
	want := []string{"00000000-000000-000", "20260101-000000-000", "20260102-000000-000", "20260103-000000-000"}
	if len(records) != len(want) {
		t.Fatalf("records = %+v, want %v", records, want)
	}
	for i, r := range records {
		ms, ok := ulidMillis(r.id)
		if r.version != want[i] || !ok || r.createdAt <= 0 || ms != r.createdAt*1000 {
			t.Fatalf("record %d = %+v, want version %s with a ULID of its created_at", i, r, want[i])
		}
	}
}
