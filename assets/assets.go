// Package assets serves an app's own static files: the scripts, stylesheets,
// fonts and images its pages load, embedded in the app, so a page loads with
// no CDN and no internet. An app embeds its static folder and registers
//
//	//go:embed static
//	var staticFS embed.FS
//
//	mux.Handle("GET /static/", assets.Handler(staticFS))
//
// and its pages, under <base href="{{.BasePath}}">, name static/... paths.
// A third-party library goes in static/lib/<package>@<version>/ beside its
// license; assettest checks both.
package assets

import (
	"io/fs"
	"net/http"
	"strings"
)

// LibDir is the folder under static/ holding vendored libraries, one folder
// each named <package>@<version>.
const LibDir = "static/lib/"

// Handler serves fsys's static/ folder at /static/. A library's path names
// its version, so its bytes never change and a browser keeps it.
func Handler(fsys fs.FS) http.Handler {
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if strings.HasPrefix(name, LibDir) {
			if info, err := fs.Stat(fsys, name); err == nil && !info.IsDir() {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
		}
		files.ServeHTTP(w, r)
	})
}
