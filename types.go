package client

import (
	"encoding/json"
	"time"
)

// Database represents a user-owned or system database in the data app.
type Database struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	OwnerID   string            `json:"owner_id"`
	System    bool              `json:"system"`
	Variables map[string]string `json:"variables"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// Column describes a table column's schema.
type Column struct {
	Name       string      `json:"name"`
	Type       string      `json:"type"`
	PrimaryKey bool        `json:"primary_key,omitempty"`
	NotNull    bool        `json:"not_null,omitempty"`
	Unique     bool        `json:"unique,omitempty"`
	Default    string      `json:"default,omitempty"`
	ForeignKey *ForeignKey `json:"foreign_key,omitempty"`
}

// ForeignKey defines a column's foreign key reference.
type ForeignKey struct {
	Table  string `json:"table"`
	Column string `json:"column"`
}

// Table represents a database table with its schema and metadata.
type Table struct {
	ID         string            `json:"id"`
	DatabaseID string            `json:"database_id"`
	Name       string            `json:"name"`
	Engine     string            `json:"engine"`
	Columns    []Column          `json:"columns"`
	Variables  map[string]string `json:"variables"`
	RowCount   int64             `json:"row_count"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// Row represents a single row in a table: each column's value by name.
type Row struct {
	ID        string              `json:"id"`
	TableID   string              `json:"table_id"`
	Values    map[string]SQLValue `json:"values"`
	CreatedAt time.Time           `json:"created_at"`
	UpdatedAt time.Time           `json:"updated_at"`
}

// databaseNameRequest is the body that creates a database.
type databaseNameRequest struct {
	Name string `json:"name"`
}

// databaseMigrationRequest is the body that applies a database migration.
type databaseMigrationRequest struct {
	Description string `json:"description"`
	DownSQL     string `json:"down_sql"`
	UpSQL       string `json:"up_sql"`
	Version     string `json:"version"`
}

// RowValues is the body that inserts a row or updates one's columns.
type RowValues struct {
	Values map[string]SQLValue `json:"values"`
}

// ShellExecuteRequest is the body of the shell app's execute endpoint: Python
// code run with each variable bound to its JSON value, after the pip
// requirements are installed.
type ShellExecuteRequest struct {
	Code         string                     `json:"code"`
	Variables    map[string]json.RawMessage `json:"variables,omitempty"`
	Requirements []string                   `json:"requirements,omitempty"`
}

// DatabaseMigration represents a schema migration applied to a database.
type DatabaseMigration struct {
	ID           string `json:"id"`
	DatabaseID   string `json:"database_id"`
	Version      string `json:"version"`
	Description  string `json:"description"`
	UpSQL        string `json:"up_sql"`
	DownSQL      string `json:"down_sql"`
	AppliedAt    int64  `json:"applied_at"`
	RolledBackAt *int64 `json:"rolled_back_at,omitempty"`
}

// SearchIndexEntry represents a single search result from the FTS/vector index.
type SearchIndexEntry struct {
	ID         string `json:"id"`
	OwnerID    string `json:"owner_id"`
	DatabaseID string `json:"database_id"`
	TableID    string `json:"table_id"`
	RowID      string `json:"row_id"`
	Content    string `json:"content"`
	Embedding  []byte `json:"embedding,omitempty"`
	UpdatedAt  int64  `json:"updated_at"`
}

// SearchResponse is the result of a SearchFTS call.
type SearchResponse struct {
	// Mode indicates how the search was executed ("fts").
	Mode    string             `json:"mode"`
	Results []SearchIndexEntry `json:"results"`
}

// SQLStatement represents a single SQL statement with optional bind arguments,
// used in SQLTransaction for atomic multi-statement execution.
type SQLStatement struct {
	SQL  string        `json:"sql"`
	Args []interface{} `json:"args,omitempty"`
}

// SQLExecResult is the result of a write SQL statement. Skipped reports a
// conditional transaction (SQLTransactionUnlessExists) whose query found a
// row: it succeeded and changed nothing.
type SQLExecResult struct {
	LastInsertID int64 `json:"last_insert_id"`
	RowsAffected int64 `json:"rows_affected"`
	Skipped      bool  `json:"skipped,omitempty"`
}

// sqlExecRequest is the body of the data API's exec endpoint.
type sqlExecRequest struct {
	SQL          string         `json:"sql,omitempty"`
	Args         []any          `json:"args,omitempty"`
	Statements   []SQLStatement `json:"statements,omitempty"`
	UnlessExists *SQLStatement  `json:"unless_exists,omitempty"`
}

// sqlQueryRequest is the body of the data API's query endpoint.
type sqlQueryRequest struct {
	SQL          string `json:"sql"`
	Args         []any  `json:"args,omitempty"`
	MaxStaleness string `json:"max_staleness,omitempty"`
}

// SQLQueryOpts are the options of SQLQueryWith. MaxStaleness, above zero,
// lets the node reached answer from its own copy when that copy was
// confirmed current within it, with no leader to ask; past it the read is
// a 503 to try again. Zero is a linearizable read, as SQLQuery's.
type SQLQueryOpts struct {
	MaxStaleness time.Duration
}

// SQLQueryResult is the result of a read SQL statement: each row's values in
// Columns order, each the storage class SQLite holds it as. Types is each
// column's declared type, upper case ("" for an expression); a value's own
// kind is what it holds, as a column without affinity holds any.
type SQLQueryResult struct {
	Columns []string     `json:"columns"`
	Types   []string     `json:"types"`
	Rows    [][]SQLValue `json:"rows"`
}
