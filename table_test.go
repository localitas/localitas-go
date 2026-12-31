package client

import (
	"encoding/json"
	"strings"
	"testing"
)

// A table is what the data API answers, field for field: no engine (a
// table is a SQLite table).
func TestTable_IsTheDataAPIsTable(t *testing.T) {
	answer := `{"id":"tbl_1","database_id":"db_1","name":"notes","columns":[{"name":"body","type":"TEXT"}],"variables":{},"row_count":2,"created_at":"2026-12-31T10:00:00Z","updated_at":"2026-12-31T10:00:00Z"}`
	dec := json.NewDecoder(strings.NewReader(answer))
	dec.DisallowUnknownFields()
	var table Table
	if err := dec.Decode(&table); err != nil {
		t.Fatalf("the data API's table does not decode: %v", err)
	}
	if table.Name != "notes" || table.RowCount != 2 || len(table.Columns) != 1 {
		t.Fatalf("decoded %+v", table)
	}

	engine := json.NewDecoder(strings.NewReader(`{"name":"notes","engine":"duckdb"}`))
	engine.DisallowUnknownFields()
	if err := engine.Decode(&Table{}); err == nil || !strings.Contains(err.Error(), `"engine"`) {
		t.Fatalf("Table still has an engine field: %v", err)
	}
}
