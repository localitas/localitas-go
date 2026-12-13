package client

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	thisTestApp  = "app_0123456789abcdef0123456789abcdef"
	otherTestApp = "app_fedcba9876543210fedcba9876543210"
)

func requestWith(token string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/sync", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}

func TestIsSystemRequest_TakesCoresCallOnlyWhenAddressedToThisApp(t *testing.T) {
	t.Setenv(TokenVar, "")
	t.Setenv(AppIDVar, thisTestApp)
	for _, c := range []struct {
		name     string
		audience string
		want     bool
	}{
		{"addressed to this app", "app:" + thisTestApp, true},
		{"addressed to another app", "app:" + otherTestApp, false},
		{"addressed to no app", "", false},
		{"addressed to apps in general", "ext-app", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := requestWith(signTestToken(TokenInfo{System: true, Audience: c.audience}))
			if got := IsSystemRequest(r); got != c.want {
				t.Fatalf("IsSystemRequest = %v, want %v", got, c.want)
			}
		})
	}
}

func TestAuthMiddleware_RefusesAPersonsTokenAddressedToAnotherApp(t *testing.T) {
	t.Setenv(AppIDVar, thisTestApp)
	served := false
	h := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { served = true }))
	for _, c := range []struct {
		audience string
		want     int
	}{
		{"app:" + thisTestApp, http.StatusOK},
		{"app:" + otherTestApp, http.StatusUnauthorized},
	} {
		served = false
		w := httptest.NewRecorder()
		h.ServeHTTP(w, requestWith(signTestToken(TokenInfo{UserID: "u1", Email: "a@example.com", Permission: "read", Audience: c.audience})))
		if w.Code != c.want || served != (c.want == http.StatusOK) {
			t.Fatalf("audience %q: %d (served %v), want %d", c.audience, w.Code, served, c.want)
		}
	}
}

func TestIsSystemRequest_AnAppThatDoesNotKnowItsIDTakesAnyOfCoresCalls(t *testing.T) {
	t.Setenv(TokenVar, "")
	t.Setenv(AppIDVar, "")
	setOwnAppID("")
	if !IsSystemRequest(requestWith(signTestToken(TokenInfo{System: true, Audience: "app:" + otherTestApp}))) {
		t.Fatal("an app with no ID refused core's call")
	}
}

func TestAnnounce_TheAppLearnsItsIDFromCoresAnswer(t *testing.T) {
	t.Setenv(TokenVar, "")
	t.Setenv(AppIDVar, "")
	setOwnAppID("")
	t.Cleanup(func() { setOwnAppID("") })
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/system/ready":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(fakeReadyAnswer{Phase: "ready", Ready: true, Want: r.URL.Query().Get("phase")})
		case "/apps/ext":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "sync-app", "id": thisTestApp})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer core.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	a := New(core.URL).WithToken("lt_app").Announce(ln)
	defer a.Withdraw()
	select {
	case <-a.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the announcement never ended")
	}
	if a.Name() != "sync-app" {
		t.Fatalf("not announced: %q", a.Name())
	}
	if IsSystemRequest(requestWith(signTestToken(TokenInfo{System: true, Audience: "app:" + otherTestApp}))) {
		t.Fatal("after core named the app, a call addressed to another app was taken as core's")
	}
	if !IsSystemRequest(requestWith(signTestToken(TokenInfo{System: true, Audience: "app:" + thisTestApp}))) {
		t.Fatal("after core named the app, core's call addressed to it was refused")
	}
}
