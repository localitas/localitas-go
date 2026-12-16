# localitas-go
Localitas client written in Go

## The `localitas` command

```bash
go install github.com/localitas/localitas-go/cmd/localitas@latest
```

It acts as whoever's token it has: `CORE_URL` and `LOCALITAS_API_TOKEN`, else
this machine's core (`$LOCALITAS_HOME/core.env`, else `~/.localitas/core.env`),
else the core whose config `--config <path>` names. Run `localitas` alone for
every command.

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
| 1 | A statement failed (or core did) |
| 2 | Usage error |
| 3 | The database does not exist or is not yours (401, 403, 404) |

Run on a terminal with no SQL, it says to use `localitas dbshell` and exits 2.
