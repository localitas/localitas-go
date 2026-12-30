package main

import (
	"context"
	"fmt"
	"io"

	client "github.com/localitas/localitas-go"
)

// variablesCommand lists, sets and removes variables: the caller's, or with
// --cluster the cluster's (admins). A variable is named on the command line
// and found by its name among the caller's (or the cluster's).
func variablesCommand(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errAutomationUsage
	}
	f, err := parseControlFlags(args[1:])
	if err != nil {
		return err
	}
	a := c.Automation()
	switch {
	case args[0] == "ls" && len(f.args) == 0:
		list, err := a.ListVariables(ctx)
		if err != nil {
			return err
		}
		printVariables(out, "Yours", list.Variables)
		printVariables(out, "The cluster's", list.Cluster)
		return nil
	case args[0] == "set" && len(f.args) == 2:
		req := client.SetVariable{Name: f.args[0], Value: f.args[1], Description: f.description}
		existing, err := findVariable(ctx, a, f.cluster, f.args[0])
		if err != nil {
			return err
		}
		var v *client.Variable
		switch {
		case existing != nil && f.cluster:
			v, err = a.UpdateClusterVariable(ctx, existing.ID, req)
		case existing != nil:
			v, err = a.UpdateVariable(ctx, existing.ID, req)
		case f.cluster:
			v, err = a.CreateClusterVariable(ctx, req)
		default:
			v, err = a.CreateVariable(ctx, req)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Variable %s set (%s, %s): templates read it as {{var.%s}}.\n", v.Name, v.Scope, v.ID, v.Name)
		return nil
	case args[0] == "rm" && len(f.args) == 1:
		existing, err := findVariable(ctx, a, f.cluster, f.args[0])
		if err != nil {
			return err
		}
		if existing == nil {
			return fmt.Errorf("no variable %s", f.args[0])
		}
		if f.cluster {
			err = a.DeleteClusterVariable(ctx, existing.ID)
		} else {
			err = a.DeleteVariable(ctx, existing.ID)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Variable %s deleted.\n", existing.Name)
		return nil
	}
	return errAutomationUsage
}

// findVariable is the caller's variable name, or the cluster's with
// cluster; nil when there is none.
func findVariable(ctx context.Context, a *client.AutomationClient, cluster bool, name string) (*client.Variable, error) {
	list, err := a.ListVariables(ctx)
	if err != nil {
		return nil, err
	}
	vs := list.Variables
	if cluster {
		vs = list.Cluster
	}
	for i := range vs {
		if vs[i].Name == name {
			return &vs[i], nil
		}
	}
	return nil, nil
}

func printVariables(out io.Writer, title string, vs []client.Variable) {
	fmt.Fprintf(out, "%s:\n", title)
	if len(vs) == 0 {
		fmt.Fprintln(out, "  none")
	}
	for _, v := range vs {
		fmt.Fprintf(out, "  %s = %s", v.Name, v.Value)
		if v.Description != "" {
			fmt.Fprintf(out, "  (%s)", v.Description)
		}
		fmt.Fprintln(out)
	}
}
