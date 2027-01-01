package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/localitas/localitas-go/nodeconfig"
)

const runUsage = `Usage: localitas [--config <path>] run [--for native|container] -- <command> [args...]

Runs the command with CORE_URL and LOCALITAS_API_TOKEN set to the node's
(its URL on this machine and its own API token), read from the node's config
(--config, default $LOCALITAS_HOME/config.yaml, else ~/.localitas/config.yaml).
The command replaces localitas: it gets the signals and its exit status is
the run's. --for container gives the URL a container on this machine reaches
the node at, for docker run -e CORE_URL -e LOCALITAS_API_TOKEN.
`

var errRunUsage = errors.New("usage")

// runPlan is the command `localitas run` execs and the environment it gives
// it (nodeconfig.Node.Environ).
func runPlan(config string, args []string, environ []string) ([]string, []string, error) {
	forContainer := false
	i := 0
flags:
	for ; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			i++
			break flags
		case a == "--for" && i+1 < len(args):
			i++
			v, err := vantage(args[i])
			if err != nil {
				return nil, nil, err
			}
			forContainer = v
		case strings.HasPrefix(a, "--for="):
			v, err := vantage(strings.TrimPrefix(a, "--for="))
			if err != nil {
				return nil, nil, err
			}
			forContainer = v
		case strings.HasPrefix(a, "-"):
			return nil, nil, fmt.Errorf("%w: unknown flag %q", errRunUsage, a)
		default:
			break flags
		}
	}
	argv := args[i:]
	if len(argv) == 0 {
		return nil, nil, fmt.Errorf("%w: no command to run", errRunUsage)
	}
	if config == "" {
		config = nodeconfig.DefaultPath()
	}
	node, err := nodeconfig.Read(config, environ)
	if err != nil {
		return nil, nil, err
	}
	return argv, node.Environ(environ, forContainer), nil
}

func vantage(v string) (bool, error) {
	switch v {
	case "native":
		return false, nil
	case "container":
		return true, nil
	}
	return false, fmt.Errorf("%w: --for %q: want native or container", errRunUsage, v)
}

// runCommand execs the command runPlan gives, in place of this process.
func runCommand(config string, args []string) error {
	argv, env, err := runPlan(config, args, os.Environ())
	if err != nil {
		return err
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, env)
}
