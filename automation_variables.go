package client

import (
	"context"
	"net/url"
	"time"
)

// Variable is a named value automations' tasks read as {{var.<name>}}
// (Airflow's Variables): the caller's (Scope VariableScopeUser) or the
// cluster's (VariableScopeCluster, set by admins). A run reads its
// automation's owner's variable of a name, else the cluster's, when each
// try starts; a task naming one neither has fails its try. A value is text
// shown to whoever reads it: secrets go in the vault.
type Variable struct {
	ID          string    `json:"id"`
	OwnerID     string    `json:"owner_id"`
	Scope       string    `json:"scope"`
	Name        string    `json:"name"`
	Value       string    `json:"value"`
	Description string    `json:"description,omitempty"`
	CreatedBy   string    `json:"created_by"`
	UpdatedBy   string    `json:"updated_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// The scopes of a variable.
const (
	VariableScopeUser    = "user"
	VariableScopeCluster = "cluster"
)

// SetVariable is a variable made or changed: a name a letter or _ then
// letters, digits or _ (at most 64), a value of at most 48 KiB. A name
// that names a secret (password, token, secret, api_key, ...) is refused.
type SetVariable struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

// Variables are the caller's variables and the cluster's.
type Variables struct {
	Variables []Variable `json:"variables"`
	Cluster   []Variable `json:"cluster"`
}

func variablesPath(cluster bool) string {
	if cluster {
		return "/apps/automation/api/cluster-variables"
	}
	return "/apps/automation/api/variables"
}

// ListVariables lists the caller's variables and the cluster's.
func (a *AutomationClient) ListVariables(ctx context.Context) (*Variables, error) {
	var out Variables
	if err := a.client.do(ctx, "GET", variablesPath(false), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetVariable reads a variable of the caller's or the cluster's; another
// person's is 404.
func (a *AutomationClient) GetVariable(ctx context.Context, id string) (*Variable, error) {
	var out Variable
	if err := a.client.do(ctx, "GET", variablesPath(false)+"/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateVariable sets a variable of the caller's; a name they have is 409.
func (a *AutomationClient) CreateVariable(ctx context.Context, v SetVariable) (*Variable, error) {
	return a.createVariable(ctx, false, v)
}

// CreateClusterVariable sets a cluster variable (admins).
func (a *AutomationClient) CreateClusterVariable(ctx context.Context, v SetVariable) (*Variable, error) {
	return a.createVariable(ctx, true, v)
}

// UpdateVariable renames a variable of the caller's or changes its value or
// description.
func (a *AutomationClient) UpdateVariable(ctx context.Context, id string, v SetVariable) (*Variable, error) {
	return a.updateVariable(ctx, false, id, v)
}

// UpdateClusterVariable changes a cluster variable (admins).
func (a *AutomationClient) UpdateClusterVariable(ctx context.Context, id string, v SetVariable) (*Variable, error) {
	return a.updateVariable(ctx, true, id, v)
}

// DeleteVariable deletes a variable of the caller's.
func (a *AutomationClient) DeleteVariable(ctx context.Context, id string) error {
	return a.client.do(ctx, "DELETE", variablesPath(false)+"/"+url.PathEscape(id), nil, nil)
}

// DeleteClusterVariable deletes a cluster variable (admins).
func (a *AutomationClient) DeleteClusterVariable(ctx context.Context, id string) error {
	return a.client.do(ctx, "DELETE", variablesPath(true)+"/"+url.PathEscape(id), nil, nil)
}

func (a *AutomationClient) createVariable(ctx context.Context, cluster bool, v SetVariable) (*Variable, error) {
	var out Variable
	if err := a.client.do(ctx, "POST", variablesPath(cluster), v, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *AutomationClient) updateVariable(ctx context.Context, cluster bool, id string, v SetVariable) (*Variable, error) {
	var out Variable
	if err := a.client.do(ctx, "PUT", variablesPath(cluster)+"/"+url.PathEscape(id), v, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
