package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	client "github.com/localitas/localitas-go"
)

// The integration cluster's seeded token of alice@test.local, an admin
// (core seeds/005_integ_api_token.sql), and bob's user ID.
const (
	integToken = "lt_integ_a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7d8e9f0a1b2"
	bobID      = "01KCN0000000000000000000B2"
)

func integNodeURL(t *testing.T, n int) string {
	t.Helper()
	name := fmt.Sprintf("INTEG_NODE%d_URL", n)
	u := os.Getenv(name)
	if u == "" {
		t.Fatalf("%s is not set: run the suite through core's make test-localitas-go", name)
	}
	return u
}

// files copy copies a file written through the other node; files quota
// reads the caller's, and an admin sets and reads another's; a quota that
// is no number is refused before anything is sent, and a wrong count of
// arguments is usage.
func TestFilesCommand_CopyAndQuota(t *testing.T) {
	ctx := context.Background()
	req, _ := http.NewRequest("POST", integNodeURL(t, 1)+"/apps/filesystem/api/nodes?"+url.Values{"name": {fmt.Sprintf("cli-copy-%d.txt", time.Now().UnixNano())}, "parent_id": {"root"}}.Encode(), strings.NewReader("cli bytes"))
	req.Header.Set("Authorization", "Bearer "+integToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var src client.FileNode
	json.NewDecoder(resp.Body).Decode(&src)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	c := client.New(integNodeURL(t, 2)).WithToken(integToken)

	var out bytes.Buffer
	if err := filesCommand(ctx, c, []string{"copy", src.ID, "root", src.Name + ".copy"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "Copied to ") || !strings.Contains(out.String(), "("+src.Name+".copy, 9 bytes)") {
		t.Fatalf("copy printed %q", out.String())
	}

	out.Reset()
	if err := filesCommand(ctx, c, []string{"quota"}, &out); err != nil || !strings.HasPrefix(out.String(), "Used: ") {
		t.Fatalf("quota printed %q, %v", out.String(), err)
	}
	t.Cleanup(func() { _, _ = c.SetUserQuota(context.Background(), bobID, nil) })
	out.Reset()
	if err := filesCommand(ctx, c, []string{"quota", bobID, "set", "1073741824"}, &out); err != nil || !strings.Contains(out.String(), "Quota: 1073741824 bytes\n") {
		t.Fatalf("quota set printed %q, %v", out.String(), err)
	}
	out.Reset()
	if err := filesCommand(ctx, c, []string{"quota", bobID, "set", "unlimited"}, &out); err != nil || !strings.Contains(out.String(), "Quota: unlimited\n") {
		t.Fatalf("quota set unlimited printed %q, %v", out.String(), err)
	}
	out.Reset()
	if err := filesCommand(ctx, c, []string{"quota", bobID, "set", "default"}, &out); err != nil || !strings.Contains(out.String(), "(the default)") {
		t.Fatalf("quota set default printed %q, %v", out.String(), err)
	}
	out.Reset()
	if err := filesCommand(ctx, c, []string{"quota", bobID}, &out); err != nil || !strings.Contains(out.String(), "(the default)") {
		t.Fatalf("quota of bob printed %q, %v", out.String(), err)
	}

	if err := filesCommand(ctx, c, []string{"quota", bobID, "set", "lots"}, &out); err == nil || !strings.Contains(err.Error(), "lots") {
		t.Fatalf("quota set lots = %v, want refused naming it", err)
	}
	if err := filesCommand(ctx, c, []string{"copy", src.ID}, &out); !errors.Is(err, errFilesUsage) {
		t.Fatalf("copy with one argument = %v, want usage", err)
	}
}

// files upload uploads a file through node 2, read back through node 1; a
// taken name fails unless --rename, which names it apart.
func TestFilesCommand_Upload(t *testing.T) {
	ctx := context.Background()
	c := client.New(integNodeURL(t, 2)).WithToken(integToken)
	name := fmt.Sprintf("cli-upload-%d.txt", time.Now().UnixNano())
	file := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(file, []byte("uploaded by the cli"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := filesCommand(ctx, c, []string{"upload", file, "root", name}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "Uploaded ") || !strings.Contains(out.String(), "("+name+", 19 bytes)") {
		t.Fatalf("upload printed %q", out.String())
	}
	id := strings.Fields(strings.TrimPrefix(out.String(), "Uploaded "))[0]
	req, _ := http.NewRequest("GET", integNodeURL(t, 1)+"/apps/filesystem/api/nodes/"+id+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+integToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "uploaded by the cli" {
		t.Fatalf("read through node 1: %d %q", resp.StatusCode, b)
	}
	if err := filesCommand(ctx, c, []string{"upload", file, "root", name}, &out); err == nil {
		t.Fatal("an upload onto a taken name succeeded")
	}
	out.Reset()
	if err := filesCommand(ctx, c, []string{"upload", file, "root", name, "--rename"}, &out); err != nil || strings.Contains(out.String(), "("+name+",") {
		t.Fatalf("upload --rename printed %q, %v", out.String(), err)
	}
	if err := filesCommand(ctx, c, []string{"upload", file}, &out); !errors.Is(err, errFilesUsage) {
		t.Fatalf("upload with one argument = %v, want usage", err)
	}
}
