package assets

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

var appFS = fstest.MapFS{
	"static/lib/htmx.org@1.9.10/htmx.min.js": {Data: []byte(`htmx version:"1.9.10"`)},
	"static/lib/htmx.org@1.9.10/LICENSE":     {Data: []byte("BSD")},
	"static/app.css":                         {Data: []byte("body{}")},
}

// A library is served with its type and kept for good; the app's own files
// and misses are not kept.
func TestHandler_KeepsOnlyALibraryForGood(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", Handler(appFS))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cases := []struct {
		path, contentType, cache string
		code                     int
	}{
		{"/static/lib/htmx.org@1.9.10/htmx.min.js", "text/javascript; charset=utf-8", "public, max-age=31536000, immutable", http.StatusOK},
		{"/static/app.css", "text/css; charset=utf-8", "", http.StatusOK},
		{"/static/lib/htmx.org@1.9.10/missing.js", "", "", http.StatusNotFound},
		{"/static/lib/nothing@1.0.0/x.js", "", "", http.StatusNotFound},
	}
	for _, c := range cases {
		resp, err := http.Get(srv.URL + c.path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.code {
			t.Errorf("%s: %d, want %d", c.path, resp.StatusCode, c.code)
		}
		if c.contentType != "" && resp.Header.Get("Content-Type") != c.contentType {
			t.Errorf("%s: Content-Type %q, want %q", c.path, resp.Header.Get("Content-Type"), c.contentType)
		}
		if got := resp.Header.Get("Cache-Control"); got != c.cache {
			t.Errorf("%s: Cache-Control %q, want %q", c.path, got, c.cache)
		}
	}
}
