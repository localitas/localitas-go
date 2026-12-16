package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

// sqlRun is one run of `localitas sql`: what it wrote and its exit code.
type sqlRun struct {
	out, errs string
	code      int
}

// runSQL runs `localitas sql args` against d with stdin given; stdout is a
// terminal when outTTY.
func runSQL(t *testing.T, d *dataServer, stdin string, outTTY bool, args ...string) sqlRun {
	t.Helper()
	var out, errs bytes.Buffer
	sio := sqlIO{in: strings.NewReader(stdin), out: &out, outTTY: outTTY, errw: &errs}
	code := sqlMain(context.Background(), args, sio, func() (*client.Client, error) { return d.client(), nil })
	return sqlRun{out: out.String(), errs: errs.String(), code: code}
}

const filesSetup = `CREATE TABLE files (id INTEGER PRIMARY KEY, name TEXT NOT NULL, size REAL)`

var filesRows = `INSERT INTO files (id, name, size) VALUES (1, 'a.txt', NULL), (2, 'b, "c"', 2.5)`

// A read goes to query and a write to exec, which replicates it; without a
// terminal the output is JSON Lines, one document per statement.
func TestSQL_JSONLinesOneDocumentPerStatement(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("files", filesSetup, filesRows)

	r := runSQL(t, d, "", false, "files", "SELECT id, name, size FROM files ORDER BY id;", "UPDATE files SET size = 3 WHERE id = 1")
	if r.code != exitOK {
		t.Fatalf("exit %d: %s", r.code, r.errs)
	}
	want := `{"columns":["id","name","size"],"rows":[[1,"a.txt",null],[2,"b, \"c\"",2.5]],"row_count":2}` + "\n" +
		`{"rows_affected":1,"last_insert_id":0}` + "\n"
	if r.out != want {
		t.Errorf("output:\n%s\nwant:\n%s", r.out, want)
	}
	calls := []string{"query " + id + ": SELECT id, name, size FROM files ORDER BY id", "exec " + id + ": UPDATE files SET size = 3 WHERE id = 1"}
	if got := d.recorded(); strings.Join(got, "\n") != strings.Join(calls, "\n") {
		t.Errorf("calls = %q, want %q", got, calls)
	}
}

// On a terminal the default is a table; --format picks any format anywhere.
func TestSQL_FormatsGolden(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup, filesRows)
	query := "SELECT id, name, size FROM files ORDER BY id"
	cases := []struct {
		name   string
		outTTY bool
		args   []string
		want   string
	}{
		{"terminal default", true, []string{"files", query}, " id |  name  | size\n" +
			"----+--------+------\n" +
			"  1 | a.txt  | NULL\n" +
			"  2 | b, \"c\" |  2.5\n" +
			"(2 rows)\n"},
		{"csv", false, []string{"--format", "csv", "files", query}, "id,name,size\n1,a.txt,\n2,\"b, \"\"c\"\"\",2.5\n"},
		{"tsv", false, []string{"--format=tsv", "files", query}, "id\tname\tsize\n1\ta.txt\t\n2\t\"b, \"\"c\"\"\"\t2.5\n"},
		{"json on a terminal", true, []string{"--format", "json", "files", query}, `{"columns":["id","name","size"],"rows":[[1,"a.txt",null],[2,"b, \"c\"",2.5]],"row_count":2}` + "\n"},
		{"csv write", false, []string{"--format", "csv", "files", "UPDATE files SET size = 1"}, "rows_affected,last_insert_id\n2,0\n"},
		{"table write", false, []string{"--format", "table", "files", "DELETE FROM files"}, "OK (2 rows affected)\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runSQL(t, d, "", tc.outTTY, tc.args...)
			if r.code != exitOK {
				t.Fatalf("exit %d: %s", r.code, r.errs)
			}
			if r.out != tc.want {
				t.Errorf("output:\n%q\nwant:\n%q", r.out, tc.want)
			}
		})
	}
}

// An empty result is still a document: no rows, its columns kept.
func TestSQL_EmptyResultJSON(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup)
	r := runSQL(t, d, "", false, "files", "SELECT id FROM files")
	if want := `{"columns":["id"],"rows":[],"row_count":0}` + "\n"; r.out != want {
		t.Errorf("output %q, want %q", r.out, want)
	}
}

// SQL comes from the arguments, else -f, else stdin, statements split at
// their ';' and run in order.
func TestSQL_ReadsSQLFromFileAndStdin(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup)
	file := filepath.Join(t.TempDir(), "seed.sql")
	if err := os.WriteFile(file, []byte("INSERT INTO files (name) VALUES ('x');\n-- a comment; with a ;\nINSERT INTO files (name) VALUES ('y;z');\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := runSQL(t, d, "", false, "-f", file, "files"); r.code != exitOK || strings.Count(r.out, "rows_affected") != 2 {
		t.Fatalf("-f: exit %d: %s%s", r.code, r.out, r.errs)
	}
	r := runSQL(t, d, "SELECT name\n  FROM files\n  ORDER BY id;\n", false, "--format", "csv", "files")
	if r.code != exitOK || r.out != "name\nx\ny;z\n" {
		t.Fatalf("stdin: exit %d: %q %s", r.code, r.out, r.errs)
	}
}

// A failed statement stops the run with exit 1 and, with JSON, an error
// document on stderr naming the statement; what ran before it stays.
func TestSQL_SQLErrorExitsOneWithItsStatement(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup)
	r := runSQL(t, d, "", false, "files", "INSERT INTO files (name) VALUES ('kept'); INSERT INTO nosuch VALUES (1); INSERT INTO files (name) VALUES ('never')")
	if r.code != exitSQLError {
		t.Fatalf("exit %d, want 1", r.code)
	}
	var doc errorDoc
	if err := json.Unmarshal([]byte(r.errs), &doc); err != nil || doc.Statement != 2 || !strings.Contains(doc.Error, "no such table: nosuch") {
		t.Fatalf("stderr = %q (%v)", r.errs, err)
	}
	if strings.Count(r.out, "\n") != 1 {
		t.Errorf("stdout = %q, want the first statement's document only", r.out)
	}
	if r := runSQL(t, d, "", false, "--format", "csv", "files", "SELECT name FROM files"); r.out != "name\nkept\n" {
		t.Errorf("rows after the failure: %q", r.out)
	}
	r = runSQL(t, d, "", true, "files", "SELECT * FROM nosuch")
	if r.code != exitSQLError || r.errs != "Error in statement 1: no such table: nosuch\n" {
		t.Errorf("text error: exit %d, stderr %q", r.code, r.errs)
	}
}

// --atomic sends every statement in one request: one failing applies none.
func TestSQL_AtomicAppliesAllOrNone(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("files", filesSetup)
	r := runSQL(t, d, "", false, "--atomic", "files", "INSERT INTO files (name) VALUES ('a'); INSERT INTO files (name) VALUES ('b')")
	if r.code != exitOK || r.out != `{"rows_affected":2,"last_insert_id":2}`+"\n" {
		t.Fatalf("exit %d: %q %s", r.code, r.out, r.errs)
	}
	if got := d.recorded(); len(got) != 1 || got[0] != "tx "+id+": INSERT INTO files (name) VALUES ('a') | INSERT INTO files (name) VALUES ('b')" {
		t.Fatalf("calls = %q, want one transaction", got)
	}
	r = runSQL(t, d, "", false, "--atomic", "files", "INSERT INTO files (name) VALUES ('c'); INSERT INTO files (nope) VALUES (1)")
	if r.code != exitSQLError || !strings.Contains(r.errs, `"statement":0`) {
		t.Fatalf("exit %d, stderr %q", r.code, r.errs)
	}
	if r := runSQL(t, d, "", false, "--format", "csv", "files", "SELECT name FROM files ORDER BY id"); r.out != "name\na\nb\n" {
		t.Errorf("rows = %q, want the failed transaction to have applied nothing", r.out)
	}
}

// A database is named by its name or its ID; a name that matches none of
// the caller's is exit 3 naming theirs, one that matches several exit 2
// naming those; an ID core does not let the caller reach is exit 3.
func TestSQL_DatabaseResolution(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("files", filesSetup)
	twin1 := d.addDatabase("twin")
	twin2 := d.addDatabase("twin")

	if r := runSQL(t, d, "", false, id, "SELECT 1"); r.code != exitOK {
		t.Fatalf("by ID: exit %d %s", r.code, r.errs)
	}
	r := runSQL(t, d, "", false, "nope", "SELECT 1")
	if r.code != exitNotFound || !strings.Contains(r.errs, `database \"nope\" not found`) || !strings.Contains(r.errs, "files ("+id+")") {
		t.Errorf("unknown name: exit %d, stderr %q", r.code, r.errs)
	}
	r = runSQL(t, d, "", false, "twin", "SELECT 1")
	if r.code != exitUsage || !strings.Contains(r.errs, twin1) || !strings.Contains(r.errs, twin2) {
		t.Errorf("ambiguous name: exit %d, stderr %q", r.code, r.errs)
	}
	r = runSQL(t, d, "", false, "db_99", "SELECT 1")
	if r.code != exitNotFound || !strings.Contains(r.errs, "database not found: db_99") {
		t.Errorf("unknown ID: exit %d, stderr %q", r.code, r.errs)
	}
	var out, errs bytes.Buffer
	code := sqlMain(context.Background(), []string{"files", "SELECT 1"}, sqlIO{in: strings.NewReader(""), out: &out, errw: &errs}, func() (*client.Client, error) {
		return client.New(d.url()).WithToken("someone-else"), nil
	})
	if code != exitNotFound {
		t.Errorf("refused token: exit %d, stderr %q", code, errs.String())
	}
}

// Usage errors exit 2; a terminal on stdin with no SQL points at dbshell
// in one line instead of waiting for input.
func TestSQL_UsageErrors(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup)
	cases := []struct {
		args []string
		want string
	}{
		{nil, "a database name or ID is required"},
		{[]string{"--format", "xml", "files", "SELECT 1"}, `--format "xml"`},
		{[]string{"--nope", "files"}, "flag provided but not defined: -nope"},
		{[]string{"-f", "x.sql", "files", "SELECT 1"}, "not both"},
		{[]string{"-f", filepath.Join(t.TempDir(), "missing.sql"), "files"}, "no such file"},
	}
	for _, tc := range cases {
		r := runSQL(t, d, "", true, tc.args...)
		if r.code != exitUsage || !strings.Contains(r.errs, tc.want) {
			t.Errorf("%q: exit %d, stderr %q, want 2 and %q", tc.args, r.code, r.errs, tc.want)
		}
	}

	var out, errs bytes.Buffer
	code := sqlMain(context.Background(), []string{"files"}, sqlIO{in: strings.NewReader(""), inTTY: true, out: &out, outTTY: true, errw: &errs}, func() (*client.Client, error) { return d.client(), nil })
	if code != exitUsage || errs.String() != "Error: no SQL given; for an interactive shell run: localitas dbshell files\n" {
		t.Errorf("terminal without SQL: exit %d, stderr %q", code, errs.String())
	}
	if len(d.recorded()) != 0 {
		t.Errorf("usage errors reached core: %q", d.recorded())
	}
}

// Exit codes: core refusing the database (401, 403, 404) is 3, any other
// failure 1, usage 2.
func TestExitCode(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{nil, exitOK},
		{&client.APIError{StatusCode: 400}, exitSQLError},
		{&client.APIError{StatusCode: 401}, exitNotFound},
		{&client.APIError{StatusCode: 403}, exitNotFound},
		{&client.APIError{StatusCode: 404}, exitNotFound},
		{&client.APIError{StatusCode: 500}, exitSQLError},
		{errors.New("connection refused"), exitSQLError},
		{usageError{"x"}, exitUsage},
		{notFoundError{"x"}, exitNotFound},
	}
	for _, tc := range cases {
		if got := exitCode(tc.err); got != tc.want {
			t.Errorf("exitCode(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}
	if got := errorMessage(&client.APIError{StatusCode: 400, Body: `{"error":"no such table: x"}`}); got != "no such table: x" {
		t.Errorf("errorMessage = %q", got)
	}
}

// Statements split at ';' outside strings, comments and trigger bodies; a
// BEGIN that starts a statement is a statement of its own.
func TestSplitSQL(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"SELECT 1; SELECT 'a;b'", []string{"SELECT 1", "SELECT 'a;b'"}},
		{"BEGIN; INSERT INTO t VALUES (1); COMMIT;", []string{"BEGIN", "INSERT INTO t VALUES (1)", "COMMIT"}},
		{"begin transaction;\nend;", []string{"begin transaction", "end"}},
		{"CREATE TRIGGER tr AFTER INSERT ON t BEGIN UPDATE t SET x = CASE WHEN 1 THEN 2 END; DELETE FROM u; END; SELECT 2",
			[]string{"CREATE TRIGGER tr AFTER INSERT ON t BEGIN UPDATE t SET x = CASE WHEN 1 THEN 2 END; DELETE FROM u; END", "SELECT 2"}},
		{"SELECT 1 /* ; */; -- ;\nSELECT 2", []string{"SELECT 1", "SELECT 2"}},
	}
	for _, tc := range cases {
		if got := splitSQL(tc.in); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("splitSQL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for in, want := range map[string]bool{
		"SELECT 1;":         true,
		"SELECT 1":          false,
		"SELECT ';'":        false,
		"SELECT 1; -- done": true,
		"CREATE TRIGGER tr AFTER INSERT ON t BEGIN DELETE FROM u;": false,
		"   ": false,
	} {
		if got := sqlComplete(in); got != want {
			t.Errorf("sqlComplete(%q) = %v, want %v", in, got, want)
		}
	}
}
