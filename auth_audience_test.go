package client

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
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

// An app core started in a container holds a token of its own, which is
// not core's: a caller presenting it is not core. An app run on the Mac by
// hand holds the node's own token, which is core's.
func TestIsSystemRequest_OnlyAnAppRunByHandTakesItsOwnTokenAsCores(t *testing.T) {
	t.Setenv(TokenVar, "lt_held_by_the_app")
	for _, c := range []struct {
		appID string
		want  bool
	}{
		{thisTestApp, false},
		{"", true},
	} {
		t.Setenv(AppIDVar, c.appID)
		if got := IsSystemRequest(requestWith("lt_held_by_the_app")); got != c.want {
			t.Errorf("an app with ID %q takes its own token as core's: %v, want %v", c.appID, got, c.want)
		}
	}
}

func TestIsSystemRequest_AnAppThatDoesNotKnowItsIDTakesAnyOfCoresCalls(t *testing.T) {
	t.Setenv(TokenVar, "")
	t.Setenv(AppIDVar, "")
	if !IsSystemRequest(requestWith(signTestToken(TokenInfo{System: true, Audience: "app:" + otherTestApp}))) {
		t.Fatal("an app with no ID refused core's call")
	}
}

// An app run by hand learns no ID from announcing: one process may serve
// several such apps (a test process does), and each takes core's calls
// addressed to it whichever was announced last.
func TestAnnounce_TwoAppsOfOneProcessEachTakeCoresCalls(t *testing.T) {
	t.Setenv(TokenVar, "")
	t.Setenv(AppIDVar, "")
	names := map[string]string{}
	var announced atomic.Int64
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/system/ready":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(fakeReadyAnswer{Phase: "ready", Ready: true, Want: r.URL.Query().Get("phase")})
		case "/apps/ext":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"name": fmt.Sprintf("app-%d", announced.Add(1)), "id": thisTestApp})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer core.Close()
	for i := 0; i < 2; i++ {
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
		names[a.Name()] = ln.Addr().String()
	}
	if len(names) != 2 {
		t.Fatalf("announced %v, want two apps", names)
	}
	for _, aud := range []string{"app:" + thisTestApp, "app:" + otherTestApp} {
		if !IsSystemRequest(requestWith(signTestToken(TokenInfo{System: true, Audience: aud}))) {
			t.Fatalf("after announcing, core's call addressed to %s was refused", aud)
		}
	}
}
