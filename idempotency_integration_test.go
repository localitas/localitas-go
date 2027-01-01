package client

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// A write sent again under its Idempotency-Key, through either node of the
// cluster, applies once and is answered as the first was; the key with
// another write is 422, and a write under a new key applies.
func TestIdempotencyKey_AWriteSentAgainThroughEitherNodeAppliesOnce(t *testing.T) {
	ctx := context.Background()
	node1 := New(integNodeURL(t, 1)).WithToken(integToken)
	node2 := New(integNodeURL(t, 2)).WithToken(integToken)
	dbID := integDatabase(t, node1, "sdk_go_idempotency")
	if _, err := node1.SQLExec(ctx, dbID, "CREATE TABLE orders (id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
		t.Fatal(err)
	}
	orders := func() int64 {
		t.Helper()
		res, err := node2.SQLQuery(ctx, dbID, "SELECT count(*) FROM orders")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("count the orders: %+v %v", res, err)
		}
		n, _ := res.Rows[0][0].Int64()
		return n
	}

	keyed := WithIdempotencyKey(ctx, NewIdempotencyKey())
	first, err := node1.SQLExec(keyed, dbID, "INSERT INTO orders (v) VALUES (?)", "a")
	if err != nil || first.RowsAffected != 1 {
		t.Fatalf("the first write: %+v %v", first, err)
	}
	for _, c := range []*Client{node1, node2} {
		again, err := c.SQLExec(keyed, dbID, "INSERT INTO orders (v) VALUES (?)", "a")
		if err != nil || *again != *first {
			t.Fatalf("the write sent again: %+v %v, want the first answer %+v", again, err, first)
		}
	}
	if n := orders(); n != 1 {
		t.Fatalf("the write applied %d times", n)
	}

	var apiErr *APIError
	if _, err := node2.SQLExec(keyed, dbID, "INSERT INTO orders (v) VALUES (?)", "b"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("the key with another write: %v, want 422", err)
	}
	if _, err := node2.SQLExec(WithIdempotencyKey(ctx, NewIdempotencyKey()), dbID, "INSERT INTO orders (v) VALUES (?)", "b"); err != nil {
		t.Fatalf("a write under a new key: %v", err)
	}
	if n := orders(); n != 2 {
		t.Fatalf("%d orders, want 2", n)
	}
}
