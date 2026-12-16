package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// dataServer serves the routes of core's data API the CLI uses, on real
// SQLite files: GET databases, POST query (on a read-only connection, so a
// write is refused and pointed at exec, as core does) and POST exec (sql,
// or statements as one transaction). It answers as core does: 401 without
// the token, 404 for a database that is not the caller's, 400 with
// {"error": ...} for SQL SQLite refuses. It records each call.
type dataServer struct {
	t     *testing.T
	token string
	addr  string

	mu    sync.Mutex
	dbs   []client.Database
	files map[string]string
	calls []string
	srv   *http.Server
}

type apiErrorBody struct {
	Error string `json:"error"`
}

type execBody struct {
	SQL        string                `json:"sql"`
	Statements []client.SQLStatement `json:"statements"`
}

func newDataServer(t *testing.T) *dataServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d := &dataServer{t: t, token: "test-token", addr: ln.Addr().String(), files: map[string]string{}}
	d.serve(ln)
	t.Cleanup(d.stop)
	return d
}

func (d *dataServer) url() string { return "http://" + d.addr }

func (d *dataServer) client() *client.Client {
	return client.New(d.url()).WithToken(d.token)
}

// addDatabase makes a database of the caller's, with the SQL given run in
// it, and returns its ID.
func (d *dataServer) addDatabase(name string, setup ...string) string {
	d.t.Helper()
	d.mu.Lock()
	id := fmt.Sprintf("db_%02d", len(d.dbs)+1)
	path := filepath.Join(d.t.TempDir(), id+".sqlitedb")
	d.files[id] = path
	d.dbs = append(d.dbs, client.Database{ID: id, Name: name})
	d.mu.Unlock()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		d.t.Fatal(err)
	}
	defer db.Close()
	for _, s := range setup {
		if _, err := db.Exec(s); err != nil {
			d.t.Fatalf("%s: %v", s, err)
		}
	}
	return id
}

// stop takes the server down, as a core that went away.
func (d *dataServer) stop() {
	d.mu.Lock()
	srv := d.srv
	d.srv = nil
	d.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
}

// start brings the server back on the address it had.
func (d *dataServer) start() {
	d.t.Helper()
	var ln net.Listener
	var err error
	for i := 0; i < 50; i++ {
		if ln, err = net.Listen("tcp", d.addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		d.t.Fatal(err)
	}
	d.serve(ln)
}

func (d *dataServer) serve(ln net.Listener) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /apps/data/api/databases", d.authed(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		dbs := append([]client.Database{}, d.dbs...)
		d.mu.Unlock()
		writeTestJSON(w, http.StatusOK, dbs)
	}))
	mux.HandleFunc("POST /apps/data/api/databases/{db}/query", d.authed(d.query))
	mux.HandleFunc("POST /apps/data/api/databases/{db}/exec", d.authed(d.exec))
	srv := &http.Server{Handler: mux}
	d.mu.Lock()
	d.srv = srv
	d.mu.Unlock()
	go srv.Serve(ln)
}

func (d *dataServer) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+d.token {
			writeTestJSON(w, http.StatusUnauthorized, apiErrorBody{Error: "unauthorized"})
			return
		}
		h(w, r)
	}
}

func (d *dataServer) record(call string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, call)
}

func (d *dataServer) recorded() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.calls...)
}

func (d *dataServer) open(w http.ResponseWriter, r *http.Request, readOnly bool) *sql.DB {
	d.mu.Lock()
	path, ok := d.files[r.PathValue("db")]
	d.mu.Unlock()
	if !ok {
		writeTestJSON(w, http.StatusNotFound, apiErrorBody{Error: "database not found: " + r.PathValue("db")})
		return nil
	}
	dsn := path
	if readOnly {
		dsn = "file:" + path + "?mode=ro"
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		writeTestJSON(w, http.StatusInternalServerError, apiErrorBody{Error: err.Error()})
		return nil
	}
	return db
}

func (d *dataServer) query(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SQL  string `json:"sql"`
		Args []any  `json:"args"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	d.record("query " + r.PathValue("db") + ": " + req.SQL)
	db := d.open(w, r, true)
	if db == nil {
		return
	}
	defer db.Close()
	rows, err := db.QueryContext(r.Context(), req.SQL, req.Args...)
	if err != nil {
		writeQueryErr(w, err)
		return
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	res := client.SQLQueryResult{Columns: cols, Rows: [][]any{}}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			writeQueryErr(w, err)
			return
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		writeQueryErr(w, err)
		return
	}
	writeTestJSON(w, http.StatusOK, res)
}

func writeQueryErr(w http.ResponseWriter, err error) {
	if strings.Contains(err.Error(), "readonly") {
		writeTestJSON(w, http.StatusBadRequest, apiErrorBody{Error: "this route only reads; send writes to the exec endpoint, which replicates them (" + err.Error() + ")"})
		return
	}
	writeTestJSON(w, http.StatusBadRequest, apiErrorBody{Error: err.Error()})
}

func (d *dataServer) exec(w http.ResponseWriter, r *http.Request) {
	var req execBody
	json.NewDecoder(r.Body).Decode(&req)
	stmts := req.Statements
	if len(stmts) == 0 {
		stmts = []client.SQLStatement{{SQL: req.SQL}}
		d.record("exec " + r.PathValue("db") + ": " + req.SQL)
	} else {
		parts := make([]string, len(stmts))
		for i, s := range stmts {
			parts[i] = s.SQL
		}
		d.record("tx " + r.PathValue("db") + ": " + strings.Join(parts, " | "))
	}
	for _, s := range stmts {
		switch firstWord(s.SQL) {
		case "BEGIN", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE":
			writeTestJSON(w, http.StatusBadRequest, apiErrorBody{Error: "statement refused on a replicated database: " + firstWord(s.SQL)})
			return
		}
	}
	db := d.open(w, r, false)
	if db == nil {
		return
	}
	defer db.Close()
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		writeTestJSON(w, http.StatusInternalServerError, apiErrorBody{Error: err.Error()})
		return
	}
	var out client.SQLExecResult
	for _, s := range stmts {
		res, err := tx.ExecContext(r.Context(), s.SQL, s.Args...)
		if err != nil {
			tx.Rollback()
			writeTestJSON(w, http.StatusBadRequest, apiErrorBody{Error: err.Error()})
			return
		}
		n, _ := res.RowsAffected()
		out.RowsAffected += n
		out.LastInsertID, _ = res.LastInsertId()
	}
	if err := tx.Commit(); err != nil {
		writeTestJSON(w, http.StatusBadRequest, apiErrorBody{Error: err.Error()})
		return
	}
	writeTestJSON(w, http.StatusOK, out)
}

func writeTestJSON[T any](w http.ResponseWriter, status int, v T) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
