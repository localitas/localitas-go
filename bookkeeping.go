package client

// The bookkeeping table, schema_migrations, where a database records the
// migrations it has applied, changes shape the way every other table does:
// through a migration, never by statements of the migrator's own.
//
// The migrator creates the table in the shape it first had (version, name,
// applied_at), which every database made before has, and puts the
// bookkeeping migrations, versions 00000000-000000-NNN, before the
// database's own migrations. Each is applied when its version is not
// recorded and is recorded like any other, so a new database walks the same
// path as an old one: an old database's records are carried into the new
// shape, a new one's empty table is. Of migrators applying the same
// bookkeeping migration at once, one applies it; the others' transactions
// are skipped on their condition or fail, change nothing, and find it
// recorded. Its version never matches one the CLI makes, which are
// timestamps.
//
// The same migrations, in the same text, are in core's runner and in the
// migrators of localitas-python and localitas-node: an app's table and
// core's have one shape and one history. Their SQL is plain SQLite,
// gen_ulid() aside in a default no migrator relies on, so it applies alike
// through core and on any other SQLite: a record's ID is made in SQL from
// the moment it was made and random(), which core draws from the write's
// seed on every node.

// migrationsTableGenesis is the bookkeeping table as the migrator first
// made it; the bookkeeping migrations bring it to its current shape.
const migrationsTableGenesis = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at INTEGER NOT NULL
)`

// ulidOfCreatedAt is a ULID of the row's created_at (Unix seconds), in plain
// SQL: ten characters of its millisecond, then sixteen of random().
const ulidOfCreatedAt = `substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 45) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 40) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 35) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 30) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 25) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 20) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 15) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 10) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (((created_at * 1000) >> 5) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', ((created_at * 1000) & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1) ||
    substr('0123456789ABCDEFGHJKMNPQRSTVWXYZ', (random() & 31) + 1, 1)`

// bookkeepingMigrations are applied before a database's own migrations, in
// this order.
var bookkeepingMigrations = []Migration{{
	Version: "00000000-000000-000",
	Name:    "schema_migrations_ids",
	SQL: `-- Every record has its own internal ID and the moment it was made. A
-- migration's record stays keyed by its version and gains a ULID beside it;
-- one recorded before was made when it was applied, and its ULID is of then.
CREATE TABLE IF NOT EXISTS schema_migrations_next (
    version    TEXT PRIMARY KEY,
    id         TEXT NOT NULL UNIQUE DEFAULT (gen_ulid()),
    name       TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);

INSERT INTO schema_migrations_next (version, id, name, created_at)
SELECT version, ` + ulidOfCreatedAt + `, name, created_at
FROM (SELECT version, name, applied_at AS created_at FROM schema_migrations ORDER BY version);

DROP TABLE schema_migrations;

ALTER TABLE schema_migrations_next RENAME TO schema_migrations;
`,
}}

// recordInGenesis records the first bookkeeping migration, which the
// migrator records before its statements run: it meets the table in its
// first shape, and its statements carry the record into the new one.
const recordInGenesis = `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`

const recordRow = `INTO schema_migrations (version, name, created_at, id)
SELECT version, name, created_at, ` + ulidOfCreatedAt + `
FROM (SELECT ? AS version, ? AS name, ? AS created_at)`

// recordMigration records any later migration, with a ULID of the moment it
// was made; recordMigrationOnce records one unless it is recorded.
const (
	recordMigration     = "INSERT " + recordRow
	recordMigrationOnce = "INSERT OR IGNORE " + recordRow
)

// recordStatement is the statement that records the migration version,
// written before its statements run.
func recordStatement(version string) string {
	if version == bookkeepingMigrations[0].Version {
		return recordInGenesis
	}
	return recordMigration
}
