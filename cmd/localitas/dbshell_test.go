package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	client "github.com/localitas/localitas-go"
)

// A newline (ctrl+j), which a Return typed while the pager had the terminal
// arrives as, is Return: it runs a complete line, and breaks an incomplete
// statement onto its next line. A plain j is still a j.
func TestShellModel_ANewlineIsReturn(t *testing.T) {
	newline := tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}
	model := func(typed string) shellModel {
		m := newShellModel(&session{format: formatTable}, loadHistory(filepath.Join(t.TempDir(), "sql_history")), "")
		m.input.SetValue(typed)
		return m
	}

	next, _ := model(`\x`).Update(newline)
	if m := next.(shellModel); !m.busy || m.input.Value() != "" {
		t.Fatalf(`\x then a newline: busy %v, input %q; want it run`, m.busy, m.input.Value())
	}

	next, _ = model("SELECT 1").Update(newline)
	if m := next.(shellModel); m.busy || m.input.Value() != "SELECT 1\n" {
		t.Fatalf("an incomplete statement then a newline: busy %v, input %q; want the next line", m.busy, m.input.Value())
	}

	next, _ = model("SELECT ").Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m := next.(shellModel); m.busy || m.input.Value() != "SELECT j" {
		t.Fatalf("a j: busy %v, input %q", m.busy, m.input.Value())
	}
}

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

// The transaction buffer, with nothing sent: BEGIN opens it and says the
// caveat once, writes (a CTE that writes among them) are queued, \c waits
// for the transaction to end, ROLLBACK drops it, an empty COMMIT sends
// nothing, \q drops an open one. What COMMIT sends is checked against core
// in its integration tests.
func TestSession_TransactionBuffer(t *testing.T) {
	s := &session{format: formatTable, db: database{ID: "db_x", Name: "files"}}
	ctx := context.Background()
	run := func(input, want string) shellReply {
		t.Helper()
		r := s.run(ctx, input)
		if !strings.Contains(r.text, want) {
			t.Fatalf("%q gave %q, want %q", input, r.text, want)
		}
		return r
	}

	if s.prompt() != (promptState{name: "files"}) {
		t.Fatalf("prompt = %+v", s.prompt())
	}
	run("BEGIN;", "Note: core runs each write")
	if !s.prompt().inTx {
		t.Fatal("no transaction open after BEGIN")
	}
	run("BEGIN;", "WARNING: a transaction is already open")
	run("INSERT INTO files (name) VALUES ('a'); UPDATE files SET name = 'b';", "QUEUED (2 in this transaction")
	run(`\c other`, "a transaction is open")
	if want := []string{"INSERT INTO files (name) VALUES ('a')", "UPDATE files SET name = 'b'"}; strings.Join(s.tx.stmts, "|") != strings.Join(want, "|") {
		t.Fatalf("queued %q", s.tx.stmts)
	}
	run("ROLLBACK;", "ROLLBACK (2 statements not sent)")
	if s.prompt().inTx || len(s.tx.stmts) != 0 {
		t.Fatalf("after ROLLBACK: %+v", s.tx)
	}

	if r := run("begin transaction", "BEGIN"); strings.Contains(r.text, "Note:") {
		t.Error("the caveat was said twice")
	}
	run("COMMIT", "COMMIT (nothing to send)")
	run("COMMIT", "WARNING: there is no transaction open")
	run("ROLLBACK", "WARNING: there is no transaction open")

	run("START TRANSACTION;", "BEGIN")
	run("DELETE FROM files;", "QUEUED (1")
	r := run(`\q`, "ROLLBACK: the open transaction's 1 statement was not sent")
	if !r.quit || s.prompt().inTx {
		t.Errorf("quit %v, still in a transaction %v", r.quit, s.prompt().inTx)
	}
}

// The meta-commands that only change the session: display, format, output
// file, \e of the last statement, help and an unknown command.
func TestSession_LocalMetaCommands(t *testing.T) {
	s := &session{format: formatTable}
	ctx := context.Background()
	cases := []struct{ in, want string }{
		{`\x`, "Expanded display is on."},
		{`\x off`, "Expanded display is off."},
		{`\timing on`, "Timing is on."},
		{`\pset format json`, "Output format is json."},
		{`\pset format xml`, `want table, csv or json, not "xml"`},
		{`\pset`, `usage: \pset format`},
		{`\?`, `\d <table>`},
		{`\nosuch`, `invalid command \nosuch`},
		{`\i`, `usage: \i <file>`},
		{`\c`, "You are not connected to a database."},
		{"SELECT 1;", `no database: connect to one with \c <name>`},
	}
	for _, tc := range cases {
		if r := s.run(ctx, tc.in); !strings.Contains(r.text, tc.want) {
			t.Errorf("%q gave %q, want %q", tc.in, r.text, tc.want)
		}
	}
	if !s.timing || s.expanded || s.format != formatJSON {
		t.Errorf("session = %+v", s)
	}

	out := filepath.Join(t.TempDir(), "out.txt")
	s.run(ctx, `\o `+out)
	if s.out == nil {
		t.Fatal(`\o did not open the file`)
	}
	s.run(ctx, `\o`)
	if s.out != nil {
		t.Fatal(`\o without a file did not go back to the terminal`)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}

	s.last = "SELECT 42"
	if r := s.run(ctx, `\e`); r.edit == nil || *r.edit != "SELECT 42;" {
		t.Errorf(`\e = %v`, r.edit)
	}
}

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;:?<=>]*[ -/]*[@-~]`)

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
