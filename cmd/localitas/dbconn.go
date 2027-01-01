package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	client "github.com/localitas/localitas-go"
)

// The exit codes of `localitas sql` (and of dbshell when it cannot start).
const (
	exitOK          = 0
	exitSQLError    = 1
	exitUsage       = 2
	exitNotFound    = 3
	exitUnreachable = 4
)

// unreachableError is a core the command could not find or reach: no
// CORE_URL and no node config, or no answer at its address. Exit 4, as a core
// that answers 503, which could not serve the call now (its copy of the
// catalog not confirmed current, say): the same command may succeed.
type unreachableError struct{ err error }

func (e unreachableError) Error() string { return e.err.Error() }
func (e unreachableError) Unwrap() error { return e.err }

// usageError is a command used wrongly: exit 2.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// notFoundError is a database that does not exist or is not the caller's:
// exit 3.
type notFoundError struct{ msg string }

func (e notFoundError) Error() string { return e.msg }

// exitCode is the exit code err ends `localitas sql` with: core refusing the
// caller the database (401, 403, 404) is 3, a usage error 2, core not found,
// not answering or not able to answer now (503) 4, any other failure (the
// SQL, or core failing it) 1.
func exitCode(err error) int {
	if err == nil {
		return exitOK
	}
	var usage usageError
	if errors.As(err, &usage) {
		return exitUsage
	}
	var notFound notFoundError
	if errors.As(err, &notFound) {
		return exitNotFound
	}
	var unreachable unreachableError
	var urlErr *url.Error
	if errors.As(err, &unreachable) || (errors.As(err, &urlErr) && !errors.Is(err, context.Canceled)) {
		return exitUnreachable
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			return exitNotFound
		case http.StatusServiceUnavailable:
			return exitUnreachable
		}
	}
	return exitSQLError
}

// errorMessage is what core said went wrong (the "error" of its JSON
// answer), or err itself when core did not answer.
func errorMessage(err error) string {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		return err.Error()
	}
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(apiErr.Body), &body) == nil && body.Error != "" {
		return body.Error
	}
	if apiErr.Body != "" {
		return apiErr.Body
	}
	return fmt.Sprintf("%d %s", apiErr.StatusCode, http.StatusText(apiErr.StatusCode))
}

// database is a database of the data API: its ID, which every call uses,
// and the name it is shown by.
type database struct {
	ID   string
	Name string
}

// resolveDatabase finds the database arg names: one of the caller's
// databases by ID, else by name. An ID none of them has (sys_<app> for a
// core app's database, reached with the machine's token, or a database a
// role opens) is used once core answers a read of it; refused, it is not
// found. A name that matches none of them, or several, is an error naming
// the candidates.
func resolveDatabase(ctx context.Context, c *client.Client, arg string) (database, error) {
	if arg == "" {
		return database{}, usageError{"a database name or ID is required"}
	}
	dbs, err := c.ListDatabases(ctx)
	if err != nil {
		return database{}, err
	}
	var named []client.Database
	for _, db := range dbs {
		if db.ID == arg {
			return database{ID: db.ID, Name: db.Name}, nil
		}
		if db.Name == arg {
			named = append(named, db)
		}
	}
	switch {
	case len(named) == 1:
		return database{ID: named[0].ID, Name: named[0].Name}, nil
	case len(named) > 1:
		return database{}, usageError{fmt.Sprintf("several of your databases are named %q; give one's ID: %s", arg, candidates(named))}
	case looksLikeDatabaseID(arg):
		if _, err := c.SQLQuery(ctx, arg, "SELECT 1"); err != nil {
			if exitCode(err) == exitNotFound {
				return database{}, notFoundError{notFoundMessage(arg, dbs)}
			}
			return database{}, err
		}
		return database{ID: arg, Name: arg}, nil
	}
	return database{}, notFoundError{notFoundMessage(arg, dbs)}
}

// looksLikeDatabaseID reports whether arg has the shape of a data-API
// database ID: db_<ULID> for a person's or an app's, sys_<app> for a core
// app's.
func looksLikeDatabaseID(arg string) bool {
	return strings.HasPrefix(arg, "db_") || strings.HasPrefix(arg, "sys_")
}

// notFoundMessage says arg names no database of the caller's and lists the
// ones it has.
func notFoundMessage(arg string, dbs []client.Database) string {
	if len(dbs) == 0 {
		return fmt.Sprintf("database %q not found, or not yours; you have no databases", arg)
	}
	return fmt.Sprintf("database %q not found, or not yours; yours: %s", arg, candidates(dbs))
}

func candidates(dbs []client.Database) string {
	names := make([]string, len(dbs))
	for i, db := range dbs {
		names[i] = fmt.Sprintf("%s (%s)", db.Name, db.ID)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// stmtResult is what one statement gave back: rows for a read, or what a
// write changed.
type stmtResult struct {
	Query *client.SQLQueryResult
	Exec  *client.SQLExecResult
}

// runStatement sends a read to the query endpoint and anything else to the
// exec endpoint, which replicates it. A read the server finds writes (a CTE
// that inserts) goes to exec.
func runStatement(ctx context.Context, c *client.Client, dbID, stmt string) (stmtResult, error) {
	if readsOnly(stmt) {
		res, err := c.SQLQuery(ctx, dbID, stmt)
		if err == nil {
			return stmtResult{Query: res}, nil
		}
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || !strings.Contains(apiErr.Body, "exec endpoint") {
			return stmtResult{}, err
		}
	}
	res, err := c.SQLExec(ctx, dbID, stmt)
	if err != nil {
		return stmtResult{}, err
	}
	return stmtResult{Exec: res}, nil
}

// runAtomic sends stmts as one transaction: core applies all of them or
// none.
func runAtomic(ctx context.Context, c *client.Client, dbID string, stmts []string) (stmtResult, error) {
	tx := make([]client.SQLStatement, len(stmts))
	for i, s := range stmts {
		tx[i] = client.SQLStatement{SQL: s}
	}
	res, err := c.SQLTransaction(ctx, dbID, tx)
	if err != nil {
		return stmtResult{}, err
	}
	return stmtResult{Exec: res}, nil
}

// readsOnly reports whether stmt starts the way a read does.
func readsOnly(stmt string) bool {
	switch firstWord(stmt) {
	case "SELECT", "PRAGMA", "EXPLAIN", "WITH", "VALUES":
		return true
	}
	return false
}

// firstWord is stmt's first word in upper case, opening parentheses
// dropped.
func firstWord(stmt string) string {
	fields := strings.Fields(stmt)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToUpper(strings.TrimRight(strings.TrimLeft(fields[0], "("), ";"))
}
