package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	client "github.com/localitas/localitas-go"
)

// session is what dbshell holds between the inputs a person submits: the
// database, how results are shown, where they go, and the statements of an
// open transaction. It draws nothing: run returns what to show.
type session struct {
	c        *client.Client
	db       database
	format   string
	expanded bool
	timing   bool

	// out is the file \o sends results to; nil sends them to the terminal.
	out     io.WriteCloser
	tx      txBuffer
	toldTx  bool
	last    string
	nesting int
}

// txBuffer holds the writes typed between BEGIN and COMMIT: core runs each
// write as one replicated transaction and refuses BEGIN, so dbshell sends
// them together, as one atomic request, at COMMIT.
type txBuffer struct {
	open  bool
	stmts []string
}

// shellReply is what one submitted input gave: the text to show, in order;
// whether the shell quits; a statement to edit (\e); whether the schema may
// have changed, so completion reads it again.
type shellReply struct {
	text          string
	quit          bool
	edit          *string
	schemaChanged bool
}

// promptState is what the prompt shows: the database and an open
// transaction.
type promptState struct {
	name string
	inTx bool
}

func (s *session) prompt() promptState {
	name := s.db.Name
	if name == "" {
		name = "(none)"
	}
	return promptState{name: name, inTx: s.tx.open}
}

// shellOut gathers what one input shows, results going to \o's file when
// one is set.
type shellOut struct {
	s             *session
	text          bytes.Buffer
	schemaChanged bool
}

func (o *shellOut) say(format string, args ...any) {
	fmt.Fprintf(&o.text, format, args...)
	if !strings.HasSuffix(format, "\n") {
		o.text.WriteByte('\n')
	}
}

func (o *shellOut) fail(err error) {
	o.say("ERROR: %s", errorMessage(err))
}

// result shows a statement's result in the session's format.
func (o *shellOut) result(r stmtResult) {
	var w io.Writer = &o.text
	if o.s.out != nil {
		w = o.s.out
	}
	if err := renderResult(w, r, renderOptions{format: o.s.format, expanded: o.s.expanded}); err != nil {
		o.fail(err)
	}
}

// run handles one submitted input: a meta-command, or statements.
func (s *session) run(ctx context.Context, input string) shellReply {
	o := &shellOut{s: s}
	reply := shellReply{}
	trimmed := strings.TrimSpace(input)
	switch {
	case trimmed == "":
	case strings.HasPrefix(trimmed, `\`):
		s.meta(ctx, parseMeta(trimmed), o, &reply)
	default:
		s.statements(ctx, trimmed, o, &reply)
	}
	reply.text = o.text.String()
	reply.schemaChanged = reply.schemaChanged || o.schemaChanged
	return reply
}

// statements runs each statement of raw: a MySQL-style command as its
// meta-command, BEGIN/COMMIT/ROLLBACK on the transaction buffer, and the
// rest against the database.
func (s *session) statements(ctx context.Context, raw string, o *shellOut, reply *shellReply) {
	for _, stmt := range splitSQL(raw) {
		if m, ok := aliasMeta(stmt); ok {
			s.meta(ctx, m, o, reply)
			if reply.quit {
				return
			}
			continue
		}
		if err := s.statement(ctx, stmt, o); err != nil {
			if errors.Is(err, context.Canceled) {
				o.say("Canceled.")
			} else {
				o.fail(err)
			}
			return
		}
	}
}

// statement runs one SQL statement, or keeps it for COMMIT.
func (s *session) statement(ctx context.Context, stmt string, o *shellOut) error {
	switch txControl(stmt) {
	case txBegin:
		if s.tx.open {
			o.say("WARNING: a transaction is already open")
			return nil
		}
		s.tx = txBuffer{open: true}
		o.say("BEGIN")
		if !s.toldTx {
			s.toldTx = true
			o.say("Note: core runs each write as one replicated transaction, so the writes until COMMIT are kept here and sent together, as one atomic request, at COMMIT. Reads inside the transaction do not see its uncommitted writes, and other people's writes can land in between.")
		}
		return nil
	case txCommit:
		return s.commit(ctx, o)
	case txRollback:
		if !s.tx.open {
			o.say("WARNING: there is no transaction open")
			return nil
		}
		n := len(s.tx.stmts)
		s.tx = txBuffer{}
		o.say("ROLLBACK (%d %s not sent)", n, plural(int64(n), "statement", "statements"))
		return nil
	}
	if s.db.ID == "" {
		return errors.New(`no database: connect to one with \c <name> (\l lists yours)`)
	}
	s.last = stmt
	start := time.Now()
	defer s.timed(o, start)
	if s.tx.open {
		return s.inTransaction(ctx, stmt, o)
	}
	res, err := runStatement(ctx, s.c, s.db.ID, stmt)
	if err != nil {
		return err
	}
	if res.Exec != nil && changesSchema(stmt) {
		o.schemaChanged = true
	}
	o.result(res)
	return nil
}

// inTransaction runs a read now, on what is committed, and keeps a write
// (a CTE that writes among them) for COMMIT.
func (s *session) inTransaction(ctx context.Context, stmt string, o *shellOut) error {
	if readsOnly(stmt) {
		res, err := s.c.SQLQuery(ctx, s.db.ID, stmt)
		if err == nil {
			o.result(stmtResult{Query: res})
			return nil
		}
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || !strings.Contains(apiErr.Body, "exec endpoint") {
			return err
		}
	}
	s.tx.stmts = append(s.tx.stmts, stmt)
	o.say("QUEUED (%d in this transaction, sent at COMMIT)", len(s.tx.stmts))
	return nil
}

// commit sends the transaction's writes as one atomic request.
func (s *session) commit(ctx context.Context, o *shellOut) error {
	if !s.tx.open {
		o.say("WARNING: there is no transaction open")
		return nil
	}
	stmts := s.tx.stmts
	s.tx = txBuffer{}
	if len(stmts) == 0 {
		o.say("COMMIT (nothing to send)")
		return nil
	}
	start := time.Now()
	defer s.timed(o, start)
	res, err := runAtomic(ctx, s.c, s.db.ID, stmts)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		o.fail(err)
		o.say("COMMIT failed: none of the transaction's %d %s applied", len(stmts), plural(int64(len(stmts)), "statement was", "statements were"))
		return nil
	}
	o.schemaChanged = true
	o.say("COMMIT (%d %s affected)", res.Exec.RowsAffected, plural(res.Exec.RowsAffected, "row", "rows"))
	return nil
}

func (s *session) timed(o *shellOut, start time.Time) {
	if s.timing {
		o.say("Time: %.3f ms", float64(time.Since(start).Microseconds())/1000)
	}
}

// changesSchema reports whether stmt may change the tables completion
// offers.
func changesSchema(stmt string) bool {
	switch firstWord(stmt) {
	case "CREATE", "DROP", "ALTER":
		return true
	}
	return false
}

// The transaction-control statements dbshell handles itself.
const (
	txNone = iota
	txBegin
	txCommit
	txRollback
)

// txControl tells whether stmt begins, commits or rolls back a transaction:
// BEGIN [DEFERRED|IMMEDIATE|EXCLUSIVE] [TRANSACTION], START TRANSACTION,
// COMMIT|END [TRANSACTION], ROLLBACK [TRANSACTION]. ROLLBACK TO a savepoint
// is none of them.
func txControl(stmt string) int {
	words := strings.Fields(strings.ToUpper(strings.TrimRight(strings.TrimSpace(stmt), ";")))
	if len(words) == 0 {
		return txNone
	}
	rest := words[1:]
	only := func(allowed ...string) bool {
		for _, w := range rest {
			found := false
			for _, a := range allowed {
				found = found || w == a
			}
			if !found {
				return false
			}
		}
		return true
	}
	switch words[0] {
	case "BEGIN":
		if only("DEFERRED", "IMMEDIATE", "EXCLUSIVE", "TRANSACTION", "WORK") {
			return txBegin
		}
	case "START":
		if len(rest) == 1 && rest[0] == "TRANSACTION" {
			return txBegin
		}
	case "COMMIT", "END":
		if only("TRANSACTION", "WORK") {
			return txCommit
		}
	case "ROLLBACK":
		if only("TRANSACTION", "WORK") {
			return txRollback
		}
	}
	return txNone
}

// metaCommand is a backslash command: its name without the backslash, and
// its arguments. rest is everything after the name, for a file name that
// holds spaces.
type metaCommand struct {
	name string
	args []string
	rest string
}

// parseMeta reads a backslash command: `\d users` is d with one argument.
func parseMeta(line string) metaCommand {
	line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), `\`))
	name, rest, _ := strings.Cut(line, " ")
	rest = strings.TrimSpace(rest)
	return metaCommand{name: name, args: strings.Fields(rest), rest: rest}
}

// aliasMeta reads the MySQL-style commands dbshell takes as meta-commands:
// SHOW DATABASES (\l), SHOW TABLES (\dt), DESCRIBE <table> (\d), USE <name>
// (\c).
func aliasMeta(stmt string) (metaCommand, bool) {
	words := strings.Fields(strings.TrimRight(strings.TrimSpace(stmt), ";"))
	if len(words) == 0 {
		return metaCommand{}, false
	}
	upper := strings.ToUpper(words[0])
	switch {
	case len(words) == 2 && upper == "SHOW" && strings.EqualFold(words[1], "DATABASES"):
		return metaCommand{name: "l"}, true
	case len(words) == 2 && upper == "SHOW" && strings.EqualFold(words[1], "TABLES"):
		return metaCommand{name: "dt"}, true
	case len(words) == 2 && (upper == "DESCRIBE" || upper == "DESC"):
		name := unquoteIdent(words[1])
		return metaCommand{name: "d", args: []string{name}, rest: name}, true
	case len(words) == 2 && upper == "USE":
		name := unquoteIdent(words[1])
		return metaCommand{name: "c", args: []string{name}, rest: name}, true
	}
	return metaCommand{}, false
}

// isAlias reports whether input is one of the MySQL-style commands, which
// run when Enter is pressed even without a ';'.
func isAlias(input string) bool {
	_, ok := aliasMeta(input)
	return ok
}

func unquoteIdent(s string) string {
	if len(s) >= 2 {
		switch {
		case s[0] == '`' && s[len(s)-1] == '`', s[0] == '"' && s[len(s)-1] == '"', s[0] == '[' && s[len(s)-1] == ']':
			return s[1 : len(s)-1]
		}
	}
	return s
}

const shellHelp = `General
  \q                 quit (Ctrl-D on an empty prompt too)
  \?                 this help
  \e                 edit the last statement in $EDITOR
  \i <file>          run the statements and commands in a file
  \o [file]          send results to a file; without one, back to the terminal

Databases and tables
  \l                 list your databases (SHOW DATABASES)
  \c <name or ID>    connect to another database (USE <name>)
  \dt                list tables (SHOW TABLES)
  \dtS               list tables with those Localitas keeps (search, replication)
  \d <table>         columns, foreign keys and indexes of a table (DESCRIBE <table>)

Display
  \x [on|off]        expanded display: one column per line
  \timing [on|off]   show how long each statement took
  \pset format table|csv|json   result format

Transactions
  BEGIN ... COMMIT   the writes in between are sent as one atomic request at COMMIT
  ROLLBACK           drop them

A statement runs when Enter follows its ';'. Tab completes keywords, tables
and columns; Up and Down walk the history, Ctrl-R searches it. Ctrl-C cancels
a running statement, or clears what is typed.`

// meta runs a backslash command.
func (s *session) meta(ctx context.Context, m metaCommand, o *shellOut, reply *shellReply) {
	switch m.name {
	case "q", "quit":
		if s.tx.open {
			o.say("ROLLBACK: the open transaction's %d %s not sent", len(s.tx.stmts), plural(int64(len(s.tx.stmts)), "statement was", "statements were"))
			s.tx = txBuffer{}
		}
		s.setOutput("", o)
		reply.quit = true
	case "?":
		o.say("%s", shellHelp)
	case "l":
		s.listDatabases(ctx, o)
	case "c", "connect":
		s.connect(ctx, m, o, reply)
	case "dt":
		s.listTables(ctx, o, false)
	case "dtS":
		s.listTables(ctx, o, true)
	case "d":
		if len(m.args) == 0 {
			s.listTables(ctx, o, false)
			return
		}
		s.describe(ctx, unquoteIdent(m.args[0]), o)
	case "x":
		s.expanded = toggle(s.expanded, m.args)
		o.say("Expanded display is %s.", onOff(s.expanded))
	case "timing":
		s.timing = toggle(s.timing, m.args)
		o.say("Timing is %s.", onOff(s.timing))
	case "pset":
		s.pset(m, o)
	case "i", "include":
		s.include(ctx, m.rest, o, reply)
	case "o", "out":
		s.setOutput(m.rest, o)
	case "e", "edit":
		text := s.last
		if text != "" && !strings.HasSuffix(text, ";") {
			text += ";"
		}
		reply.edit = &text
	default:
		o.say(`invalid command \%s; \? lists the commands`, m.name)
	}
}

func toggle(cur bool, args []string) bool {
	if len(args) == 0 {
		return !cur
	}
	switch strings.ToLower(args[0]) {
	case "on", "true", "1":
		return true
	case "off", "false", "0":
		return false
	}
	return !cur
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (s *session) pset(m metaCommand, o *shellOut) {
	if len(m.args) != 2 || m.args[0] != "format" {
		o.say(`usage: \pset format table|csv|json`)
		return
	}
	switch m.args[1] {
	case formatTable, formatCSV, formatJSON, formatTSV:
		s.format = m.args[1]
		o.say("Output format is %s.", s.format)
	default:
		o.say(`\pset format: want table, csv or json, not %q`, m.args[1])
	}
}

// setOutput sends results to the file path names (created or emptied), or
// with no path back to the terminal.
func (s *session) setOutput(path string, o *shellOut) {
	if s.out != nil {
		s.out.Close()
		s.out = nil
	}
	if path == "" {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		o.fail(err)
		return
	}
	s.out = f
}

// include runs a file as if it were typed: its meta-commands, and its
// statements once each one's ';' is read.
func (s *session) include(ctx context.Context, path string, o *shellOut, reply *shellReply) {
	if path == "" {
		o.say(`usage: \i <file>`)
		return
	}
	if s.nesting >= 16 {
		o.say(`\i: files include each other too deep`)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		o.fail(err)
		return
	}
	s.nesting++
	defer func() { s.nesting-- }()
	var buf strings.Builder
	for _, line := range strings.Split(string(data), "\n") {
		if buf.Len() == 0 && strings.HasPrefix(strings.TrimSpace(line), `\`) {
			s.meta(ctx, parseMeta(line), o, reply)
			if reply.quit || ctx.Err() != nil {
				return
			}
			continue
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
		if sqlComplete(buf.String()) {
			s.statements(ctx, buf.String(), o, reply)
			buf.Reset()
			if reply.quit || ctx.Err() != nil {
				return
			}
		}
	}
	if strings.TrimSpace(buf.String()) != "" {
		s.statements(ctx, buf.String(), o, reply)
	}
}

// connect switches to another database.
func (s *session) connect(ctx context.Context, m metaCommand, o *shellOut, reply *shellReply) {
	if len(m.args) == 0 {
		if s.db.ID == "" {
			o.say("You are not connected to a database.")
		} else {
			o.say("You are connected to database %q (%s).", s.db.Name, s.db.ID)
		}
		return
	}
	if s.tx.open {
		o.say("ERROR: a transaction is open: COMMIT or ROLLBACK it first")
		return
	}
	db, err := resolveDatabase(ctx, s.c, unquoteIdent(m.args[0]))
	if err != nil {
		o.fail(err)
		return
	}
	s.db = db
	reply.schemaChanged = true
	o.say("You are now connected to database %q (%s).", db.Name, db.ID)
}

func (s *session) listDatabases(ctx context.Context, o *shellOut) {
	dbs, err := s.c.ListDatabases(ctx)
	if err != nil {
		o.fail(err)
		return
	}
	rows := make([][]client.SQLValue, len(dbs))
	for i, db := range dbs {
		rows[i] = []client.SQLValue{client.SQLText(db.Name), client.SQLText(db.ID)}
	}
	o.say("%s", strings.TrimSuffix(renderText(stmtResult{Query: &client.SQLQueryResult{Columns: []string{"Name", "ID"}, Rows: rows}}, false), "\n"))
}

// query runs a read dbshell makes itself, args bound.
func (s *session) query(ctx context.Context, sql string, args ...any) (*client.SQLQueryResult, error) {
	if s.db.ID == "" {
		return nil, errors.New(`no database: connect to one with \c <name> (\l lists yours)`)
	}
	return s.c.SQLQuery(ctx, s.db.ID, sql, args...)
}

// notLocalitasTable leaves out, by its name column, the tables Localitas
// keeps in a database for itself (its search index, its replication
// record), as psql's \dt leaves out the system catalogs; \dtS lists them
// too.
func notLocalitasTable(col string) string {
	return col + ` NOT LIKE '\_data\_search%' ESCAPE '\' AND ` + col + ` NOT LIKE '\_raft\_%' ESCAPE '\'`
}

const allTablesSQL = `SELECT name AS "Name", type AS "Type" FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%' ORDER BY name`

var tablesSQL = `SELECT name AS "Name", type AS "Type" FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%' AND ` + notLocalitasTable("name") + ` ORDER BY name`

func (s *session) listTables(ctx context.Context, o *shellOut, all bool) {
	q := tablesSQL
	if all {
		q = allTablesSQL
	}
	res, err := s.query(ctx, q)
	if err != nil {
		o.fail(err)
		return
	}
	if len(res.Rows) == 0 {
		o.say("Did not find any tables.")
		return
	}
	o.say("%s", strings.TrimSuffix(renderText(stmtResult{Query: res}, false), "\n"))
}

const (
	columnsSQL = `SELECT name AS "Column", type AS "Type", CASE WHEN "notnull" THEN 'not null' ELSE '' END AS "Nullable", dflt_value AS "Default", CASE WHEN pk > 0 THEN pk END AS "Primary key" FROM pragma_table_info(?) ORDER BY cid`
	foreignSQL = `SELECT "from" AS "Column", "table" AS "References", "to" AS "Referenced column", on_update AS "On update", on_delete AS "On delete" FROM pragma_foreign_key_list(?) ORDER BY id, seq`
	indexesSQL = `SELECT il.name AS "Index", CASE WHEN il."unique" THEN 'unique' ELSE '' END AS "Unique", il.origin AS "Origin", (SELECT group_concat(ii.name, ', ') FROM pragma_index_info(il.name) ii) AS "Columns" FROM pragma_index_list(?) il ORDER BY il.name`
)

// describe shows a table's columns, foreign keys and indexes.
func (s *session) describe(ctx context.Context, table string, o *shellOut) {
	cols, err := s.query(ctx, columnsSQL, table)
	if err != nil {
		o.fail(err)
		return
	}
	if len(cols.Rows) == 0 {
		o.say("Did not find any table named %q.", table)
		return
	}
	o.say("Table %q", table)
	o.text.WriteString(textTable(cols.Columns, cols.Rows))
	for _, part := range []struct{ title, sql string }{{"Foreign keys:", foreignSQL}, {"Indexes:", indexesSQL}} {
		res, err := s.query(ctx, part.sql, table)
		if err != nil {
			o.fail(err)
			return
		}
		if len(res.Rows) > 0 {
			o.say("%s", part.title)
			o.text.WriteString(textTable(res.Columns, res.Rows))
		}
	}
}
