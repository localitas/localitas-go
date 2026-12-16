package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

var (
	cliOnce sync.Once
	cliPath string
	cliErr  error
	cliDir  string
)

// cliBinary is the localitas command built from this package: the binary a
// person runs.
func cliBinary(t *testing.T) string {
	t.Helper()
	cliOnce.Do(func() {
		cliDir, cliErr = os.MkdirTemp("", "localitas-cli-")
		if cliErr != nil {
			return
		}
		cliPath = filepath.Join(cliDir, "localitas")
		out, err := exec.Command("go", "build", "-o", cliPath, ".").CombinedOutput()
		if err != nil {
			cliErr = &exec.ExitError{Stderr: out}
		}
	})
	if cliErr != nil {
		if exit, ok := cliErr.(*exec.ExitError); ok {
			t.Fatalf("build localitas: %s", exit.Stderr)
		}
		t.Fatalf("build localitas: %v", cliErr)
	}
	return cliPath
}

func TestMain(m *testing.M) {
	code := m.Run()
	if cliDir != "" {
		os.RemoveAll(cliDir)
	}
	os.Exit(code)
}

// ptyShell is dbshell running on a pseudo-terminal: what is typed into it
// and what it drew, escape sequences stripped.
type ptyShell struct {
	t    *testing.T
	f    *os.File
	cmd  *exec.Cmd
	done chan error

	mu     sync.Mutex
	raw    bytes.Buffer
	notify chan struct{}
	mark   int
}

// shellEnv is how a test's dbshell is run: its home (history), its
// database, its terminal's rows and any extra environment.
type shellEnv struct {
	home string
	rows uint16
	env  []string
}

func startShell(t *testing.T, d *dataServer, se shellEnv, args ...string) *ptyShell {
	t.Helper()
	return startShellAt(t, d.url(), d.token, se, args...)
}

// startShellAt runs dbshell against the core at coreURL, acting as token.
func startShellAt(t *testing.T, coreURL, token string, se shellEnv, args ...string) *ptyShell {
	t.Helper()
	if se.home == "" {
		se.home = t.TempDir()
	}
	if se.rows == 0 {
		se.rows = 40
	}
	cmd := exec.Command(cliBinary(t), append([]string{"dbshell"}, args...)...)
	cmd.Env = append(os.Environ(),
		"CORE_URL="+coreURL, "LOCALITAS_API_TOKEN="+token,
		"HOME="+se.home, "LOCALITAS_HOME="+se.home,
		"TERM=xterm-256color", "PAGER=cat", "EDITOR=true", "VISUAL=")
	cmd.Env = append(cmd.Env, se.env...)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: se.rows, Cols: 150})
	if err != nil {
		t.Fatal(err)
	}
	p := &ptyShell{t: t, f: f, cmd: cmd, done: make(chan error, 1), notify: make(chan struct{}, 1)}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				p.mu.Lock()
				p.raw.Write(buf[:n])
				p.mu.Unlock()
				select {
				case p.notify <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		f.Close()
	})
	return p
}

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;:?<=>]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1bP[^\x1b]*\x1b\\|\x1b[()][0-9A-Za-z]|\x1b[=>78DEHMNOZc]`)

// screenText is what the shell drew, escape sequences dropped.
func (p *ptyShell) screenText() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.ReplaceAll(ansiSeq.ReplaceAllString(p.raw.String(), ""), "\r", "")
}

// waitFor waits until the shell has drawn want after what earlier waits
// matched, and moves past it.
func (p *ptyShell) waitFor(want string) {
	p.t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		text := p.screenText()
		if i := strings.Index(text[min(p.mark, len(text)):], want); i >= 0 {
			p.mark += i + len(want)
			return
		}
		select {
		case <-p.notify:
		case <-deadline:
			p.t.Fatalf("the shell never showed %q; it showed:\n%s", want, text[min(p.mark, len(text)):])
		}
	}
}

// waitAbsent fails if, once marker is drawn, what was drawn before it
// holds unwanted.
func (p *ptyShell) waitAbsent(marker, unwanted string) {
	p.t.Helper()
	from := p.mark
	p.waitFor(marker)
	if seen := p.screenText()[from:p.mark]; strings.Contains(seen, unwanted) {
		p.t.Fatalf("the shell showed %q:\n%s", unwanted, seen)
	}
}

// typeText types s; "\r" is Enter.
func (p *ptyShell) typeText(s string) {
	p.t.Helper()
	if _, err := p.f.Write([]byte(s)); err != nil {
		p.t.Fatal(err)
	}
}

// run types a statement and Enter, and waits for want.
func (p *ptyShell) run(stmt, want string) {
	p.t.Helper()
	p.typeText(stmt + "\r")
	p.waitFor(want)
}

// exit waits for the shell to end and returns its exit code.
func (p *ptyShell) exit() int {
	p.t.Helper()
	select {
	case err := <-p.done:
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		}
		if err != nil {
			p.t.Fatal(err)
		}
		return 0
	case <-time.After(15 * time.Second):
		p.t.Fatalf("the shell did not exit; it showed:\n%s", p.screenText())
		return -1
	}
}

// A statement typed and submitted prints its table into the scrollback;
// one over several lines runs only once its ';' is typed; \q quits with 0.
func TestDBShell_RunsAStatementIntoTheScrollback(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup, filesRows)
	p := startShell(t, d, shellEnv{}, "files")
	p.waitFor(`You are connected to database "files"`)

	p.run("SELECT id, name FROM files ORDER BY id;", "(2 rows)")
	p.typeText("SELECT name\r")
	p.typeText("FROM files\r")
	p.typeText("WHERE id = 2\r")
	p.waitAbsent("files-> ", "(1 row)")
	p.run(";", "(1 row)")
	if !strings.Contains(p.screenText(), ` b, "c"`) {
		t.Errorf("the scrollback lacks the row:\n%s", p.screenText())
	}
	p.typeText(`\q` + "\r")
	if code := p.exit(); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := d.recorded(); len(got) != 2 || !strings.HasSuffix(got[1], "SELECT name\nFROM files\nWHERE id = 2") {
		t.Errorf("calls = %q", got)
	}
}

const shopSetup = `CREATE TABLE owners (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE);
CREATE TABLE items (id INTEGER PRIMARY KEY, owner_id INTEGER REFERENCES owners(id) ON DELETE CASCADE, title TEXT DEFAULT 'untitled');
CREATE INDEX items_owner ON items(owner_id);
INSERT INTO owners (id, email) VALUES (1, 'ann@example.com');`

// The meta-commands, and the MySQL-style commands that stand for them.
func TestDBShell_MetaCommands(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup, filesRows)
	shopID := d.addDatabase("shop", shopSetup)
	dir := t.TempDir()
	script := filepath.Join(dir, "script.sql")
	if err := os.WriteFile(script, []byte("SELECT 'from' || '_file' AS src;\n\\dt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(dir, "out.txt")
	p := startShell(t, d, shellEnv{}, "files")
	p.waitFor("files=>")

	p.run(`\?`, "Databases and tables")
	p.waitFor(`\timing [on|off]`)

	p.run(`\dt`, "files | table")
	p.run("SHOW TABLES", "(1 row)")

	p.run(`\l`, "Name  |  ID")
	p.waitFor("files | db_01")
	p.waitFor("shop  | " + shopID)

	p.run(`\c shop`, `You are now connected to database "shop" (`+shopID+`).`)
	p.run(`\d items`, `shop=> \d items`)
	p.waitFor(`Table "items"`)
	p.waitFor("owner_id | INTEGER")
	p.waitFor("title    | TEXT")
	p.waitFor("'untitled'")
	p.waitFor("Foreign keys:")
	p.waitFor("owner_id | owners")
	p.waitFor("CASCADE")
	p.waitFor("Indexes:")
	p.waitFor("items_owner")
	p.run("DESCRIBE owners;", `Table "owners"`)
	p.waitFor("sqlite_autoindex_owners_1")
	p.run(`\d nosuch`, `Did not find any table named "nosuch".`)

	p.run("USE files;", `You are now connected to database "files"`)
	p.run(`\x`, "Expanded display is on.")
	p.run("SELECT id, name FROM files WHERE id = 1;", "-[ RECORD 1 ]")
	p.waitFor("id   | 1")
	p.waitFor("name | a.txt")
	p.run(`\x off`, "Expanded display is off.")

	p.run(`\timing`, "Timing is on.")
	p.run("SELECT 1 AS one;", "(1 row)")
	p.waitFor("Time: ")
	p.waitFor(" ms")
	p.run(`\timing off`, "Timing is off.")

	p.run(`\i `+script, "from_file")
	p.waitFor("(1 row)")
	p.waitFor("files | table")

	p.run(`\pset format csv`, "Output format is csv.")
	p.run("SELECT name FROM files WHERE id = 1;", "name\na.txt")
	p.run(`\pset format table`, "Output format is table.")

	p.typeText(`\o ` + outFile + "\r")
	p.typeText("SELECT 'to' || '_out' AS dest;\r")
	p.typeText(`\o` + "\r")
	p.typeText("SELECT 'back' AS here;\r")
	p.waitAbsent("files=> SELECT 'back' AS here;", "(1 row)")
	p.waitFor("(1 row)")
	data, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(data), "to_out") || !strings.Contains(string(data), "(1 row)") {
		t.Errorf(`\o file = %q (%v)`, data, err)
	}

	p.run(`\nosuch`, `invalid command \nosuch`)
	p.typeText(`\q` + "\r")
	if code := p.exit(); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// History: a statement from an earlier session comes back with Up after
// restarting, and Ctrl-R finds an older one by what it holds.
func TestDBShell_HistoryPersistsAndSearches(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("files", filesSetup, filesRows)
	home := t.TempDir()
	remembered := "SELECT 'remembered' AS memo;"

	p := startShell(t, d, shellEnv{home: home}, "files")
	p.waitFor("files=>")
	p.run(remembered, "(1 row)")
	p.typeText("\x04")
	if code := p.exit(); code != 0 {
		t.Fatalf("Ctrl-D: exit %d", code)
	}
	data, err := os.ReadFile(filepath.Join(home, ".localitas", "sql_history"))
	if err != nil || !strings.Contains(string(data), `"SELECT 'remembered' AS memo;"`) {
		t.Fatalf("history file = %q (%v)", data, err)
	}

	p = startShell(t, d, shellEnv{home: home}, "files")
	p.waitFor("files=>")
	before := len(d.recorded())
	p.typeText("\x1b[A\r")
	p.waitFor("(1 row)")
	if got := d.recorded()[before:]; len(got) != 1 || got[0] != "query "+id+": SELECT 'remembered' AS memo" {
		t.Fatalf("Up then Enter ran %q", got)
	}

	p.run("SELECT 'newer' AS other;", "(1 row)")
	before = len(d.recorded())
	p.typeText("\x12rememb")
	p.waitFor("(reverse-i-search)")
	p.typeText("\r\r")
	p.waitFor("(1 row)")
	if got := d.recorded()[before:]; len(got) != 1 || got[0] != "query "+id+": SELECT 'remembered' AS memo" {
		t.Fatalf("Ctrl-R then Enter ran %q", got)
	}
}

// Tab completes a table name, a table's columns after "table.", offers a
// menu when several match, and offers a table made after the shell read
// the schema.
func TestDBShell_TabCompletion(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("shop",
		"CREATE TABLE gadgets (alpha TEXT, beta TEXT)",
		"CREATE TABLE t_one (v TEXT)", "INSERT INTO t_one VALUES ('one')",
		"CREATE TABLE t_two (v TEXT)", "INSERT INTO t_two VALUES ('two')")
	p := startShell(t, d, shellEnv{}, "shop")
	p.waitFor("shop=>")
	ran := func(want string) {
		t.Helper()
		for _, c := range d.recorded() {
			if c == "query "+id+": "+want {
				return
			}
		}
		t.Fatalf("no statement %q ran: %q", want, d.recorded())
	}

	p.run("SELECT * FROM gad\t;", "(0 rows)")
	ran("SELECT * FROM gadgets")

	p.run("SELECT gadgets.al\t FROM gadgets;", "(0 rows)")
	ran("SELECT gadgets.alpha FROM gadgets")

	p.typeText("SELECT v FROM t_\t")
	p.waitFor("> t_one")
	p.waitFor("t_two")
	p.run("\t\r;", "(1 row)")
	ran("SELECT v FROM t_two")

	p.run("CREATE TABLE fresh_table (x INTEGER);", "OK (0 rows affected)")
	p.run("SELECT * FROM fre\t;", "(0 rows)")
	ran("SELECT * FROM fresh_table")
}

// BEGIN ... COMMIT: the writes between them are sent together in one
// request, the prompt shows * while it is open, ROLLBACK drops them, the
// caveat is said once, and a COMMIT that fails applies none of it.
func TestDBShell_Transactions(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("files", filesSetup)
	p := startShell(t, d, shellEnv{}, "files")
	p.waitFor("files=>")
	count := func(want string) {
		t.Helper()
		p.run("SELECT 'rows=' || count(*) AS n FROM files;", "rows="+want+"\n")
	}

	p.run("BEGIN;", "BEGIN")
	p.waitFor("Reads inside the transaction do not see its uncommitted writes")
	p.run("INSERT INTO files (name) VALUES ('a');", "files=*> INSERT INTO files")
	p.waitFor("QUEUED (1 in this transaction, sent at COMMIT)")
	p.run("INSERT INTO files (name) VALUES ('b');", "QUEUED (2 in this transaction, sent at COMMIT)")
	count("0")
	before := len(d.recorded())
	p.run("COMMIT;", "files=*> COMMIT;")
	p.waitFor("COMMIT (2 rows affected)")
	if got := d.recorded()[before:]; len(got) != 1 || got[0] != "tx "+id+": INSERT INTO files (name) VALUES ('a') | INSERT INTO files (name) VALUES ('b')" {
		t.Fatalf("COMMIT sent %q, want one request", got)
	}
	p.run("SELECT 1 AS one;", "files=> SELECT 1 AS one;")
	count("2")

	p.run("begin transaction;", "BEGIN")
	p.run("DELETE FROM files;", "QUEUED (1")
	p.run("ROLLBACK;", "ROLLBACK (1 statement not sent)")
	count("2")

	p.run("BEGIN;", "BEGIN")
	p.run("INSERT INTO files (name) VALUES ('c');", "QUEUED (1")
	p.run("INSERT INTO nosuch VALUES (1);", "QUEUED (2")
	p.run("COMMIT;", "ERROR: no such table: nosuch")
	p.waitFor("COMMIT failed: none of the transaction's 2 statements were applied")
	count("2")

	if n := strings.Count(p.screenText(), "Reads inside the transaction"); n != 1 {
		t.Errorf("the caveat was said %d times, want once", n)
	}
	for _, c := range d.recorded() {
		if strings.Contains(strings.ToUpper(c), "BEGIN") || strings.Contains(strings.ToUpper(c), "COMMIT") {
			t.Errorf("core was sent %q", c)
		}
	}
}

// Failures leave the shell running: a SQL error, a database that is not
// there on start and on \c, Ctrl-C on a running query, core going away and
// coming back.
func TestDBShell_FailuresKeepTheShellRunning(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup, filesRows)
	p := startShell(t, d, shellEnv{}, "nope")
	p.waitFor(`ERROR: database "nope" not found, or not yours; yours: files (db_01)`)
	p.run("SELECT 1;", "(none)=> SELECT 1;")
	p.waitFor(`ERROR: no database: connect to one with \c <name>`)
	p.run(`\c nope`, `ERROR: database "nope" not found`)
	p.run(`\c files`, `You are now connected to database "files"`)

	p.run("SELECT * FROM nosuch;", "ERROR: no such table: nosuch")
	p.run("SELECT count(*) AS n FROM files;", "(1 row)")

	p.typeText("WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 100000000000) SELECT count(*) FROM c;\r")
	p.waitFor("running (Ctrl-C cancels)")
	p.typeText("\x03")
	p.waitFor("Canceled.")
	p.run("SELECT 'after' || '_cancel' AS a;", "after_cancel")

	d.stop()
	p.run("SELECT 1 AS one;", "ERROR: ")
	p.waitFor("connection refused")
	d.start()
	p.run("SELECT 'back' || '_again' AS b;", "back_again")
	p.waitFor("(1 row)")
}

// Without a terminal on stdin dbshell refuses, exit 2, and points at
// localitas sql.
func TestDBShell_RefusesWithoutATerminal(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup)
	cmd := exec.Command(cliBinary(t), "dbshell", "files")
	cmd.Env = append(os.Environ(), "CORE_URL="+d.url(), "LOCALITAS_API_TOKEN="+d.token)
	cmd.Stdin = strings.NewReader("SELECT 1;\n")
	var errs bytes.Buffer
	cmd.Stderr = &errs
	err := cmd.Run()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != exitUsage || !strings.Contains(errs.String(), "use: localitas sql <database>") {
		t.Fatalf("err %v, stderr %q", err, errs.String())
	}
	if len(d.recorded()) != 0 {
		t.Errorf("it reached core: %q", d.recorded())
	}
}

// A result taller than the terminal goes through $PAGER instead of the
// scrollback; a short one does not.
func TestDBShell_PagesTallResults(t *testing.T) {
	d := newDataServer(t)
	d.addDatabase("files", filesSetup)
	paged := filepath.Join(t.TempDir(), "paged.txt")
	p := startShell(t, d, shellEnv{rows: 20, env: []string{"PAGER=cat > " + paged}}, "files")
	p.waitFor("files=>")

	p.typeText("WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 50) SELECT x FROM c;\r")
	p.typeText("SELECT 'short' || '_one' AS s;\r")
	p.waitAbsent("short_one", "(50 rows)")
	p.waitFor("(1 row)")
	data, err := os.ReadFile(paged)
	if err != nil || !strings.Contains(string(data), "(50 rows)") || !strings.Contains(string(data), "\n 50\n") {
		t.Fatalf("the pager got %q (%v)", data, err)
	}
	if strings.Contains(string(data), "short_one") {
		t.Errorf("a short result was paged")
	}
}

// \e opens the last statement in $EDITOR and puts what it saved in the
// prompt, to run with Enter.
func TestDBShell_EditsInEditor(t *testing.T) {
	d := newDataServer(t)
	id := d.addDatabase("files", filesSetup)
	editor := `sh -c 'echo "SELECT 42 AS edited;" > "$1"' sh`
	p := startShell(t, d, shellEnv{env: []string{"EDITOR=" + editor}}, "files")
	p.waitFor("files=>")
	p.run("SELECT 1 AS first;", "(1 row)")
	p.typeText(`\e` + "\r")
	p.typeText("\r")
	p.waitFor("files=> SELECT 42 AS edited;")
	p.waitFor("(1 row)")
	if got := d.recorded(); got[len(got)-1] != "query "+id+": SELECT 42 AS edited" {
		t.Fatalf("calls = %q", got)
	}
}
