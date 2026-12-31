package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// AppFiles is this app's own area of the cluster's managed files: the tree
// core keeps for the app under its ID (owner app:<its ID>), replicated as
// every managed file is. The app reaches it with its own token and no role,
// as it reaches its own databases and caches; no person, admin or other app
// does. When the app is uninstalled its files go to the area's trash. Hold
// a file by its ID: its path only shows where it is.
type AppFiles struct {
	c     *Client
	owner string
}

// ErrNoAppID is the error of every AppFiles call of an app that knows no
// ID of its own.
var ErrNoAppID = errors.New(AppIDVar + " is not set: core sets it for every app it starts; an app's own files are kept under its ID")

// AppFiles is this app's own area of the managed files, named by the ID
// core gave the app (LOCALITAS_APP_ID).
func (c *Client) AppFiles() *AppFiles {
	f := &AppFiles{c: c}
	if id := ownAppID(); id != "" {
		f.owner = "app:" + id
	}
	return f
}

// path is the node route rest with the area named, and q's values.
func (f *AppFiles) path(rest string, q url.Values) (string, error) {
	if f.owner == "" {
		return "", ErrNoAppID
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("owner_id", f.owner)
	return "/apps/filesystem/api/nodes" + rest + "?" + q.Encode(), nil
}

// Create stores body as a new file named name in the area's folder folder,
// a path made as needed ("" for the area's top), under a free variant of
// the name where it is taken ("name (2).ext"), and returns its node.
func (f *AppFiles) Create(ctx context.Context, folder, name string, body io.Reader) (*FileNode, error) {
	q := url.Values{"name": {name}, "conflict": {"rename"}}
	if folder != "" {
		q.Set("folder", folder)
	}
	p, err := f.path("", q)
	if err != nil {
		return nil, err
	}
	var out FileNode
	if err := f.c.send(ctx, http.MethodPost, p, "application/octet-stream", body, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, fmt.Errorf("core stored %s but named no file ID", name)
	}
	return &out, nil
}

// Stat is the area's file or folder id.
func (f *AppFiles) Stat(ctx context.Context, id string) (*FileNode, error) {
	p, err := f.path("/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	var out FileNode
	if err := f.c.do(ctx, http.MethodGet, p, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Remove moves the area's file or folder id to the area's trash.
func (f *AppFiles) Remove(ctx context.Context, id string) error {
	p, err := f.path("/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	return f.c.do(ctx, http.MethodDelete, p, nil, nil)
}

// ReadRange writes the n bytes of the area's file id from offset off to w,
// read from whichever node holds them, and returns how many it wrote.
// Core's answer must be those bytes (206 from off): the whole file, or
// bytes from elsewhere, is an error, never bytes at the wrong place.
func (f *AppFiles) ReadRange(ctx context.Context, id string, off, n int64, w io.Writer) (int64, error) {
	if off < 0 || n <= 0 {
		return 0, fmt.Errorf("a range of %d bytes from %d is no range", n, off)
	}
	p, err := f.path("/"+url.PathEscape(id)+"/content", nil)
	if err != nil {
		return 0, err
	}
	if f.c == nil {
		return 0, fmt.Errorf("localitas client is nil: GET %s", p)
	}
	target, err := f.c.urlFor(http.MethodGet, p)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	if token := f.c.bearer(ctx); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+n-1))
	resp, err := f.c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, &APIError{Method: http.MethodGet, Path: p, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	if start, ok := rangeStart(resp.Header.Get("Content-Range")); resp.StatusCode != http.StatusPartialContent || !ok || start != off {
		return 0, fmt.Errorf("asked core for bytes %d-%d of %s, it answered %d %q", off, off+n-1, id, resp.StatusCode, resp.Header.Get("Content-Range"))
	}
	return io.Copy(w, io.LimitReader(resp.Body, n))
}

// rangeStart is the first byte a Content-Range header ("bytes 10-19/100")
// names.
func rangeStart(header string) (int64, bool) {
	spec, ok := strings.CutPrefix(header, "bytes ")
	if !ok {
		return 0, false
	}
	first, _, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(first, 10, 64)
	return v, err == nil
}
