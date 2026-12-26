package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

// filesResult is a read as core answers it: each value its storage class.
func filesResult() stmtResult {
	return stmtResult{Query: &client.SQLQueryResult{
		Columns: []string{"id", "name", "size"},
		Rows: [][]client.SQLValue{
			{client.SQLInt(1), client.SQLText("a.txt"), client.SQLNull()},
			{client.SQLInt(2), client.SQLText(`b, "c"`), client.SQLReal(2.5)},
		},
	}}
}

// typedResult holds a whole real and a blob of bytes that are no UTF-8.
func typedResult() stmtResult {
	return stmtResult{Query: &client.SQLQueryResult{
		Columns: []string{"r", "b"},
		Rows:    [][]client.SQLValue{{client.SQLReal(2), client.SQLBlob([]byte{0xff, 0, 'a'})}},
	}}
}

// infinityResult holds the reals JSON has no number for.
func infinityResult() stmtResult {
	return stmtResult{Query: &client.SQLQueryResult{
		Columns: []string{"r"},
		Rows:    [][]client.SQLValue{{client.SQLReal(math.Inf(1))}, {client.SQLReal(math.Inf(-1))}},
	}}
}

func render(t *testing.T, r stmtResult, opts renderOptions) string {
	t.Helper()
	var b bytes.Buffer
	if err := renderResult(&b, r, opts); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Every format, golden: JSON Lines documents, CSV/TSV with a header and
// NULL as an empty field, psql's table with NULL shown and numbers
// right-aligned, and expanded records.
func TestRenderGolden(t *testing.T) {
	write := stmtResult{Exec: &client.SQLExecResult{RowsAffected: 2, LastInsertID: 7}}
	empty := stmtResult{Query: &client.SQLQueryResult{Columns: []string{"id"}}}
	cases := []struct {
		name string
		r    stmtResult
		opts renderOptions
		want string
	}{
		{"json read", filesResult(), renderOptions{format: formatJSON}, `{"columns":["id","name","size"],"rows":[[1,"a.txt",null],[2,"b, \"c\"",2.5]],"row_count":2}` + "\n"},
		{"json write", write, renderOptions{format: formatJSON}, `{"rows_affected":2,"last_insert_id":7}` + "\n"},
		{"json empty", empty, renderOptions{format: formatJSON}, `{"columns":["id"],"rows":[],"row_count":0}` + "\n"},
		{"csv read", filesResult(), renderOptions{format: formatCSV}, "id,name,size\n1,a.txt,\n2,\"b, \"\"c\"\"\",2.5\n"},
		{"csv write", write, renderOptions{format: formatCSV}, "rows_affected,last_insert_id\n2,7\n"},
		{"tsv read", filesResult(), renderOptions{format: formatTSV}, "id\tname\tsize\n1\ta.txt\t\n2\t\"b, \"\"c\"\"\"\t2.5\n"},
		{"table read", filesResult(), renderOptions{format: formatTable}, " id |  name  | size\n" +
			"----+--------+------\n" +
			"  1 | a.txt  | NULL\n" +
			"  2 | b, \"c\" |  2.5\n" +
			"(2 rows)\n"},
		{"table write", write, renderOptions{format: formatTable}, "OK (2 rows affected)\n"},
		{"table one row", stmtResult{Query: &client.SQLQueryResult{Columns: []string{"n"}, Rows: [][]client.SQLValue{{client.SQLInt(1)}}}}, renderOptions{format: formatTable}, " n\n---\n 1\n(1 row)\n"},
		{"json typed", typedResult(), renderOptions{format: formatJSON}, `{"columns":["r","b"],"rows":[[2.0,{"base64":"/wBh"}]],"row_count":1}` + "\n"},
		{"csv typed", typedResult(), renderOptions{format: formatCSV}, "r,b\n2.0,\\xff0061\n"},
		{"json infinities", infinityResult(), renderOptions{format: formatJSON}, `{"columns":["r"],"rows":[[{"real":"Infinity"}],[{"real":"-Infinity"}]],"row_count":2}` + "\n"},
		{"csv infinities", infinityResult(), renderOptions{format: formatCSV}, "r\nInfinity\n-Infinity\n"},
		{"table typed", typedResult(), renderOptions{format: formatTable}, "  r  |    b\n-----+----------\n 2.0 | \\xff0061\n(1 row)\n"},
		{"expanded", filesResult(), renderOptions{format: formatTable, expanded: true}, "-[ RECORD 1 ]\nid   | 1\nname | a.txt\nsize | NULL\n-[ RECORD 2 ]\nid   | 2\nname | b, \"c\"\nsize | 2.5\n(2 rows)\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := render(t, tc.r, tc.opts); got != tc.want {
				t.Errorf("got\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

func TestParseSQLArgs(t *testing.T) {
	a, err := parseSQLArgs([]string{"--format", "csv", "--atomic", "-f", "x.sql", "notes"})
	if err != nil || a.format != formatCSV || !a.atomic || a.file != "x.sql" || a.database != "notes" || len(a.sql) != 0 {
		t.Fatalf("%+v %v", a, err)
	}
	a, err = parseSQLArgs([]string{"--format=json", "notes", "SELECT", "1"})
	if err != nil || a.format != formatJSON || strings.Join(a.sql, " ") != "SELECT 1" {
		t.Fatalf("%+v %v", a, err)
	}
	a, err = parseSQLArgs([]string{"notes", "SELECT", "-1"})
	if err != nil || strings.Join(a.sql, " ") != "SELECT -1" {
		t.Fatalf("SQL after the database is not read as flags: %+v %v", a, err)
	}
}

// Usage errors exit 2 before core is reached; a terminal on stdin with no
// SQL points at dbshell in one line instead of waiting for input; a core
// that cannot be found exits 4.
func TestSQLMain_UsageErrorsAndNoCore(t *testing.T) {
	notReached := func() (*client.Client, error) {
		t.Fatal("core was reached")
		return nil, nil
	}
	cases := []struct {
		args []string
		want string
	}{
		{nil, "a database name or ID is required"},
		{[]string{"--format", "xml", "files", "SELECT 1"}, `--format "xml"`},
		{[]string{"--nope", "files"}, "flag provided but not defined: -nope"},
		{[]string{"-f", "x.sql", "files", "SELECT 1"}, "not both"},
		{[]string{"-f", filepath.Join(t.TempDir(), "missing.sql"), "files"}, "no such file"},
		{[]string{"files", "  "}, "no SQL to run"},
	}
	for _, tc := range cases {
		var out, errs bytes.Buffer
		code := sqlMain(context.Background(), tc.args, sqlIO{in: strings.NewReader(""), out: &out, outTTY: true, errw: &errs}, notReached)
		if code != exitUsage || !strings.Contains(errs.String(), tc.want) {
			t.Errorf("%q: exit %d, stderr %q, want 2 and %q", tc.args, code, errs.String(), tc.want)
		}
	}

	var out, errs bytes.Buffer
	code := sqlMain(context.Background(), []string{"files"}, sqlIO{in: strings.NewReader(""), inTTY: true, out: &out, outTTY: true, errw: &errs}, notReached)
	if code != exitUsage || errs.String() != "Error: no SQL given; for an interactive shell run: localitas dbshell files\n" {
		t.Errorf("terminal without SQL: exit %d, stderr %q", code, errs.String())
	}

	errs.Reset()
	code = sqlMain(context.Background(), []string{"files", "SELECT 1"}, sqlIO{in: strings.NewReader(""), out: &out, errw: &errs}, func() (*client.Client, error) {
		return nil, client.ErrNoCoreURL
	})
	var doc errorDoc
	if code != exitUnreachable || json.Unmarshal(errs.Bytes(), &doc) != nil || !strings.Contains(doc.Error, "CORE_URL") {
		t.Errorf("no core: exit %d, stderr %q", code, errs.String())
	}
}

// Exit codes: core refusing the database (401, 403, 404) is 3, core not
// found, not answering or not able to answer now (503) 4, usage 2, any
// other failure 1.
func TestExitCode(t *testing.T) {
	refused := &url.Error{Op: "Post", URL: "http://127.0.0.1:1", Err: errors.New("connection refused")}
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
		{&client.APIError{StatusCode: 503}, exitUnreachable},
		{refused, exitUnreachable},
		{unreachableError{client.ErrNoCoreURL}, exitUnreachable},
		{&url.Error{Op: "Post", URL: "x", Err: context.Canceled}, exitSQLError},
		{errors.New("something else"), exitSQLError},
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
	if got := errorMessage(&client.APIError{StatusCode: 502}); got != "502 Bad Gateway" {
		t.Errorf("errorMessage of an empty body = %q", got)
	}
}

// A database name matching several of the caller's is a usage error naming
// them; one matching none is not found, naming the caller's.
func TestDatabaseMessages(t *testing.T) {
	dbs := []client.Database{{ID: "db_2", Name: "notes"}, {ID: "db_1", Name: "money"}}
	if got := notFoundMessage("nope", dbs); got != `database "nope" not found, or not yours; yours: money (db_1), notes (db_2)` {
		t.Errorf("not found = %q", got)
	}
	if got := notFoundMessage("nope", nil); !strings.Contains(got, "you have no databases") {
		t.Errorf("none = %q", got)
	}
	for in, want := range map[string]bool{"db_01J": true, "sys_filesystem": true, "notes": false, "dbnotes": false} {
		if looksLikeDatabaseID(in) != want {
			t.Errorf("looksLikeDatabaseID(%q) != %v", in, want)
		}
	}
	for in, want := range map[string]bool{"SELECT 1": true, "(SELECT 1)": true, "with x as (select 1) select * from x": true, "PRAGMA table_info(t)": true, "INSERT INTO t VALUES (1)": false, "": false} {
		if readsOnly(in) != want {
			t.Errorf("readsOnly(%q) != %v", in, want)
		}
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
