package client

import (
	"context"
	"crypto/rand"
	"net/http"
)

// ReplayedHeader marks core's answer to a write sent again under its key:
// the first answer, kept.
const ReplayedHeader = "Idempotent-Replayed"

type idempotencyKeyOf struct{}

// WithIdempotencyKey is ctx whose writes (every call but GET and HEAD) carry
// key as their Idempotency-Key, so a write retried after a timeout, a lost
// connection, a 502 or a 504 applies once:
//
//	ctx := client.WithIdempotencyKey(ctx, client.NewIdempotencyKey())
//	_, err := c.SQLExec(ctx, db, "INSERT INTO orders (id) VALUES (?)", 42)
//	// on a failure that may have applied, call again with the same ctx
//
// Use one key per write, and the same key for every attempt of it; uploads
// (tus) resume by offset and carry none.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKeyOf{}, key)
}

// NewIdempotencyKey is a new random key: 26 characters of crypto/rand.
func NewIdempotencyKey() string {
	return rand.Text()
}

// setIdempotencyKey sets the Idempotency-Key ctx carries on req, a write,
// unless req names one already.
func setIdempotencyKey(ctx context.Context, req *http.Request) {
	key, _ := ctx.Value(idempotencyKeyOf{}).(string)
	if key == "" || req.Method == http.MethodGet || req.Method == http.MethodHead || req.Header.Get(IdempotencyKeyHeader) != "" {
		return
	}
	req.Header.Set(IdempotencyKeyHeader, key)
}
