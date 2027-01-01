// Package nodeconfig is what a person's tools read of a node's one config
// file (config.yaml in its home, or the file --config names): where the
// node serves on its machine and the node's own API token. It is how
// `localitas run -- <cmd>` gives a command CORE_URL and LOCALITAS_API_TOKEN
// (client.CoreEnv), as 1Password's `op run` and `doppler run` give a command
// its secrets as environment variables. An app never reads it: an app takes
// both from its environment alone (client.Default).
//
// The node lays its LOCALITAS_* variables over the file (core's
// internal/config), so the two keys read here are laid over the same way:
// LOCALITAS_CORE__SERVER__HTTP_PORT and LOCALITAS_CORE__AUTH__API_TOKEN.
package nodeconfig

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	client "github.com/localitas/localitas-go"
	"gopkg.in/yaml.v3"
)

const (
	// HomeVar names the home of the node the tools reach by default, for a
	// machine with more than one node (a dev cluster); unset, it is
	// ~/.localitas.
	HomeVar = "LOCALITAS_HOME"
	// File is the node's config file in its home.
	File = "config.yaml"
	// DefaultHTTPPort is the port a node serves on when its file names
	// none (core's config.DefaultHTTPPort).
	DefaultHTTPPort = 8090
	// PortKey and TokenKey are the two keys read, and PortVar and TokenVar
	// the variables the node lays over them.
	PortKey  = "core.server.http_port"
	TokenKey = "core.auth.api_token"
	PortVar  = "LOCALITAS_CORE__SERVER__HTTP_PORT"
	TokenVar = "LOCALITAS_CORE__AUTH__API_TOKEN"
)

// Home is the home of the node the tools reach by default: $LOCALITAS_HOME,
// else ~/.localitas ("" when there is no user home).
func Home() string {
	if h := os.Getenv(HomeVar); h != "" {
		return h
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(user, ".localitas")
}

// DefaultPath is the config file of the node the tools reach when no
// --config names one: config.yaml in Home().
func DefaultPath() string {
	return filepath.Join(Home(), File)
}

// Node is a node as a process of its machine reaches it.
type Node struct {
	// URL is the node's own address on its machine (loopback).
	URL string
	// Token is the node's own API token (core.auth.api_token).
	Token string
}

// Env is the environment that gives a process the node: CORE_URL and
// LOCALITAS_API_TOKEN, with the URL as a container on this machine reaches
// it when forContainer is set.
func (n Node) Env(forContainer bool) []string {
	u := n.URL
	if forContainer {
		u = client.ContainerURL(u)
	}
	return client.CoreEnv(u, n.Token)
}

// Environ is environ with the node's CORE_URL and LOCALITAS_API_TOKEN (Env)
// in place of any it had, the rest kept: what `localitas run` gives the
// command it runs, as op run's and doppler run's secrets win over the
// shell's variables of the same name.
func (n Node) Environ(environ []string, forContainer bool) []string {
	out := make([]string, 0, len(environ)+2)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name != client.CoreURLVar && name != client.TokenVar {
			out = append(out, kv)
		}
	}
	return append(out, n.Env(forContainer)...)
}

type file struct {
	Core struct {
		Server struct {
			HTTPPort int `yaml:"http_port"`
		} `yaml:"server"`
		Auth struct {
			APIToken string `yaml:"api_token"`
		} `yaml:"auth"`
	} `yaml:"core"`
}

// Read is the node whose config file is at path, with environ's (nil: the
// process's) PortVar and TokenVar laid over the file as the node lays them.
// It fails, naming the file, when there is no file, it is not YAML, or the
// node has no token (a node writes core.auth.api_token into its file at its
// first boot).
func Read(path string, environ []string) (Node, error) {
	if environ == nil {
		environ = os.Environ()
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Node{}, fmt.Errorf("no node config at %s: give the node's file with --config, or set %s to the node's home", path, HomeVar)
	}
	if err != nil {
		return Node{}, err
	}
	var f file
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return Node{}, fmt.Errorf("%s: %w", path, err)
	}
	port, token := f.Core.Server.HTTPPort, f.Core.Auth.APIToken
	for _, kv := range environ {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch name {
		case PortVar:
			p, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || p <= 0 || p > 65535 {
				return Node{}, fmt.Errorf("%s=%q is not a port", PortVar, value)
			}
			port = p
		case TokenVar:
			token = value
		}
	}
	if port == 0 {
		port = DefaultHTTPPort
	}
	if token == "" {
		return Node{}, fmt.Errorf("%s has no %s: the node writes its token there at its first boot; start it once first", path, TokenKey)
	}
	return Node{URL: "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), Token: token}, nil
}
