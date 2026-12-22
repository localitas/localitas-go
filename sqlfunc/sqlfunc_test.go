package sqlfunc

import (
	"database/sql"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"golang.org/x/text/unicode/norm"
)

const testDriver = "sqlite3_sqlfunc_test"

func init() {
	sql.Register(testDriver, &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		return Register(c, Stock)
	}})
}

// A migration naming every function, as an app's may (a gen_ulid()
// default, an fs_fold() index), runs on a connection the functions are
// registered on, and each answers as core's databases do.
func TestRegister_AMigrationUsingEveryFunctionRuns(t *testing.T) {
	db, err := sql.Open(testDriver, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS names (id TEXT PRIMARY KEY NOT NULL DEFAULT (gen_ulid()), name TEXT NOT NULL, token BLOB NOT NULL DEFAULT (randomblob(8)), n INTEGER NOT NULL DEFAULT (random()))`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_names_fold ON names(fs_fold(name))`,
		`INSERT INTO names (name) VALUES ('` + norm.NFC.String("Café") + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var id, folded string
	var token []byte
	if err := db.QueryRow(`SELECT id, fs_fold(name), token FROM names`).Scan(&id, &folded, &token); err != nil {
		t.Fatal(err)
	}
	if len(id) != 26 || folded != norm.NFC.String("café") || len(token) != 8 {
		t.Fatalf("id %q, fs_fold %q, token %d bytes", id, folded, len(token))
	}
	if got := FoldName(norm.NFD.String("CAFÉ")); got != folded {
		t.Fatalf("FoldName of the NFD spelling = %q, want %q", got, folded)
	}
}
