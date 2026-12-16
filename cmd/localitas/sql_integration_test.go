//go:build integration

// These run the built localitas command against a running core: the
// integration cluster's node, named by CORE_URL and LOCALITAS_API_TOKEN.
//
//	CORE_URL=http://127.0.0.1:<port> LOCALITAS_API_TOKEN=<token> \
//	  go test -tags integration -count=1 -run Integration ./cmd/localitas

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// liveCore is the core the integration tests run against.
func liveCore(t *testing.T) (string, string, *client.Client) {
	t.Helper()
	u, token := os.Getenv("CORE_URL"), os.Getenv("LOCALITAS_API_TOKEN")
	if u == "" || token == "" {
		t.Fatal("CORE_URL and LOCALITAS_API_TOKEN must name a running core")
	}
	return u, token, client.New(u).WithToken(token)
}

// liveDatabase makes a database of the caller's for one test, deleted
// after it.
func liveDatabase(t *testing.T, c *client.Client) client.Database {
	t.Helper()
	db, err := c.CreateDatabase(context.Background(), fmt.Sprintf("cli_%s_%d", strings.ToLower(t.Name()), time.Now().UTC().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.DeleteDatabase(context.Background(), db.ID) })
	return *db
}

// liveSQL runs `localitas sql args` against the live core.
func liveSQL(t *testing.T, coreURL, token, stdin string, args ...string) sqlRun {
	t.Helper()
	cmd := exec.Command(cliBinary(t), append([]string{"sql"}, args...)...)
	cmd.Env = append(os.Environ(), "CORE_URL="+coreURL, "LOCALITAS_API_TOKEN="+token)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	r := sqlRun{out: out.String(), errs: errs.String()}
	if exit, ok := err.(*exec.ExitError); ok {
		r.code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return r
}

// localitas sql against core: writes replicate through exec, reads come
// back as JSON Lines, --atomic applies all or none, core's refusal of
// BEGIN is a SQL error, and a database that is not there is exit 3.
func TestIntegration_SQL(t *testing.T) {
	coreURL, token, c := liveCore(t)
	db := liveDatabase(t, c)

	r := liveSQL(t, coreURL, token, "CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT, done INTEGER);\nINSERT INTO notes (title, done) VALUES ('milk', 0), (NULL, 1);\n", db.Name)
	if r.code != exitOK || strings.Count(r.out, "rows_affected") != 2 {
		t.Fatalf("seed: exit %d: %s%s", r.code, r.out, r.errs)
	}
	r = liveSQL(t, coreURL, token, "", db.ID, "SELECT id, title, done FROM notes ORDER BY id")
	want := `{"columns":["id","title","done"],"rows":[[1,"milk",0],[2,null,1]],"row_count":2}` + "\n"
	if r.code != exitOK || r.out != want {
		t.Fatalf("read: exit %d: %q %s, want %q", r.code, r.out, r.errs, want)
	}

	r = liveSQL(t, coreURL, token, "", "--atomic", db.Name, "INSERT INTO notes (title) VALUES ('kept?'); INSERT INTO nosuch VALUES (1)")
	if r.code != exitSQLError {
		t.Fatalf("failing --atomic: exit %d: %s%s", r.code, r.out, r.errs)
	}
	r = liveSQL(t, coreURL, token, "", "--format", "csv", db.Name, "SELECT count(*) AS n FROM notes")
	if r.out != "n\n2\n" {
		t.Fatalf("after the failed transaction: %q, want nothing applied", r.out)
	}
	r = liveSQL(t, coreURL, token, "", "--atomic", db.Name, "INSERT INTO notes (title) VALUES ('a'); INSERT INTO notes (title) VALUES ('b')")
	if r.code != exitOK || !strings.Contains(r.out, `"rows_affected":2`) {
		t.Fatalf("--atomic: exit %d: %s%s", r.code, r.out, r.errs)
	}

	r = liveSQL(t, coreURL, token, "", db.Name, "BEGIN; INSERT INTO notes (title) VALUES ('x'); COMMIT")
	var doc errorDoc
	if r.code != exitSQLError || json.Unmarshal([]byte(r.errs), &doc) != nil || doc.Statement != 1 || !strings.Contains(doc.Error, "BEGIN") {
		t.Fatalf("BEGIN: exit %d, stderr %q", r.code, r.errs)
	}

	r = liveSQL(t, coreURL, token, "", "no_such_database_name", "SELECT 1")
	if r.code != exitNotFound || !strings.Contains(r.errs, "no_such_database_name") {
		t.Fatalf("unknown name: exit %d, stderr %q", r.code, r.errs)
	}
	r = liveSQL(t, coreURL, token, "", "db_01JZZZZZZZZZZZZZZZZZZZZZZZ", "SELECT 1")
	if r.code != exitNotFound {
		t.Fatalf("unknown ID: exit %d, stderr %q", r.code, r.errs)
	}
	r = liveSQL(t, coreURL, "not-a-token", "", db.ID, "SELECT 1")
	if r.code != exitNotFound {
		t.Fatalf("refused token: exit %d, stderr %q", r.code, r.errs)
	}
}

// dbshell against core: BEGIN ... COMMIT lands as one replicated
// transaction, a failing COMMIT applies none of it, \d reads the schema
// through the query endpoint, and Ctrl-C cancels a long query.
func TestIntegration_DBShell(t *testing.T) {
	coreURL, token, c := liveCore(t)
	db := liveDatabase(t, c)
	if _, err := c.SQLExec(context.Background(), db.ID, "CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SQLExec(context.Background(), db.ID, "CREATE INDEX notes_title ON notes(title)"); err != nil {
		t.Fatal(err)
	}
	p := startShellAt(t, coreURL, token, shellEnv{}, db.Name)
	p.waitFor(`You are connected to database "` + db.Name + `"`)

	p.run("BEGIN;", "BEGIN")
	p.run("INSERT INTO notes (title) VALUES ('a');", "QUEUED (1")
	p.run("INSERT INTO notes (title) VALUES ('b');", "QUEUED (2")
	p.run("COMMIT;", "COMMIT (2 rows affected)")
	p.run("SELECT 'rows=' || count(*) AS n FROM notes;", "rows=2\n")

	p.run("BEGIN;", "BEGIN")
	p.run("INSERT INTO notes (title) VALUES ('c');", "QUEUED (1")
	p.run("INSERT INTO notes (title) VALUES (NULL);", "QUEUED (2")
	p.run("COMMIT;", "COMMIT failed: none of the transaction's 2 statements were applied")
	p.run("SELECT 'rows=' || count(*) AS n FROM notes;", "rows=2\n")

	p.run(`\d notes`, `Table "notes"`)
	p.waitFor("title  | TEXT")
	p.waitFor("notes_title")

	p.typeText("WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 100000000000) SELECT count(*) FROM c;\r")
	p.waitFor("running (Ctrl-C cancels)")
	p.typeText("\x03")
	p.waitFor("Canceled.")
	p.run("SELECT 'still' || '_here' AS s;", "still_here")

	p.typeText(`\q` + "\r")
	if code := p.exit(); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
