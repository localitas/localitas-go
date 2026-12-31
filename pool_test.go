package client

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

// Calls to core many at a time keep their connections: 20 rounds of 8 calls
// at once through the shared client, each round's calls all in flight
// together, take 8 connections, not a new one for each call past the second
// (Go's default keeps 2 idle a host).
func TestDefaultClient_CallsAtOnceReuseTheirConnections(t *testing.T) {
	const rounds, width = 20, 8
	var mu sync.Mutex
	arrived, release := 0, make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		arrived++
		held := release
		if arrived == width {
			close(release)
			arrived, release = 0, make(chan struct{})
		}
		mu.Unlock()
		<-held
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	}))
	var conns atomic.Int64
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	old := defaultHTTPClient
	defaultHTTPClient = newDefaultHTTPClient(responseHeaderTimeout)
	t.Cleanup(func() { defaultHTTPClient = old })

	c := New(srv.URL)
	for range rounds {
		var wg sync.WaitGroup
		for range width {
			wg.Go(func() {
				var out struct {
					OK bool `json:"ok"`
				}
				if err := c.Do(context.Background(), http.MethodGet, "/calls", nil, &out); err != nil || !out.OK {
					t.Errorf("call: %v, %+v", err, out)
				}
			})
		}
		wg.Wait()
	}
	if got := conns.Load(); got != width {
		t.Fatalf("%d rounds of %d calls at once took %d connections, want %d", rounds, width, got, width)
	}
}
