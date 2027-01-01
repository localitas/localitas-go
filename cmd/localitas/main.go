package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	client "github.com/localitas/localitas-go"
	"github.com/localitas/localitas-go/nodeconfig"
	"github.com/localitas/localitas-go/sqlfunc"
	sqlite3 "github.com/mattn/go-sqlite3"
)

var configPath string

// checkDriver is SQLite with the functions core's databases know beyond
// stock SQLite (sqlfunc): migrate check runs a migration with the
// functions core will run it with.
const checkDriver = "sqlite3_localitas_check"

func init() {
	sql.Register(checkDriver, &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		return sqlfunc.Register(c, sqlfunc.Stock)
	}})
}

func main() {
	args := os.Args[1:]

	// Parse --config from anywhere in args up to a "--": what follows it is
	// the command localitas run runs, with its own flags.
	var filtered []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			filtered = append(filtered, args[i:]...)
			break
		}
		if args[i] == "--config" && i+1 < len(args) {
			configPath = args[i+1]
			i++
		} else if strings.HasPrefix(args[i], "--config=") {
			configPath = strings.TrimPrefix(args[i], "--config=")
		} else {
			filtered = append(filtered, args[i])
		}
	}
	args = filtered

	if len(args) < 1 {
		printUsage()
		os.Exit(1)
	}

	switch args[0] {
	case "migrate":
		if len(args) < 2 {
			printMigrateUsage()
			os.Exit(1)
		}
		switch args[1] {
		case "new":
			if len(args) < 3 {
				fmt.Fprintln(os.Stderr, "Usage: localitas migrate new <name>")
				os.Exit(1)
			}
			migrateNew(args[2])
		case "check":
			migrateCheck()
		case "status":
			migrateStatus()
		case "run":
			migrateRun()
		default:
			printMigrateUsage()
			os.Exit(1)
		}
	case "sql":
		sqlCommand(args[1:])
	case "dbshell":
		dbshellCommand(args[1:])
	case "cluster":
		clusterCommand(args[1:])
	case "app-store":
		err := appStoreCommand(context.Background(), newClient(), args[1:], os.Stdin, os.Stdout)
		if errors.Is(err, errAppStoreUsage) {
			fmt.Fprint(os.Stderr, appStoreUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "roles":
		err := rolesCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errRolesUsage) {
			fmt.Fprint(os.Stderr, rolesUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "users":
		err := usersCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errUsersUsage) {
			fmt.Fprint(os.Stderr, usersUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "audit":
		err := auditCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errAuditUsage) {
			fmt.Fprint(os.Stderr, auditUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "settings":
		err := settingsCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errSettingsUsage) {
			fmt.Fprint(os.Stderr, settingsUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "backup":
		err := backupCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errBackupUsage) {
			fmt.Fprint(os.Stderr, backupUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "automation":
		err := automationCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errAutomationUsage) {
			fmt.Fprint(os.Stderr, automationUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "db":
		err := dbCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errDBUsage) {
			fmt.Fprint(os.Stderr, dbUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "files":
		err := filesCommand(context.Background(), newClient(), args[1:], os.Stdout)
		if errors.Is(err, errFilesUsage) {
			fmt.Fprint(os.Stderr, filesUsage)
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "run":
		err := runCommand(configPath, args[1:])
		if errors.Is(err, errRunUsage) {
			fmt.Fprintf(os.Stderr, "Error: %v\n\n%s", err, runUsage)
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	default:
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "Usage: localitas [--config <path>] <command>")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "Flags:")
	fmt.Fprintln(os.Stderr, "  --config <path>      The config file of the node to reach: its URL and its own API token")
	fmt.Fprintln(os.Stderr, "                       (default: CORE_URL and LOCALITAS_API_TOKEN when set, else")
	fmt.Fprintln(os.Stderr, "                       $LOCALITAS_HOME/config.yaml, else ~/.localitas/config.yaml)")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "Commands:")
	fmt.Fprintln(os.Stderr, "  migrate new <name>   Create a new migration file")
	fmt.Fprintln(os.Stderr, "  migrate check        Run all migration SQL files on an empty database with core's SQL functions")
	fmt.Fprintln(os.Stderr, "  migrate status       Show applied vs pending migrations")
	fmt.Fprintln(os.Stderr, "  migrate run          Run all pending migrations")
	fmt.Fprintln(os.Stderr, "  sql [flags] <database> [SQL...]")
	fmt.Fprintln(os.Stderr, "                       Run SQL and exit, for scripts: SQL from the arguments, -f <file> or stdin;")
	fmt.Fprintln(os.Stderr, "                       --format json|csv|tsv|table, --atomic; localitas sql -h for output and exit codes")
	fmt.Fprintln(os.Stderr, "  dbshell [<database>] Interactive SQL shell for a terminal, like psql: \\? lists its commands")
	fmt.Fprintln(os.Stderr, "  cluster force-active Make this node the active when the cluster lost its majority")
	fmt.Fprintln(os.Stderr, "  app-store <subcommand>")
	fmt.Fprintln(os.Stderr, "                       Install, change, start, stop and remove apps (list, show, install, update,")
	fmt.Fprintln(os.Stderr, "                       start, stop, remove, ports, nodes); run it alone for each one's flags")
	fmt.Fprintln(os.Stderr, "  roles requests       What the apps ask for in their roles.json, and where each stands")
	fmt.Fprintln(os.Stderr, "  roles approve <app> <name>")
	fmt.Fprintln(os.Stderr, "                       Approve the role an app asks for: saved as a role for that app alone")
	fmt.Fprintln(os.Stderr, "  users list|disable|enable")
	fmt.Fprintln(os.Stderr, "                       The cluster's people; disable or enable one (admin)")
	fmt.Fprintln(os.Stderr, "  audit [--mine]       What admins did to what people keep, and to people (localitas audit -h)")
	fmt.Fprintln(os.Stderr, "  settings list|get|set|reset")
	fmt.Fprintln(os.Stderr, "                       The cluster settings: one value every node runs a declared key with")
	fmt.Fprintln(os.Stderr, "  backup keys|kit|add-passphrase|remove-key")
	fmt.Fprintln(os.Stderr, "                       The backup keys: the emergency kit, shown once, and passphrase slots (admin)")
	fmt.Fprintln(os.Stderr, "  automation runs|run|cancel|mark|clear|rerun|versions|diff|export|import")
	fmt.Fprintln(os.Stderr, "                       An automation's runs; end, mark, clear or rerun a run; its versions, export and import (localitas automation for more)")
	fmt.Fprintln(os.Stderr, "  db migrations list|rollback")
	fmt.Fprintln(os.Stderr, "                       A database's migrations; run one's down SQL (localitas db for more)")
	fmt.Fprintln(os.Stderr, "  db export|import     A whole database as a SQLite file, out or in as a new database")
	fmt.Fprintln(os.Stderr, "  files copy|quota     Copy a managed file or folder; read or set storage quotas (localitas files for more)")
	fmt.Fprintln(os.Stderr, "  run [--for native|container] -- <command> [args...]")
	fmt.Fprintln(os.Stderr, "                       Run a command with the node's CORE_URL and LOCALITAS_API_TOKEN set, from")
	fmt.Fprintln(os.Stderr, "                       its config; --for container gives the URL a container here reaches it at")
}

func printMigrateUsage() {
	fmt.Fprintln(os.Stderr, "Usage: localitas migrate <subcommand>")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "Subcommands:")
	fmt.Fprintln(os.Stderr, "  new <name>   Create migrations/YYYYMMDD-HHMMSS-000-name.sql")
	fmt.Fprintln(os.Stderr, "  check        Run the SQL files in migrations/ on an empty database with core's SQL functions")
	fmt.Fprintln(os.Stderr, "  status       Show applied vs pending (requires running server)")
	fmt.Fprintln(os.Stderr, "  run          Run all pending migrations (requires running server)")
}

func migrateNew(name string) {
	name = sanitizeName(name)
	if name == "" {
		fmt.Fprintln(os.Stderr, "Error: name is required")
		os.Exit(1)
	}

	if err := os.MkdirAll("migrations", 0755); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating migrations dir: %v\n", err)
		os.Exit(1)
	}

	now := time.Now().UTC()
	datePrefix := now.Format("20060102") + "-" + now.Format("150405")

	seq := 0
	if entries, err := os.ReadDir("migrations"); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), datePrefix) {
				if m := timestampPattern.FindStringSubmatch(e.Name()); m != nil {
					n := 0
					fmt.Sscanf(m[3], "%d", &n)
					if n >= seq {
						seq = n + 1
					}
				}
			}
		}
	}

	version := fmt.Sprintf("%s-%03d", datePrefix, seq)
	filename := fmt.Sprintf("%s-%s.sql", version, name)
	path := filepath.Join("migrations", filename)

	content := fmt.Sprintf("-- Migration: %s\n-- Created: %s\n\n", name, now.Format(time.RFC3339))

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing file: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Created %s\n", path)
}

func migrateCheck() {
	files, err := findMigrationFiles()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	if len(files) == 0 {
		fmt.Println("No migration files found in migrations/")
		return
	}

	db, err := sql.Open(checkDriver, ":memory:")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error opening in-memory db: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()
	// Each connection to :memory: is a database of its own: the migrations
	// build one schema on one.
	db.SetMaxOpenConns(1)

	hasErrors := false
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  FAIL  %s: %v\n", filepath.Base(f), err)
			hasErrors = true
			continue
		}

		stmts := splitSQL(string(data))
		fileOk := true
		for _, stmt := range stmts {
			if _, err := db.Exec(stmt); err != nil {
				fmt.Fprintf(os.Stderr, "  FAIL  %s: %v\n", filepath.Base(f), err)
				hasErrors = true
				fileOk = false
				break
			}
		}
		if fileOk {
			fmt.Printf("  OK    %s\n", filepath.Base(f))
		}
	}

	if hasErrors {
		os.Exit(1)
	}
	fmt.Printf("\nAll %d migrations run clean.\n", len(files))
}

// appMigrations is the ID of the app's database, as the app's Install
// opens it (CreateSystemDatabase by the app's name), and the migrations
// applied to it by file name, the version Install records them by: a
// migration this command applied is one Install skips, and the other way
// round.
func appMigrations(ctx context.Context, c *client.Client) (string, map[string]bool, error) {
	db, err := c.CreateSystemDatabase(ctx, detectAppName())
	if err != nil {
		return "", nil, fmt.Errorf("the app's database: %w", err)
	}
	list, err := c.ListDatabaseMigrations(ctx, db.ID)
	if err != nil {
		return "", nil, fmt.Errorf("listing migrations: %w", err)
	}
	applied := make(map[string]bool, len(list))
	for _, m := range list {
		if m.RolledBackAt == nil {
			applied[m.Version] = true
		}
	}
	return db.ID, applied, nil
}

func migrateStatus() {
	_, applied, err := appMigrations(context.Background(), newClient())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	files, err := findMigrationFiles()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	pending := 0
	for _, f := range files {
		status := "applied"
		if !applied[filepath.Base(f)] {
			status = "pending"
			pending++
		}
		fmt.Printf("  %-10s %s\n", status, filepath.Base(f))
	}

	fmt.Printf("\n%d applied, %d pending\n", len(files)-pending, pending)
}

func migrateRun() {
	c := newClient()
	ctx := context.Background()
	dbID, applied, err := appMigrations(ctx, c)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	files, err := findMigrationFiles()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	ran := 0
	for _, f := range files {
		version := filepath.Base(f)
		name, err := migrationName(version)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  SKIP  %s: %v\n", version, err)
			continue
		}
		if applied[version] {
			continue
		}

		data, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  FAIL  %s: %v\n", filepath.Base(f), err)
			os.Exit(1)
		}

		_, err = c.ApplyDatabaseMigration(ctx, dbID, version, name, string(data), "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "  FAIL  %s: %v\n", filepath.Base(f), err)
			os.Exit(1)
		}

		fmt.Printf("  OK    %s\n", filepath.Base(f))
		ran++
	}

	if ran == 0 {
		fmt.Println("No pending migrations.")
	} else {
		fmt.Printf("\n%d migration(s) applied.\n", ran)
	}
}

func newClient() *client.Client {
	c, err := coreClient(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	return c
}

// coreClient is the client of the core coreAddress names.
func coreClient(config string) (*client.Client, error) {
	u, token, err := coreAddress(config)
	if err != nil {
		return nil, err
	}
	return client.New(u).WithToken(token), nil
}

// coreAddress is the URL and token of the node whose config file is at
// config; without one, what the environment gives (client.Default: an app
// core started, or a command localitas run runs), else the node of the
// default config file ($LOCALITAS_HOME/config.yaml, else
// ~/.localitas/config.yaml).
func coreAddress(config string) (string, string, error) {
	if config == "" {
		c, err := client.Default()
		if err == nil {
			return c.BaseURL(), c.Token(), nil
		}
		if !errors.Is(err, client.ErrNoCoreURL) {
			return "", "", err
		}
		config = nodeconfig.DefaultPath()
	}
	n, err := nodeconfig.Read(config, nil)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", client.ErrNoCoreURL, err)
	}
	return n.URL, n.Token, nil
}

func detectAppName() string {
	data, err := os.ReadFile("go.mod")
	if err == nil {
		lines := strings.Split(string(data), "\n")
		if len(lines) > 0 {
			mod := strings.TrimPrefix(lines[0], "module ")
			mod = strings.TrimSpace(mod)
			parts := strings.Split(mod, "/")
			name := parts[len(parts)-1]
			name = strings.TrimPrefix(name, "localitas-app-")
			name = strings.TrimPrefix(name, "localitas-")
			return name
		}
	}

	dir, _ := os.Getwd()
	base := filepath.Base(dir)
	base = strings.TrimPrefix(base, "localitas-app-")
	base = strings.TrimPrefix(base, "localitas-")
	return base
}

func findMigrationFiles() ([]string, error) {
	if _, err := os.Stat("migrations"); os.IsNotExist(err) {
		return nil, fmt.Errorf("no migrations/ directory found")
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		return nil, err
	}

	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, filepath.Join("migrations", e.Name()))
		}
	}
	return files, nil
}

var (
	timestampPattern = regexp.MustCompile(`^(\d{8})-(\d{6})-(\d{3})-(.+)\.sql$`)
	legacyPattern    = regexp.MustCompile(`^(\d+)_(.+)\.sql$`)
)

// migrationName is the name a migration's file name gives it.
func migrationName(filename string) (string, error) {
	if matches := timestampPattern.FindStringSubmatch(filename); matches != nil {
		return matches[4], nil
	}
	if matches := legacyPattern.FindStringSubmatch(filename); matches != nil {
		return matches[2], nil
	}
	return "", fmt.Errorf("invalid migration filename: %s", filename)
}

func sanitizeName(name string) string {
	name = strings.ToLower(name)
	name = strings.ReplaceAll(name, " ", "_")
	name = strings.ReplaceAll(name, "-", "_")
	return name
}

// splitSQL splits raw into its statements, the last one whether or not a
// ';' ends it.
func splitSQL(raw string) []string {
	stmts, tail := scanSQL(raw)
	if tail != "" {
		stmts = append(stmts, tail)
	}
	return stmts
}

// sqlComplete reports whether raw holds statements and ends with the ';' of
// the last one: what dbshell waits for before it sends what was typed.
func sqlComplete(raw string) bool {
	stmts, tail := scanSQL(raw)
	return len(stmts) > 0 && tail == ""
}

// scanSQL splits raw at each ';' outside a string, a comment and a
// trigger's BEGIN ... END body, and returns the statements a ';' ended and
// the text after the last one. A BEGIN opens a body only inside a statement
// (CREATE TRIGGER ... BEGIN): one that starts a statement is the
// transaction's. CASE ... END nests the same way, so a CASE inside a
// trigger's body does not close it.
func scanSQL(raw string) ([]string, string) {
	var stmts []string
	var buf strings.Builder
	depth := 0
	inString := false
	var stringChar byte

	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if inString {
			buf.WriteByte(ch)
			if ch == stringChar {
				if i+1 < len(raw) && raw[i+1] == stringChar {
					buf.WriteByte(raw[i+1])
					i++
				} else {
					inString = false
				}
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			inString = true
			stringChar = ch
			buf.WriteByte(ch)
			continue
		}
		if ch == '-' && i+1 < len(raw) && raw[i+1] == '-' {
			for i < len(raw) && raw[i] != '\n' {
				i++
			}
			buf.WriteByte('\n')
			continue
		}
		if ch == '/' && i+1 < len(raw) && raw[i+1] == '*' {
			end := strings.Index(raw[i+2:], "*/")
			if end < 0 {
				i = len(raw)
			} else {
				i += end + 3
			}
			buf.WriteByte(' ')
			continue
		}
		if i == 0 || !isIdentChar(raw[i-1]) {
			switch {
			case keywordAt(raw, i, "BEGIN") && strings.TrimSpace(buf.String()) != "":
				depth++
			case keywordAt(raw, i, "CASE"):
				depth++
			case keywordAt(raw, i, "END") && depth > 0:
				depth--
			}
		}
		if ch == ';' && depth == 0 {
			s := strings.TrimSpace(buf.String())
			if s != "" {
				stmts = append(stmts, s)
			}
			buf.Reset()
			continue
		}
		buf.WriteByte(ch)
	}
	return stmts, strings.TrimSpace(buf.String())
}

// keywordAt reports whether the word kw (upper case) starts at raw[i], in
// any case, and ends there.
func keywordAt(raw string, i int, kw string) bool {
	end := i + len(kw)
	return end <= len(raw) && strings.EqualFold(raw[i:end], kw) && (end == len(raw) || !isIdentChar(raw[end]))
}

func isIdentChar(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}
