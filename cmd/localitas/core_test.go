package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	client "github.com/localitas/localitas-go"
)

// standInNode serves as a node on loopback, recording each call's
// Authorization header, and writes the node's config as the node keeps it.
func standInNode(t *testing.T, token string) (string, chan string) {
	t.Helper()
	got := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Authorization")
		w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "config-dev.yaml")
	body := "core:\n  server:\n    http_port: " + u.Port() + "\n  auth:\n    api_token: " + token + "\n"
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return config, got
}

// The CLI reaches the node its --config names, else the one its
// environment names (an app core started, a command localitas run runs),
// else the node of the default file in $LOCALITAS_HOME.
func TestCoreClient_ReachesTheNodeOfItsConfig(t *testing.T) {
	config, got := standInNode(t, "lt_node")
	envNode := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- "env " + r.Header.Get("Authorization")
		w.Write([]byte(`[]`))
	}))
	defer envNode.Close()

	t.Setenv("CORE_URL", envNode.URL)
	t.Setenv("LOCALITAS_API_TOKEN", "lt_env")
	byConfig, err := coreClient(config)
	if err != nil {
		t.Fatal(err)
	}
	byEnv, err := coreClient("")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CORE_URL", "")
	t.Setenv("LOCALITAS_API_TOKEN", "")
	home := filepath.Dir(config)
	if err := os.Rename(config, filepath.Join(home, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALITAS_HOME", home)
	byHome, err := coreClient("")
	if err != nil {
		t.Fatal(err)
	}
	for c, want := range map[*client.Client]string{byConfig: "Bearer lt_node", byEnv: "env Bearer lt_env", byHome: "Bearer lt_node"} {
		if _, err := c.ListDatabases(context.Background()); err != nil {
			t.Fatal(err)
		}
		if auth := <-got; auth != want {
			t.Fatalf("node got %q, want %q", auth, want)
		}
	}
}

// Pointed at a node with no config, or one that wrote no token yet, the
// CLI fails naming the file instead of guessing an address.
func TestCoreClient_NoConfigFailsLoudly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CORE_URL", "")
	t.Setenv("LOCALITAS_HOME", home)
	_, err := coreClient("")
	if !errors.Is(err, client.ErrNoCoreURL) || !strings.Contains(err.Error(), filepath.Join(home, "config.yaml")) {
		t.Fatalf("coreClient with no node = %v, want ErrNoCoreURL naming %s", err, filepath.Join(home, "config.yaml"))
	}
	noToken := filepath.Join(home, "config-dev.yaml")
	if err := os.WriteFile(noToken, []byte("core:\n  server:\n    http_port: 20190\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := coreClient(noToken); err == nil || !strings.Contains(err.Error(), "core.auth.api_token") {
		t.Fatalf("coreClient for a node without a token = %v", err)
	}
}

// run gives the command the node's URL and token in place of any the
// caller had, keeps the rest of the caller's environment, and takes its
// own flags only before the command.
func TestRunPlan(t *testing.T) {
	config, _ := standInNode(t, "lt_node")
	caller := []string{"PATH=/bin", "CORE_URL=http://elsewhere:1", "LOCALITAS_API_TOKEN=lt_stale", "KEEP=1"}
	argv, env, err := runPlan(config, []string{"--", "sh", "-c", "echo", "--for", "container"}, caller)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(argv, " ") != "sh -c echo --for container" {
		t.Fatalf("argv = %v, want the command and all its arguments", argv)
	}
	joined := strings.Join(env, " ")
	if strings.Contains(joined, "elsewhere") || strings.Contains(joined, "lt_stale") || !strings.Contains(joined, "KEEP=1") || !strings.Contains(joined, "PATH=/bin") || !strings.Contains(joined, "LOCALITAS_API_TOKEN=lt_node") || !strings.Contains(joined, "CORE_URL=http://127.0.0.1:") {
		t.Fatalf("env = %v", env)
	}
	_, env, err = runPlan(config, []string{"--for", "container", "docker", "run"}, nil)
	if err != nil || !strings.Contains(strings.Join(env, " "), "CORE_URL=http://host.docker.internal:") {
		t.Fatalf("--for container: %v %v", env, err)
	}
	for _, bad := range [][]string{{}, {"--"}, {"--for", "moon", "--", "true"}, {"--bogus", "true"}} {
		if _, _, err := runPlan(config, bad, nil); !errors.Is(err, errRunUsage) {
			t.Errorf("runPlan %v = %v, want a usage error", bad, err)
		}
	}
	if _, _, err := runPlan(filepath.Join(t.TempDir(), "config.yaml"), []string{"true"}, nil); err == nil {
		t.Fatal("run with no node config succeeded")
	}
}

// runChildEnv marks the test binary run as the command localitas run
// runs: an app reaching core through client.Default, as core's apps do.
const runChildEnv = "LOCALITAS_TEST_RUN_CHILD"

func TestRunChild(t *testing.T) {
	if os.Getenv(runChildEnv) == "" {
		return
	}
	c, err := client.Default()
	if err != nil {
		t.Fatalf("client.Default(): %v", err)
	}
	if _, err := c.ListDatabases(context.Background()); err != nil {
		t.Fatalf("call: %v", err)
	}
}

// buildCLI builds this command, as a person runs it.
func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "localitas")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// The built CLI runs a command that knows nothing of core but its
// environment, and the command reaches the node with the node's token.
// Without run the same command is told where to look; a command's exit
// status is run's.
func TestRun_TheBuiltCLIGivesACommandAWorkingToken(t *testing.T) {
	bin := buildCLI(t)
	config, got := standInNode(t, "lt_node")
	child := []string{os.Args[0], "-test.run=^TestRunChild$", "-test.count=1"}
	base := []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), runChildEnv + "=1"}

	alone := exec.Command(child[0], child[1:]...)
	alone.Env = base
	if out, err := alone.CombinedOutput(); err == nil || !strings.Contains(string(out), "localitas run") {
		t.Fatalf("the command without run reached core or did not say how to: %v\n%s", err, out)
	}

	run := exec.Command(bin, append([]string{"--config", config, "run", "--"}, child...)...)
	run.Env = base
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("localitas run: %v\n%s", err, out)
	}
	if auth := <-got; auth != "Bearer lt_node" {
		t.Fatalf("node got %q, want the node's token", auth)
	}

	status := exec.Command(bin, "--config", config, "run", "--", "sh", "-c", "exit 7")
	status.Env = base
	var exit *exec.ExitError
	if err := status.Run(); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("run of a command exiting 7 = %v", err)
	}
}
