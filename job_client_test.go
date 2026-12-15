package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// bearerServer answers GET /api/users and the completion, telling which
// bearer each call to /api/users carried.
func bearerServer(t *testing.T) (*Client, <-chan string) {
	t.Helper()
	bearers := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users" {
			bearers <- r.Header.Get("Authorization")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"users":[],"status":"completed"}`))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL).WithToken(testAPIToken), bearers
}

func nextBearer(t *testing.T, bearers <-chan string) string {
	t.Helper()
	select {
	case got := <-bearers:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("no call reached core")
		return ""
	}
}

// The work of a job core called makes its calls with the job's token, for
// as long as the try runs, so a role given to that job is what the work
// gets; a call that is not a job's works with the app's own token.
func TestRunAsync_TheWorkCallsCoreWithTheJobsToken(t *testing.T) {
	c, bearers := bearerServer(t)
	runToken := signTestToken(TokenInfo{System: true, Permission: "admin", App: thisTestApp, Job: "sync", Run: "run-9", Try: "run-9/sync/1"})
	personal := signTestToken(TokenInfo{UserID: "u-1", Email: "a@b.c", Permission: "write"})

	for _, c2 := range []struct{ sent, callsWith string }{
		{runToken, "Bearer " + runToken},
		{personal, "Bearer " + testAPIToken},
		{"", "Bearer " + testAPIToken},
	} {
		req := httptest.NewRequest("POST", "/api/sync", nil)
		req.Header.Set(AutomationRunIDHeader, "run-9")
		if c2.sent != "" {
			req.Header.Set("Authorization", "Bearer "+c2.sent)
		}
		if !RunAsync(c, httptest.NewRecorder(), req, func(ctx context.Context) (int, error) {
			_, err := c.ForJob(ctx).ListUsers(ctx)
			return 1, err
		}) {
			t.Fatal("expected RunAsync to handle the request")
		}
		if got := nextBearer(t, bearers); got != c2.callsWith {
			t.Errorf("the work of a call sent %q calls core with %q, want %q", c2.sent, got, c2.callsWith)
		}
	}
}

// A job core calls and the app answers at once: JobContext gives the
// handler the job's token the same way.
func TestJobContext_AHandlerAnsweringAtOnceCallsCoreWithTheJobsToken(t *testing.T) {
	c, bearers := bearerServer(t)
	runToken := signTestToken(TokenInfo{System: true, Permission: "admin", App: thisTestApp, Job: "sync", Run: "run-9", Try: "run-9/sync/1"})
	req := httptest.NewRequest("POST", "/api/sync", nil)
	req.Header.Set("Authorization", "Bearer "+runToken)
	ctx := JobContext(req)
	if _, err := c.ForJob(ctx).ListUsers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := nextBearer(t, bearers); got != "Bearer "+runToken {
		t.Fatalf("the handler calls core with %q, want the job's token", got)
	}
	if _, err := c.ForJob(context.Background()).ListUsers(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := nextBearer(t, bearers); got != "Bearer "+testAPIToken {
		t.Fatalf("with no job, the client calls core with %q, want its own token", got)
	}
}

// Core refusing a request is no reason to ask again; core failing, or
// being too busy, is.
func TestIsRefused_TellsARefusalFromAFailure(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&APIError{StatusCode: http.StatusForbidden}, true},
		{&APIError{StatusCode: http.StatusBadRequest}, true},
		{&APIError{StatusCode: http.StatusNotFound}, true},
		{&APIError{StatusCode: http.StatusTooManyRequests}, false},
		{&APIError{StatusCode: http.StatusRequestTimeout}, false},
		{&APIError{StatusCode: http.StatusServiceUnavailable}, false},
		{errors.New("connection refused"), false},
		{nil, false},
	} {
		if got := IsRefused(c.err); got != c.want {
			t.Errorf("IsRefused(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}
