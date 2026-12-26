package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// tusServer is core's upload protocol for one upload, answering 409 "the
// upload is being written" to the first heldPatches PATCHes and heldHeads
// HEADs, as core does while a dropped PATCH still holds the upload, and
// headStatus, when set, to every HEAD.
type tusServer struct {
	mu          sync.Mutex
	got         []byte
	length      int64
	heldPatches int
	heldHeads   int
	headStatus  int
	calls       []string
}

func (s *tusServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, r.Method)
	if r.Method != http.MethodGet && r.Header.Get("Tus-Resumable") != tusVersion {
		http.Error(w, "Tus-Resumable is required", http.StatusPreconditionFailed)
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/apps/filesystem/api/uploads":
		n, err := strconv.ParseInt(r.Header.Get("Upload-Length"), 10, 64)
		if err != nil {
			http.Error(w, "Upload-Length is required", http.StatusBadRequest)
			return
		}
		s.length = n
		w.Header().Set("Location", "/apps/filesystem/api/uploads/u1")
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodHead && r.URL.Path == "/apps/filesystem/api/uploads/u1":
		if s.headStatus != 0 {
			w.WriteHeader(s.headStatus)
			return
		}
		if s.heldHeads > 0 {
			s.heldHeads--
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.Header().Set("Upload-Offset", strconv.Itoa(len(s.got)))
		w.Header().Set("Upload-Length", strconv.FormatInt(s.length, 10))
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPatch && r.URL.Path == "/apps/filesystem/api/uploads/u1":
		body, _ := io.ReadAll(r.Body)
		if s.heldPatches > 0 {
			s.heldPatches--
			http.Error(w, "the upload is held by another request that has not let go; try again", http.StatusConflict)
			return
		}
		if r.Header.Get("Upload-Offset") != strconv.Itoa(len(s.got)) {
			w.Header().Set("Upload-Offset", strconv.Itoa(len(s.got)))
			http.Error(w, "wrong offset", http.StatusConflict)
			return
		}
		s.got = append(s.got, body...)
		w.Header().Set("Upload-Offset", strconv.Itoa(len(s.got)))
		if int64(len(s.got)) == s.length {
			w.Header().Set("Localitas-Node-Id", "n1")
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/apps/filesystem/api/nodes/n1":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(FileNode{ID: "n1", Name: "held.bin", Size: int64(len(s.got))})
	default:
		http.NotFound(w, r)
	}
}

func (s *tusServer) seen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.calls, " ")
}

// A PATCH and then a HEAD answered 409 while the upload is held are tried
// again, the offset read again before the next PATCH, and the upload lands
// whole.
func TestUploadFile_ARequestRefusedWhileTheUploadIsHeldIsTriedAgain(t *testing.T) {
	s := &tusServer{heldPatches: 1, heldHeads: 1}
	srv := httptest.NewServer(s)
	defer srv.Close()
	content := bytes.Repeat([]byte("held upload "), 100)
	n, err := New(srv.URL).UploadFile(context.Background(), "root", "held.bin", bytes.NewReader(content), int64(len(content)), UploadOptions{ChunkBytes: 500})
	if err != nil {
		t.Fatalf("upload: %v (requests %s)", err, s.seen())
	}
	if n.ID != "n1" || !bytes.Equal(s.got, content) {
		t.Fatalf("node %+v, %d bytes landed, want %d", n, len(s.got), len(content))
	}
	if got, want := s.seen(), "POST PATCH HEAD HEAD PATCH PATCH PATCH GET"; got != want {
		t.Fatalf("requests %q, want %q", got, want)
	}
}

// An upload held past every retry fails with core's 409, not as lost.
func TestUploadFile_AnUploadHeldPastTheRetriesFails(t *testing.T) {
	s := &tusServer{heldPatches: 1, headStatus: http.StatusConflict}
	srv := httptest.NewServer(s)
	defer srv.Close()
	_, err := New(srv.URL).UploadFile(context.Background(), "root", "held.bin", strings.NewReader("held"), 4, UploadOptions{Retries: 2})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict || apiErr.Method != http.MethodHead {
		t.Fatalf("an upload held past the retries: %v, want HEAD's 409", err)
	}
	if got, want := s.seen(), "POST PATCH HEAD HEAD"; got != want {
		t.Fatalf("requests %q, want %q", got, want)
	}
}

// An upload core no longer has (404, 410) is lost: it is not tried again.
func TestUploadFile_AnUploadGoneIsNotTriedAgain(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusGone} {
		s := &tusServer{heldPatches: 1, headStatus: status}
		srv := httptest.NewServer(s)
		_, err := New(srv.URL).UploadFile(context.Background(), "root", "held.bin", strings.NewReader("held"), 4, UploadOptions{})
		srv.Close()
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != status || !strings.Contains(apiErr.Body, "start it again") {
			t.Fatalf("HEAD %d: %v, want the upload gone", status, err)
		}
		if got, want := s.seen(), "POST PATCH HEAD"; got != want {
			t.Fatalf("HEAD %d: requests %q, want %q", status, got, want)
		}
	}
}
