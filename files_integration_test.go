package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

// bobToken is the integration cluster's seeded write token of bob, its
// second test user (core seeds/006_integ_api_token_bob.sql).
const (
	bobToken = "lt_integ_b0b2222222222222222222222222222222222222222222222222222222222222"
	bobID    = "01KCN0000000000000000000B2"
)

func uploadFile(t *testing.T, c *Client, name, content string) FileNode {
	t.Helper()
	var n FileNode
	path := "/apps/filesystem/api/nodes?" + url.Values{"name": {name}, "parent_id": {"root"}}.Encode()
	if err := c.send(context.Background(), "POST", path, "application/octet-stream", strings.NewReader(content), &n); err != nil {
		t.Fatalf("upload %s: %v", name, err)
	}
	return n
}

func nodeContent(t *testing.T, nodeURL, token, id string) string {
	t.Helper()
	req, err := http.NewRequest("GET", nodeURL+"/apps/filesystem/api/nodes/"+url.PathEscape(id)+"/content", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("content of %s: %d %s", id, resp.StatusCode, b)
	}
	return string(b)
}

// A file written through one node is copied through the other: the copy is
// a node of its own with the same bytes, a taken name is refused, and
// Replace puts the copy's bytes into the file there.
func TestCopyNode_ThroughTheOtherNode(t *testing.T) {
	ctx := context.Background()
	writer := New(integNodeURL(t, 1)).WithToken(integToken)
	copier := New(integNodeURL(t, 2)).WithToken(integToken)
	stamp := time.Now().UnixNano()
	src := uploadFile(t, writer, fmt.Sprintf("sdk-go-copy-%d.txt", stamp), "the original bytes")
	other := uploadFile(t, writer, fmt.Sprintf("sdk-go-other-%d.txt", stamp), "other bytes")

	cp, err := copier.CopyNode(ctx, src.ID, CopyTo{ParentID: "root", Name: fmt.Sprintf("sdk-go-copy-%d-2.txt", stamp)})
	if err != nil {
		t.Fatal(err)
	}
	if cp.ID == src.ID || cp.Size != src.Size || cp.Kind != src.Kind {
		t.Fatalf("copy %+v of %+v: want a node of its own, the same size and kind", cp, src)
	}
	if got := nodeContent(t, integNodeURL(t, 1), integToken, cp.ID); got != "the original bytes" {
		t.Fatalf("the copy reads %q through node 1", got)
	}

	var apiErr *APIError
	if _, err := copier.CopyNode(ctx, src.ID, CopyTo{ParentID: "root", Name: other.Name}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("a copy onto a taken name: %v, want 409", err)
	}
	replaced, err := copier.CopyNode(ctx, src.ID, CopyTo{ParentID: "root", Name: other.Name, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if replaced.ID != other.ID {
		t.Fatalf("replace answered node %s, want %s, the file it replaced", replaced.ID, other.ID)
	}
	if got := nodeContent(t, integNodeURL(t, 1), integToken, other.ID); got != "the original bytes" {
		t.Fatalf("the replaced file reads %q", got)
	}
}

// An admin sets a person's quota; the person reads it as their own; a copy
// past it is refused 507; the default is set back with nil.
func TestQuota_SetReadAndRefusedPastIt(t *testing.T) {
	ctx := context.Background()
	admin := New(integNodeURL(t, 1)).WithToken(integToken)
	bob := New(integNodeURL(t, 2)).WithToken(bobToken)
	t.Cleanup(func() { _, _ = admin.SetUserQuota(context.Background(), bobID, nil) })

	before, err := bob.Quota(ctx)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Repeat("q", 4096)
	f := uploadFile(t, bob, fmt.Sprintf("sdk-go-quota-%d.bin", time.Now().UnixNano()), content)
	limit := before.UsedBytes + int64(len(content)) + 1024
	set, err := admin.SetUserQuota(ctx, bobID, &limit)
	if err != nil {
		t.Fatal(err)
	}
	if !set.QuotaSet || set.QuotaBytes != limit || set.UsedBytes < before.UsedBytes+int64(len(content)) {
		t.Fatalf("SetUserQuota = %+v, want quota %d set and the upload counted", set, limit)
	}
	own, err := bob.Quota(ctx)
	if err != nil || *own != *set {
		t.Fatalf("bob's own Quota = %+v, %v; want %+v", own, err, set)
	}
	read, err := admin.UserQuota(ctx, bobID)
	if err != nil || *read != *set {
		t.Fatalf("UserQuota = %+v, %v; want %+v", read, err, set)
	}

	var apiErr *APIError
	if _, err := bob.CopyNode(ctx, f.ID, CopyTo{ParentID: "root", Name: f.Name + ".copy"}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("a copy past the quota: %v, want 507", err)
	}

	back, err := admin.SetUserQuota(ctx, bobID, nil)
	if err != nil || back.QuotaSet {
		t.Fatalf("SetUserQuota(nil) = %+v, %v; want the default", back, err)
	}
}

// flakyReader is a file that fails one read past failAt, as a dropped
// connection fails a part mid-way.
type flakyReader struct {
	b      []byte
	failAt int64
	failed bool
}

func (f *flakyReader) ReadAt(p []byte, off int64) (int, error) {
	if !f.failed && off+int64(len(p)) > f.failAt {
		f.failed = true
		n := copy(p, f.b[off:f.failAt])
		return n, errors.New("the connection dropped")
	}
	if off >= int64(len(f.b)) {
		return 0, io.EOF
	}
	n := copy(p, f.b[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// A 20 MB upload through node 1 whose second part fails mid-way goes on
// from where core says it is and lands whole, read back through node 2; a
// taken name is a 409 unless renamed.
func TestUploadFile_GoesOnAfterAPartFails(t *testing.T) {
	ctx := context.Background()
	c := New(integNodeURL(t, 1)).WithToken(integToken)
	content := []byte(strings.Repeat("resumable upload bytes ", 20<<20/23))
	name := fmt.Sprintf("sdk-go-upload-%d.bin", time.Now().UnixNano())
	r := &flakyReader{b: content, failAt: 12 << 20}
	n, err := c.UploadFile(ctx, "root", name, r, int64(len(content)), UploadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !r.failed || n.Name != name || n.Size != int64(len(content)) {
		t.Fatalf("the upload: failed once %v, node %+v", r.failed, n)
	}
	if got := nodeContent(t, integNodeURL(t, 2), integToken, n.ID); got != string(content) {
		t.Fatalf("read through node 2: %d bytes, want %d", len(got), len(content))
	}
	var apiErr *APIError
	if _, err := c.UploadFile(ctx, "root", name, strings.NewReader("again"), 5, UploadOptions{}); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("an upload onto a taken name: %v, want 409", err)
	}
	renamed, err := c.UploadFile(ctx, "root", name, strings.NewReader("again"), 5, UploadOptions{Conflict: "rename"})
	if err != nil || renamed.ID == n.ID || renamed.Name == name {
		t.Fatalf("a renamed upload: %+v %v", renamed, err)
	}
}

// Items shared together through node 2 are shared with bob, read through
// node 1's Shared with me; a batch naming one item bob owns shares none.
// A nested group's members are listed whole.
func TestShareItems_AllOrNothingAndGroupMembers(t *testing.T) {
	ctx := context.Background()
	alice := New(integNodeURL(t, 2)).WithToken(integToken)
	bob := New(integNodeURL(t, 1)).WithToken(bobToken)
	stamp := time.Now().UnixNano()
	a := uploadFile(t, alice, fmt.Sprintf("sdk-go-share-a-%d.txt", stamp), "a")
	b := uploadFile(t, alice, fmt.Sprintf("sdk-go-share-b-%d.txt", stamp), "b")
	n, err := alice.ShareItems(ctx, ShareRequest{ItemIDs: []string{a.ID, b.ID}, UserID: bobID, Level: "read"})
	if err != nil || n != 2 {
		t.Fatalf("share two items: %d %v", n, err)
	}
	for _, id := range []string{a.ID, b.ID} {
		if got := nodeContent(t, integNodeURL(t, 1), bobToken, id); got == "" {
			t.Fatalf("bob reads nothing of %s", id)
		}
	}
	c := uploadFile(t, alice, fmt.Sprintf("sdk-go-share-c-%d.txt", stamp), "c")
	own := uploadFile(t, bob, fmt.Sprintf("sdk-go-share-bobs-%d.txt", stamp), "bob's")
	var apiErr *APIError
	if _, err := alice.ShareItems(ctx, ShareRequest{ItemIDs: []string{c.ID, own.ID}, UserID: bobID, Level: "read"}); !errors.As(err, &apiErr) || apiErr.StatusCode < 400 || apiErr.StatusCode >= 500 {
		t.Fatalf("a batch with an item alice may not share: %v, want refused", err)
	}
	req, _ := http.NewRequest("GET", integNodeURL(t, 1)+"/apps/filesystem/api/nodes/"+url.PathEscape(c.ID)+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+bobToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("bob reads the item of the refused batch: %d, want 404", resp.StatusCode)
	}

	ids, err := alice.GroupMemberIDs(ctx, "01KCN0000000000000000000V5")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(ids)
	if strings.Join(ids, ",") != "01KCN0000000000000000000A1,01KCN0000000000000000000B2,01KCN0000000000000000000C3" {
		t.Fatalf("the viewers group's members: %v", ids)
	}
}

// Bob adds a file Alice shares with him to his own files through node 1
// and reads it through the link on node 2; once Alice stops sharing it, the
// link is not listed and reads nothing.
func TestAddToMyFiles_AShareInBobsOwnFiles(t *testing.T) {
	ctx := context.Background()
	alice := New(integNodeURL(t, 2)).WithToken(integToken)
	bob := New(integNodeURL(t, 1)).WithToken(bobToken)
	item := uploadFile(t, alice, fmt.Sprintf("sdk-go-add-%d.txt", time.Now().UnixNano()), "shared bytes")
	if _, err := alice.ShareItems(ctx, ShareRequest{ItemIDs: []string{item.ID}, UserID: bobID, Level: "read"}); err != nil {
		t.Fatal(err)
	}
	link, err := bob.AddToMyFiles(ctx, item.ID, "root", "")
	if err != nil {
		t.Fatal(err)
	}
	if link.Kind != "link" || link.LinkTargetID != item.ID || link.TargetKind != "file" || link.Name != item.Name {
		t.Fatalf("the link: %+v", link)
	}
	if got := nodeContent(t, integNodeURL(t, 2), bobToken, link.ID); got != "shared bytes" {
		t.Fatalf("the link reads %q through node 2", got)
	}
	if err := alice.Do(ctx, "DELETE", "/apps/filesystem/ui/nodes/"+url.PathEscape(item.ID)+"/shares?user_id="+bobID, nil, nil); err != nil {
		t.Fatalf("alice stops sharing: %v", err)
	}
	var apiErr *APIError
	if err := bob.Do(ctx, "GET", "/apps/filesystem/api/nodes/"+url.PathEscape(link.ID)+"/content", nil, nil); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("the link once the share ended: %v, want 404", err)
	}
}
