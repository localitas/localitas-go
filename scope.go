package client

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
)

// Scope represents an authorization level.
// The hierarchy is: Guest < Read < Write < Admin.
type Scope string

const (
	ScopeGuest Scope = ""
	ScopeRead  Scope = "read"
	ScopeWrite Scope = "write"
	ScopeAdmin Scope = "admin"
)

type contextKey string

const (
	ctxUserID     contextKey = "user_id"
	ctxEmail      contextKey = "user_email"
	ctxName       contextKey = "user_name"
	ctxPermission contextKey = "user_permission"
	ctxSystem     contextKey = "system_caller"
	ctxApp        contextKey = "caller_app"
)

// CallerApp is the internal ID of the app whose call this is: another
// installed app, calling this one through core at the level its roles give
// it (GetScope), with no person and not as core. "" for a person's request
// and for core's own.
func CallerApp(ctx context.Context) string {
	v, _ := ctx.Value(ctxApp).(string)
	return v
}

// IsSystemCaller reports whether the request comes from the system caller:
// the node itself (core's own work, Homebase, the CLI, this Mac's apps
// holding the node's token), with admin scope and no person. A handler that
// acts for a person refuses it (GetUserID is "").
func IsSystemCaller(ctx context.Context) bool {
	v, _ := ctx.Value(ctxSystem).(bool)
	return v
}

func scopeRank(s Scope) int {
	switch s {
	case ScopeAdmin:
		return 3
	case ScopeWrite:
		return 2
	case ScopeRead:
		return 1
	default:
		return 0
	}
}

// HasScope returns true if the user's scope meets or exceeds the required scope.
func HasScope(userScope, required Scope) bool {
	return scopeRank(userScope) >= scopeRank(required)
}

// GetScope returns the user's scope from the request context.
func GetScope(ctx context.Context) Scope {
	if s, ok := ctx.Value(ctxPermission).(Scope); ok {
		return s
	}
	if GetUserID(ctx) != "" {
		return ScopeRead
	}
	return ScopeGuest
}

// GetUserID returns the user ID from the request context.
func GetUserID(ctx context.Context) string {
	v, _ := ctx.Value(ctxUserID).(string)
	return v
}

// GetEmail returns the user email from the request context.
func GetEmail(ctx context.Context) string {
	v, _ := ctx.Value(ctxEmail).(string)
	return v
}

// GetName returns the user name from the request context.
func GetName(ctx context.Context) string {
	v, _ := ctx.Value(ctxName).(string)
	return v
}

// NoIdentityKeyMessage is what an app answers, 503, while it holds no
// public key of core's to verify identity tokens with: the app is not set
// up, and the caller's token may be good.
const NoIdentityKeyMessage = "this app cannot verify who is calling: it holds no identity public key of core's; give it LOCALITAS_IDENTITY_PUBLIC_KEY, or CORE_URL and LOCALITAS_API_TOKEN to fetch it from core"

// noIdentityKeyLogged is whether the app's log says it holds no key, since
// it last verified a token.
var noIdentityKeyLogged atomic.Bool

// refuseNoIdentityKey answers 503 for an app that cannot verify any token,
// and says so in the app's log once, until it verifies a token again.
func refuseNoIdentityKey(w http.ResponseWriter) {
	if noIdentityKeyLogged.CompareAndSwap(false, true) {
		slog.Error("refusing every request: " + NoIdentityKeyMessage)
	}
	body, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{NoIdentityKeyMessage})
	w.Header().Set("Retry-After", strconv.Itoa(int(keyFetchRetry.Seconds())))
	http.Error(w, string(body), http.StatusServiceUnavailable)
}

// AuthMiddleware verifies the identity token core puts on every request it
// forwards to the app (see ParseBearerToken) and sets the user and scope in
// the request context. Requests without a verified user get a 401. An app
// holding no key to verify with (ErrNoIdentityKey) answers 503: it is not
// set up, which is no fault of the caller's token.
func AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := TokenFromRequest(r)
		if token == "" {
			http.Error(w, `{"error":"authorization required"}`, http.StatusUnauthorized)
			return
		}
		claims, err := parseForThisApp(token)
		if errors.Is(err, ErrNotForThisApp) {
			http.Error(w, `{"error":"the token is addressed to another app"}`, http.StatusUnauthorized)
			return
		}
		if errors.Is(err, ErrNoIdentityKey) {
			refuseNoIdentityKey(w)
			return
		}
		if err != nil {
			http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
			return
		}
		if noIdentityKeyLogged.Load() {
			noIdentityKeyLogged.Store(false)
		}
		if claims.System {
			ctx := context.WithValue(r.Context(), ctxSystem, true)
			ctx = context.WithValue(ctx, ctxPermission, ScopeAdmin)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if claims.UserID == "" && claims.App != "" {
			// Another app, calling this one through core at the level its
			// roles give it here: no person, and not core.
			ctx := context.WithValue(r.Context(), ctxApp, claims.App)
			ctx = context.WithValue(ctx, ctxPermission, Scope(claims.Permission))
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if claims.UserID == "" {
			http.Error(w, `{"error":"invalid token: no user identity"}`, http.StatusUnauthorized)
			return
		}

		ctx := context.WithValue(r.Context(), ctxUserID, claims.UserID)
		ctx = context.WithValue(ctx, ctxEmail, claims.Email)
		ctx = context.WithValue(ctx, ctxName, claims.Name)
		if claims.Permission != "" {
			ctx = context.WithValue(ctx, ctxPermission, Scope(claims.Permission))
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireScope returns a middleware that enforces a minimum scope level.
// If the user's scope is lower than required, it responds with 403 Forbidden.
//
// Usage:
//
//	mux.Handle("POST /api/items", client.RequireScope(client.ScopeWrite)(handleCreate))
//	mux.Handle("GET /api/items", client.RequireScope(client.ScopeRead)(handleList))
//	mux.Handle("DELETE /api/admin/reset", client.RequireScope(client.ScopeAdmin)(handleReset))
func RequireScope(scope Scope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userScope := GetScope(r.Context())
			if !HasScope(userScope, scope) {
				http.Error(w, `{"error":"insufficient permission"}`, http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireScopeFunc is the same as RequireScope but wraps an http.HandlerFunc.
//
// Usage:
//
//	mux.HandleFunc("POST /api/items", client.RequireScopeFunc(client.ScopeWrite, handleCreate))
func RequireScopeFunc(scope Scope, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userScope := GetScope(r.Context())
		if !HasScope(userScope, scope) {
			http.Error(w, `{"error":"insufficient permission"}`, http.StatusForbidden)
			return
		}
		handler(w, r)
	}
}
