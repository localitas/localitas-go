package main

import (
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	client "github.com/localitas/localitas-go"
)

// The output formats of `localitas sql` and dbshell's \pset format.
const (
	formatTable = "table"
	formatJSON  = "json"
	formatCSV   = "csv"
	formatTSV   = "tsv"
)

// queryDoc is a read's JSON document: one per statement, one per line. Each
// value is written as the data API writes it.
type queryDoc struct {
	Columns  []string            `json:"columns"`
	Rows     [][]client.SQLValue `json:"rows"`
	RowCount int                 `json:"row_count"`
}

// execDoc is a write's JSON document (or a whole --atomic transaction's).
type execDoc struct {
	RowsAffected int64 `json:"rows_affected"`
	LastInsertID int64 `json:"last_insert_id"`
}

// errorDoc is a failure with --format json, written to stderr. Statement
// is the failed statement's number, from 1, or 0 when no one statement
// failed (the database, or an --atomic transaction).
type errorDoc struct {
	Error     string `json:"error"`
	Statement int    `json:"statement"`
}

// renderOptions are how a result is shown.
type renderOptions struct {
	format string
	// expanded shows a table's rows one column per line (dbshell's \x).
	expanded bool
}

// renderResult writes r in the format opts names.
func renderResult(w io.Writer, r stmtResult, opts renderOptions) error {
	switch opts.format {
	case formatJSON:
		return renderJSON(w, r)
	case formatCSV:
		return renderDelimited(w, r, ',')
	case formatTSV:
		return renderDelimited(w, r, '\t')
	}
	_, err := io.WriteString(w, renderText(r, opts.expanded))
	return err
}

func renderJSON(w io.Writer, r stmtResult) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if r.Exec != nil {
		return enc.Encode(execDoc{RowsAffected: r.Exec.RowsAffected, LastInsertID: r.Exec.LastInsertID})
	}
	doc := queryDoc{Columns: r.Query.Columns, Rows: r.Query.Rows, RowCount: len(r.Query.Rows)}
	if doc.Columns == nil {
		doc.Columns = []string{}
	}
	if doc.Rows == nil {
		doc.Rows = [][]client.SQLValue{}
	}
	return enc.Encode(doc)
}

// renderDelimited writes a read as a header and its rows, NULL as an empty
// field, and a write as rows_affected,last_insert_id and its values.
func renderDelimited(w io.Writer, r stmtResult, sep rune) error {
	cw := csv.NewWriter(w)
	cw.Comma = sep
	if r.Exec != nil {
		cw.Write([]string{"rows_affected", "last_insert_id"})
		cw.Write([]string{fmt.Sprint(r.Exec.RowsAffected), fmt.Sprint(r.Exec.LastInsertID)})
	} else {
		cw.Write(r.Query.Columns)
		for _, row := range r.Query.Rows {
			cells := make([]string, len(row))
			for i, v := range row {
				cells[i] = cellText(v)
			}
			cw.Write(cells)
		}
	}
	cw.Flush()
	return cw.Error()
}

// renderText is a result as a person reads it: a read as a table (or one
// record per block when expanded) and its row count, a write as the rows it
// changed.
func renderText(r stmtResult, expanded bool) string {
	if r.Exec != nil {
		return fmt.Sprintf("OK (%d %s affected)\n", r.Exec.RowsAffected, plural(r.Exec.RowsAffected, "row", "rows"))
	}
	var b strings.Builder
	if len(r.Query.Columns) > 0 {
		if expanded {
			b.WriteString(expandedTable(r.Query.Columns, r.Query.Rows))
		} else {
			b.WriteString(textTable(r.Query.Columns, r.Query.Rows))
		}
	}
	fmt.Fprintf(&b, "(%d %s)\n", len(r.Query.Rows), plural(int64(len(r.Query.Rows)), "row", "rows"))
	return b.String()
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// psqlBorder draws a table the way psql does: columns split by |, the
// header underlined with - and + where they cross, no outer frame.
var psqlBorder = lipgloss.Border{Left: "|", Right: "|", Top: "-", Bottom: "-", Middle: "+"}

// textTable is rows under their column names, numbers right-aligned and
// NULL shown as NULL.
func textTable(columns []string, rows [][]client.SQLValue) string {
	numeric := make([]bool, len(columns))
	for i := range numeric {
		numeric[i] = true
	}
	cells := make([][]string, len(rows))
	for r, row := range rows {
		cells[r] = make([]string, len(columns))
		for i := range columns {
			var v client.SQLValue
			if i < len(row) {
				v = row[i]
			}
			cells[r][i] = shownValue(v)
			if k := v.Kind(); k != client.SQLKindInt && k != client.SQLKindReal && k != client.SQLKindNull {
				numeric[i] = false
			}
		}
	}
	t := table.New().
		Border(psqlBorder).
		BorderTop(false).BorderBottom(false).BorderLeft(false).BorderRight(false).
		BorderHeader(true).BorderColumn(true).
		Wrap(false).
		Headers(columns...).
		Rows(cells...).
		StyleFunc(func(row, col int) lipgloss.Style {
			s := lipgloss.NewStyle().Padding(0, 1)
			switch {
			case row == table.HeaderRow:
				return s.Align(lipgloss.Center)
			case col < len(numeric) && numeric[col]:
				return s.Align(lipgloss.Right)
			}
			return s
		})
	return trimLineEnds(t.Render()) + "\n"
}

// expandedTable shows each row as a block of column | value lines under a
// -[ RECORD n ]- header, as psql's \x does.
func expandedTable(columns []string, rows [][]client.SQLValue) string {
	var b strings.Builder
	for r, row := range rows {
		pairs := make([][]string, len(columns))
		for i, col := range columns {
			var v client.SQLValue
			if i < len(row) {
				v = row[i]
			}
			pairs[i] = []string{col, shownValue(v)}
		}
		block := trimLineEnds(table.New().
			Border(psqlBorder).
			BorderTop(false).BorderBottom(false).BorderLeft(false).BorderRight(false).
			BorderHeader(false).BorderColumn(true).
			Wrap(false).
			Rows(pairs...).
			StyleFunc(func(_, col int) lipgloss.Style {
				if col == 0 {
					return lipgloss.NewStyle().PaddingRight(1)
				}
				return lipgloss.NewStyle().PaddingLeft(1)
			}).
			Render())
		width := 0
		for _, line := range strings.Split(block, "\n") {
			width = max(width, lipgloss.Width(line))
		}
		head := fmt.Sprintf("-[ RECORD %d ]", r+1)
		b.WriteString(head + strings.Repeat("-", max(0, width-len(head))) + "\n")
		b.WriteString(block + "\n")
	}
	return b.String()
}

// trimLineEnds drops the spaces padding each line's last cell.
func trimLineEnds(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.Join(lines, "\n")
}

// shownValue is a value as a table shows it: NULL for a null.
func shownValue(v client.SQLValue) string {
	if v.IsNull() {
		return "NULL"
	}
	return cellText(v)
}

// cellText is a value as text: a number as core sent it (a real always
// with its point), a blob as psql shows bytea, \x and its bytes in hex, a
// boolean as the 1 or 0 SQLite holds.
func cellText(v client.SQLValue) string {
	switch v.Kind() {
	case client.SQLKindNull:
		return ""
	case client.SQLKindReal:
		switch f, _ := v.Float64(); {
		case math.IsInf(f, 1):
			return "Infinity"
		case math.IsInf(f, -1):
			return "-Infinity"
		case math.IsNaN(f):
			return "NaN"
		}
		b, err := json.Marshal(v)
		if err != nil {
			return v.String()
		}
		return string(b)
	case client.SQLKindBlob:
		b, _ := v.Bytes()
		return `\x` + hex.EncodeToString(b)
	case client.SQLKindBool:
		if b, _ := v.Bool(); b {
			return "1"
		}
		return "0"
	case client.SQLKindTime:
		t, _ := v.Time()
		return t.Format(time.RFC3339Nano)
	}
	return v.String()
}
