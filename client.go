// Package client is the Go SDK for the Localitas platform HTTP API.
//
// It is the contract between the platform and apps built on top of it. Apps call
// methods on Client; Client issues HTTP requests with a bearer token. The SDK
// never stores credentials or validates tokens — that is the responsibility of
// the upstream reverse proxy.
//
// Quick start, in any app, container or native: core sets CORE_URL and
// LOCALITAS_API_TOKEN for every app it starts, and writes both to core.env
// in its home (~/.localitas, or $LOCALITAS_HOME) for the other processes of
// its machine, such as an app launchd runs:
//
//	c, err := client.Default()
//	secrets, _ := c.VaultGetSecrets(ctx, "my-credential-id")
//	db, _ := c.DB(ctx, "myapp")
//	c.App("antivirus").Post(ctx, "/api/scan", req, &verdict)
//	c.Cache("events").Subscribe("orders", "worker-1", onMessage)
//
// An app never names a host, a port or a protocol: the client reaches core
// at the URL core gave it, other apps by name, and picks ws or wss itself.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ErrNoCoreURL is the error of Default, and of every call of a client that
// was given no core URL, when neither the environment nor the core's home
// says where core is.
var ErrNoCoreURL = errors.New("CORE_URL is not set: core sets it for every app it starts and writes it to " + CoreEnvFile + " in its home ($" + HomeVar + ", else ~/.localitas) for the other processes of its machine; outside core pass the URL to client.New")

// Default is the client of an app: core's URL (CORE_URL) and the app's API
// token (LOCALITAS_API_TOKEN), each from the environment, which core sets
// for every app it starts (containers, FaaS functions), else from the
// core.env core writes in its home for the processes of its machine
// (natively run apps, tools). It fails, naming the variable and the file,
// when either is missing or the URL is not an http(s) URL; it never
// guesses an address.
func Default() (*Client, error) {
	s := resolveCore()
	base, err := s.checkedURL()
	if err != nil {
		return nil, err
	}
	if s.token == "" {
		return nil, fmt.Errorf("%s is not set: core sets it for every app it starts and writes it to %s for the other processes of its machine; outside core pass a token to WithToken", TokenVar, s.file)
	}
	return New(base).WithToken(s.token), nil
}

// DefaultToken is the API token Default uses (LOCALITAS_API_TOKEN, else
// the home's core.env), or "" when there is none.
func DefaultToken() string {
	return resolveCore().token
}

// TokenFromConfig reads the API token from the given config file path.
func TokenFromConfig(path string) string {
	return readAPITokenFromConfig(path)
}

func readAPITokenFromConfig(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "api_token:") {
			val := strings.TrimPrefix(trimmed, "api_token:")
			val = strings.TrimSpace(val)
			val = strings.Trim(val, "\"'")
			if strings.HasPrefix(val, "lt_") {
				return val
			}
		}
	}
	return ""
}

// DefaultCoreURL is the core URL Default uses (CORE_URL, else the home's
// core.env), or "" when there is none or it is not an http(s) URL: a
// client given "" fails every call with ErrNoCoreURL instead of guessing
// where core is.
func DefaultCoreURL() string {
	u, err := resolveCore().checkedURL()
	if err != nil {
		return ""
	}
	return u
}

func isContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	data, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	s := string(data)
	return strings.Contains(s, "docker") || strings.Contains(s, "containerd") || strings.Contains(s, "kubepods")
}

// Client is the Localitas platform API client. It is safe for concurrent use.
// Use WithToken to set per-request authentication.
type Client struct {
	baseURL string
	http    *http.Client
	token   *bearerToken
}

// bearerToken is the token a client sends, shared by its copies so a
// refreshed identity token reaches all of them.
type bearerToken struct {
	mu    sync.Mutex
	value string
}

// requestTimeout bounds a call that reads a whole answer (Do and the calls
// built on it) when its context has no deadline of its own. Core's own
// write timeouts are at most a few minutes, so a call past this one is a
// core that will not answer.
var requestTimeout = 5 * time.Minute

// responseHeaderTimeout bounds how long any call, a streaming download or
// upload included, waits for core to start answering once the request is
// sent. A body that is arriving is never cut by it.
const responseHeaderTimeout = 5 * time.Minute

// defaultHTTPClient is the pooled client every Client shares unless given
// its own with WithHTTPClient.
var defaultHTTPClient = newDefaultHTTPClient(responseHeaderTimeout)

// newDefaultHTTPClient keeps idle as many connections to core as its pool
// keeps at all (MaxIdleConns, 100; each closed after IdleConnTimeout, 90 s):
// every call goes to one host, and Go's default keeps 2 a host
// (DefaultMaxIdleConnsPerHost), so the third of three calls at once closed
// its connection as it ended, a socket in TIME_WAIT per call
// (golang/go#13801); four goroutines querying core ran a machine out of
// ephemeral ports. Envoy bounds its pool by connections, not idle ones a
// host; nginx keeps 32 idle upstream connections a worker by default.
func newDefaultHTTPClient(headerTimeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = transport.MaxIdleConns
	transport.ResponseHeaderTimeout = headerTimeout
	return &http.Client{Transport: transport}
}

// New creates a Client bound to core's base URL, for code that is told it
// (an app uses Default). The returned client has no token set — call
// WithToken before making authenticated requests.
func New(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    defaultHTTPClient,
	}
}

// WithHTTPClient returns a shallow copy of the client using the given http.Client.
// Use this to set custom timeouts or transport for specific operations.
func (c *Client) WithHTTPClient(h *http.Client) *Client {
	clone := *c
	clone.http = h
	return &clone
}

// WithToken returns a shallow copy of the client that sends the given bearer
// token on every request. Typically called per incoming HTTP request:
//
//	appClient := client.New(url).WithToken(client.TokenFromRequest(r))
func (c *Client) WithToken(bearer string) *Client {
	clone := *c
	clone.token = &bearerToken{value: bearer}
	return &clone
}

// bearer returns the token to send. An identity token within a minute of its
// expiry is first refreshed with core (POST /api/auth/identity/refresh), up
// to the max claim core fixed when it minted it; if the refresh fails the
// current token is sent and core decides.
func (c *Client) bearer(ctx context.Context) string {
	if c.token == nil {
		return ""
	}
	c.token.mu.Lock()
	defer c.token.mu.Unlock()
	info, ok := unverifiedClaims(c.token.value)
	if ok && info.ExpiresAt != 0 && info.MaxExpiry > info.ExpiresAt && info.ExpiresAt-identityNow().Unix() < refreshBeforeSeconds {
		if refreshed, err := c.refreshIdentity(ctx, c.token.value); err == nil && refreshed != "" {
			c.token.value = refreshed
		}
	}
	return c.token.value
}

type identityTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
}

func (c *Client) refreshIdentity(ctx context.Context, token string) (string, error) {
	ctx, cancel := bounded(ctx)
	defer cancel()
	target, err := c.urlFor(http.MethodPost, "/api/auth/identity/refresh")
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("refresh identity token: %d", resp.StatusCode)
	}
	var out identityTokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.Token, nil
}

type identityForUserRequest struct {
	UserID     string `json:"user_id"`
	Permission string `json:"permission"`
	TTLSeconds int    `json:"ttl_seconds"`
}

// IdentityForUser asks core for a short-lived identity token for an existing
// user, so an app's background work (a scheduled sync) can act as that user.
// Only core's system token (LOCALITAS_API_TOKEN) may ask; core grants at
// most write and never more than the user's own permission, caps ttl at 15
// minutes, and audit-logs the request. The token cannot be refreshed: ask
// again for more.
func (c *Client) IdentityForUser(ctx context.Context, userID string, permission Scope, ttl time.Duration) (string, error) {
	var out identityTokenResponse
	err := c.do(ctx, http.MethodPost, "/api/auth/identity/for-user", identityForUserRequest{
		UserID: userID, Permission: string(permission), TTLSeconds: int(ttl / time.Second),
	}, &out)
	return out.Token, err
}

// ----- Databases -------------------------------------------------------------

// ListDatabases returns all databases accessible to the authenticated user.
func (c *Client) ListDatabases(ctx context.Context) ([]Database, error) {
	var out []Database
	if err := c.do(ctx, "GET", "/apps/data/api/databases", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateDatabase creates a new user-owned database with the given name.
func (c *Client) CreateDatabase(ctx context.Context, name string) (*Database, error) {
	var out Database
	if err := c.do(ctx, "POST", "/apps/data/api/databases", databaseNameRequest{Name: name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateSystemDatabase creates a system database visible to all users.
// Idempotent by name. Requires admin role.
func (c *Client) CreateSystemDatabase(ctx context.Context, name string) (*Database, error) {
	var out Database
	if err := c.do(ctx, "POST", "/apps/data/api/system-dbs", databaseNameRequest{Name: name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetDatabase returns a single database by ID.
func (c *Client) GetDatabase(ctx context.Context, id string) (*Database, error) {
	var out Database
	if err := c.do(ctx, "GET", "/apps/data/api/databases/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteDatabase permanently deletes a database and all its tables/rows.
func (c *Client) DeleteDatabase(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/apps/data/api/databases/"+url.PathEscape(id), nil, nil)
}

// ExportDatabase writes database id, whole, to w as a SQLite file: one
// point in time, the person's tables without Localitas's own (its
// replication tables and search index), which any sqlite3 opens. It
// returns the bytes written. A system database is refused (403), as is an
// export the node has no room to copy (507).
func (c *Client) ExportDatabase(ctx context.Context, id string, w io.Writer) (int64, error) {
	return c.Download(ctx, "/apps/data/api/databases/"+url.PathEscape(id)+"/export", w)
}

// ImportDatabase makes a new database named name ("" for the server's
// default) from the SQLite file read from r: its tables, rows and rowids,
// sequences, indexes, views, triggers and pragmas. Nothing is kept unless
// all of it is. A file that is not SQLite, is in WAL mode, damaged, a
// node's own copy or holds virtual tables is refused (400); one past
// core.apps.data.import_max_bytes is 413; no room on the node is 507.
func (c *Client) ImportDatabase(ctx context.Context, name string, r io.Reader) (*Database, error) {
	path := "/apps/data/api/databases/import"
	if name != "" {
		path += "?name=" + url.QueryEscape(name)
	}
	var out Database
	if err := c.Send(ctx, http.MethodPost, path, "application/vnd.sqlite3", r, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ----- Migrations ------------------------------------------------------------

// ListDatabaseMigrations returns all migrations applied to a database.
func (c *Client) ListDatabaseMigrations(ctx context.Context, dbID string) ([]DatabaseMigration, error) {
	var out []DatabaseMigration
	path := fmt.Sprintf("/apps/data/api/databases/%s/migrations", url.PathEscape(dbID))
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ApplyDatabaseMigration applies a schema migration to the database.
// Idempotent by (dbID, version) — re-applying the same version is a no-op.
func (c *Client) ApplyDatabaseMigration(ctx context.Context, dbID, version, description, upSQL, downSQL string) (*DatabaseMigration, error) {
	var out DatabaseMigration
	path := fmt.Sprintf("/apps/data/api/databases/%s/migrations", url.PathEscape(dbID))
	body := databaseMigrationRequest{Version: version, Description: description, UpSQL: upSQL, DownSQL: downSQL}
	if err := c.do(ctx, "POST", path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RollbackDatabaseMigration runs migration migrationID's down SQL (its ID as
// ApplyDatabaseMigration answered it) in one replicated transaction and
// records it rolled back. A migration already rolled back answers its
// record and runs nothing; one with no down SQL is a 409. Applying its
// version again runs its up SQL again, under the same ID.
func (c *Client) RollbackDatabaseMigration(ctx context.Context, dbID, migrationID string) (*DatabaseMigration, error) {
	var out DatabaseMigration
	path := fmt.Sprintf("/apps/data/api/databases/%s/migrations/%s/rollback", url.PathEscape(dbID), url.PathEscape(migrationID))
	if err := c.do(ctx, "POST", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ----- Tables & Rows ---------------------------------------------------------

// ListTables returns all tables in a database.
func (c *Client) ListTables(ctx context.Context, dbID string) ([]Table, error) {
	var out []Table
	path := fmt.Sprintf("/apps/data/api/databases/%s/tables", url.PathEscape(dbID))
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// InsertRow inserts a new row into a table with the given column values.
func (c *Client) InsertRow(ctx context.Context, dbID, tableID string, values map[string]SQLValue) (*Row, error) {
	var out Row
	path := fmt.Sprintf("/apps/data/api/databases/%s/tables/%s/rows",
		url.PathEscape(dbID), url.PathEscape(tableID))
	if err := c.do(ctx, "POST", path, RowValues{Values: values}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateRow updates an existing row's column values.
func (c *Client) UpdateRow(ctx context.Context, dbID, tableID, rowID string, values map[string]SQLValue) error {
	path := fmt.Sprintf("/apps/data/api/databases/%s/tables/%s/rows/%s",
		url.PathEscape(dbID), url.PathEscape(tableID), url.PathEscape(rowID))
	return c.do(ctx, "PUT", path, RowValues{Values: values}, nil)
}

// DeleteRow permanently deletes a row by ID.
func (c *Client) DeleteRow(ctx context.Context, dbID, tableID, rowID string) error {
	path := fmt.Sprintf("/apps/data/api/databases/%s/tables/%s/rows/%s",
		url.PathEscape(dbID), url.PathEscape(tableID), url.PathEscape(rowID))
	return c.do(ctx, "DELETE", path, nil, nil)
}

// ListRows returns rows from a table with pagination.
func (c *Client) ListRows(ctx context.Context, dbID, tableID string, limit, offset int) ([]Row, error) {
	var out []Row
	path := fmt.Sprintf("/apps/data/api/databases/%s/tables/%s/rows?limit=%d&offset=%d",
		url.PathEscape(dbID), url.PathEscape(tableID), limit, offset)
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetRow returns a single row by ID.
func (c *Client) GetRow(ctx context.Context, dbID, tableID, rowID string) (*Row, error) {
	var out Row
	path := fmt.Sprintf("/apps/data/api/databases/%s/tables/%s/rows/%s",
		url.PathEscape(dbID), url.PathEscape(tableID), url.PathEscape(rowID))
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ----- Raw SQL ---------------------------------------------------------------

// SQLExec executes a write SQL statement (INSERT, UPDATE, DELETE, CREATE TABLE, etc.)
// against the database. Returns the number of rows affected.
func (c *Client) SQLExec(ctx context.Context, dbID, sql string, args ...interface{}) (*SQLExecResult, error) {
	return c.sqlExec(ctx, dbID, sqlExecRequest{SQL: sql, Args: args})
}

// SQLQuery executes a read SQL statement (SELECT) against the database.
// Returns columns, types, and row data.
func (c *Client) SQLQuery(ctx context.Context, dbID, sql string, args ...interface{}) (*SQLQueryResult, error) {
	var out SQLQueryResult
	path := fmt.Sprintf("/apps/data/api/databases/%s/query", url.PathEscape(dbID))
	if err := c.do(ctx, "POST", path, sqlQueryRequest{SQL: sql, Args: sqlArgs(args)}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SQLQueryWith is SQLQuery with opts: a read that may be stale by at most
// opts.MaxStaleness, served where no leader can be reached.
func (c *Client) SQLQueryWith(ctx context.Context, dbID string, opts SQLQueryOpts, sql string, args ...interface{}) (*SQLQueryResult, error) {
	var out SQLQueryResult
	req := sqlQueryRequest{SQL: sql, Args: sqlArgs(args)}
	if opts.MaxStaleness > 0 {
		req.MaxStaleness = opts.MaxStaleness.String()
	}
	path := fmt.Sprintf("/apps/data/api/databases/%s/query", url.PathEscape(dbID))
	if err := c.do(ctx, "POST", path, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SQLTransaction executes multiple SQL statements as an atomic transaction.
// Either all statements succeed or none are applied.
func (c *Client) SQLTransaction(ctx context.Context, dbID string, stmts []SQLStatement) (*SQLExecResult, error) {
	return c.sqlExec(ctx, dbID, sqlExecRequest{Statements: stmts})
}

// SQLTransactionUnlessExists applies stmts as one atomic transaction unless
// the read-only query unlessExists returns a row. Core runs the query inside
// the replicated transaction, on the state every node holds at its place in
// the log, so of writers racing on one condition exactly one applies; the
// others succeed with Skipped set and change nothing. This is a write's
// compare-and-set: "insert this version row unless it is there" never fails
// on a lost race. Core refuses a query that is not one read-only SELECT,
// WITH or VALUES statement.
func (c *Client) SQLTransactionUnlessExists(ctx context.Context, dbID string, unlessExists SQLStatement, stmts []SQLStatement) (*SQLExecResult, error) {
	return c.sqlExec(ctx, dbID, sqlExecRequest{Statements: stmts, UnlessExists: &unlessExists})
}

func (c *Client) sqlExec(ctx context.Context, dbID string, body sqlExecRequest) (*SQLExecResult, error) {
	var out SQLExecResult
	body.Args = sqlArgs(body.Args)
	stmts := make([]SQLStatement, len(body.Statements))
	for i, st := range body.Statements {
		stmts[i] = SQLStatement{SQL: st.SQL, Args: sqlArgs(st.Args)}
	}
	body.Statements = stmts
	if body.UnlessExists != nil {
		body.UnlessExists = &SQLStatement{SQL: body.UnlessExists.SQL, Args: sqlArgs(body.UnlessExists.Args)}
	}
	path := fmt.Sprintf("/apps/data/api/databases/%s/exec", url.PathEscape(dbID))
	if err := c.do(ctx, "POST", path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ----- Search ----------------------------------------------------------------

// SearchOptions configures a search call. Zero values mean "no restriction".
type SearchOptions struct {
	// DatabaseID restricts results to rows owned by this database. Empty = all databases.
	DatabaseID string
	// Limit caps the number of returned results. <= 0 means server default (100).
	Limit int
}

// SearchFTS runs a full-text keyword search (FTS5) over the authenticated user's data.
func (c *Client) SearchFTS(ctx context.Context, query string, opts SearchOptions) (*SearchResponse, error) {
	var out SearchResponse
	limit := opts.Limit
	if limit <= 0 {
		limit = 100
	}
	path := "/apps/data/api/search?q=" + url.QueryEscape(query) + "&limit=" + strconv.Itoa(limit)
	if opts.DatabaseID != "" {
		path += "&database_id=" + url.QueryEscape(opts.DatabaseID)
	}
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ----- Permissions -----------------------------------------------------------

// ResourcePermission represents an access control entry for a shared resource.
type ResourcePermission struct {
	App          string `json:"app"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	OwnerID      string `json:"owner_id"`
	Permission   string `json:"permission"`
}

// ResourceMember represents a user or group with a permission level on a resource.
type ResourceMember struct {
	UserID     string `json:"user_id,omitempty"`
	GroupID    string `json:"group_id,omitempty"`
	Permission string `json:"permission"`
}

type resourceRef struct {
	App          string `json:"app"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
}

// ClaimResource makes the calling user the owner of a resource that has no
// owner yet (or that the caller already owns); the owner has implicit admin
// access. Claiming a resource another user owns fails with a 409.
func (c *Client) ClaimResource(ctx context.Context, app, resourceType, resourceID string) error {
	return c.do(ctx, "POST", "/api/permissions/set-owner", resourceRef{app, resourceType, resourceID}, nil)
}

// CheckPermission returns the calling user's effective permission (read,
// write, admin, or "") on a resource, combining direct and group grants.
func (c *Client) CheckPermission(ctx context.Context, app, resourceType, resourceID string) (string, error) {
	var result struct {
		Permission string `json:"permission"`
	}
	if err := c.do(ctx, "POST", "/api/permissions/check", resourceRef{app, resourceType, resourceID}, &result); err != nil {
		return "", err
	}
	return result.Permission, nil
}

// ListResourceMembers returns all users and groups that have been granted
// access to a resource.
func (c *Client) ListResourceMembers(ctx context.Context, app, resourceType, resourceID string) ([]ResourceMember, error) {
	var result struct {
		OwnerID string           `json:"owner_id"`
		Members []ResourceMember `json:"members"`
	}
	path := fmt.Sprintf("/api/permissions/%s/%s/%s/members",
		url.PathEscape(app), url.PathEscape(resourceType), url.PathEscape(resourceID))
	if err := c.do(ctx, "GET", path, nil, &result); err != nil {
		return nil, err
	}
	return result.Members, nil
}

// AddResourceMember grants a user or group access to a resource.
// Set either UserID or GroupID (not both) on the member.
func (c *Client) AddResourceMember(ctx context.Context, app, resourceType, resourceID string, member ResourceMember) error {
	path := fmt.Sprintf("/api/permissions/%s/%s/%s/members",
		url.PathEscape(app), url.PathEscape(resourceType), url.PathEscape(resourceID))
	return c.do(ctx, "POST", path, member, nil)
}

// RemoveResourceMember revokes a user's or group's access to a resource.
// Provide either userID or groupID (not both).
func (c *Client) RemoveResourceMember(ctx context.Context, app, resourceType, resourceID, userID, groupID string) error {
	path := fmt.Sprintf("/api/permissions/%s/%s/%s/members",
		url.PathEscape(app), url.PathEscape(resourceType), url.PathEscape(resourceID))
	return c.do(ctx, "DELETE", path, map[string]string{"user_id": userID, "group_id": groupID}, nil)
}

// GetResourceOwner returns the owner ID of a resource.
func (c *Client) GetResourceOwner(ctx context.Context, app, resourceType, resourceID string) (string, error) {
	var result struct {
		OwnerID string `json:"owner_id"`
	}
	path := fmt.Sprintf("/api/permissions/%s/%s/%s/owner",
		url.PathEscape(app), url.PathEscape(resourceType), url.PathEscape(resourceID))
	if err := c.do(ctx, "GET", path, nil, &result); err != nil {
		return "", err
	}
	return result.OwnerID, nil
}

// DeleteResourcePermissions removes every grant on a resource, its owner
// included. The calling user must administer the resource.
func (c *Client) DeleteResourcePermissions(ctx context.Context, app, resourceType, resourceID string) error {
	path := fmt.Sprintf("/api/permissions/%s/%s/%s",
		url.PathEscape(app), url.PathEscape(resourceType), url.PathEscape(resourceID))
	return c.do(ctx, "DELETE", path, nil, nil)
}

// ListAccessibleResources returns all resources of a given type that the
// authenticated user can access (owned + shared via user/group grants).
func (c *Client) ListAccessibleResources(ctx context.Context, app, resourceType string) ([]ResourcePermission, error) {
	var result struct {
		Resources []ResourcePermission `json:"resources"`
	}
	path := fmt.Sprintf("/api/permissions/accessible?app=%s&resource_type=%s",
		url.QueryEscape(app), url.QueryEscape(resourceType))
	if err := c.do(ctx, "GET", path, nil, &result); err != nil {
		return nil, err
	}
	return result.Resources, nil
}

// The ...AsUser methods let an app backend act for the user making a request.
// App backends reach core with core's own system token, whose identity is not
// that user, so the user is passed explicitly. Core admits them from its own
// system token alone: a person's token, an admin's too, is refused with 403,
// as an admin acting as another person could add themselves to that person's
// resources.

// SetResourceOwnerAsUser records userID as the owner of a resource a backend
// created for them. It fails with a 409 when another user owns it.
func (c *Client) SetResourceOwnerAsUser(ctx context.Context, userID, app, resourceType, resourceID string) error {
	path := fmt.Sprintf("/api/permissions/users/%s/set-owner", url.PathEscape(userID))
	return c.do(ctx, "POST", path, resourceRef{app, resourceType, resourceID}, nil)
}

// CheckPermissionAsUser is CheckPermission for userID.
func (c *Client) CheckPermissionAsUser(ctx context.Context, userID, app, resourceType, resourceID string) (string, error) {
	var result struct {
		Permission string `json:"permission"`
	}
	path := fmt.Sprintf("/api/permissions/users/%s/check", url.PathEscape(userID))
	if err := c.do(ctx, "POST", path, resourceRef{app, resourceType, resourceID}, &result); err != nil {
		return "", err
	}
	return result.Permission, nil
}

// DeleteResourcePermissionsAsUser is DeleteResourcePermissions acting as
// userID, who must administer the resource.
func (c *Client) DeleteResourcePermissionsAsUser(ctx context.Context, userID, app, resourceType, resourceID string) error {
	path := fmt.Sprintf("/api/permissions/users/%s/resources/%s/%s/%s",
		url.PathEscape(userID), url.PathEscape(app), url.PathEscape(resourceType), url.PathEscape(resourceID))
	return c.do(ctx, "DELETE", path, nil, nil)
}

// ListAccessibleResourcesAsUser is ListAccessibleResources for userID.
func (c *Client) ListAccessibleResourcesAsUser(ctx context.Context, userID, app, resourceType string) ([]ResourcePermission, error) {
	var result struct {
		Resources []ResourcePermission `json:"resources"`
	}
	path := fmt.Sprintf("/api/permissions/users/%s/accessible?app=%s&resource_type=%s",
		url.PathEscape(userID), url.QueryEscape(app), url.QueryEscape(resourceType))
	if err := c.do(ctx, "GET", path, nil, &result); err != nil {
		return nil, err
	}
	return result.Resources, nil
}

func asUserMembersPath(actingUserID, app, resourceType, resourceID string) string {
	return fmt.Sprintf("/api/permissions/users/%s/resources/%s/%s/%s/members",
		url.PathEscape(actingUserID), url.PathEscape(app), url.PathEscape(resourceType), url.PathEscape(resourceID))
}

// ListResourceMembersAsUser lists a resource's members; actingUserID must have
// access to the resource.
func (c *Client) ListResourceMembersAsUser(ctx context.Context, actingUserID, app, resourceType, resourceID string) ([]ResourceMember, error) {
	var result struct {
		Members []ResourceMember `json:"members"`
	}
	if err := c.do(ctx, "GET", asUserMembersPath(actingUserID, app, resourceType, resourceID), nil, &result); err != nil {
		return nil, err
	}
	return result.Members, nil
}

// AddResourceMemberAsUser grants access; actingUserID must be admin on the resource.
func (c *Client) AddResourceMemberAsUser(ctx context.Context, actingUserID, app, resourceType, resourceID string, member ResourceMember) error {
	return c.do(ctx, "POST", asUserMembersPath(actingUserID, app, resourceType, resourceID), member, nil)
}

// RemoveResourceMemberAsUser revokes access; actingUserID must be admin on the resource.
func (c *Client) RemoveResourceMemberAsUser(ctx context.Context, actingUserID, app, resourceType, resourceID, userID, groupID string) error {
	return c.do(ctx, "DELETE", asUserMembersPath(actingUserID, app, resourceType, resourceID),
		ResourceMember{UserID: userID, GroupID: groupID}, nil)
}

// GetUserGroupIDs returns all group IDs that a user belongs to.
func (c *Client) GetUserGroupIDs(ctx context.Context, userID string) ([]string, error) {
	var result struct {
		GroupIDs []string `json:"group_ids"`
	}
	path := fmt.Sprintf("/api/users/%s/groups", url.PathEscape(userID))
	if err := c.do(ctx, "GET", path, nil, &result); err != nil {
		return nil, err
	}
	return result.GroupIDs, nil
}

// UserSummary represents basic user info.
type UserSummary struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
	// DisabledAt is when an admin disabled the person (Unix seconds), 0
	// while they are enabled.
	DisabledAt int64 `json:"disabled_at,omitempty"`
}

// DisableUser disables userID (admin only): they sign in through no door
// (their sessions are ended, their API tokens refused) and their
// automations do not run, until EnableUser; recorded in the audit log.
// Refused (409) for the caller themselves, the last enabled admin, no such
// person and one disabled already.
func (c *Client) DisableUser(ctx context.Context, userID string) (*UserSummary, error) {
	var out UserSummary
	if err := c.do(ctx, "POST", "/api/users/"+url.PathEscape(userID)+"/disable", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// EnableUser enables userID again (admin only): they sign in again, their
// API tokens work again and their automations that were on run again.
// Refused (409) for no such person and one not disabled.
func (c *Client) EnableUser(ctx context.Context, userID string) (*UserSummary, error) {
	var out UserSummary
	if err := c.do(ctx, "POST", "/api/users/"+url.PathEscape(userID)+"/enable", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListUsers returns all users in the system.
func (c *Client) ListUsers(ctx context.Context) ([]UserSummary, error) {
	var result struct {
		Users []UserSummary `json:"users"`
	}
	if err := c.do(ctx, "GET", "/api/users", nil, &result); err != nil {
		return nil, err
	}
	return result.Users, nil
}

// UserGroup represents a user group.
type UserGroup struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Permission string `json:"permission"`
}

// ListGroups returns all user groups.
func (c *Client) ListGroups(ctx context.Context) ([]UserGroup, error) {
	var result struct {
		Groups []UserGroup `json:"groups"`
	}
	if err := c.do(ctx, "GET", "/api/groups", nil, &result); err != nil {
		return nil, err
	}
	return result.Groups, nil
}

// ----- Vault -----------------------------------------------------------------

// VaultCredentialSummary is a credential's metadata without its secret values.
type VaultCredentialSummary struct {
	PublicID     string `json:"public_id"`
	Name         string `json:"name"`
	URL          string `json:"url,omitempty"`
	KeychainSync bool   `json:"keychain_sync"`
}

// VaultListCredentials returns all credentials accessible to the authenticated user.
func (c *Client) VaultListCredentials(ctx context.Context) ([]VaultCredentialSummary, error) {
	var out struct {
		Credentials []VaultCredentialSummary `json:"credentials"`
	}
	if err := c.do(ctx, "GET", "/apps/vault/api/credentials", nil, &out); err != nil {
		return nil, err
	}
	return out.Credentials, nil
}

// VaultGetSecrets returns the decrypted key-value pairs for a credential.
// The credential is identified by its public ID.
func (c *Client) VaultGetSecrets(ctx context.Context, publicID string) (map[string]string, error) {
	var out map[string]string
	if err := c.do(ctx, "GET", "/apps/vault/api/credentials/"+publicID+"/secrets", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// vaultCredentialRequest is the body that creates or replaces a credential.
type vaultCredentialRequest struct {
	Data         map[string]string `json:"data"`
	KeychainSync bool              `json:"keychain_sync"`
	Name         string            `json:"name"`
	URL          string            `json:"url"`
}

// ErrNotText is a value refused before it is sent: a store that keeps text
// (a vault secret, a cache value) was given bytes that are not valid UTF-8,
// which JSON would carry as U+FFFD. Core answers 400 for one that arrives.
// Keep bytes as text: base64 or hex them.
var ErrNotText = errors.New("not text: the bytes are not valid UTF-8 (base64 or hex them)")

// checkCredentialText refuses a credential whose name, URL or a secret's
// key or value is not text: vault secrets are text, as HashiCorp Vault's KV
// values are JSON strings.
func checkCredentialText(name, credURL string, data map[string]string) error {
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: the credential's name", ErrNotText)
	}
	if !utf8.ValidString(credURL) {
		return fmt.Errorf("%w: the credential's URL", ErrNotText)
	}
	for k, v := range data {
		if !utf8.ValidString(k) {
			return fmt.Errorf("%w: a secret's key %q", ErrNotText, k)
		}
		if !utf8.ValidString(v) {
			return fmt.Errorf("%w: the secret %q", ErrNotText, k)
		}
	}
	return nil
}

// VaultCreateCredential creates a new encrypted credential holding the
// secret key-value pairs data, which are text (ErrNotText).
func (c *Client) VaultCreateCredential(ctx context.Context, name, credURL string, keychainSync bool, data map[string]string) (*VaultCredentialSummary, error) {
	if err := checkCredentialText(name, credURL, data); err != nil {
		return nil, err
	}
	var out VaultCredentialSummary
	if err := c.do(ctx, "POST", "/apps/vault/api/credentials", vaultCredentialRequest{
		Data: data, KeychainSync: keychainSync, Name: name, URL: credURL,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// VaultUpdateCredential updates an existing credential's name, URL, and secret data.
func (c *Client) VaultUpdateCredential(ctx context.Context, publicID, name, credURL string, keychainSync bool, data map[string]string) error {
	if err := checkCredentialText(name, credURL, data); err != nil {
		return err
	}
	return c.do(ctx, "PUT", "/apps/vault/api/credentials/"+url.PathEscape(publicID), vaultCredentialRequest{
		Data: data, KeychainSync: keychainSync, Name: name, URL: credURL,
	}, nil)
}

// vaultSecretsRequest is PUT .../secrets: the secret's new data.
type vaultSecretsRequest struct {
	Data map[string]string `json:"data"`
}

// VaultUpdateSecrets replaces the secret data of credential publicID,
// keeping its name and address: what a job does with a token that rotates.
// A person needs write on the credential. A job, or core's own caller,
// needs both sides: the owner shares the credential with Localitas at
// write, and a role opens it to the job at write.
func (c *Client) VaultUpdateSecrets(ctx context.Context, publicID string, data map[string]string) error {
	if err := checkCredentialText("", "", data); err != nil {
		return err
	}
	return c.do(ctx, "PUT", "/apps/vault/api/credentials/"+url.PathEscape(publicID)+"/secrets", vaultSecretsRequest{Data: data}, nil)
}

// VaultDeleteCredential deletes a credential by its public ID.
func (c *Client) VaultDeleteCredential(ctx context.Context, publicID string) error {
	return c.do(ctx, "DELETE", "/apps/vault/api/credentials/"+url.PathEscape(publicID), nil, nil)
}

// VaultGetCredential returns a credential's metadata (never its secrets).
func (c *Client) VaultGetCredential(ctx context.Context, publicID string) (*VaultCredentialSummary, error) {
	var out VaultCredentialSummary
	if err := c.do(ctx, "GET", "/apps/vault/api/credentials/"+url.PathEscape(publicID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// VaultRegenerateID gives a credential a new public ID (invalidating the old
// one) and returns it. The secrets are unchanged.
func (c *Client) VaultRegenerateID(ctx context.Context, publicID string) (string, error) {
	var out struct {
		PublicID string `json:"public_id"`
	}
	if err := c.do(ctx, "POST", "/apps/vault/api/credentials/"+url.PathEscape(publicID)+"/regenerate-id", nil, &out); err != nil {
		return "", err
	}
	return out.PublicID, nil
}

// VaultListMembers returns the users and groups a credential is shared with.
func (c *Client) VaultListMembers(ctx context.Context, publicID string) ([]ResourceMember, error) {
	var out struct {
		Members []ResourceMember `json:"members"`
	}
	if err := c.do(ctx, "GET", "/apps/vault/api/credentials/"+url.PathEscape(publicID)+"/members", nil, &out); err != nil {
		return nil, err
	}
	return out.Members, nil
}

// VaultAddMember shares a credential with a user or group.
func (c *Client) VaultAddMember(ctx context.Context, publicID string, member ResourceMember) error {
	return c.do(ctx, "POST", "/apps/vault/api/credentials/"+url.PathEscape(publicID)+"/members", member, nil)
}

// VaultRemoveMember stops sharing a credential with a user or group.
func (c *Client) VaultRemoveMember(ctx context.Context, publicID, userID, groupID string) error {
	return c.do(ctx, "DELETE", "/apps/vault/api/credentials/"+url.PathEscape(publicID)+"/members",
		ResourceMember{UserID: userID, GroupID: groupID}, nil)
}

// VaultImportResult summarizes a 1Password import.
type VaultImportResult struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
	Total    int `json:"total"`
}

// VaultImport1Password imports a 1Password export (.1pux or .csv, chosen by
// filename). Credentials that already exist (same name and URL) are skipped.
func (c *Client) VaultImport1Password(ctx context.Context, filename string, data []byte) (*VaultImportResult, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	ctx, cancel := bounded(ctx)
	defer cancel()
	target, err := c.urlFor("POST", "/apps/vault/api/import/1password")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", target, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token := c.bearer(ctx); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	setIdempotencyKey(ctx, req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, &APIError{Method: "POST", Path: "/apps/vault/api/import/1password", StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(respBody))}
	}
	var out VaultImportResult
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("decode import result: %w (body=%s)", err, respBody)
	}
	return &out, nil
}

// CreateNotificationRequest is the payload for creating a notification.
type CreateNotificationRequest struct {
	App     string `json:"app"`
	Level   string `json:"level"`
	Title   string `json:"title"`
	Message string `json:"message"`
	// Delivery is how the notification reaches its people beyond their
	// inbox: DeliveryPush also sends it to each one's Pushover, DeliverySilent
	// shows no toast; empty shows it as usual.
	Delivery string `json:"delivery,omitempty"`
	// To names whose inbox the notification is for. A person's token may
	// leave it out: it goes to their own inbox. The node's own token has no
	// inbox and must name one.
	To *NotificationRecipient `json:"to,omitempty"`
}

// The ways a notification is delivered (CreateNotificationRequest.Delivery).
const (
	DeliveryPush   = "push"
	DeliverySilent = "silent"
)

// NotificationRecipient is one of: a person, or everyone who is an admin.
type NotificationRecipient struct {
	UserID string `json:"user_id,omitempty"`
	Admins bool   `json:"admins,omitempty"`
}

// CreateNotification creates a notification in the caller's inbox, or in
// the inbox req.To names.
func (c *Client) CreateNotification(ctx context.Context, req CreateNotificationRequest) error {
	return c.do(ctx, "POST", "/api/notifications", req, nil)
}

// ----- Metrics ---------------------------------------------------------------

// MetricPoint represents a single time series data point for TSDB ingestion.
type MetricPoint struct {
	// Name is the metric name (e.g. "http.request.duration").
	Name string `json:"name"`
	// Value is the numeric value of the metric.
	Value float64 `json:"value"`
	// Type is the metric type: "gauge", "counter", "histogram", etc.
	Type string `json:"type,omitempty"`
	// Tags are key-value labels for the metric (e.g. {"method": "GET", "status": "200"}).
	Tags map[string]string `json:"tags,omitempty"`
	// Timestamp is the metric timestamp. If nil, the server uses the current time.
	Timestamp *time.Time `json:"timestamp,omitempty"`
}

// ingestRequest is the body of a structured metrics ingest.
type ingestRequest struct {
	Metrics []MetricPoint `json:"metrics"`
}

// IngestMetrics sends structured metric points to the TSDB.
// Returns the number of accepted points.
func (c *Client) IngestMetrics(ctx context.Context, metrics []MetricPoint) (int, error) {
	var out struct {
		Accepted int `json:"accepted"`
	}
	if err := c.do(ctx, "POST", "/apps/tsdb/api/ingest", ingestRequest{Metrics: metrics}, &out); err != nil {
		return 0, err
	}
	return out.Accepted, nil
}

// MetricSeries is one tag set's points of a metric, as QueryMetrics reads
// them.
type MetricSeries struct {
	Metric string            `json:"metric"`
	Tags   map[string]string `json:"tags,omitempty"`
	Points []MetricValue     `json:"points"`
}

// MetricValue is one point of a MetricSeries.
type MetricValue struct {
	Timestamp time.Time `json:"timestamp"`
	Value     float64   `json:"value"`
}

// MetricsQuery bounds QueryMetrics: From and To (zero: core's default, the
// last hour), and Tags, which keeps the series carrying every one of them
// (a tag value holds no comma).
type MetricsQuery struct {
	From, To time.Time
	Tags     map[string]string
}

// QueryMetrics reads metric's points within q, one series per tag set.
func (c *Client) QueryMetrics(ctx context.Context, metric string, q MetricsQuery) ([]MetricSeries, error) {
	v := url.Values{"metric": {metric}}
	if !q.From.IsZero() {
		v.Set("from", q.From.UTC().Format(time.RFC3339Nano))
	}
	if !q.To.IsZero() {
		v.Set("to", q.To.UTC().Format(time.RFC3339Nano))
	}
	if len(q.Tags) > 0 {
		pairs := make([]string, 0, len(q.Tags))
		for k, val := range q.Tags {
			pairs = append(pairs, k+":"+val)
		}
		v.Set("tags", strings.Join(pairs, ","))
	}
	var out []MetricSeries
	if err := c.do(ctx, "GET", "/apps/tsdb/api/query?"+v.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// IngestDogStatsD sends metrics in DogStatsD text format.
// Each line follows the format: metric.name:value|type|#tag1:val1,tag2:val2
// Returns the number of accepted metric lines.
func (c *Client) IngestDogStatsD(ctx context.Context, lines string) (int, error) {
	var out struct {
		Accepted int `json:"accepted"`
	}
	if err := c.send(ctx, "POST", "/apps/tsdb/api/ingest", "text/plain", strings.NewReader(lines), &out); err != nil {
		return 0, err
	}
	return out.Accepted, nil
}

// ----- Transport -------------------------------------------------------------

// Do makes an authenticated API call to an arbitrary endpoint. Use this for
// app-specific endpoints not covered by named methods. body is JSON-marshalled
// if non-nil. out is JSON-decoded from the response body if non-nil.
//
//	var functions []FaaSFunction
//	err := c.Do(ctx, "GET", "/apps/faas/api/functions", nil, &functions)
func (c *Client) Do(ctx context.Context, method, path string, body any, out any) error {
	return c.do(ctx, method, path, body, out)
}

// Send makes an authenticated call with a raw body of contentType, such as a
// file's bytes, streamed as it is read, and JSON-decodes the response into
// out if non-nil. A long upload is bounded only by ctx; core must start
// answering within responseHeaderTimeout of the body's end.
func (c *Client) Send(ctx context.Context, method, path, contentType string, body io.Reader, out any) error {
	return c.send(ctx, method, path, contentType, body, out)
}

// Download streams the response body of an authenticated GET to w, for
// endpoints that return files rather than JSON. It returns the bytes written.
// A long body is bounded only by ctx; core must start answering within
// responseHeaderTimeout.
func (c *Client) Download(ctx context.Context, path string, w io.Writer) (int64, error) {
	if c == nil {
		return 0, fmt.Errorf("localitas client is nil: GET %s", path)
	}
	target, err := c.urlFor(http.MethodGet, path)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	if token := c.bearer(ctx); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, &APIError{Method: http.MethodGet, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(respBody))}
	}
	return io.Copy(w, resp.Body)
}

// urlFor is the URL of path on core, or ErrNoCoreURL for a client that was
// given no core URL.
func (c *Client) urlFor(method, path string) (string, error) {
	if c.baseURL == "" {
		return "", fmt.Errorf("%s %s: %w", method, path, ErrNoCoreURL)
	}
	return c.baseURL + path, nil
}

// bounded is ctx, limited to requestTimeout when it has no deadline of its
// own.
func bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, requestTimeout)
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	return c.doWithHeader(ctx, method, path, nil, body, out)
}

// send makes an authenticated call with a raw body of the given content type
// and decodes a JSON response into out. A 4xx or 5xx answer is an *APIError.
func (c *Client) send(ctx context.Context, method, path, contentType string, body io.Reader, out any) error {
	return c.sendWithHeader(ctx, method, path, contentType, nil, body, out)
}

// doWithHeader is do with header's fields set on the request.
func (c *Client) doWithHeader(ctx context.Context, method, path string, header http.Header, body any, out any) error {
	ctx, cancel := bounded(ctx)
	defer cancel()
	if body == nil {
		return c.sendWithHeader(ctx, method, path, "", header, nil, out)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return c.sendWithHeader(ctx, method, path, "application/json", header, bytes.NewReader(b), out)
}

// sendWithHeader is send with header's fields set on the request.
func (c *Client) sendWithHeader(ctx context.Context, method, path, contentType string, header http.Header, body io.Reader, out any) error {
	respBody, err := c.sendRaw(ctx, method, path, contentType, header, body)
	if err != nil {
		return err
	}
	if out != nil && len(respBody) > 0 {
		dec := json.NewDecoder(bytes.NewReader(respBody))
		dec.UseNumber()
		if err := dec.Decode(out); err != nil {
			return fmt.Errorf("decode %s %s: %w (body=%s)", method, path, err, string(respBody))
		}
	}
	return nil
}

// sendRaw makes an authenticated call with a raw body of the given content
// type and header's fields, and returns the response's body as sent. A 4xx
// or 5xx answer is an *APIError.
func (c *Client) sendRaw(ctx context.Context, method, path, contentType string, header http.Header, body io.Reader) ([]byte, error) {
	if c == nil {
		return nil, fmt.Errorf("localitas client is nil: %s %s", method, path)
	}
	target, err := c.urlFor(method, path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if token := c.bearer(ctx); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range header {
		for _, s := range v {
			req.Header.Add(k, s)
		}
	}
	setIdempotencyKey(ctx, req)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read %s %s: %w", method, path, err)
	}
	if resp.StatusCode >= 400 {
		return nil, &APIError{
			Method:     method,
			Path:       path,
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(respBody)),
			RetryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
	}
	return respBody, nil
}

// APIError is returned when the server responds with HTTP 4xx or 5xx.
type APIError struct {
	Method     string
	Path       string
	StatusCode int
	Body       string
	// RetryAfter is how long core said to wait before asking again (its
	// Retry-After header, in seconds or as a date), 0 when it said nothing.
	RetryAfter time.Duration
}

// retryAfter reads a Retry-After header (RFC 9110 10.2.3): delay-seconds,
// or an HTTP date, as the time until it from now; 0 for none, a date past,
// or a value that is neither.
func retryAfter(header string, now time.Time) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if s, err := strconv.Atoi(header); err == nil {
		return time.Duration(max(s, 0)) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(at.Sub(now), 0)
	}
	return 0
}

// Error returns a human-readable error string including the HTTP method, path,
// status code, and response body.
func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.StatusCode, e.Body)
}
