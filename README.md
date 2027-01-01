# localitas-go
Localitas client written in Go

## The `localitas` command

```bash
go install github.com/localitas/localitas-go/cmd/localitas@latest
```

It acts as whoever's token it has: the node whose config `--config <path>`
names, with the node's own token; else `CORE_URL` and `LOCALITAS_API_TOKEN`;
else the node of `$LOCALITAS_HOME/config.yaml`, else `~/.localitas/config.yaml`.
Run `localitas` alone for every command.

### `localitas run`: run a command with the node's address and token

```bash
localitas run -- ./bin/my-app serve
localitas --config ~/.localitas-dev/node-1/config-dev.yaml run -- go test ./...
localitas run --for container -- docker run -e CORE_URL -e LOCALITAS_API_TOKEN my-app
```

An app takes core's address and its token from its environment alone
(`client.Default()`): core sets `CORE_URL` and `LOCALITAS_API_TOKEN` for every
app it starts, and `localitas run` sets them for any other process, from the
node's config (`core.server.http_port`, `core.auth.api_token`, with the node's
`LOCALITAS_CORE__SERVER__HTTP_PORT` and `LOCALITAS_CORE__AUTH__API_TOKEN` over
them), as 1Password's `op run` and `doppler run` give a command its secrets.
The command replaces `localitas`: it gets the signals, and its exit status is
the run's. `--for container` gives the address a container on this machine
reaches the node at.

### `localitas sql`: run SQL and exit

For scripts and other programs: it never prompts and never waits for a person.

```bash
localitas sql [flags] <database> [SQL...]
localitas sql notes "SELECT id, title FROM notes WHERE done = 0"
localitas sql -f seed.sql notes
localitas sql --atomic notes < migrate-titles.sql
localitas sql --format csv notes "SELECT * FROM notes" > notes.csv
```

The SQL is the arguments, else the file `-f` names, else stdin. `<database>` is
a database's name or ID (`sys_<app>` for a core app's, with the machine's
token). A name that matches none of your databases, or several, is an error
naming the candidates. Reads go to the data API's query endpoint, everything
else to its exec endpoint, which replicates it.

| Flag | |
|---|---|
| `--format json\|csv\|tsv\|table` | Default: `table` when stdout is a terminal, `json` when it is not |
| `-f`, `--file <file.sql>` | Read the SQL from a file |
| `--atomic` | Send every statement as one transaction: all apply or none |

Output is one document per statement. JSON is JSON Lines, one object per line:

```json
{"columns":["id","title"],"rows":[[1,"milk"],[2,null]],"row_count":2}
{"rows_affected":1,"last_insert_id":0}
```

A read is `{"columns":[...],"rows":[[...]],"row_count":N}`, a write (or a whole
`--atomic` transaction) `{"rows_affected":N,"last_insert_id":N}`. NULL is JSON
`null`; CSV and TSV write a header row and NULL as an empty field. Errors go to
stderr, with `--format json` as `{"error":"...","statement":N}` (`N` counts
from 1; 0 when no one statement failed). The first failed statement stops the
run.

| Exit code | |
|---|---|
| 0 | Success |
| 1 | A statement failed (or core failed it) |
| 2 | Usage error |
| 3 | The database does not exist or is not yours (401, 403, 404) |
| 4 | Core not found (no `CORE_URL` and no node config) or not answering |

Run on a terminal with no SQL, it says to use `localitas dbshell` and exits 2.

### `localitas dbshell`: an interactive SQL shell

For a person at a terminal, as `psql` or `mysql` (named after Django's
`manage.py dbshell`). Run without a terminal on stdin it refuses, exit 2, and
points to `localitas sql`.

```bash
localitas dbshell [<database>]
```

A statement runs when Enter follows its closing `;`; until then Enter starts a
new line of it (`name->`). Results are printed into the terminal's scrollback;
one taller than the terminal goes through `$PAGER` (default `less -FRX`). The
SQL being typed is highlighted; Tab completes keywords, table names and
columns (`table.` offers its columns), from a menu when several match. Up and
Down walk the history, Ctrl-R searches it; it is kept in
`~/.localitas/sql_history`. Ctrl-C cancels a running statement, or clears what
is typed; Ctrl-D on an empty prompt quits. Keys typed while a statement runs
are kept and handled after it.

| Command | |
|---|---|
| `\?` | Help |
| `\q` | Quit |
| `\l` (`SHOW DATABASES`) | Your databases |
| `\c <name or ID>` (`USE <name>`) | Connect to another database |
| `\dt` (`SHOW TABLES`) | Tables and views |
| `\d <table>` (`DESCRIBE <table>`) | Its columns, foreign keys and indexes |
| `\x [on\|off]` | Expanded display: one column per line |
| `\timing [on\|off]` | Show how long each statement took |
| `\i <file>` | Run the statements and commands in a file |
| `\o [file]` | Send results to a file; without one, back to the terminal |
| `\e` | Edit the last statement in `$VISUAL`/`$EDITOR`; it comes back to the prompt |
| `\pset format table\|csv\|json` | Result format |

`BEGIN` ... `COMMIT`: core runs every write as one replicated transaction and
refuses `BEGIN`, so the shell keeps the writes typed in between and sends them
as one atomic request at `COMMIT` (all apply or none); `ROLLBACK` drops them.
The prompt shows `*` (`name=*>`) while one is open. Reads inside it run at
once, on what is committed: they do not see its uncommitted writes, and other
people's writes can land in between.
