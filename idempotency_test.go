package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// keysSeen is a server that records the Idempotency-Key of each request it
// is sent, by method and path.
func keysSeen(t *testing.T) (*Client, func() map[string]string) {
	t.Helper()
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Method+" "+r.URL.Path] = r.Header.Get(IdempotencyKeyHeader)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL), func() map[string]string {
		mu.Lock()
		defer mu.Unlock()
		out := make(map[string]string, len(seen))
		for k, v := range seen {
			out[k] = v
		}
		return out
	}
}

// A context's key goes on every write made with it, a raw Send's too, and
// on no read; a key the call sets itself wins; a context without one sends
// none.
func TestWithIdempotencyKey_GoesOnWritesOnly(t *testing.T) {
	c, seen := keysSeen(t)
	ctx := WithIdempotencyKey(context.Background(), "order-42")
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodGet} {
		if err := c.Do(ctx, method, "/do", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Send(ctx, http.MethodPost, "/send", "text/plain", strings.NewReader("x"), nil); err != nil {
		t.Fatal(err)
	}
	if err := c.doWithHeader(ctx, http.MethodPost, "/own", http.Header{IdempotencyKeyHeader: {"its-own"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(context.Background(), http.MethodPost, "/none", nil, nil); err != nil {
		t.Fatal(err)
	}
	got := seen()
	for req, want := range map[string]string{
		"POST /do": "order-42", "PUT /do": "order-42", "PATCH /do": "order-42", "DELETE /do": "order-42",
		"GET /do": "", "POST /send": "order-42", "POST /own": "its-own", "POST /none": "",
	} {
		if got[req] != want {
			t.Errorf("%s carried key %q, want %q", req, got[req], want)
		}
	}
}

func TestNewIdempotencyKey_IsNewEachTimeAndAKeyCoreTakes(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		k := NewIdempotencyKey()
		if len(k) < 20 || len(k) > 255 || strings.ContainsAny(k, " \t\"") || seen[k] {
			t.Fatalf("key %q", k)
		}
		seen[k] = true
	}
}
