package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// integSystemToken is the integration nodes' own token
// (core.auth.api_token in core's config-integration.yaml): core's own
// calls, which name the app whose area they act in, as an app run on the
// node with localitas run does.
const integSystemToken = "lt_integsys_529a41042a5a57a7e0c8f39734077565a4c58aa9943766210ebbc20cc11fe8a6"

// An app's own area is reached by the app's ID: a file stored through one
// node is read a range at a time through the other, stated, and removed to
// the area's trash, after which it is not there; a taken name is stored
// apart.
func TestAppFiles_StoresReadsAndRemovesInTheAppsOwnArea(t *testing.T) {
	ctx := context.Background()
	appID := fmt.Sprintf("app_sdkgo%023d", time.Now().UnixNano())
	t.Setenv(AppIDVar, appID)
	writer := New(integNodeURL(t, 1)).WithToken(integSystemToken).AppFiles()
	reader := New(integNodeURL(t, 2)).WithToken(integSystemToken).AppFiles()
	body := []byte("PMTiles\x03 the bytes of a region")

	n, err := writer.Create(ctx, "Maps", "region.pmtiles", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("store a file in the app's area: %v", err)
	}
	if n.OwnerID != "app:"+appID || n.Path != "Maps/region.pmtiles" || n.Size != int64(len(body)) {
		t.Fatalf("the stored file is %+v, want Maps/region.pmtiles of app:%s", n, appID)
	}
	again, err := writer.Create(ctx, "Maps", "region.pmtiles", bytes.NewReader(body))
	if err != nil || again.Name != "region (2).pmtiles" {
		t.Fatalf("a taken name is stored apart: %+v, %v", again, err)
	}

	var got bytes.Buffer
	if w, err := reader.ReadRange(ctx, n.ID, 3, 5, &got); err != nil || w != 5 || got.String() != string(body[3:8]) {
		t.Fatalf("read bytes 3-7 through the other node: %d %q, %v; want %q", w, got.String(), err, body[3:8])
	}
	if _, err := reader.ReadRange(ctx, n.ID, 0, 0, &got); err == nil {
		t.Fatal("a range of no bytes is read")
	}
	if s, err := reader.Stat(ctx, n.ID); err != nil || s.ID != n.ID || s.Hash == "" {
		t.Fatalf("stat the file through the other node: %+v, %v", s, err)
	}

	for _, id := range []string{n.ID, again.ID} {
		if err := writer.Remove(ctx, id); err != nil {
			t.Fatalf("remove %s to the area's trash: %v", id, err)
		}
	}
	var apiErr *APIError
	if _, err := reader.Stat(ctx, n.ID); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("a removed file is still there: %v", err)
	}
	if _, err := reader.ReadRange(ctx, n.ID, 0, 4, &got); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("a removed file's bytes are still read: %v", err)
	}
}

// An app that knows no ID of its own has no area: every call says so, and
// asks core nothing.
func TestAppFiles_AnAppWithNoIDHasNoArea(t *testing.T) {
	t.Setenv(AppIDVar, "")
	f := New("http://localhost:1").WithToken(integSystemToken).AppFiles()
	ctx := context.Background()
	if _, err := f.Create(ctx, "Maps", "a.bin", strings.NewReader("x")); !errors.Is(err, ErrNoAppID) {
		t.Errorf("create: %v, want ErrNoAppID", err)
	}
	if _, err := f.Stat(ctx, "x"); !errors.Is(err, ErrNoAppID) {
		t.Errorf("stat: %v, want ErrNoAppID", err)
	}
	if err := f.Remove(ctx, "x"); !errors.Is(err, ErrNoAppID) {
		t.Errorf("remove: %v, want ErrNoAppID", err)
	}
	if _, err := f.ReadRange(ctx, "x", 0, 1, &bytes.Buffer{}); !errors.Is(err, ErrNoAppID) {
		t.Errorf("read: %v, want ErrNoAppID", err)
	}
}
