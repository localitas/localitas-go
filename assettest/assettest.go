// Package assettest keeps an app's pages loading only from the app: no
// template, script, stylesheet or Go file has the browser fetch a script,
// stylesheet, font or image from another host, every static/ path a page
// names is a file the app holds, and each vendored library sits beside its
// license. An app's tests call NoExternalLoads, StaticPathsExist and
// LibrariesLicensed on its source tree, and PageLoadsOnlyFrom on its index
// page served by its own routes.
package assettest

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Versions are what each vendored library's main file holds to show its
// version, by path under static/lib/.
var Versions = map[string]string{
	"htmx.org@1.9.10/htmx.min.js":         `version:"1.9.10"`,
	"htmx.org@2.0.4/htmx.min.js":          `version:"2.0.4"`,
	"lucide@1.96.0/lucide.min.js":         "lucide v1.96.0",
	"tailwindcss@2.2.19/tailwind.min.css": "tailwindcss v2.2.19",
	"echarts@5.6.0/echarts.min.js":        `version="5.6.0"`,
	"leaflet@1.9.4/leaflet.js":            "Leaflet 1.9.4",
}

// ContentTypes are the types static files are served with, by extension.
var ContentTypes = map[string]string{
	".js":    "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".png":   "image/png",
	".svg":   "image/svg+xml",
	".woff2": "font/woff2",
}

var loadingTags = []string{"<script", "<link", "<img", "<iframe", "<source", "<audio", "<video", "<embed", "<track", "<input"}

var externalAttr = regexp.MustCompile(`\s(src|href)\s*=\s*["']?(https?:)?//`)

var externalInCode = regexp.MustCompile(`@import\s+(url\(\s*)?["']?(https?:)?//` +
	`|url\(\s*["']?(https?:)?//` +
	`|\.(src|workersrc)\s*=\s*["'](https?:)?//` +
	`|\bimport\s*\(?\s*["'](https?:)?//` +
	`|\bfrom\s+["'](https?:)?//` +
	`|importscripts\(\s*["'](https?:)?//` +
	`|new\s+(shared)?worker\(\s*["'](https?:)?//`)

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// ExternalLoads are the offsets in text of each tag, CSS or script that has
// the browser fetch a file from another host: a src or href in a tag that
// loads one (read whole, across lines), a CSS import or url(), a script
// setting a src or worker, a module import or a worker.
func ExternalLoads(text string) []int {
	lower := asciiLower(text)
	var at []int
	for _, open := range loadingTags {
		for from := 0; ; {
			i := strings.Index(lower[from:], open)
			if i < 0 {
				break
			}
			i += from
			from = i + len(open)
			if from < len(lower) && lower[from] >= 'a' && lower[from] <= 'z' {
				continue
			}
			end := strings.IndexByte(lower[i:], '>')
			if end < 0 {
				end = len(lower) - i
			}
			if externalAttr.MatchString(lower[i : i+end]) {
				at = append(at, i)
			}
		}
	}
	for start := 0; start < len(lower); {
		end := strings.IndexByte(lower[start:], '\n')
		if end < 0 {
			end = len(lower) - start
		}
		if line := lower[start : start+end]; strings.Contains(line, "//") &&
			(strings.Contains(line, "import") || strings.Contains(line, "url(") || strings.Contains(line, "src") ||
				strings.Contains(line, "from") || strings.Contains(line, "worker")) && externalInCode.MatchString(line) {
			at = append(at, start)
		}
		start += end + 1
	}
	sort.Ints(at)
	return at
}

// sources visits each template, script, stylesheet and non-test Go file
// under dir, by slash path relative to dir. Directories named testdata,
// vendor or node_modules, hidden ones and static/lib are not read.
func sources(t testing.TB, dir string, visit func(rel, text string)) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if p != dir && (name == "testdata" || name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".") || rel+"/" == LibDir) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, "_test.go") {
			return nil
		}
		switch filepath.Ext(p) {
		case ".html", ".go", ".js", ".css", ".tmpl":
		default:
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		visit(rel, string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// LibDir is the folder vendored libraries are in, relative to the app.
const LibDir = "static/lib/"

func lineOf(text string, offset int) int {
	return strings.Count(text[:offset], "\n") + 1
}

// NoExternalLoads fails t for each place under dir that has the browser
// fetch a file from another host.
func NoExternalLoads(t testing.TB, dir string) {
	t.Helper()
	var found []string
	sources(t, dir, func(rel, text string) {
		for _, at := range ExternalLoads(text) {
			found = append(found, rel+":"+strconv.Itoa(lineOf(text, at))+": "+strings.TrimSpace(strings.SplitN(text[at:], "\n", 2)[0]))
		}
	})
	sort.Strings(found)
	for _, f := range found {
		t.Errorf("loads a file from another host (vendor it under %s<package>@<version>): %s", LibDir, f)
	}
}

var staticRef = regexp.MustCompile(`["'(=]\.?/?static/([A-Za-z0-9@._/+-]*)`)

// StaticPathsExist fails t for each static/ path a file under dir names that
// is not a file in dir's static folder, and when none is named at all.
func StaticPathsExist(t testing.TB, dir string) {
	t.Helper()
	var missing []string
	named := 0
	sources(t, dir, func(rel, text string) {
		for _, m := range staticRef.FindAllStringSubmatchIndex(text, -1) {
			name := text[m[2]:m[3]]
			if name == "" || strings.HasSuffix(name, "/") {
				continue
			}
			named++
			if info, err := os.Stat(filepath.Join(dir, "static", filepath.FromSlash(name))); err != nil || info.IsDir() {
				missing = append(missing, rel+":"+strconv.Itoa(lineOf(text, m[0]))+": static/"+name)
			}
		}
	})
	if named == 0 {
		t.Error("no file names a static/ path: the app's pages load nothing of their own")
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("names a static file the app does not hold: %s", m)
	}
}

var libVersion = regexp.MustCompile(`^[a-z0-9@._-]+@\d+\.\d+\.\d+$`)

// LibrariesLicensed fails t unless each folder in fsys's static/lib is named
// <package>@<major.minor.patch> and holds a LICENSE file, and each main file
// Versions knows of holds its version.
func LibrariesLicensed(t testing.TB, fsys fs.FS) {
	t.Helper()
	libs, err := fs.ReadDir(fsys, strings.TrimSuffix(LibDir, "/"))
	if err != nil || len(libs) == 0 {
		t.Fatalf("no vendored libraries in %s: %v", LibDir, err)
	}
	for _, lib := range libs {
		if !lib.IsDir() || !libVersion.MatchString(lib.Name()) {
			t.Errorf("%s%s is not a folder named <package>@<major.minor.patch>", LibDir, lib.Name())
			continue
		}
		files, _ := fs.ReadDir(fsys, LibDir+lib.Name())
		licensed := false
		for _, f := range files {
			licensed = licensed || strings.HasPrefix(f.Name(), "LICENSE")
		}
		if !licensed {
			t.Errorf("%s%s carries no LICENSE file", LibDir, lib.Name())
		}
	}
	for name, version := range Versions {
		data, err := fs.ReadFile(fsys, LibDir+name)
		if err == nil && !bytes.Contains(data, []byte(version)) {
			t.Errorf("%s%s does not hold %q", LibDir, name, version)
		}
	}
}

var assetRefPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)<script\b[^>]*\bsrc\s*=\s*["']([^"']+)["']`),
	regexp.MustCompile(`(?i)<link\b[^>]*\bhref\s*=\s*["']([^"']+)["']`),
	regexp.MustCompile(`(?i)<(?:img|iframe|audio|video|source|embed|track)\b[^>]*\bsrc\s*=\s*["']([^"']+)["']`),
	regexp.MustCompile(`(?i)\.(?:src|workerSrc)\s*=\s*["']([^"']+)["']`),
	regexp.MustCompile(`(?i)@import\s+(?:url\(\s*)?["']?([^"')\s;]+)`),
	regexp.MustCompile(`(?i)url\(\s*["']?([^"')\s]+)`),
}

// AssetRefs are the files page has the browser load, sorted: every script,
// link and media src, a src a script sets, and what CSS imports or names in
// url(). Template placeholders, in-page anchors and data: URLs are left out.
func AssetRefs(page string) []string {
	seen := map[string]bool{}
	var refs []string
	for _, re := range assetRefPatterns {
		for _, m := range re.FindAllStringSubmatch(page, -1) {
			ref := m[1]
			if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(ref, "data:") || strings.Contains(ref, "{{") || seen[ref] {
				continue
			}
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	return refs
}

// IsExternal reports whether ref names a file on another host.
func IsExternal(ref string) bool {
	return strings.HasPrefix(ref, "//") || strings.Contains(ref, "://")
}

var baseHref = regexp.MustCompile(`(?i)<base\s+href\s*=\s*["']([^"']+)["']`)

// PageLoadsOnlyFrom fails t unless every file page names is on origin: page
// was served at pagePath, and its refs resolve against its <base href> (or
// pagePath). Each file under the page's static/ folder is fetched with c
// from origin and must answer 200 with its type and the bytes of the same
// file in fsys (the app's folder or embedded files, holding static/), a
// library's with its version; a stylesheet's own url()s are fetched too.
// It returns the static paths it fetched, under static/.
func PageLoadsOnlyFrom(t testing.TB, c *http.Client, origin, pagePath, page string, fsys fs.FS) []string {
	t.Helper()
	base := pagePath
	if m := baseHref.FindStringSubmatch(page); m != nil {
		base = m[1]
	}
	baseURL, err := url.Parse(base)
	if err != nil || !strings.HasPrefix(baseURL.Path, "/") {
		t.Fatalf("the page's base %q is not a path on the app", base)
	}
	staticPrefix := path.Join(path.Dir(baseURL.Path+"x"), "static") + "/"
	fetched := map[string]bool{}
	var queue []string
	for _, ref := range AssetRefs(page) {
		if IsExternal(ref) {
			t.Errorf("%s loads %s from another host", pagePath, ref)
			continue
		}
		u, err := url.Parse(ref)
		if err != nil {
			t.Errorf("%s names %q, not a URL", pagePath, ref)
			continue
		}
		queue = append(queue, baseURL.ResolveReference(u).Path)
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		name, ok := strings.CutPrefix(p, staticPrefix)
		if !ok || fetched[name] {
			continue
		}
		fetched[name] = true
		body := requireServed(t, c, origin+p, "static/"+name, fsys)
		if path.Ext(name) != ".css" || body == nil {
			continue
		}
		cssURL, _ := url.Parse(p)
		for _, ref := range AssetRefs(string(body)) {
			if IsExternal(ref) {
				t.Errorf("%s loads %s from another host", p, ref)
				continue
			}
			if u, err := url.Parse(ref); err == nil {
				queue = append(queue, cssURL.ResolveReference(u).Path)
			}
		}
	}
	var names []string
	for name := range fetched {
		names = append(names, "static/"+name)
	}
	sort.Strings(names)
	return names
}

func requireServed(t testing.TB, c *http.Client, u, name string, fsys fs.FS) []byte {
	t.Helper()
	want, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Errorf("%s names %s, which the app does not hold", u, name)
		return nil
	}
	resp, err := c.Get(u)
	if err != nil {
		t.Errorf("GET %s: %v", u, err)
		return nil
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Errorf("GET %s: %v", u, err)
		return nil
	}
	wantType, known := ContentTypes[path.Ext(name)]
	switch {
	case resp.StatusCode != http.StatusOK:
		t.Errorf("GET %s: %d", u, resp.StatusCode)
		return nil
	case !known:
		t.Errorf("%s: no content type is expected for its extension", name)
	case resp.Header.Get("Content-Type") != wantType:
		t.Errorf("GET %s: Content-Type %q, want %q", u, resp.Header.Get("Content-Type"), wantType)
	case !bytes.Equal(got, want):
		t.Errorf("GET %s: %d bytes, not the %d of %s", u, len(got), len(want), name)
	}
	if version, ok := Versions[strings.TrimPrefix(name, LibDir)]; ok && !bytes.Contains(got, []byte(version)) {
		t.Errorf("GET %s does not hold %q", u, version)
	}
	return got
}
