package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// standInCore stands in for core: it records each request's path and
// Authorization header.
type standInCore struct {
	srv   *httptest.Server
	calls chan string
}

func newStandInCore(t *testing.T) *standInCore {
	t.Helper()
	f := &standInCore{calls: make(chan string, 16)}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls <- r.URL.Path + " " + r.Header.Get("Authorization")
		w.Write([]byte(`[]`))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// What core (or localitas run) put in the environment is where the app
// reaches core and the token it calls with.
func TestDefault_ReachesTheCoreItsEnvironmentNames(t *testing.T) {
	core := newStandInCore(t)
	t.Setenv("CORE_URL", core.srv.URL)
	t.Setenv("LOCALITAS_API_TOKEN", "lt_container")

	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != core.srv.URL || c.Token() != "lt_container" {
		t.Fatalf("Default() = %q %q, want the environment's URL and token", c.BaseURL(), c.Token())
	}
	if _, err := c.ListDatabases(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := <-core.calls; got != "/apps/data/api/databases Bearer lt_container" {
		t.Fatalf("core got %q, want the environment's URL and token", got)
	}
}

// A file a node once wrote in its home (core.env) is read no more: with
// nothing in the environment, Default fails, naming the variable and
// localitas run, even with such a file in the home.
func TestDefault_ReadsNoFileOfTheHome(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "core.env"), []byte("CORE_URL=http://127.0.0.1:1\nLOCALITAS_API_TOKEN=lt_node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("core:\n  auth:\n    api_token: lt_node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALITAS_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("CORE_URL", "")
	t.Setenv("LOCALITAS_API_TOKEN", "")

	_, err := Default()
	if !errors.Is(err, ErrNoCoreURL) {
		t.Fatalf("Default() = %v, want ErrNoCoreURL", err)
	}
	for _, want := range []string{"CORE_URL", "localitas run"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	if tok := systemToken(); tok != "" {
		t.Fatalf("systemToken = %q, want none from a file", tok)
	}
}

// A URL with no token is refused naming the token's variable: the app
// would be refused by core on every call.
func TestDefault_URLWithoutATokenNamesTheVariable(t *testing.T) {
	t.Setenv("CORE_URL", "http://127.0.0.1:1")
	t.Setenv("LOCALITAS_API_TOKEN", "")
	_, err := Default()
	if err == nil || !strings.Contains(err.Error(), "LOCALITAS_API_TOKEN is not set") || !strings.Contains(err.Error(), "localitas run") {
		t.Fatalf("Default() = %v, want an error naming LOCALITAS_API_TOKEN and localitas run", err)
	}
}

// CoreURL is the environment's URL whether or not a token is set, and
// fails as Default does without one or with a bad one.
func TestCoreURL_NeedsNoToken(t *testing.T) {
	t.Setenv("CORE_URL", "http://127.0.0.1:20190")
	t.Setenv("LOCALITAS_API_TOKEN", "")
	if u, err := CoreURL(); err != nil || u != "http://127.0.0.1:20190" {
		t.Fatalf("CoreURL = %q %v, want the environment's URL", u, err)
	}
	t.Setenv("CORE_URL", "")
	if _, err := CoreURL(); !errors.Is(err, ErrNoCoreURL) {
		t.Fatalf("CoreURL without CORE_URL = %v, want ErrNoCoreURL", err)
	}
	t.Setenv("CORE_URL", "localhost:1")
	if _, err := CoreURL(); err == nil || errors.Is(err, ErrNoCoreURL) || !strings.Contains(err.Error(), "localhost:1") {
		t.Fatalf("CoreURL with a bad URL = %v, want an error naming it", err)
	}
}

// A CORE_URL that is not core's http(s) URL is refused, naming it.
func TestDefault_RefusesABadURL(t *testing.T) {
	t.Setenv("CORE_URL", "localhost:8090")
	t.Setenv("LOCALITAS_API_TOKEN", "lt_node")
	_, err := Default()
	if err == nil || !strings.Contains(err.Error(), `"localhost:8090"`) || !strings.Contains(err.Error(), "environment") {
		t.Fatalf("Default() = %v, want an error naming the URL and where it came from", err)
	}
}

// A client given no token has none to show; WithToken's is the one it
// sends.
func TestClient_TokenIsWhatItSends(t *testing.T) {
	core := newStandInCore(t)
	c := New(core.srv.URL + "/")
	if c.Token() != "" || c.BaseURL() != core.srv.URL {
		t.Fatalf("New = %q %q, want no token and the URL without its slash", c.BaseURL(), c.Token())
	}
	c = c.WithToken("lt_app")
	if _, err := c.ListDatabases(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := <-core.calls; got != "/apps/data/api/databases Bearer "+c.Token() {
		t.Fatalf("core got %q, want the token Token shows", got)
	}
}

// CoreEnv is the environment core gives an app it starts, with the names
// Default reads.
func TestCoreEnv_NamesWhatDefaultReads(t *testing.T) {
	env := CoreEnv("http://host.docker.internal:9090", "lt_app")
	if strings.Join(env, " ") != "CORE_URL=http://host.docker.internal:9090 LOCALITAS_API_TOKEN=lt_app" {
		t.Fatalf("CoreEnv = %v", env)
	}
	urlOnly := CoreEnv("http://core.test", "")
	if len(urlOnly) != 1 {
		t.Fatalf("CoreEnv with no token = %v, want the URL only", urlOnly)
	}
	for _, kv := range urlOnly {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	t.Setenv("LOCALITAS_API_TOKEN", "lt_app")
	if c, err := Default(); err != nil || c.BaseURL() != "http://core.test" {
		t.Fatalf("Default() over CoreEnv = %v", err)
	}
}

// A container on core's machine reaches core's loopback URL through
// Docker's name for the host, on the same port; other URLs stay.
func TestContainerURL_LoopbackBecomesTheContainersHost(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:8090":         "http://host.docker.internal:8090",
		"http://localhost:9090/":        "http://host.docker.internal:9090/",
		"http://[::1]:8190":             "http://host.docker.internal:8190",
		"https://family.localitas.test": "https://family.localitas.test",
		"http://192.168.1.20:8090":      "http://192.168.1.20:8090",
		"":                              "",
	} {
		if got := ContainerURL(in); got != want {
			t.Errorf("ContainerURL(%q) = %q, want %q", in, got, want)
		}
	}
}
