package nodeconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The node is where its file says it serves, on loopback, with the token it
// wrote there; a file naming no port is the default port's.
func TestRead_TheNodeOfItsFile(t *testing.T) {
	path := writeConfig(t, "environment: dev\ncore:\n  server:\n    http_port: 20190\n  auth:\n    api_token: lt_node\n  cluster:\n    raft_port: 20193\n")
	n, err := Read(path, []string{})
	if err != nil {
		t.Fatal(err)
	}
	if n.URL != "http://127.0.0.1:20190" || n.Token != "lt_node" {
		t.Fatalf("Read = %+v", n)
	}
	n, err = Read(writeConfig(t, "core:\n  auth:\n    api_token: lt_node\n"), []string{})
	if err != nil || n.URL != "http://127.0.0.1:8090" {
		t.Fatalf("Read with no port = %+v %v, want the default port", n, err)
	}
}

// The node's variables lay over its file as the node lays them; others of
// the prefix (LOCALITAS_HOME) and single-underscore spellings set nothing.
func TestRead_TheNodesVariablesLayOverTheFile(t *testing.T) {
	path := writeConfig(t, "core:\n  server:\n    http_port: 20190\n  auth:\n    api_token: lt_file\n")
	n, err := Read(path, []string{PortVar + "=21190", TokenVar + "=lt_env", "LOCALITAS_HOME=/elsewhere", "LOCALITAS_CORE_SERVER_HTTP_PORT=1"})
	if err != nil {
		t.Fatal(err)
	}
	if n.URL != "http://127.0.0.1:21190" || n.Token != "lt_env" {
		t.Fatalf("Read = %+v, want the variables' port and token", n)
	}
	if _, err := Read(path, []string{PortVar + "=http"}); err == nil || !strings.Contains(err.Error(), PortVar) {
		t.Fatalf("a port that is not one = %v, want an error naming %s", err, PortVar)
	}
}

// With no file, a file that is not YAML, or a node that has not written its
// token yet, Read fails naming the file and what to do.
func TestRead_FailsNamingTheFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "config.yaml")
	for name, c := range map[string]struct {
		path string
		want []string
	}{
		"no file":  {missing, []string{missing, "--config", HomeVar}},
		"not yaml": {writeConfig(t, "core: [\n"), []string{"config.yaml"}},
		"no token": {writeConfig(t, "core:\n  server:\n    http_port: 20190\n"), []string{"config.yaml", TokenKey, "first boot"}},
	} {
		_, err := Read(c.path, []string{})
		if err == nil {
			t.Fatalf("%s: Read succeeded", name)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q does not name %q", name, err, w)
			}
		}
	}
}

// Env is what the node gives a process here, or a container here.
func TestNode_Env(t *testing.T) {
	n := Node{URL: "http://127.0.0.1:20190", Token: "lt_node"}
	if got := strings.Join(n.Env(false), " "); got != "CORE_URL=http://127.0.0.1:20190 LOCALITAS_API_TOKEN=lt_node" {
		t.Fatalf("Env(native) = %s", got)
	}
	if got := strings.Join(n.Env(true), " "); got != "CORE_URL=http://host.docker.internal:20190 LOCALITAS_API_TOKEN=lt_node" {
		t.Fatalf("Env(container) = %s", got)
	}
}

// The default file is config.yaml in LOCALITAS_HOME, else ~/.localitas.
func TestDefaultPath(t *testing.T) {
	t.Setenv(HomeVar, "/nodes/one")
	if p := DefaultPath(); p != "/nodes/one/config.yaml" {
		t.Fatalf("DefaultPath = %s", p)
	}
	user := t.TempDir()
	t.Setenv(HomeVar, "")
	t.Setenv("HOME", user)
	if p := DefaultPath(); p != filepath.Join(user, ".localitas", "config.yaml") {
		t.Fatalf("DefaultPath = %s", p)
	}
}
