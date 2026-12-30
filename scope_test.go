package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestScopeRank(t *testing.T) {
	if scopeRank(ScopeGuest) >= scopeRank(ScopeRead) {
		t.Error("guest should be lower than read")
	}
	if scopeRank(ScopeRead) >= scopeRank(ScopeWrite) {
		t.Error("read should be lower than write")
	}
	if scopeRank(ScopeWrite) >= scopeRank(ScopeAdmin) {
		t.Error("write should be lower than admin")
	}
}

func TestHasScope(t *testing.T) {
	tests := []struct {
		user     Scope
		required Scope
		expected bool
	}{
		{ScopeAdmin, ScopeAdmin, true},
		{ScopeAdmin, ScopeWrite, true},
		{ScopeAdmin, ScopeRead, true},
		{ScopeWrite, ScopeWrite, true},
		{ScopeWrite, ScopeRead, true},
		{ScopeWrite, ScopeAdmin, false},
		{ScopeRead, ScopeRead, true},
		{ScopeRead, ScopeWrite, false},
		{ScopeRead, ScopeAdmin, false},
		{ScopeGuest, ScopeRead, false},
	}

	for _, tt := range tests {
		result := HasScope(tt.user, tt.required)
		if result != tt.expected {
			t.Errorf("HasScope(%q, %q) = %v, want %v", tt.user, tt.required, result, tt.expected)
		}
	}
}

func TestGetScope_FromContext(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxPermission, ScopeWrite)
	if s := GetScope(ctx); s != ScopeWrite {
		t.Errorf("expected ScopeWrite, got %q", s)
	}
}

func TestGetScope_DefaultsToReadForAuthenticatedUser(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxUserID, "user-123")
	if s := GetScope(ctx); s != ScopeRead {
		t.Errorf("expected ScopeRead for authenticated user, got %q", s)
	}
}

func TestGetScope_DefaultsToGuestForAnonymous(t *testing.T) {
	if s := GetScope(context.Background()); s != ScopeGuest {
		t.Errorf("expected ScopeGuest for anonymous, got %q", s)
	}
}

func makeToken(userID, email, permission string) string {
	return signTestToken(TokenInfo{UserID: userID, Email: email, Permission: permission})
}

func TestAuthMiddleware_SetsScope(t *testing.T) {
	var gotScope Scope
	handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotScope = GetScope(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+makeToken("u1", "test@example.com", "write"))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if gotScope != ScopeWrite {
		t.Errorf("expected ScopeWrite, got %q", gotScope)
	}
}

// A token a caller made up — unsigned, re-signed with another key, or with
// its claims edited — is refused, so nobody can act as another user.
func TestAuthMiddleware_RejectsForgedTokens(t *testing.T) {
	handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("forged token reached the handler as %q", GetUserID(r.Context()))
	}))
	claims, _ := json.Marshal(TokenInfo{UserID: "alice", Permission: "admin"})
	signed := makeToken("bob", "bob@example.com", "read")
	payload, sig, _ := strings.Cut(signed, ".")
	tampered := base64.RawURLEncoding.EncodeToString(claims) + "." + sig
	for name, token := range map[string]string{
		"unsigned base64 claims": base64.StdEncoding.EncodeToString(claims),
		"other key":              signEd25519(make([]byte, 32), TokenInfo{UserID: "alice", Permission: "admin", ExpiresAt: time.Now().Add(time.Minute).Unix()}),
		"hmac":                   signLegacyHMAC(testAPIToken, TokenInfo{UserID: "alice", Permission: "admin", ExpiresAt: time.Now().Add(time.Minute).Unix()}),
		"edited claims":          tampered,
		"signature only":         "." + sig,
		"payload only":           payload,
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: got %d, want 401", name, w.Code)
		}
	}
}

func TestAuthMiddleware_RejectsTokenWithoutUser(t *testing.T) {
	handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a token naming no user reached the handler")
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+makeToken("", "admin@example.com", "admin"))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("got %d, want 401", w.Code)
	}
}

// Core forwards the system caller (the node itself, no person: Homebase,
// the CLI, this Mac's apps holding the node's token) as a signed token with
// "sys": it reaches the handler as the system caller, admin and no user. A
// forged one is refused like any other.
func TestAuthMiddleware_AdmitsTheSystemCaller(t *testing.T) {
	var system bool
	var user string
	var scope Scope
	handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		system, user, scope = IsSystemCaller(r.Context()), GetUserID(r.Context()), GetScope(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+signTestToken(TokenInfo{System: true, Permission: "admin"}))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("the system caller: %d %s", w.Code, w.Body.String())
	}
	if !system || user != "" || scope != ScopeAdmin {
		t.Fatalf("handler saw system=%v user=%q scope=%q; want the system caller, admin, no user", system, user, scope)
	}

	forged := signEd25519(make([]byte, 32), TokenInfo{System: true, Permission: "admin", ExpiresAt: time.Now().Add(time.Minute).Unix()})
	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+forged)
	w = httptest.NewRecorder()
	AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a forged system token reached the handler")
	})).ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("forged system token: %d, want 401", w.Code)
	}
}

// An app holding no public key of core's (no LOCALITAS_IDENTITY_PUBLIC_KEY,
// none fetched from core) cannot verify any token: it answers 503 naming
// what it lacks, not 401 "invalid token", which blames the caller's token,
// and says so in its log once until it verifies a token again. The answer
// holds no secret of the app's. A forged token to an app that holds the key
// is still a 401.
func TestAuthMiddleware_NoIdentityKeyIsTheAppsMisconfiguration(t *testing.T) {
	t.Setenv("LOCALITAS_API_TOKEN", testAPIToken)
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	call := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/items", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	good := makeToken("u1", "test@example.com", "write")
	keyless := func() {
		if err := SetIdentityPublicKeys(); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(restoreTestIdentity)

	if w := call(good); w.Code != http.StatusOK {
		t.Fatalf("with the key: %d %s", w.Code, w.Body)
	}
	keyless()
	for range 3 {
		w := call(good)
		var body struct {
			Error string `json:"error"`
		}
		if w.Code != http.StatusServiceUnavailable || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("with no key: %d %s, want 503 and a JSON error", w.Code, w.Body)
		}
		if !strings.Contains(body.Error, "LOCALITAS_IDENTITY_PUBLIC_KEY") || strings.Contains(body.Error, "invalid token") {
			t.Fatalf("with no key the app answers %q; want it to name the missing LOCALITAS_IDENTITY_PUBLIC_KEY", body.Error)
		}
		if strings.Contains(w.Body.String(), testAPIToken) {
			t.Fatalf("the answer holds the app's token: %s", w.Body)
		}
	}
	if n := strings.Count(logged.String(), "LOCALITAS_IDENTITY_PUBLIC_KEY"); n != 1 {
		t.Fatalf("the app logged the missing key %d times over 3 requests, want once:\n%s", n, logged.String())
	}
	if strings.Contains(logged.String(), testAPIToken) {
		t.Fatalf("the log holds the app's token:\n%s", logged.String())
	}

	restoreTestIdentity()
	if w := call(good); w.Code != http.StatusOK {
		t.Fatalf("with the key back: %d %s", w.Code, w.Body)
	}
	forged := signEd25519(make([]byte, 32), TokenInfo{UserID: "alice", ExpiresAt: time.Now().Add(time.Minute).Unix()})
	if w := call(forged); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "invalid token") {
		t.Fatalf("a forged token to an app holding the key: %d %s, want 401 invalid token", w.Code, w.Body)
	}
	keyless()
	call(good)
	if n := strings.Count(logged.String(), "LOCALITAS_IDENTITY_PUBLIC_KEY"); n != 2 {
		t.Fatalf("the key lost again after a verified token is logged again: %d lines, want 2", n)
	}
}

func TestAuthMiddleware_RejectsNoToken(t *testing.T) {
	handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestRequireScope_Allows(t *testing.T) {
	called := false
	handler := RequireScope(ScopeWrite)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	ctx := context.WithValue(context.Background(), ctxPermission, ScopeAdmin)
	req := httptest.NewRequest("GET", "/", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if !called {
		t.Error("handler should have been called")
	}
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

func TestRequireScope_Rejects(t *testing.T) {
	called := false
	handler := RequireScope(ScopeAdmin)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))

	ctx := context.WithValue(context.Background(), ctxPermission, ScopeRead)
	req := httptest.NewRequest("GET", "/", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if called {
		t.Error("handler should not have been called")
	}
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", w.Code)
	}
}

func TestRequireScopeFunc(t *testing.T) {
	called := false
	handler := RequireScopeFunc(ScopeWrite, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	ctx := context.WithValue(context.Background(), ctxPermission, ScopeWrite)
	req := httptest.NewRequest("GET", "/", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if !called {
		t.Error("handler should have been called")
	}
}
