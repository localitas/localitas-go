package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

const AutomationRunIDHeader = "Localitas-Automation-Run-ID"

// RunAsync runs work after answering 202 when core's automation called with
// a run ID, and publishes its outcome to the run: the work's own result type
// on success (any value that encodes to JSON: object, list, string, number),
// its error on failure, or a failure saying the result could not be encoded.
// The completion echoes the call's Idempotency-Key, so core ends the try it
// called and no other. Core times the run itself. Without a run ID it
// returns false and the handler answers the call itself.
func RunAsync[T any](c *Client, w http.ResponseWriter, r *http.Request, work func(ctx context.Context) (T, error)) bool {
	if c == nil {
		return false
	}
	call := AsyncCallFrom(r)
	if call.RunID == "" {
		return false
	}
	completer := jobClient(c, r)
	jobCtx := context.WithoutCancel(JobContext(r))

	go func() {
		result, err := runAsyncWork(jobCtx, work)
		if err != nil {
			completer.publishCompletion(call, "failed", nil, err.Error())
			return
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			completer.publishCompletion(call, "failed", nil, fmt.Sprintf("result could not be encoded: %v", err))
			return
		}
		completer.publishCompletion(call, "completed", encoded, "")
	}()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]string{"run_id": call.RunID})
	return true
}

// jobClient is c acting with the token core sent with r when it is a job's
// token, minted for the try r is: it lasts as long as that try, a job of
// days included, and completes it. Any other call is answered with c's own
// token.
func jobClient(c *Client, r *http.Request) *Client {
	return c.ForJob(JobContext(r))
}

// runAsyncWork runs work, turning a panic into the run's error: the work runs
// on its own goroutine, where a panic would otherwise end the process.
func runAsyncWork[T any](ctx context.Context, work func(ctx context.Context) (T, error)) (result T, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return work(ctx)
}

type jobTokenKey struct{}

// JobContext is r's context carrying the token core sent with r when r is
// core's call of a job, minted for the try r is: the context a job's
// handler, or the work RunAsync runs for it, makes its calls in. With any
// other call it is r's context.
func JobContext(r *http.Request) context.Context {
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || bearer == "" {
		return r.Context()
	}
	if info, err := ParseBearerToken(bearer); err != nil || info.Try == "" {
		return r.Context()
	}
	return context.WithValue(r.Context(), jobTokenKey{}, bearer)
}

// ForJob is c acting with the token of the job ctx is for (JobContext), so
// that what the job does at core is what the roles give that job; c itself
// when ctx is no job's.
func (c *Client) ForJob(ctx context.Context) *Client {
	if bearer, ok := ctx.Value(jobTokenKey{}).(string); ok {
		return c.WithToken(bearer)
	}
	return c
}

// IsRefused reports whether err is core refusing the request (a 4xx other
// than 408 and 429): asking again will be refused again, so a caller stops
// and says why instead of retrying.
func IsRefused(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	code := apiErr.StatusCode
	return code >= 400 && code < 500 && code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
}

const (
	publishAttempts     = 6
	publishFirstBackoff = 250 * time.Millisecond
)

// publishCompletion reports a run's outcome, retrying a publish that failed
// for a reason that may pass (a 5xx, a dropped connection): a run whose
// completion never arrives stays running until its caller times out.
func (c *Client) publishCompletion(call AsyncCall, status string, result json.RawMessage, errMsg string) {
	runID := call.RunID
	backoff := publishFirstBackoff
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := c.Automation().Complete(ctx, call, status, result, errMsg)
		cancel()
		if err == nil {
			return
		}
		var apiErr *APIError
		retryable := !errors.As(err, &apiErr) || apiErr.StatusCode >= 500 || apiErr.StatusCode == http.StatusTooManyRequests
		if !retryable || attempt == publishAttempts {
			log.Printf("async run %s: completion (%s) not published after %d attempts: %v", runID, status, attempt, err)
			return
		}
		time.Sleep(backoff)
		backoff *= 2
	}
}
