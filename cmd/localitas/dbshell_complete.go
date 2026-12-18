package main

import (
	"context"
	"sort"
	"strings"
	"unicode"

	client "github.com/localitas/localitas-go"
)

// schemaInfo is what completion offers from the database: its tables and
// views with their columns, and the caller's databases for \c and USE.
type schemaInfo struct {
	tables    []string
	columns   map[string][]string
	databases []string
}

var schemaSQL = `SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type IN ('table', 'view') AND m.name NOT LIKE 'sqlite_%' AND ` + notLocalitasTable("m.name") + ` ORDER BY m.name, p.cid`

// loadSchema reads the tables and columns of dbID (none when dbID is
// empty) and the caller's databases.
func loadSchema(ctx context.Context, c *client.Client, dbID string) (schemaInfo, error) {
	info := schemaInfo{columns: map[string][]string{}}
	dbs, err := c.ListDatabases(ctx)
	if err != nil {
		return info, err
	}
	for _, db := range dbs {
		info.databases = append(info.databases, db.Name)
	}
	if dbID == "" {
		return info, nil
	}
	res, err := c.SQLQuery(ctx, dbID, schemaSQL)
	if err != nil {
		return info, err
	}
	for _, row := range res.Rows {
		if len(row) != 2 {
			continue
		}
		table, column := cellText(row[0]), cellText(row[1])
		if _, ok := info.columns[table]; !ok {
			info.tables = append(info.tables, table)
		}
		info.columns[table] = append(info.columns[table], column)
	}
	return info, nil
}

var sqlKeywords = strings.Fields(`ABORT ACTION ADD AFTER ALL ALTER ANALYZE AND AS ASC AUTOINCREMENT
BEFORE BEGIN BETWEEN BY CASCADE CASE CAST CHECK COLLATE COLUMN COMMIT CONFLICT CONSTRAINT
CREATE CROSS CURRENT_DATE CURRENT_TIME CURRENT_TIMESTAMP DEFAULT DEFERRABLE DEFERRED DELETE
DESC DESCRIBE DISTINCT DO DROP EACH ELSE END ESCAPE EXCEPT EXISTS EXPLAIN FILTER FOREIGN FROM
FULL GLOB GROUP HAVING IF IGNORE IMMEDIATE IN INDEX INNER INSERT INSTEAD INTERSECT INTO IS
JOIN KEY LEFT LIKE LIMIT MATCH NATURAL NOT NOTHING NULL NULLS OF OFFSET ON OR ORDER OUTER
OVER PARTITION PRAGMA PRIMARY RECURSIVE REFERENCES REGEXP RENAME REPLACE RESTRICT RETURNING
RIGHT ROLLBACK ROW ROWS SELECT SET SHOW TABLE TABLES TEMP THEN TO TRANSACTION TRIGGER UNION
UNIQUE UPDATE UPSERT USE USING VALUES VIEW WHEN WHERE WINDOW WITH WITHOUT
INTEGER TEXT REAL BLOB NUMERIC count sum avg min max coalesce ifnull length lower upper
substr trim replace json_extract json_object json_array group_concat datetime date time strftime`)

var metaNames = []string{`\?`, `\c`, `\d`, `\dt`, `\e`, `\i`, `\l`, `\o`, `\pset`, `\q`, `\timing`, `\x`}

// wordBefore is where the word that ends at col in line starts: letters,
// digits, _, a dot and a leading backslash make a word.
func wordBefore(line []rune, col int) int {
	start := col
	for start > 0 {
		r := line[start-1]
		if r == '_' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			start--
			continue
		}
		if r == '\\' {
			start--
		}
		break
	}
	return start
}

// completions are the words that can replace the word ending at col in
// line: meta-commands at the start of a line, databases after \c or USE,
// tables after FROM, JOIN, INTO, UPDATE, TABLE, \d or DESCRIBE, a table's
// columns after "table.", else keywords, tables and columns. Keywords take
// the word's case.
func completions(line []rune, col int, schema schemaInfo) (start int, cands []string) {
	start = wordBefore(line, col)
	word := string(line[start:col])
	before := strings.Fields(string(line[:start]))
	prev := ""
	if len(before) > 0 {
		prev = strings.ToUpper(before[len(before)-1])
	}
	var pool []string
	switch {
	case strings.HasPrefix(word, `\`):
		if len(before) == 0 {
			pool = metaNames
		}
	case prev == `\C` || prev == "USE":
		pool = schema.databases
	case prev == "FROM" || prev == "JOIN" || prev == "INTO" || prev == "UPDATE" || prev == "TABLE" || prev == `\D` || prev == "DESCRIBE" || prev == "DESC":
		pool = schema.tables
	case strings.Contains(word, "."):
		table := word[:strings.LastIndex(word, ".")]
		for t, cols := range schema.columns {
			if strings.EqualFold(t, table) {
				for _, c := range cols {
					pool = append(pool, table+"."+c)
				}
			}
		}
	case word == "":
		return start, nil
	default:
		lower := strings.ToLower(word) == word
		for _, k := range sqlKeywords {
			if lower {
				k = strings.ToLower(k)
			}
			pool = append(pool, k)
		}
		pool = append(pool, schema.tables...)
		for _, t := range schema.tables {
			pool = append(pool, schema.columns[t]...)
		}
	}
	seen := map[string]bool{}
	for _, cand := range pool {
		if strings.HasPrefix(strings.ToLower(cand), strings.ToLower(word)) && !seen[cand] {
			seen[cand] = true
			cands = append(cands, cand)
		}
	}
	sort.Strings(cands)
	return start, cands
}
