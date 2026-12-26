package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	client "github.com/localitas/localitas-go"
	"golang.org/x/term"
)

const sqlUsage = `Usage: localitas sql [flags] <database> [SQL...]

Runs SQL on a database and exits: for scripts and other programs. It never
prompts; for an interactive shell use localitas dbshell.

The SQL is the arguments, else the file -f names, else stdin. <database> is a
database's name or ID (sys_<app> for a core app's, with the machine's token).

Flags:
  --format json|csv|tsv|table   Output format (default: table on a terminal, json otherwise)
  -f, --file <file.sql>         Read the SQL from a file
  --atomic                      Send every statement as one transaction: all apply or none

Output: one document per statement. JSON is one object per line: a read is
{"columns":[...],"rows":[[...]],"row_count":N}, a write {"rows_affected":N,"last_insert_id":N}.
CSV and TSV write a header row; NULL is null in JSON and an empty field in CSV/TSV.

Exit codes: 0 success, 1 SQL error (or core failed it), 2 usage error,
3 database not found or not yours, 4 core not found, not answering, or not
able to answer now (503: run it again).
`

// sqlIO is where `localitas sql` reads and writes, and whether stdin and
// stdout are terminals.
type sqlIO struct {
	in     io.Reader
	inTTY  bool
	out    io.Writer
	outTTY bool
	errw   io.Writer
}

// stdSQLIO is the process's own stdin, stdout and stderr.
func stdSQLIO() sqlIO {
	return sqlIO{
		in:     os.Stdin,
		inTTY:  term.IsTerminal(int(os.Stdin.Fd())),
		out:    os.Stdout,
		outTTY: term.IsTerminal(int(os.Stdout.Fd())),
		errw:   os.Stderr,
	}
}

// sqlCommand runs `localitas sql` and exits with its code.
func sqlCommand(args []string) {
	os.Exit(sqlMain(context.Background(), args, stdSQLIO(), func() (*client.Client, error) {
		return coreClient(configPath)
	}))
}

// sqlArgs are the parsed arguments of `localitas sql`.
type sqlArgs struct {
	format   string
	file     string
	atomic   bool
	database string
	sql      []string
}

// parseSQLArgs reads the flags, which come before <database>, and the
// database and SQL after them. format is "" when --format is not given.
func parseSQLArgs(args []string) (sqlArgs, error) {
	var a sqlArgs
	fs := flag.NewFlagSet("localitas sql", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&a.format, "format", "", "")
	fs.StringVar(&a.file, "f", "", "")
	fs.StringVar(&a.file, "file", "", "")
	fs.BoolVar(&a.atomic, "atomic", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return a, err
		}
		return a, usageError{err.Error()}
	}
	switch a.format {
	case "", formatJSON, formatCSV, formatTSV, formatTable:
	default:
		return a, usageError{fmt.Sprintf("--format %q: want json, csv, tsv or table", a.format)}
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return a, usageError{"a database name or ID is required"}
	}
	a.database, a.sql = rest[0], rest[1:]
	if a.file != "" && len(a.sql) > 0 {
		return a, usageError{"give the SQL as arguments or with -f, not both"}
	}
	return a, nil
}

// sqlMain runs `localitas sql` and returns its exit code.
func sqlMain(ctx context.Context, args []string, sio sqlIO, connect func() (*client.Client, error)) int {
	a, err := parseSQLArgs(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(sio.out, sqlUsage)
		return exitOK
	}
	format := a.format
	if format == "" {
		format = formatJSON
		if sio.outTTY {
			format = formatTable
		}
	}
	fail := func(err error, statement int) int {
		if format == formatJSON {
			enc := json.NewEncoder(sio.errw)
			enc.SetEscapeHTML(false)
			enc.Encode(errorDoc{Error: errorMessage(err), Statement: statement})
		} else {
			if statement > 0 {
				fmt.Fprintf(sio.errw, "Error in statement %d: %s\n", statement, errorMessage(err))
			} else {
				fmt.Fprintf(sio.errw, "Error: %s\n", errorMessage(err))
			}
		}
		return exitCode(err)
	}
	if err != nil {
		return fail(usageError{err.Error() + " (localitas sql -h for usage)"}, 0)
	}

	raw, err := readSQL(a, sio)
	if err != nil {
		return fail(err, 0)
	}
	stmts := splitSQL(raw)
	if len(stmts) == 0 {
		return fail(usageError{"no SQL to run"}, 0)
	}

	c, err := connect()
	if err != nil {
		return fail(unreachableError{err}, 0)
	}
	db, err := resolveDatabase(ctx, c, a.database)
	if err != nil {
		return fail(err, 0)
	}
	opts := renderOptions{format: format}
	if a.atomic {
		res, err := runAtomic(ctx, c, db.ID, stmts)
		if err != nil {
			return fail(err, 0)
		}
		if err := renderResult(sio.out, res, opts); err != nil {
			return fail(err, 0)
		}
		return exitOK
	}
	for i, stmt := range stmts {
		res, err := runStatement(ctx, c, db.ID, stmt)
		if err != nil {
			return fail(err, i+1)
		}
		if err := renderResult(sio.out, res, opts); err != nil {
			return fail(err, i+1)
		}
	}
	return exitOK
}

// readSQL is the SQL to run: the arguments, else the file, else stdin. A
// terminal on stdin with neither is a person who wants the shell.
func readSQL(a sqlArgs, sio sqlIO) (string, error) {
	switch {
	case len(a.sql) > 0:
		return strings.Join(a.sql, " "), nil
	case a.file != "":
		b, err := os.ReadFile(a.file)
		if err != nil {
			return "", usageError{err.Error()}
		}
		return string(b), nil
	case sio.inTTY:
		return "", usageError{"no SQL given; for an interactive shell run: localitas dbshell " + a.database}
	}
	b, err := io.ReadAll(sio.in)
	return string(b), err
}
