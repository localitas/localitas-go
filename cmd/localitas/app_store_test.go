package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testCompose = "services:\n  web:\n    image: ghcr.io/acme/weather:1\n"

func composeFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(path, []byte(testCompose), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstallRequest_CarriesEveryFlag(t *testing.T) {
	install, start, err := installRequest([]string{
		"--name", "weather", "--port", "9301", "--compose", composeFile(t),
		"--display-name", "Weather", "--icon", "cloud", "--node", "node-a", "--node", "node-b", "--auto-start", "--start",
	}, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if install.Name != "weather" || install.Port != 9301 || install.ComposeYAML != testCompose ||
		install.DisplayName != "Weather" || install.Icon != "cloud" || !install.AutoStart || !start ||
		!reflect.DeepEqual(install.NodeAssignments, []string{"node-a", "node-b"}) {
		t.Fatalf("the install asked for is %+v (start: %v)", install, start)
	}
}

func TestInstallRequest_CarriesTheIDToInstallUnder(t *testing.T) {
	install, _, err := installRequest([]string{"--name", "weather", "--port", "9301", "--compose", composeFile(t), "--id", "app_29ffb70f72a6bde9eaf3b1b8f12cfd2f"}, strings.NewReader(""))
	if err != nil || install.ID != "app_29ffb70f72a6bde9eaf3b1b8f12cfd2f" {
		t.Fatalf("the install asked for is %+v (%v), want it under the ID given", install, err)
	}
	if install, _, err := installRequest([]string{"--name", "weather", "--port", "9301", "--compose", composeFile(t)}, strings.NewReader("")); err != nil || install.ID != "" {
		t.Fatalf("with no --id the install asks for %q (%v), want none", install.ID, err)
	}
}

func TestInstallRequest_ReadsTheComposeFileFromStdin(t *testing.T) {
	install, start, err := installRequest([]string{"--name", "weather", "--port", "9301", "--compose", "-"}, strings.NewReader(testCompose))
	if err != nil {
		t.Fatal(err)
	}
	if install.ComposeYAML != testCompose || start || install.AutoStart || len(install.NodeAssignments) != 0 {
		t.Fatalf("the install asked for is %+v (start: %v)", install, start)
	}
}

func TestInstallRequest_RefusesWhatCannotBeInstalled(t *testing.T) {
	compose := composeFile(t)
	empty := filepath.Join(t.TempDir(), "empty.yaml")
	if err := os.WriteFile(empty, []byte("  \n"), 0644); err != nil {
		t.Fatal(err)
	}
	for why, args := range map[string][]string{
		"no name":                {"--port", "9301", "--compose", compose},
		"no port":                {"--name", "weather", "--compose", compose},
		"no compose file":        {"--name", "weather", "--port", "9301"},
		"a port that is no port": {"--name", "weather", "--port", "http", "--compose", compose},
		"a flag it has not":      {"--name", "weather", "--port", "9301", "--compose", compose, "--force"},
		"a stray word":           {"--name", "weather", "--port", "9301", "--compose", compose, "now"},
		"a missing compose file": {"--name", "weather", "--port", "9301", "--compose", filepath.Join(t.TempDir(), "none.yaml")},
		"an empty compose file":  {"--name", "weather", "--port", "9301", "--compose", empty},
		"an empty node":          {"--name", "weather", "--port", "9301", "--compose", compose, "--node", ""},
	} {
		if install, _, err := installRequest(args, strings.NewReader("")); err == nil {
			t.Errorf("%s: accepted as %+v", why, install)
		}
	}
}

func TestChangeRequest_ChangesOnlyWhatWasGiven(t *testing.T) {
	ref, change, err := changeRequest([]string{"weather", "--port", "9302"}, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if ref != "weather" || change.Port == nil || *change.Port != 9302 {
		t.Fatalf("the change is %q %+v", ref, change)
	}
	if change.ComposeYAML != nil || change.DisplayName != nil || change.Icon != nil || change.NodeAssignments != nil || change.AutoStart != nil {
		t.Fatalf("the change touches what was not given: %+v", change)
	}
}

func TestChangeRequest_CarriesEveryFlag(t *testing.T) {
	_, change, err := changeRequest([]string{
		"weather", "--compose", "-", "--port", "9302", "--display-name", "", "--icon", "sun", "--node", "node-b", "--auto-start=false",
	}, strings.NewReader(testCompose))
	if err != nil {
		t.Fatal(err)
	}
	if change.ComposeYAML == nil || *change.ComposeYAML != testCompose || *change.Port != 9302 ||
		change.DisplayName == nil || *change.DisplayName != "" || *change.Icon != "sun" ||
		change.NodeAssignments == nil || !reflect.DeepEqual(*change.NodeAssignments, []string{"node-b"}) ||
		change.AutoStart == nil || *change.AutoStart {
		t.Fatalf("the change is %+v", change)
	}
}

func TestChangeRequest_NoNodesClearsTheNodes(t *testing.T) {
	_, change, err := changeRequest([]string{"weather", "--no-nodes"}, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if change.NodeAssignments == nil || len(*change.NodeAssignments) != 0 {
		t.Fatalf("the nodes asked for are %v, want an empty list", change.NodeAssignments)
	}
}

func TestChangeRequest_RefusesWhatChangesNothingOrCannotBe(t *testing.T) {
	for why, args := range map[string][]string{
		"no app":                 {"--port", "9302"},
		"nothing to change":      {"weather"},
		"nodes and no nodes":     {"weather", "--node", "node-a", "--no-nodes"},
		"a flag it has not":      {"weather", "--name", "other"},
		"a stray word":           {"weather", "--port", "9302", "now"},
		"a missing compose file": {"weather", "--compose", filepath.Join(t.TempDir(), "none.yaml")},
	} {
		if ref, change, err := changeRequest(args, strings.NewReader("")); err == nil {
			t.Errorf("%s: accepted as %q %+v", why, ref, change)
		}
	}
}

func TestGiveNameRequest_NamesTheNameTheImageAndThePreview(t *testing.T) {
	name, image, preview, err := giveNameRequest([]string{"weather", "--image", "ghcr.io/acme/weather:2", "--preview"})
	if err != nil || name != "weather" || image != "ghcr.io/acme/weather:2" || !preview {
		t.Fatalf("got %q %q preview=%v (%v)", name, image, preview, err)
	}
	if _, _, preview, err := giveNameRequest([]string{"weather", "--image", "weather:dev"}); err != nil || preview {
		t.Fatalf("without --preview: preview=%v (%v)", preview, err)
	}
}

func TestGiveNameRequest_RefusesWhatNamesNoMove(t *testing.T) {
	for why, args := range map[string][]string{
		"no name":           {"--image", "ghcr.io/acme/weather:2"},
		"no image":          {"weather"},
		"an empty image":    {"weather", "--image", ""},
		"a flag it has not": {"weather", "--image", "x", "--force"},
		"a stray word":      {"weather", "--image", "x", "now"},
		"nothing":           {},
	} {
		if name, image, _, err := giveNameRequest(args); err == nil {
			t.Errorf("%s: accepted as %q %q", why, name, image)
		}
	}
}

func TestRenameRequest_NamesTheAppItsNewNameAndThePreview(t *testing.T) {
	name, newName, preview, err := renameRequest([]string{"weather", "localitas.weather", "--preview"})
	if err != nil || name != "weather" || newName != "localitas.weather" || !preview {
		t.Fatalf("got %q %q preview=%v (%v)", name, newName, preview, err)
	}
	if _, _, preview, err := renameRequest([]string{"weather", "forecast"}); err != nil || preview {
		t.Fatalf("without --preview: preview=%v (%v)", preview, err)
	}
}

func TestRenameRequest_RefusesWhatNamesNoRename(t *testing.T) {
	for why, args := range map[string][]string{
		"no new name":       {"weather"},
		"a stray word":      {"weather", "forecast", "now"},
		"a flag it has not": {"weather", "--force"},
		"nothing":           {},
	} {
		if name, newName, _, err := renameRequest(args); !errors.Is(err, errAppStoreUsage) {
			t.Errorf("%s: accepted as %q %q", why, name, newName)
		}
	}
}

func TestAppStoreCommand_AnUnknownSubcommandIsAUsageError(t *testing.T) {
	for _, args := range [][]string{nil, {"launch"}, {"show"}, {"start", "a", "b"}} {
		if err := appStoreCommand(t.Context(), nil, args, strings.NewReader(""), os.Stdout); !errors.Is(err, errAppStoreUsage) {
			t.Errorf("%v: %v, want the usage", args, err)
		}
	}
}
