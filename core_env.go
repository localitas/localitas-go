package client

import (
	"fmt"
	"net"
	"net/url"
	"os"
)

// How a process learns where core is and which token it acts with: from
// its environment alone, set by whoever starts it. Core gives an app it
// starts (a container, a FaaS function, a component of its install) the
// environment CoreEnv builds; a person runs any other process with
// `localitas run -- <cmd>`, which reads the node's config and sets the same
// variables. Default reads them and nothing else.
const (
	// CoreURLVar is core's base URL as the process reaches it.
	CoreURLVar = "CORE_URL"
	// TokenVar is the API token the process acts with.
	TokenVar = "LOCALITAS_API_TOKEN"
	// AppIDVar is the ID core knows an app it started in a container by:
	// the identity tokens core sends the app are addressed to it.
	AppIDVar = "LOCALITAS_APP_ID"
)

// CoreEnv is the environment that tells a process where core is and which
// token to act with, as KEY=VALUE entries; an empty value is left out.
func CoreEnv(coreURL, token string) []string {
	var env []string
	if coreURL != "" {
		env = append(env, CoreURLVar+"="+coreURL)
	}
	if token != "" {
		env = append(env, TokenVar+"="+token)
	}
	return env
}

// ContainerHost is the name by which a container reaches the machine it
// runs on (Docker gives it to every container core or start-docker runs).
const ContainerHost = "host.docker.internal"

// ContainerURL is coreURL as a container on core's machine reaches it: a
// loopback host (core's own URL on its machine) becomes ContainerHost, the
// port kept; any other URL is reachable as it is.
func ContainerURL(coreURL string) string {
	u, err := url.Parse(coreURL)
	if err != nil || u.Host == "" {
		return coreURL
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return coreURL
	}
	port := u.Port()
	u.Host = ContainerHost
	if port != "" {
		u.Host = net.JoinHostPort(ContainerHost, port)
	}
	return u.String()
}

// coreSettings is where the environment says core is.
type coreSettings struct {
	url, token string
}

// resolveCore reads CORE_URL and LOCALITAS_API_TOKEN from the environment.
func resolveCore() coreSettings {
	return coreSettings{url: os.Getenv(CoreURLVar), token: os.Getenv(TokenVar)}
}

// checkedURL is s.url checked to be core's http(s) URL.
func (s coreSettings) checkedURL() (string, error) {
	if s.url == "" {
		return "", ErrNoCoreURL
	}
	u, err := url.Parse(s.url)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%s %q (from the environment) is not an http(s) URL of core", CoreURLVar, s.url)
	}
	return s.url, nil
}
