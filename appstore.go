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
	// ID is the internal ID to install the app under: "app_" and 32
	// lowercase hex digits. Leave it empty for core to make one; a seed
	// gives its apps fixed IDs.
	ID              string   `json:"id,omitempty"`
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

// AppNameMove is one time an admin gave a name to another app.
type AppNameMove struct {
	From        string    `json:"from,omitempty"`
	FromUnknown bool      `json:"from_unknown,omitempty"`
	To          string    `json:"to,omitempty"`
	At          time.Time `json:"at"`
	By          string    `json:"by,omitempty"`
}

// HeldAppName is a name an app holds in the cluster. Source is the
// registry repository its app comes from, "" for an app with none; Moves
// is each time the name was given to another app, oldest first.
type HeldAppName struct {
	Name string `json:"name"`
	// AppID is the internal ID of the app that holds the name, "" for a
	// holder the cluster has not identified yet.
	AppID     string        `json:"app_id,omitempty"`
	Publisher string        `json:"publisher,omitempty"`
	Source    string        `json:"source,omitempty"`
	ByHand    bool          `json:"by_hand"`
	Unknown   bool          `json:"unknown,omitempty"`
	ClaimedAt time.Time     `json:"claimed_at"`
	ClaimedBy string        `json:"claimed_by,omitempty"`
	Installed bool          `json:"installed"`
	Moves     []AppNameMove `json:"moves"`
}

// HeldAppPublisher is a publisher prefix and the owner its apps come from.
type HeldAppPublisher struct {
	Publisher string `json:"publisher"`
	Owner     string `json:"owner"`
}

// HeldAppNames is the names apps hold in the cluster. Kept is false while
// a member runs a build from before names were kept.
type HeldAppNames struct {
	Kept       bool               `json:"kept"`
	Names      []HeldAppName      `json:"names"`
	Publishers []HeldAppPublisher `json:"publishers"`
	// Apps is each app by its internal ID, in the order of their current
	// names.
	Apps []HeldApp `json:"apps"`
}

// AppNameEntry is one name an app has had: active while it reaches the
// app, disabled once it was given to another.
type AppNameEntry struct {
	Name   string    `json:"name"`
	Since  time.Time `json:"since"`
	By     string    `json:"by,omitempty"`
	Status string    `json:"status"`
}

// AppNameConflict is a name an app was refused.
type AppNameConflict struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	By   string    `json:"by,omitempty"`
	Why  string    `json:"why"`
}

// HeldApp is an app of the cluster, whatever it is named now. ID is its
// internal ID, which never changes and is what the cluster's records point
// at; Names is every name it has had, newest first.
type HeldApp struct {
	ID          string            `json:"id"`
	CurrentName string            `json:"current_name"`
	Source      string            `json:"source,omitempty"`
	Unknown     bool              `json:"unknown,omitempty"`
	Names       []AppNameEntry    `json:"names"`
	Conflicts   []AppNameConflict `json:"conflicts"`
}

// AppNames reads the names apps hold. Admin only.
func (c *Client) AppNames(ctx context.Context) (*HeldAppNames, error) {
	var out HeldAppNames
	if err := c.do(ctx, http.MethodGet, "/api/app-names", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AppNameGiven is what giving a name away answered: the checks core made
// and whether the name was given.
type AppNameGiven struct {
	AppStoreReport
	Given bool `json:"given"`
}

type giveAppName struct {
	Image string `json:"image"`
}

// GiveAppName gives name, which an app that is gone from the cluster
// holds, to the app run from image. Admin only. A refusal is an error
// AppStoreRefusal reads.
func (c *Client) GiveAppName(ctx context.Context, name, image string) (*AppNameGiven, error) {
	var out AppNameGiven
	if err := c.do(ctx, http.MethodPost, "/api/app-store/names/"+url.PathEscape(name)+"/give", giveAppName{Image: image}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AppRenamed is what renaming an app answered: the checks core made, the
// app's ID, which a rename keeps, and whether it was renamed.
type AppRenamed struct {
	AppStoreReport
	AppID   string `json:"app_id"`
	Renamed bool   `json:"renamed"`
}

type renameApp struct {
	Name string `json:"name"`
}

// RenameApp renames the app named name to newName. Admin only. The app
// keeps its ID; an app the App Store installed is started again under its
// new name, and one run by hand is renamed only while it runs nowhere. A
// refusal is an error AppStoreRefusal reads.
func (c *Client) RenameApp(ctx context.Context, name, newName string) (*AppRenamed, error) {
	return c.renameApp(ctx, "/api/app-store/names/"+url.PathEscape(name)+"/rename", newName)
}

// PreviewRenameApp checks renaming the app named name to newName and
// renames nothing.
func (c *Client) PreviewRenameApp(ctx context.Context, name, newName string) (*AppRenamed, error) {
	return c.renameApp(ctx, "/api/app-store/names/"+url.PathEscape(name)+"/rename?preview=1", newName)
}

func (c *Client) renameApp(ctx context.Context, path, newName string) (*AppRenamed, error) {
	var out AppRenamed
	if err := c.do(ctx, http.MethodPost, path, renameApp{Name: newName}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PreviewGiveAppName checks giving name to the app run from image and
// gives nothing.
func (c *Client) PreviewGiveAppName(ctx context.Context, name, image string) (*AppNameGiven, error) {
	var out AppNameGiven
	if err := c.do(ctx, http.MethodPost, "/api/app-store/names/"+url.PathEscape(name)+"/give?preview=1", giveAppName{Image: image}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
