package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	client "github.com/localitas/localitas-go"
)

const appStoreUsage = `Usage: localitas app-store <subcommand>

  list                       The installed apps
  status                     Whether each app's instance on each node takes requests, and why not
  show <app>                 One app, with its compose file
  install --name <name> --port <port> --compose <file> [--id <app id>]
          [--display-name <text>] [--icon <text>] [--node <id>]... [--auto-start] [--start] [--preview]
                             Install an app; --id installs it under that internal ID (default: core
                             makes one); --start also starts it on this node;
                             --preview shows every check core makes and installs nothing
  update <app> [--compose <file>] [--port <port>] [--display-name <text>] [--icon <text>]
          [--node <id>]... [--no-nodes] [--auto-start=true|false]
                             Change an installed app
  start <app>                Start an app on this node
  stop <app>                 Stop an app on this node
  remove <app>               Stop an app and remove it from the store
  ports                      The ports installed apps hold
  nodes                      The machines an app can run on
  names                      The names apps hold, who holds each, and each time one was given away
  give-name <name> --image <image> [--preview]
                             Give a name, whose app is gone from the cluster, to the app run
                             from <image>; --preview shows the checks and gives nothing
  rename <name> <new-name> [--preview]
                             Rename an app; it keeps its ID, and its old name stays its own,
                             disabled. An installed app is started again under its new name;
                             --preview shows the checks and renames nothing

<app> is an app's name or its ID. --compose - reads the file from stdin.
`

var errAppStoreUsage = errors.New("usage")

type nodeList []string

func (n *nodeList) String() string { return strings.Join(*n, ",") }

func (n *nodeList) Set(v string) error {
	if v == "" {
		return errors.New("a node ID is required")
	}
	*n = append(*n, v)
	return nil
}

// appStoreCommand runs `localitas app-store <subcommand>` through the App
// Store's API, the one its page uses.
func appStoreCommand(ctx context.Context, c *client.Client, args []string, in io.Reader, out io.Writer) error {
	if len(args) < 1 {
		return errAppStoreUsage
	}
	rest := args[1:]
	switch args[0] {
	case "list":
		return appStoreList(ctx, c, out)
	case "status":
		return appStoreStatus(ctx, c, out)
	case "show":
		return appStoreOne(ctx, c, rest, func(app *client.AppStoreApp) error { return printAppStoreApp(out, app, true) })
	case "install":
		return appStoreInstall(ctx, c, rest, in, out)
	case "update":
		return appStoreUpdate(ctx, c, rest, in, out)
	case "start":
		return appStoreAct(ctx, c, rest, out, c.StartAppStoreApp)
	case "stop":
		return appStoreAct(ctx, c, rest, out, c.StopAppStoreApp)
	case "remove":
		return appStoreAct(ctx, c, rest, out, c.RemoveAppStoreApp)
	case "ports":
		return appStorePorts(ctx, c, out)
	case "nodes":
		return appStoreNodes(ctx, c, out)
	case "names":
		return appStoreNames(ctx, c, out)
	case "give-name":
		return appStoreGiveName(ctx, c, rest, out)
	case "rename":
		return appStoreRename(ctx, c, rest, out)
	}
	return errAppStoreUsage
}

func appStoreFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("app-store "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// findAppStoreApp is the installed app named, or with the ID, ref.
func findAppStoreApp(ctx context.Context, c *client.Client, ref string) (*client.AppStoreApp, error) {
	apps, err := c.AppStoreApps(ctx)
	if err != nil {
		return nil, err
	}
	for i := range apps {
		if apps[i].Name == ref || apps[i].ID == ref {
			return &apps[i], nil
		}
	}
	return nil, fmt.Errorf("no installed app is named %q or has that ID", ref)
}

func appStoreOne(ctx context.Context, c *client.Client, args []string, then func(*client.AppStoreApp) error) error {
	if len(args) != 1 {
		return errAppStoreUsage
	}
	app, err := findAppStoreApp(ctx, c, args[0])
	if err != nil {
		return err
	}
	return then(app)
}

func appStoreList(ctx context.Context, c *client.Client, out io.Writer) error {
	apps, err := c.AppStoreApps(ctx)
	if err != nil {
		return err
	}
	if len(apps) == 0 {
		fmt.Fprintln(out, "No apps are installed.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATUS\tPORT\tNODES\tID")
	for _, app := range apps {
		nodes := strings.Join(app.NodeAssignments, ",")
		if nodes == "" {
			nodes = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", app.Name, app.Status, app.Port, nodes, app.ID)
	}
	return w.Flush()
}

// appStoreStatus prints each node's instance of each app: ready (it takes
// requests) or not, since when, and why not; then each node that did not
// answer.
func appStoreStatus(ctx context.Context, c *client.Client, out io.Writer) error {
	s, err := c.Supervision(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "APP\tNODE\tSTATE\tSINCE\tREASON")
	rows := 0
	var silent []string
	for _, node := range s.Nodes {
		if node.Error != "" {
			silent = append(silent, node.NodeID+": "+node.Error)
			continue
		}
		for _, in := range node.Instances {
			state, reason := "ready", "-"
			if !in.Ready {
				state, reason = "not ready", in.Reason
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", in.App, in.NodeID, state, in.Since.Local().Format(time.DateTime), reason)
			rows++
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if rows == 0 {
		fmt.Fprintln(out, "No app instances.")
	}
	for _, s := range silent {
		fmt.Fprintln(out, "Node not answering: "+s)
	}
	return nil
}

func printAppStoreApp(out io.Writer, app *client.AppStoreApp, withCompose bool) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "Name\t%s\n", app.Name)
	fmt.Fprintf(w, "ID\t%s\n", app.ID)
	if app.DisplayName != "" {
		fmt.Fprintf(w, "Display name\t%s\n", app.DisplayName)
	}
	fmt.Fprintf(w, "Status\t%s\n", app.Status)
	fmt.Fprintf(w, "Port\t%d\n", app.Port)
	nodes := strings.Join(app.NodeAssignments, ", ")
	if nodes == "" {
		nodes = "-"
	}
	fmt.Fprintf(w, "Nodes\t%s\n", nodes)
	fmt.Fprintf(w, "Starts with core\t%t\n", app.AutoStart)
	if err := w.Flush(); err != nil {
		return err
	}
	if withCompose {
		fmt.Fprintf(out, "\n%s\n", strings.TrimRight(app.ComposeYAML, "\n"))
	}
	return nil
}

// readCompose reads a compose file: path, or stdin for "-".
func readCompose(path string, in io.Reader) (string, error) {
	var body []byte
	var err error
	if path == "-" {
		body, err = io.ReadAll(in)
	} else {
		body, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read the compose file: %w", err)
	}
	if strings.TrimSpace(string(body)) == "" {
		return "", errors.New("the compose file is empty")
	}
	return string(body), nil
}

// installRequest is the app `app-store install` was asked to install, and
// whether to start it after.
func installRequest(args []string, in io.Reader) (client.AppStoreInstall, bool, error) {
	var install client.AppStoreInstall
	var compose string
	var nodes nodeList
	var start bool
	fs := appStoreFlags("install")
	fs.StringVar(&install.Name, "name", "", "")
	fs.StringVar(&install.ID, "id", "", "")
	fs.IntVar(&install.Port, "port", 0, "")
	fs.StringVar(&compose, "compose", "", "")
	fs.StringVar(&install.DisplayName, "display-name", "", "")
	fs.StringVar(&install.Icon, "icon", "", "")
	fs.Var(&nodes, "node", "")
	fs.BoolVar(&install.AutoStart, "auto-start", false, "")
	fs.BoolVar(&start, "start", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return install, false, errAppStoreUsage
	}
	if install.Name == "" || install.Port == 0 || compose == "" {
		return install, false, errors.New("install needs --name, --port and --compose")
	}
	body, err := readCompose(compose, in)
	if err != nil {
		return install, false, err
	}
	install.ComposeYAML, install.NodeAssignments = body, nodes
	return install, start, nil
}

// withoutPreview is args without --preview, and whether it was there.
func withoutPreview(args []string) ([]string, bool) {
	rest := make([]string, 0, len(args))
	preview := false
	for _, arg := range args {
		if arg == "--preview" || arg == "-preview" {
			preview = true
			continue
		}
		rest = append(rest, arg)
	}
	return rest, preview
}

// printAppStoreReport prints each check core made, and what it found.
func printAppStoreReport(out io.Writer, report *client.AppStoreReport) {
	for _, check := range report.Checks {
		mark := "ok     "
		if !check.OK {
			mark = "REFUSED"
		}
		fmt.Fprintf(out, "%s  %s\n", mark, check.Says)
	}
}

// errAppStoreRefused is a command core refused because a check failed:
// what failed was printed.
var errAppStoreRefused = errors.New("core refused it: nothing was changed")

// refusalOr prints the checks behind err when core refused for one, and
// answers errAppStoreRefused; any other error is answered as it is.
func refusalOr(out io.Writer, err error) error {
	report := client.AppStoreRefusal(err)
	if report == nil {
		return err
	}
	printAppStoreReport(out, report)
	return fmt.Errorf("%w: %s", errAppStoreRefused, report.Refusal)
}

func appStoreInstall(ctx context.Context, c *client.Client, args []string, in io.Reader, out io.Writer) error {
	args, preview := withoutPreview(args)
	install, start, err := installRequest(args, in)
	if err != nil {
		return err
	}
	if preview {
		if start {
			return errors.New("--preview installs and starts nothing: leave --start out")
		}
		report, err := c.PreviewAppStoreInstall(ctx, install)
		if err != nil {
			return err
		}
		printAppStoreReport(out, report)
		if !report.OK {
			return fmt.Errorf("%w: %s", errAppStoreRefused, report.Refusal)
		}
		fmt.Fprintf(out, "%s would be installed. Nothing was changed.\n", install.Name)
		return nil
	}
	app, err := c.InstallAppStoreApp(ctx, install)
	if err != nil {
		return refusalOr(out, err)
	}
	fmt.Fprintf(out, "Installed %s (%s) on port %d.\n", app.Name, app.ID, app.Port)
	if !start {
		return nil
	}
	return printAppStoreAction(ctx, out, app, c.StartAppStoreApp)
}

// changeRequest is the app `app-store update` names and what to change of
// it.
func changeRequest(args []string, in io.Reader) (string, client.AppStoreChange, error) {
	var change client.AppStoreChange
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return "", change, errAppStoreUsage
	}
	var compose, displayName, icon string
	var port int
	var nodes nodeList
	var noNodes, autoStart bool
	fs := appStoreFlags("update")
	fs.StringVar(&compose, "compose", "", "")
	fs.IntVar(&port, "port", 0, "")
	fs.StringVar(&displayName, "display-name", "", "")
	fs.StringVar(&icon, "icon", "", "")
	fs.Var(&nodes, "node", "")
	fs.BoolVar(&noNodes, "no-nodes", false, "")
	fs.BoolVar(&autoStart, "auto-start", false, "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return "", change, errAppStoreUsage
	}
	if noNodes && len(nodes) > 0 {
		return "", change, errors.New("--node and --no-nodes cannot both be given")
	}
	var readErr error
	changed := false
	fs.Visit(func(f *flag.Flag) {
		changed = true
		switch f.Name {
		case "compose":
			var body string
			if body, readErr = readCompose(compose, in); readErr == nil {
				change.ComposeYAML = &body
			}
		case "port":
			change.Port = &port
		case "display-name":
			change.DisplayName = &displayName
		case "icon":
			change.Icon = &icon
		case "node":
			list := []string(nodes)
			change.NodeAssignments = &list
		case "no-nodes":
			change.NodeAssignments = &[]string{}
		case "auto-start":
			change.AutoStart = &autoStart
		}
	})
	if readErr != nil {
		return "", change, readErr
	}
	if !changed {
		return "", change, errors.New("update needs something to change")
	}
	return args[0], change, nil
}

func appStoreUpdate(ctx context.Context, c *client.Client, args []string, in io.Reader, out io.Writer) error {
	ref, change, err := changeRequest(args, in)
	if err != nil {
		return err
	}
	app, err := findAppStoreApp(ctx, c, ref)
	if err != nil {
		return err
	}
	updated, err := c.UpdateAppStoreApp(ctx, app.ID, change)
	if err != nil {
		return refusalOr(out, err)
	}
	fmt.Fprintf(out, "Updated %s.\n", updated.Name)
	return printAppStoreApp(out, updated, false)
}

func appStoreAct(ctx context.Context, c *client.Client, args []string, out io.Writer, act func(context.Context, string) (*client.AppStoreAction, error)) error {
	return appStoreOne(ctx, c, args, func(app *client.AppStoreApp) error {
		return printAppStoreAction(ctx, out, app, act)
	})
}

func printAppStoreAction(ctx context.Context, out io.Writer, app *client.AppStoreApp, act func(context.Context, string) (*client.AppStoreAction, error)) error {
	done, err := act(ctx, app.ID)
	if err != nil {
		return refusalOr(out, err)
	}
	fmt.Fprintf(out, "%s: %s.\n", app.Name, done.Status)
	if text := strings.TrimSpace(done.Output); text != "" {
		fmt.Fprintln(out, text)
	}
	return nil
}

func appStorePorts(ctx context.Context, c *client.Client, out io.Writer) error {
	ports, err := c.AppStorePorts(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PORT\tAPP\tID")
	for _, p := range ports {
		fmt.Fprintf(w, "%d\t%s\t%s\n", p.Port, p.AppName, p.AppID)
	}
	return w.Flush()
}

func appStoreNodes(ctx context.Context, c *client.Client, out io.Writer) error {
	nodes, err := c.AppStoreNodes(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NODE\tHOSTNAME\tADDRESS")
	for _, n := range nodes {
		fmt.Fprintf(w, "%s\t%s\t%s:%d\n", n.NodeID, n.Hostname, n.Address, n.HTTPPort)
	}
	return w.Flush()
}

func describeAppSource(source string, unknown bool) string {
	switch {
	case unknown:
		return "an app from before sources were recorded"
	case source == "":
		return "an app run by hand"
	}
	return source
}

func appStoreNames(ctx context.Context, c *client.Client, out io.Writer) error {
	held, err := c.AppNames(ctx)
	if err != nil {
		return err
	}
	if !held.Kept {
		fmt.Fprintln(out, "The cluster does not keep app names yet: a Mac runs an older build.")
	}
	if len(held.Names) == 0 {
		fmt.Fprintln(out, "No app holds a name.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tHELD BY\tSINCE\tINSTALLED\tGIVEN AWAY\tAPP")
	for _, n := range held.Names {
		id := n.AppID
		if id == "" {
			id = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%t\t%d\t%s\n", n.Name, describeAppSource(n.Source, n.Unknown), n.ClaimedAt.UTC().Format("2006-01-02"), n.Installed, len(n.Moves), id)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, app := range held.Apps {
		if len(app.Names) > 1 {
			names := make([]string, 0, len(app.Names))
			for _, n := range app.Names {
				names = append(names, n.Name+" ("+n.Status+")")
			}
			fmt.Fprintf(out, "%s: its names, newest first: %s\n", app.ID, strings.Join(names, ", "))
		}
		for _, c := range app.Conflicts {
			fmt.Fprintf(out, "%s: refused the name %s on %s: %s\n", app.ID, c.Name, c.At.UTC().Format("2006-01-02 15:04 UTC"), c.Why)
		}
	}
	for _, n := range held.Names {
		for _, m := range n.Moves {
			by := m.By
			if by == "" {
				by = "an admin"
			}
			fmt.Fprintf(out, "%s: given by %s on %s, from %s to %s\n", n.Name, by, m.At.UTC().Format("2006-01-02 15:04 UTC"),
				describeAppSource(m.From, m.FromUnknown), describeAppSource(m.To, false))
		}
	}
	return nil
}

// renameRequest is the app `app-store rename` renames, its new name, and
// whether only to preview it.
func renameRequest(args []string) (name, newName string, preview bool, err error) {
	rest, preview := withoutPreview(args)
	if len(rest) != 2 || strings.HasPrefix(rest[0], "-") || strings.HasPrefix(rest[1], "-") {
		return "", "", false, errAppStoreUsage
	}
	return rest[0], rest[1], preview, nil
}

func appStoreRename(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	name, newName, preview, err := renameRequest(args)
	if err != nil {
		return err
	}
	if preview {
		renamed, err := c.PreviewRenameApp(ctx, name, newName)
		if err != nil {
			return err
		}
		printAppStoreReport(out, &renamed.AppStoreReport)
		if !renamed.OK {
			return fmt.Errorf("%w: %s", errAppStoreRefused, renamed.Refusal)
		}
		fmt.Fprintf(out, "%s would be renamed %s, keeping its ID %s. Nothing was changed.\n", name, newName, renamed.AppID)
		return nil
	}
	renamed, err := c.RenameApp(ctx, name, newName)
	if err != nil {
		return refusalOr(out, err)
	}
	printAppStoreReport(out, &renamed.AppStoreReport)
	fmt.Fprintf(out, "Renamed %s to %s (%s). Its old name stays its own, disabled: localitas app-store names.\n", name, newName, renamed.AppID)
	return nil
}

// giveNameRequest is the name `app-store give-name` gives, the image of
// the app it goes to, and whether only to preview it.
func giveNameRequest(args []string) (name, image string, preview bool, err error) {
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return "", "", false, errAppStoreUsage
	}
	rest, preview := withoutPreview(args[1:])
	fs := appStoreFlags("give-name")
	fs.StringVar(&image, "image", "", "")
	if err := fs.Parse(rest); err != nil || fs.NArg() != 0 {
		return "", "", false, errAppStoreUsage
	}
	if image == "" {
		return "", "", false, errors.New("give-name needs --image: the image of the app the name goes to")
	}
	return args[0], image, preview, nil
}

func appStoreGiveName(ctx context.Context, c *client.Client, args []string, out io.Writer) error {
	name, image, preview, err := giveNameRequest(args)
	if err != nil {
		return err
	}
	if preview {
		given, err := c.PreviewGiveAppName(ctx, name, image)
		if err != nil {
			return err
		}
		printAppStoreReport(out, &given.AppStoreReport)
		if !given.OK {
			return fmt.Errorf("%w: %s", errAppStoreRefused, given.Refusal)
		}
		fmt.Fprintf(out, "%s would be given to the app run from %s. Nothing was changed.\n", name, image)
		return nil
	}
	given, err := c.GiveAppName(ctx, name, image)
	if err != nil {
		return refusalOr(out, err)
	}
	printAppStoreReport(out, &given.AppStoreReport)
	fmt.Fprintf(out, "%s is now the name of the app run from %s. The move is on record: localitas app-store names.\n", name, image)
	return nil
}
