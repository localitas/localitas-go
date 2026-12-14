package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Another app's job calls this app through core, which tells this app
// which app calls and at what level its roles let it: the handler sees
// that app, at that scope, with no person and not as core.
func TestAuthMiddleware_AdmitsAnotherAppAtItsLevel(t *testing.T) {
	const caller = "app_000000000000000000000000000000a1"
	for _, level := range []Scope{ScopeRead, ScopeWrite} {
		var app, user string
		var scope Scope
		var system bool
		handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app, user, scope, system = CallerApp(r.Context()), GetUserID(r.Context()), GetScope(r.Context()), IsSystemCaller(r.Context())
		}))
		req := httptest.NewRequest("POST", "/api/scan-file", nil)
		req.Header.Set("Authorization", "Bearer "+signTestToken(TokenInfo{App: caller, Job: "scan-attachments", Permission: string(level)}))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("app at %s: %d %s", level, w.Code, w.Body.String())
		}
		if app != caller || user != "" || scope != level || system {
			t.Fatalf("handler saw app=%q user=%q scope=%q system=%v; want app %s at %s, no person, not core", app, user, scope, system, caller, level)
		}
	}

	// It is not core: a route only core may call refuses it.
	req := httptest.NewRequest("POST", "/api/cron/scan", nil)
	req.Header.Set("Authorization", "Bearer "+signTestToken(TokenInfo{App: caller, Permission: string(ScopeWrite)}))
	if IsSystemRequest(req) {
		t.Fatal("another app's call is taken for core's own")
	}
	w := httptest.NewRecorder()
	RequireSystem(func(w http.ResponseWriter, r *http.Request) {
		t.Error("another app reached a route only core may call")
	})(w, req)
	if w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
		t.Fatalf("a route only core may call answers another app %d", w.Code)
	}

	// Above its level, it is refused like a person would be.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("DELETE", "/api/scans", nil)
	req.Header.Set("Authorization", "Bearer "+signTestToken(TokenInfo{App: caller, Permission: string(ScopeRead)}))
	AuthMiddleware(RequireScopeFunc(ScopeWrite, func(w http.ResponseWriter, r *http.Request) { t.Error("an app at read reached a write route") })).ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("an app at read on a write route: %d, want 403", w.Code)
	}
}
