package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

func TestParseMeta(t *testing.T) {
	cases := []struct {
		in   string
		want metaCommand
	}{
		{`\dt`, metaCommand{name: "dt", args: []string{}}},
		{`  \d  users `, metaCommand{name: "d", args: []string{"users"}, rest: "users"}},
		{`\x on`, metaCommand{name: "x", args: []string{"on"}, rest: "on"}},
		{`\i /tmp/my file.sql`, metaCommand{name: "i", args: []string{"/tmp/my", "file.sql"}, rest: "/tmp/my file.sql"}},
		{`\pset format csv`, metaCommand{name: "pset", args: []string{"format", "csv"}, rest: "format csv"}},
	}
	for _, tc := range cases {
		got := parseMeta(tc.in)
		if got.name != tc.want.name || got.rest != tc.want.rest || strings.Join(got.args, "|") != strings.Join(tc.want.args, "|") {
			t.Errorf("parseMeta(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestAliasMeta(t *testing.T) {
	cases := []struct {
		in   string
		name string
		arg  string
		ok   bool
	}{
		{"SHOW DATABASES;", "l", "", true},
		{"show tables", "dt", "", true},
		{"DESCRIBE `items`;", "d", "items", true},
		{"desc items", "d", "items", true},
		{`USE "shop";`, "c", "shop", true},
		{"SELECT 1", "", "", false},
		{"USE", "", "", false},
		{"SHOW CREATE TABLE x", "", "", false},
	}
	for _, tc := range cases {
		m, ok := aliasMeta(tc.in)
		if ok != tc.ok || m.name != tc.name || m.rest != tc.arg {
			t.Errorf("aliasMeta(%q) = %+v %v", tc.in, m, ok)
		}
	}
}

func TestTxControl(t *testing.T) {
	cases := map[string]int{
		"BEGIN":                     txBegin,
		"begin transaction;":        txBegin,
		"BEGIN IMMEDIATE":           txBegin,
		"START TRANSACTION":         txBegin,
		"COMMIT":                    txCommit,
		"end transaction":           txCommit,
		"ROLLBACK":                  txRollback,
		"rollback work;":            txRollback,
		"ROLLBACK TO SAVEPOINT a":   txNone,
		"BEGIN; INSERT":             txNone,
		"SELECT 'BEGIN'":            txNone,
		"COMMIT AND CHAIN":          txNone,
		"END IF":                    txNone,
		"CREATE TABLE begin (x)":    txNone,
		"UPDATE t SET x = 'COMMIT'": txNone,
	}
	for in, want := range cases {
		if got := txControl(in); got != want {
			t.Errorf("txControl(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestCompletions(t *testing.T) {
	schema := schemaInfo{
		tables:    []string{"items", "owners"},
		columns:   map[string][]string{"items": {"id", "owner_id", "title"}, "owners": {"id", "email"}},
		databases: []string{"files", "shop"},
	}
	cases := []struct {
		line      string
		wantStart int
		want      []string
	}{
		{"SELECT * FROM it", 14, []string{"items"}},
		{"SELECT * FROM ", 14, []string{"items", "owners"}},
		{"SELECT items.ti", 7, []string{"items.title"}},
		{"SELECT owners.", 7, []string{"owners.email", "owners.id"}},
		{"sel", 0, []string{"select"}},
		{"SEL", 0, []string{"SELECT"}},
		{"SELECT em", 7, []string{"email"}},
		{"SELECT ow", 7, []string{"owner_id", "owners"}},
		{`\d`, 0, []string{`\d`, `\dt`}},
		{`\c sh`, 3, []string{"shop"}},
		{"USE f", 4, []string{"files"}},
		{`\d ow`, 3, []string{"owners"}},
		{"SELECT ", 7, nil},
		{"SELECT zz", 7, nil},
	}
	for _, tc := range cases {
		line := []rune(tc.line)
		start, got := completions(line, len(line), schema)
		if start != tc.wantStart || strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("completions(%q) = %d %q, want %d %q", tc.line, start, got, tc.wantStart, tc.want)
		}
	}
	start, got := completions([]rune("SELECT ti FROM items"), 9, schema)
	if start != 7 || strings.Join(got, "|") != "time|title" {
		t.Errorf("mid-line: %d %q", start, got)
	}
}

// The history keeps entries across sessions, a statement of several lines
// as one entry, skips a repeat of the last, walks back and forth keeping
// the draft, and Ctrl-R finds the newest match, then older ones.
func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".localitas", "sql_history")
	h := loadHistory(path)
	for _, e := range []string{"SELECT 1;", "SELECT\n  'two';", "SELECT 1;", `\dt`, `\dt`} {
		if err := h.add(e); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("history file: %v %v", info, err)
	}

	h = loadHistory(path)
	if want := []string{"SELECT 1;", "SELECT\n  'two';", "SELECT 1;", `\dt`}; strings.Join(h.entries, "|") != strings.Join(want, "|") {
		t.Fatalf("entries = %q, want %q", h.entries, want)
	}
	if e, _ := h.prev("draft"); e != `\dt` {
		t.Errorf("prev = %q", e)
	}
	h.prev("")
	if e, _ := h.prev(""); e != "SELECT\n  'two';" {
		t.Errorf("prev prev prev = %q", e)
	}
	h.next()
	h.next()
	if e, _ := h.next(); e != "draft" {
		t.Errorf("back to the draft = %q", e)
	}
	if _, ok := h.next(); ok {
		t.Error("next past the draft")
	}

	i, ok := h.search("SELECT", len(h.entries))
	if !ok || i != 2 {
		t.Fatalf("search = %d %v", i, ok)
	}
	if i, ok = h.search("SELECT", i); !ok || i != 1 {
		t.Fatalf("older match = %d %v", i, ok)
	}
	if _, ok = h.search("nothing like it", len(h.entries)); ok {
		t.Error("search found a non-match")
	}

	for i := 0; i < historyLimit+5; i++ {
		h.add(strings.Repeat("x", i%7+1) + string(rune('a'+i%26)))
	}
	if h = loadHistory(path); len(h.entries) != historyLimit {
		t.Errorf("kept %d entries, want %d", len(h.entries), historyLimit)
	}
}

// shellSession is a dbshell session on d's database name, as the shell
// holds it.
func shellSession(t *testing.T, d *dataServer, name string) *session {
	t.Helper()
	s := &session{c: d.client(), format: formatTable}
	db, err := resolveDatabase(context.Background(), s.c, name)
	if err != nil {
		t.Fatal(err)
	}
	s.db = db
	return s
}

// The transaction buffer: writes wait for COMMIT and go in one request,
// reads run at once, a CTE that writes is kept too, \c waits for the
// transaction to end, \q drops it.
func TestSession_TransactionBuffer(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("files", filesSetup)
	d.addDatabase("other")
	s := shellSession(t, d, "files")
	ctx := context.Background()
	run := func(input, want string) shellReply {
		t.Helper()
		r := s.run(ctx, input)
		if !strings.Contains(r.text, want) {
			t.Fatalf("%q gave %q, want %q", input, r.text, want)
		}
		return r
	}

	run("BEGIN;", "Note: core runs each write")
	if !s.prompt().inTx {
		t.Fatal("no transaction open after BEGIN")
	}
	run("INSERT INTO files (name) VALUES ('a'); WITH x AS (SELECT 'b' AS n) INSERT INTO files (name) SELECT n FROM x;", "QUEUED (2 in this transaction")
	run("SELECT count(*) AS n FROM files;", "(1 row)")
	run(`\c other`, "a transaction is open")
	if r := run("COMMIT;", "COMMIT (2 rows affected)"); !r.schemaChanged {
		t.Error("COMMIT did not mark the schema as changed")
	}
	var txs []string
	for _, c := range d.recorded() {
		if strings.HasPrefix(c, "tx ") || strings.HasPrefix(c, "exec ") {
			txs = append(txs, c)
		}
	}
	if len(txs) != 1 || txs[0] != "tx "+id+": INSERT INTO files (name) VALUES ('a') | WITH x AS (SELECT 'b' AS n) INSERT INTO files (name) SELECT n FROM x" {
		t.Fatalf("writes sent: %q", txs)
	}

	if r := run("BEGIN", "BEGIN"); strings.Contains(r.text, "Note:") {
		t.Error("the caveat was said twice")
	}
	run("DELETE FROM files;", "QUEUED (1")
	r := run(`\q`, "ROLLBACK: the open transaction's 1 statement was not sent")
	if !r.quit || s.prompt().inTx {
		t.Errorf("quit %v, still in a transaction %v", r.quit, s.prompt().inTx)
	}
	run("COMMIT", "WARNING: there is no transaction open")
	run("ROLLBACK", "WARNING: there is no transaction open")
}

// \pset format json gives one JSON document per statement, as localitas
// sql does; \x shows a record per block.
func TestSession_FormatsAndExpanded(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup, filesRows)
	s := shellSession(t, d, "files")
	ctx := context.Background()
	s.run(ctx, `\pset format json`)
	r := s.run(ctx, "SELECT id, name FROM files WHERE id = 1;")
	var doc queryDoc
	if err := json.Unmarshal([]byte(r.text), &doc); err != nil || doc.RowCount != 1 || doc.Columns[1] != "name" {
		t.Fatalf("json = %q (%v)", r.text, err)
	}
	s.run(ctx, `\pset format table`)
	s.run(ctx, `\x on`)
	r = s.run(ctx, "SELECT id, name, size FROM files ORDER BY id;")
	want := "-[ RECORD 1 ]\nid   | 1\nname | a.txt\nsize | NULL\n-[ RECORD 2 ]\nid   | 2\nname | b, \"c\"\nsize | 2.5\n(2 rows)\n"
	if r.text != want {
		t.Errorf("expanded:\n%q\nwant\n%q", r.text, want)
	}
}

// The statement being typed is coloured by chroma's SQL lexer, line by
// line, its text unchanged.
func TestHighlightSQL(t *testing.T) {
	src := "SELECT name\nFROM files WHERE note = 'a\nb';"
	lines := highlightSQL(src)
	if len(lines) != 3 {
		t.Fatalf("lines = %q", lines)
	}
	if !strings.Contains(lines[0], "\x1b[") {
		t.Errorf("SELECT is not coloured: %q", lines[0])
	}
	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = ansiSeq.ReplaceAllString(l, "")
	}
	if strings.Join(plain, "\n") != src {
		t.Errorf("text changed: %q", plain)
	}
}

// dbshell without a terminal on stdin refuses before it reaches core.
func TestDBShellMain_RefusesAPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	w.Close()
	var out, errs bytes.Buffer
	reached := false
	code := dbshellMain([]string{"files"}, r, &out, &errs, func() (*client.Client, error) {
		reached = true
		return nil, nil
	})
	if code != exitUsage || reached || !strings.Contains(errs.String(), "localitas sql") {
		t.Errorf("exit %d, reached core %v, stderr %q", code, reached, errs.String())
	}
}
