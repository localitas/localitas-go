package client

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ----- Resumable uploads -----------------------------------------------------

// tusVersion is the tus protocol core's resumable uploads speak.
const tusVersion = "1.0.0"

// UploadOptions shape UploadFile. The zero value fails on a taken name,
// sends 8 MiB a request, and tries each part again 5 times.
type UploadOptions struct {
	// Conflict is what a taken name does: "fail" (the default, a 409),
	// "rename" ("name (2).ext") or "replace" (the file there gets the
	// bytes and keeps its ID).
	Conflict string
	// ChunkBytes is how much one request sends; 8 MiB by default.
	ChunkBytes int64
	// Retries is how many times a part that failed is sent again from
	// where core says the upload is; 5 by default.
	Retries int
}

func (o UploadOptions) chunk() int64 {
	if o.ChunkBytes > 0 {
		return o.ChunkBytes
	}
	return 8 << 20
}

func (o UploadOptions) retries() int {
	if o.Retries > 0 {
		return o.Retries
	}
	return 5
}

// UploadFile uploads size bytes read from r into folder parentID ("root"
// for the root) as name, as a resumable upload (tus 1.0,
// /apps/filesystem/api/uploads): a part at a time, and after a part that
// failed (a dropped connection, a node restarting) from where core says the
// upload is, so nothing sent twice and nothing lost. It returns the file.
// Refusals come as an *APIError: 413 past core.apps.filesystem.upload.max_bytes,
// 507 past the owner's quota or a full disk (at the start, or at the end
// when another upload took the room meanwhile), 409 a taken name, 404 a
// folder the caller cannot see, or an upload whose node is gone.
func (c *Client) UploadFile(ctx context.Context, parentID, name string, r io.ReaderAt, size int64, opts UploadOptions) (*FileNode, error) {
	if c == nil {
		return nil, errors.New("localitas client is nil: upload " + name)
	}
	meta := []string{"parent_id " + b64(parentID), "name " + b64(name)}
	if opts.Conflict != "" {
		meta = append(meta, "conflict "+b64(opts.Conflict))
	}
	resp, err := c.tus(ctx, http.MethodPost, "/apps/filesystem/api/uploads", nil, 0,
		"Upload-Length", strconv.FormatInt(size, 10), "Upload-Metadata", strings.Join(meta, ","))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusCreated {
		return nil, apiErrorOf(resp, http.MethodPost, "/apps/filesystem/api/uploads")
	}
	resp.Body.Close()
	at := resp.Header.Get("Location")
	if !strings.HasPrefix(at, "/apps/filesystem/api/uploads/") {
		return nil, fmt.Errorf("upload %s: core named the upload %q", name, at)
	}
	var offset int64
	failed := 0
	for {
		end := min(offset+opts.chunk(), size)
		resp, err := c.tus(ctx, http.MethodPatch, at, io.NewSectionReader(r, offset, end-offset), end-offset,
			"Content-Type", "application/offset+octet-stream", "Upload-Offset", strconv.FormatInt(offset, 10))
		if err == nil && resp.StatusCode == http.StatusNoContent {
			resp.Body.Close()
			offset, err = strconv.ParseInt(resp.Header.Get("Upload-Offset"), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("upload %s: Upload-Offset %q", name, resp.Header.Get("Upload-Offset"))
			}
			failed = 0
			if offset >= size {
				var n FileNode
				if err := c.do(ctx, http.MethodGet, "/apps/filesystem/api/nodes/"+url.PathEscape(resp.Header.Get("Localitas-Node-Id")), nil, &n); err != nil {
					return nil, err
				}
				return &n, nil
			}
			continue
		}
		if err == nil {
			// A refusal (not a conflict of offsets, not core failing) is the
			// upload's answer; the upload is gone with it at its end.
			if resp.StatusCode != http.StatusConflict && resp.StatusCode < 500 {
				return nil, apiErrorOf(resp, http.MethodPatch, at)
			}
			resp.Body.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		failed++
		if failed > opts.retries() {
			if err != nil {
				return nil, fmt.Errorf("upload %s: %w", name, err)
			}
			return nil, fmt.Errorf("upload %s: core answered %d %d times", name, resp.StatusCode, failed)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(failed) * 500 * time.Millisecond):
		}
		head, err := c.tus(ctx, http.MethodHead, at, nil, 0)
		if err != nil {
			continue
		}
		head.Body.Close()
		if head.StatusCode != http.StatusOK {
			return nil, &APIError{Method: http.MethodHead, Path: at, StatusCode: head.StatusCode, Body: "the upload is gone; start it again"}
		}
		if offset, err = strconv.ParseInt(head.Header.Get("Upload-Offset"), 10, 64); err != nil {
			return nil, fmt.Errorf("upload %s: Upload-Offset %q", name, head.Header.Get("Upload-Offset"))
		}
	}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// tus makes one tus request of the upload at path, with headers in pairs;
// the caller closes the answer's body.
func (c *Client) tus(ctx context.Context, method, path string, body io.Reader, length int64, headers ...string) (*http.Response, error) {
	target, err := c.urlFor(method, path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = length
	}
	if token := c.bearer(ctx); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Tus-Resumable", tusVersion)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return c.http.Do(req)
}

// apiErrorOf is resp, a refusal, as an *APIError; it closes resp's body.
func apiErrorOf(resp *http.Response, method, path string) error {
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return &APIError{Method: method, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(b))}
}
