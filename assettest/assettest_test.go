package assettest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/localitas/localitas-go/assets"
)

// recorder is a testing.TB that keeps what a check reports.
type recorder struct {
	testing.TB
	errs []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *recorder) Error(args ...any) { r.errs = append(r.errs, fmt.Sprint(args...)) }

// The scan catches each way a page can load from another host, and passes
// what loads from the app or only links elsewhere.
func TestExternalLoads_TheRule(t *testing.T) {
	for _, src := range []string{
		`<script src="https://unpkg.com/lucide@latest"></script>`,
		`<link href="https://cdn.jsdelivr.net/npm/tailwindcss@2/dist/tailwind.min.css" rel="stylesheet">`,
		"<link rel=\"stylesheet\"\n  href=\"https://unpkg.com/leaflet@1.9.4/dist/leaflet.css\">",
		`<SCRIPT SRC=//cdn.example.com/a.js></SCRIPT>`,
		`<img src="https://api.qrserver.com/v1/create-qr-code/">`,
		`  s.src = 'https://cdn.jsdelivr.net/npm/echarts@5/dist/echarts.min.js';`,
		`@import url(https://fonts.googleapis.com/css2?family=Inter);`,
		`src: url(https://fonts.gstatic.com/s/inter.woff2) format("woff2");`,
		`import { marked } from "https://esm.sh/marked";`,
		`new Worker("https://cdn.example.com/w.js")`,
	} {
		if len(ExternalLoads(src)) != 1 {
			t.Errorf("the scan misses a load from another host: %s", src)
		}
	}
	for _, src := range []string{
		`<script src="static/lib/lucide@1.96.0/lucide.min.js"></script>`,
		`<a href="https://myaccount.google.com/apppasswords" target="_blank">`,
		`L.tileLayer('https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png', {`,
		`resp, err := http.Get("https://query1.finance.yahoo.com/v8/finance/chart/AAPL")`,
		"// See https://example.com/docs, imported from upstream.",
		`<linkedin-badge href="https://example.com">`,
	} {
		if len(ExternalLoads(src)) != 0 {
			t.Errorf("the scan flags what loads nothing from another host: %s", src)
		}
	}
}

// NoExternalLoads names each file and line that loads from another host and
// leaves static/lib, testdata and tests unread.
func TestNoExternalLoads_NamesEachPlace(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("templates/index.html", "<head>\n<script src=\"https://unpkg.com/lucide@latest\"></script>\n</head>")
	write("static/lib/x@1.0.0/x.js", `import a from "https://esm.sh/a";`)
	write("testdata/page.html", `<script src="https://unpkg.com/a"></script>`)
	write("page_test.go", `const page = "<script src=\"https://unpkg.com/a\"></script>"`)
	r := &recorder{TB: t}
	NoExternalLoads(r, dir)
	if len(r.errs) != 1 || !strings.Contains(r.errs[0], "templates/index.html:2:") {
		t.Fatalf("reports: %q", r.errs)
	}
}

var app = fstest.MapFS{
	"static/lib/lucide@1.96.0/lucide.min.js":         {Data: []byte("/** @license lucide v1.96.0 - ISC */")},
	"static/lib/lucide@1.96.0/LICENSE":               {Data: []byte("ISC")},
	"static/lib/leaflet@1.9.4/leaflet.css":           {Data: []byte(".leaflet-control-layers-toggle{background-image:url(images/layers.png)}")},
	"static/lib/leaflet@1.9.4/images/layers.png":     {Data: []byte("\x89PNG")},
	"static/lib/leaflet@1.9.4/leaflet.js":            {Data: []byte("/* @preserve Leaflet 1.9.4 */")},
	"static/lib/leaflet@1.9.4/LICENSE":               {Data: []byte("BSD")},
	"static/lib/tailwindcss@2.2.19/tailwind.min.css": {Data: []byte(`/*! tailwindcss v2.2.19 */a{background:url("data:image/svg+xml,x")}`)},
	"static/lib/tailwindcss@2.2.19/LICENSE":          {Data: []byte("MIT")},
}

func serve(t *testing.T, prefix string, fsys fstest.MapFS) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("GET /static/", assets.Handler(fsys))
	var h http.Handler = mux
	if prefix != "" {
		h = http.StripPrefix(strings.TrimSuffix(prefix, "/"), mux)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

const page = `<html><head><base href="/apps/ext/maps/">
<script src="static/lib/lucide@1.96.0/lucide.min.js"></script>
<link rel="stylesheet" href="static/lib/leaflet@1.9.4/leaflet.css">
<script src="static/lib/leaflet@1.9.4/leaflet.js"></script>
<link href="static/lib/tailwindcss@2.2.19/tailwind.min.css" rel="stylesheet">
<style>.x{background:url(#grad)}</style></head></html>`

// Under a proxy's prefix, every file the page names, and the images its
// stylesheet names, are fetched and match the app's files.
func TestPageLoadsOnlyFrom_FetchesEachFileAndWhatItsStylesheetsName(t *testing.T) {
	srv := serve(t, "/apps/ext/maps/", app)
	got := PageLoadsOnlyFrom(t, srv.Client(), srv.URL, "/apps/ext/maps/", page, app)
	want := []string{
		"static/lib/leaflet@1.9.4/images/layers.png",
		"static/lib/leaflet@1.9.4/leaflet.css",
		"static/lib/leaflet@1.9.4/leaflet.js",
		"static/lib/lucide@1.96.0/lucide.min.js",
		"static/lib/tailwindcss@2.2.19/tailwind.min.css",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("fetched %v, want %v", got, want)
	}
}

// A page naming another host, a file the app does not serve, or a file
// whose bytes differ from the app's is reported.
func TestPageLoadsOnlyFrom_ReportsEachFault(t *testing.T) {
	served := fstest.MapFS{}
	for k, v := range app {
		served[k] = v
	}
	delete(served, "static/lib/leaflet@1.9.4/images/layers.png")
	served["static/lib/lucide@1.96.0/lucide.min.js"] = &fstest.MapFile{Data: []byte("/** lucide v1.0.0 */")}
	srv := serve(t, "/apps/ext/maps/", served)
	bad := strings.Replace(page, "</head>", `<script src="https://unpkg.com/htmx.org@1.9.10"></script></head>`, 1)
	r := &recorder{TB: t}
	PageLoadsOnlyFrom(r, srv.Client(), srv.URL, "/apps/ext/maps/", bad, app)
	joined := strings.Join(r.errs, "\n")
	for _, want := range []string{
		"loads https://unpkg.com/htmx.org@1.9.10 from another host",
		"images/layers.png: 404",
		"lucide.min.js: 20 bytes, not the 36",
		`lucide.min.js does not hold "lucide v1.96.0"`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("no report holding %q in:\n%s", want, joined)
		}
	}
}

// Each library sits in <package>@<version> beside its license, its main
// file holding its version.
func TestLibrariesLicensed_TheRule(t *testing.T) {
	r := &recorder{TB: t}
	LibrariesLicensed(r, app)
	if len(r.errs) != 0 {
		t.Fatalf("a well-formed static/lib reported: %q", r.errs)
	}
	broken := fstest.MapFS{
		"static/lib/lucide@latest/lucide.min.js":     {Data: []byte("lucide")},
		"static/lib/echarts@5.6.0/echarts.min.js":    {Data: []byte(`version="5.5.0"`)},
		"static/lib/htmx.org@1.9.10/htmx.min.js":     {Data: []byte(`version:"1.9.10"`)},
		"static/lib/htmx.org@1.9.10/LICENSE":         {Data: []byte("BSD")},
		"static/lib/echarts@5.6.0/LICENSE":           {Data: []byte("Apache")},
		"static/lib/tailwindcss@2.2.19/tailwind.css": {Data: []byte("x")},
	}
	r = &recorder{TB: t}
	LibrariesLicensed(r, broken)
	joined := strings.Join(r.errs, "\n")
	for _, want := range []string{"lucide@latest is not a folder", "tailwindcss@2.2.19 carries no LICENSE", `echarts.min.js does not hold "version=\"5.6.0\""`} {
		if !strings.Contains(joined, want) {
			t.Errorf("no report holding %q in:\n%s", want, joined)
		}
	}
}

// The SDK's own pages and the apps it scaffolds load nothing from another
// host.
func TestSDK_NoExternalLoads(t *testing.T) {
	NoExternalLoads(t, "..")
}
