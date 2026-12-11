package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// AppStoreApp is an app an admin installed through the App Store.
type AppStoreApp struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	DisplayName     string    `json:"display_name"`
	Icon            string    `json:"icon"`
	ComposeYAML     string    `json:"compose_yaml"`
	Port            int       `json:"port"`
	NodeAssignments []string  `json:"node_assignments"`
	AutoStart       bool      `json:"auto_start"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// AppStoreInstall is an app to install: its name, the compose file that
// runs it, and the port it listens on.
type AppStoreInstall struct {
	Name            string   `json:"name"`
	DisplayName     string   `json:"display_name,omitempty"`
	Icon            string   `json:"icon,omitempty"`
	ComposeYAML     string   `json:"compose_yaml"`
	Port            int      `json:"port"`
	NodeAssignments []string `json:"node_assignments,omitempty"`
	AutoStart       bool     `json:"auto_start,omitempty"`
}

// AppStoreChange is what to change of an installed app: a nil field is
// left as it is.
type AppStoreChange struct {
	DisplayName     *string   `json:"display_name,omitempty"`
	Icon            *string   `json:"icon,omitempty"`
	ComposeYAML     *string   `json:"compose_yaml,omitempty"`
	Port            *int      `json:"port,omitempty"`
	NodeAssignments *[]string `json:"node_assignments,omitempty"`
	AutoStart       *bool     `json:"auto_start,omitempty"`
}

// AppStoreAction is what starting, stopping or removing an app did.
type AppStoreAction struct {
	Status string `json:"status"`
	Output string `json:"output,omitempty"`
}

// AppStorePort is a port an installed app holds.
type AppStorePort struct {
	Port    int    `json:"port"`
	AppName string `json:"app_name"`
	AppID   string `json:"app_id"`
}

// AppStoreNode is a machine of the cluster an app can run on.
type AppStoreNode struct {
	NodeID   string `json:"node_id"`
	Hostname string `json:"hostname"`
	Address  string `json:"address"`
	HTTPPort int    `json:"http_port"`
}

type appStoreApps struct {
	Apps []AppStoreApp `json:"apps"`
}

type appStorePorts struct {
	Ports []AppStorePort `json:"ports"`
}

type appStoreNodes struct {
	Nodes []AppStoreNode `json:"nodes"`
}

func appStoreAppPath(id string) string {
	return "/api/app-store/apps/" + url.PathEscape(id)
}

// AppStoreApps lists the installed apps. Every App Store call is an
// admin's.
func (c *Client) AppStoreApps(ctx context.Context) ([]AppStoreApp, error) {
	var out appStoreApps
	if err := c.do(ctx, http.MethodGet, "/api/app-store/apps", nil, &out); err != nil {
		return nil, err
	}
	return out.Apps, nil
}

// AppStoreApp reads one installed app by its ID.
func (c *Client) AppStoreApp(ctx context.Context, id string) (*AppStoreApp, error) {
	var out AppStoreApp
	if err := c.do(ctx, http.MethodGet, appStoreAppPath(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// InstallAppStoreApp installs an app, or replaces the compose file, port
// and labels of the app already installed under its name.
func (c *Client) InstallAppStoreApp(ctx context.Context, install AppStoreInstall) (*AppStoreApp, error) {
	var out AppStoreApp
	if err := c.do(ctx, http.MethodPost, "/api/app-store/apps", install, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AppStoreCheck is one thing core checked before installing or starting an
// app, and what it found.
type AppStoreCheck struct {
	ID   string `json:"id"`
	OK   bool   `json:"ok"`
	Says string `json:"says"`
}

// AppStoreReport is every check core made of an install. OK is false when
// any failed, and Refusal is then the first that did.
type AppStoreReport struct {
	OK      bool            `json:"ok"`
	Checks  []AppStoreCheck `json:"checks"`
	Refusal string          `json:"error,omitempty"`
}

// PreviewAppStoreInstall checks an install as InstallAppStoreApp would and
// installs nothing.
func (c *Client) PreviewAppStoreInstall(ctx context.Context, install AppStoreInstall) (*AppStoreReport, error) {
	var out AppStoreReport
	if err := c.do(ctx, http.MethodPost, "/api/app-store/apps?preview=1", install, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AppStoreRefusal is the report in err when core refused an install, an
// update or a start because a check failed: nil for any other error.
func AppStoreRefusal(err error) *AppStoreReport {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || (apiErr.StatusCode != http.StatusConflict && apiErr.StatusCode != http.StatusUnprocessableEntity) {
		return nil
	}
	var report AppStoreReport
	if json.Unmarshal([]byte(apiErr.Body), &report) != nil || len(report.Checks) == 0 {
		return nil
	}
	return &report
}

// UpdateAppStoreApp changes an installed app.
func (c *Client) UpdateAppStoreApp(ctx context.Context, id string, change AppStoreChange) (*AppStoreApp, error) {
	var out AppStoreApp
	if err := c.do(ctx, http.MethodPut, appStoreAppPath(id), change, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RemoveAppStoreApp stops an installed app and removes it from the store.
func (c *Client) RemoveAppStoreApp(ctx context.Context, id string) (*AppStoreAction, error) {
	return c.appStoreAction(ctx, http.MethodDelete, appStoreAppPath(id))
}

// StartAppStoreApp starts an installed app on the node this client talks
// to.
func (c *Client) StartAppStoreApp(ctx context.Context, id string) (*AppStoreAction, error) {
	return c.appStoreAction(ctx, http.MethodPost, appStoreAppPath(id)+"/start")
}

// StopAppStoreApp stops an installed app on the node this client talks to.
func (c *Client) StopAppStoreApp(ctx context.Context, id string) (*AppStoreAction, error) {
	return c.appStoreAction(ctx, http.MethodPost, appStoreAppPath(id)+"/stop")
}

func (c *Client) appStoreAction(ctx context.Context, method, path string) (*AppStoreAction, error) {
	var out AppStoreAction
	if err := c.do(ctx, method, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AppStorePorts lists the ports installed apps hold.
func (c *Client) AppStorePorts(ctx context.Context) ([]AppStorePort, error) {
	var out appStorePorts
	if err := c.do(ctx, http.MethodGet, "/api/app-store/ports", nil, &out); err != nil {
		return nil, err
	}
	return out.Ports, nil
}

// AppStoreNodes lists the machines an app can run on.
func (c *Client) AppStoreNodes(ctx context.Context) ([]AppStoreNode, error) {
	var out appStoreNodes
	if err := c.do(ctx, http.MethodGet, "/api/app-store/nodes", nil, &out); err != nil {
		return nil, err
	}
	return out.Nodes, nil
}
