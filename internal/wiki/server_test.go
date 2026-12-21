package wiki

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// fakeBackend answers from fixed pages, and records the words and the prefix of each search, and the path of each
// raw text.
type fakeBackend struct {
	pages    map[string]Page
	searches *[][]string
	prefixes *[]bool
	review   Review
	raws     map[string]string // the raw text of each path
	rawErrs  map[string]error  // the error of the raw text of each path
	rawPaths *[]string
	history  History
	queries  *[]HistoryQuery
	versions map[string]HistoryVersion
}

func (b fakeBackend) History(_ context.Context, q HistoryQuery) (History, error) {
	if b.queries != nil {
		*b.queries = append(*b.queries, q)
	}
	return b.history, nil
}

func (b fakeBackend) HistoryVersion(_ context.Context, id string) (HistoryVersion, error) {
	v, ok := b.versions[id]
	if !ok {
		return HistoryVersion{}, ErrNotFound
	}
	return v, nil
}

func (b fakeBackend) Raw(_ context.Context, p string) (string, error) {
	if b.rawPaths != nil {
		*b.rawPaths = append(*b.rawPaths, p)
	}
	if err, ok := b.rawErrs[p]; ok {
		return "", err
	}
	text, ok := b.raws[p]
	if !ok {
		return "", fmt.Errorf("no document at %s: %w", p, ErrNotFound)
	}
	return text, nil
}

func (b fakeBackend) Review(_ context.Context) (Review, error) {
	return b.review, nil
}

func (b fakeBackend) Search(_ context.Context, words []string, prefix bool) ([]Hit, error) {
	if b.searches != nil {
		*b.searches = append(*b.searches, words)
	}
	if b.prefixes != nil {
		*b.prefixes = append(*b.prefixes, prefix)
	}
	var hits []Hit
	for _, p := range b.pages {
		if p.Kind == KindDocument && strings.Contains(p.Text, strings.Join(words, " ")) {
			hits = append(hits, Hit{Path: p.Path, Text: p.Text})
		}
	}
	return hits, nil
}

func (b fakeBackend) Paths(_ context.Context) ([]Path, error) {
	var out []Path
	for p, pg := range b.pages {
		if p != "" {
			out = append(out, Path{Path: p, Folder: pg.Kind == KindFolder})
		}
	}
	slices.SortFunc(out, func(a, b Path) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func (b fakeBackend) Page(_ context.Context, p string) (Page, error) {
	pg, ok := b.pages[p]
	if !ok {
		return Page{}, ErrNotFound
	}
	return pg, nil
}

// testServer returns a server of the fake backend on the port 6362.
func testServer(b fakeBackend) *Server {
	return &Server{Backend: b, Port: 6362}
}

// browser returns the headers of a request that a browser sends for a page of the wiki itself.
func browser(site, mode, dest string) map[string]string {
	h := map[string]string{}
	if site != "" {
		h["Sec-Fetch-Site"] = site
	}
	if mode != "" {
		h["Sec-Fetch-Mode"] = mode
	}
	if dest != "" {
		h["Sec-Fetch-Dest"] = dest
	}
	return h
}

func TestRules(t *testing.T) {
	type rule struct {
		name    string
		method  string
		host    string
		headers map[string]string
		want    int
	}
	tests := []rule{
		// What the server serves.
		{"a page of the wiki", "GET", "localhost:6362", browser("same-origin", "cors", "empty"), 200},
		{"a typed address", "GET", "localhost:6362", browser("none", "navigate", "document"), 200},
		{"a program with no header", "GET", "localhost:6362", nil, 200},
		{"a HEAD", "HEAD", "localhost:6362", nil, 200},
		{"the address 127.0.0.1", "GET", "127.0.0.1:6362", nil, 200},
		{"the address ::1", "GET", "[::1]:6362", nil, 200},
		// The methods.
		{"a POST", "POST", "localhost:6362", browser("same-origin", "cors", "empty"), 405},
		{"a PUT", "PUT", "localhost:6362", nil, 405},
		{"a DELETE", "DELETE", "localhost:6362", nil, 405},
		{"a preflight", "OPTIONS", "localhost:6362", browser("cross-site", "cors", "empty"), 405},
		{"a PATCH", "PATCH", "localhost:6362", nil, 405},
		// Rule 2: the Host check.
		{"DNS rebinding", "GET", "evil.example:6362", browser("same-origin", "cors", "empty"), 403},
		{"another port", "GET", "localhost:8080", nil, 403},
		{"no port", "GET", "localhost", nil, 403},
		{"a subdomain of localhost", "GET", "evil.localhost:6362", nil, 403},
		// Rule 3: the Sec-Fetch-Site check.
		{"a fetch of another site", "GET", "localhost:6362", browser("cross-site", "cors", "empty"), 403},
		{"a fetch of another port", "GET", "localhost:6362", browser("same-site", "cors", "empty"), 403},
		{"a script tag of another site", "GET", "localhost:6362", browser("cross-site", "no-cors", "script"), 403},
		{"an image of another site", "GET", "localhost:6362", browser("cross-site", "no-cors", "image"), 403},
		{"an unknown site", "GET", "localhost:6362", browser("somewhere", "navigate", "document"), 403},
		// Rule 4: the exception for a link.
		{"a link in another site", "GET", "localhost:6362", browser("cross-site", "navigate", "document"), 200},
		{"a link in another local server", "GET", "localhost:6362", browser("same-site", "navigate", "document"), 200},
		{"a frame of another site", "GET", "localhost:6362", browser("cross-site", "navigate", "iframe"), 403},
		{"a nested navigation of another site", "GET", "localhost:6362", browser("cross-site", "nested-navigate", "document"), 403},
		{"a HEAD of a link in another site", "HEAD", "localhost:6362", browser("cross-site", "navigate", "document"), 403},
		{"a link in another site with another host", "GET", "evil.example:6362", browser("cross-site", "navigate", "document"), 403},
	}
	s := testServer(fakeBackend{raws: map[string]string{"bin/check": "echo check\n"}})
	h := s.Handler()
	// The raw text of a document follows the rules of a page.
	tests = append(tests,
		rule{"a fetch of the raw text by another site", "GET", "localhost:6362", browser("cross-site", "cors", "empty"), 403},
		rule{"a fetch of the raw text by another port", "GET", "localhost:6362", browser("same-site", "cors", "empty"), 403},
		rule{"a fetch of the raw text by the wiki", "GET", "localhost:6362", browser("same-origin", "cors", "empty"), 200},
	)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := "/"
			if strings.Contains(tt.name, "the raw text") {
				target = "/-/raw/bin/check"
			}
			r := httptest.NewRequest(tt.method, "http://"+tt.host+target, nil)
			r.Host = tt.host
			r.Header.Set("Origin", "https://evil.example")
			for k, v := range tt.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Errorf("the status is %d, want %d: %s", w.Code, tt.want, w.Body)
			}
			checkHeaders(t, w)
			if tt.want == http.StatusMethodNotAllowed && w.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("the header Allow is %q, want GET, HEAD", w.Header().Get("Allow"))
			}
		})
	}
}

func checkHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	// Rule 1, and rule 5: every answer, a refusal too.
	for _, k := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Access-Control-Allow-Methods"} {
		if v := w.Header().Get(k); v != "" {
			t.Errorf("the answer carries %s: %s", k, v)
		}
	}
	want := map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Cross-Origin-Opener-Policy":   "same-origin",
		"Content-Security-Policy":      CSP,
		"Referrer-Policy":              "no-referrer",
		"Cache-Control":                "no-store",
		"Cross-Origin-Resource-Policy": "same-origin",
	}
	for k, v := range want {
		if got := w.Header().Get(k); got != v {
			t.Errorf("the header %s is %q, want %q", k, got, v)
		}
	}
}

var ribbonFiles = []string{
	"ribbon-theme.css", "viewer.css", "ribbon-reader.css", "ribbon-history.css", "ribbon-inspector.css",
	"viewer.js", "ribbon-reader.js", "ribbon-markdown.js", "ribbon-comparison.js", "ribbon-history.js", "ribbon-inspector.js",
}

func TestViewerAssets(t *testing.T) {
	h := testServer(fakeBackend{}).Handler()
	for _, name := range ribbonFiles {
		media, dest := "text/javascript", "script"
		if strings.HasSuffix(name, ".css") {
			media, dest = "text/css", "style"
		}
		for _, tt := range []struct {
			method, host, file, site, dest string
			want                           int
			media                          string
		}{
			{"GET", "localhost:6362", name, "same-origin", dest, 200, media},
			{"HEAD", "localhost:6362", name, "same-origin", dest, 200, media},
			{"GET", "localhost:6362", name + ".map", "same-origin", dest, 404, ""},
			{"GET", "localhost:6362", "x" + name, "same-origin", dest, 404, ""},
			{"POST", "localhost:6362", name, "same-origin", dest, 405, ""},
			{"GET", "evil.example:6362", name, "same-origin", dest, 403, ""},
			{"GET", "localhost:6362", name, "cross-site", dest, 403, ""},
			{"GET", "localhost:6362", name, "same-site", dest, 403, ""},
		} {
			t.Run(tt.method+" "+tt.host+" "+tt.file+" "+tt.site, func(t *testing.T) {
				r := httptest.NewRequest(tt.method, "http://"+tt.host+"/-/static/"+tt.file, nil)
				for k, v := range browser(tt.site, "no-cors", tt.dest) {
					r.Header.Set(k, v)
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				checkHeaders(t, w)
				if w.Code != tt.want {
					t.Fatalf("status %d, want %d", w.Code, tt.want)
				}
				if tt.media != "" {
					if got, _, _ := strings.Cut(w.Header().Get("Content-Type"), ";"); got != tt.media {
						t.Errorf("type %q, want %q", got, tt.media)
					}
				}
				if tt.method == "HEAD" && w.Body.Len() != 0 {
					t.Errorf("HEAD returned %d bytes", w.Body.Len())
				}
			})
		}
	}
}

// TestCSP checks the policy of the design: no inline script, and no remote image or connection.
func TestCSP(t *testing.T) {
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "img-src 'self'", "connect-src 'self'", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'", "form-action 'none'"} {
		if !strings.Contains(CSP, want) {
			t.Errorf("the policy %q lacks %q", CSP, want)
		}
	}
	for _, bad := range []string{"unsafe-inline", "unsafe-eval", "data:", "http:", "https:", "*"} {
		if strings.Contains(CSP, bad) {
			t.Errorf("the policy %q holds %q", CSP, bad)
		}
	}
}

// TestOptionsStar checks that the rules also answer OPTIONS *, which Go answers before the handler unless the
// server turns that off.
func TestOptionsStar(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Backend: fakeBackend{}}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	defer func() {
		ln.Close()
		<-done
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "OPTIONS * HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", ln.Addr())
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("OPTIONS * got %d, want 405", resp.StatusCode)
	}
	if resp.Header.Get("Content-Security-Policy") != CSP || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Errorf("OPTIONS * lacks the headers of the design: %v", resp.Header)
	}
}

// get sends a GET of a page of the wiki itself, and returns the recorded answer.
func get(t *testing.T, s *Server, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "http://localhost:6362"+target, nil)
	r.Host = "localhost:6362"
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// wantPage checks that an answer is the page of the wiki.
func wantPage(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), `<script type="module" src="/-/static/wiki.js"></script>`) {
		t.Errorf("the answer is no page of the wiki: %d %s\n%s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
}

// wantJSON decodes a JSON answer into a page.
func wantJSON(t *testing.T, w *httptest.ResponseRecorder) Page {
	t.Helper()
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("the answer is no JSON: %d %s\n%s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	var p Page
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

var testPages = map[string]Page{
	"":                           {Path: "", Kind: KindFolder, Title: "~", Lines: []Line{{Kind: "levels", Name: "work", Path: "work", Text: "Read when you work."}}},
	"work":                       {Path: "work", Kind: KindFolder, Title: "~/work", Lines: []Line{{Kind: "memories", Name: "fact", Path: "work/memories/fact.md", Text: "Read when you need a fact."}, {Kind: "notes", Name: "ideas/", Path: "work/notes/ideas", Folder: true}}},
	"work/memories":              {Path: "work/memories", Kind: KindFolder, Title: "work/memories", Lines: []Line{{Kind: "memories", Name: "fact", Path: "work/memories/fact.md"}}},
	"work/memories/fact.md":      {Path: "work/memories/fact.md", Kind: KindDocument, Text: "---\nname: fact\n---\n\nA fact.\n"},
	"work/notes/a b/c d.md":      {Path: "work/notes/a b/c d.md", Kind: KindDocument, Text: "A note.\n"},
	"work/notes/ideas":           {Path: "work/notes/ideas", Kind: KindFolder, Title: "work/notes/ideas"},
	"app/memories/thing.md":      {Path: "app/memories/thing.md", Kind: KindDocument, Text: "A thing.\n"},
	"work/memories/other.md":     {Path: "work/memories/other.md", Kind: KindDocument, Text: "See [fact](fact.md).\n"},
	"work/skills/web/index.html": {Path: "work/skills/web/index.html", Kind: KindDocument, Text: "<p>A page of a skill.</p>\n"},
	"work/memories/empty.md":     {Path: "work/memories/empty.md", Kind: KindDocument, Text: ""},
	"bin/empty":                  {Path: "bin/empty", Kind: KindDocument, Text: "", Raw: new(string)},
}

func TestDocument(t *testing.T) {
	s := testServer(fakeBackend{pages: testPages})
	// A document named index.html gets the page too, with no redirect.
	for _, target := range []string{"/work/memories/fact.md", "/work/notes/a%20b/c%20d.md", "/app/memories/thing.md", "/work/skills/web/index.html", "/index.html"} {
		wantPage(t, get(t, s, target))
	}
	// An empty document still carries its text, so the page renders it.
	if w := get(t, s, "/-/api/page?path=work/memories/empty.md"); !strings.Contains(w.Body.String(), `"text":""`) {
		t.Errorf("an empty document carries no text: %s", w.Body)
	}
	// A page with no raw text omits raw, and an empty raw text stays in the answer.
	if w := get(t, s, "/-/api/page?path=work/memories/fact.md"); strings.Contains(w.Body.String(), `"raw"`) {
		t.Errorf("a page with no raw text carries raw: %s", w.Body)
	}
	if w := get(t, s, "/-/api/page?path=bin/empty"); !strings.Contains(w.Body.String(), `"raw":""`) {
		t.Errorf("an empty raw text is not in the answer: %s", w.Body)
	}
	for p, want := range map[string]string{"work/memories/fact.md": "A fact.", "work/notes/a b/c d.md": "A note.", "app/memories/thing.md": "A thing."} {
		got := wantJSON(t, get(t, s, "/-/api/page?path="+url.QueryEscape(p)))
		if got.Kind != KindDocument || got.Path != p || !strings.Contains(got.Text, want) {
			t.Errorf("the content of %s is %+v, want a document with %q", p, got, want)
		}
	}
	if w := get(t, s, "/-/api/page?path=work/memories/missing.md"); w.Code != 404 {
		t.Errorf("a missing document got %d, want 404", w.Code)
	}
	// The page and its files come from the server itself, under the reserved prefix.
	for _, f := range []string{"/-/static/wiki.js", "/-/static/nav.js", "/-/static/wiki.css", "/-/static/icon.svg", "/-/static/vendor/marked.umd.js", "/-/static/vendor/purify.min.js"} {
		if w := get(t, s, f); w.Code != 200 {
			t.Errorf("%s got %d, want 200", f, w.Code)
		}
	}
	// A browser runs a module script only with the type of JavaScript.
	for _, f := range []string{"/-/static/wiki.js", "/-/static/nav.js", "/-/static/tokens.js", "/-/static/review.js", "/-/static/comparison.js", "/-/static/history-reader.js", "/-/static/history-model.js", "/-/static/history.js", "/-/static/history-view.js", "/-/static/timeline.js", "/-/static/timeline-view.js"} {
		w := get(t, s, f)
		if w.Code != http.StatusOK {
			t.Errorf("%s got %d, want 200", f, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
			t.Errorf("%s has the type %q, want text/javascript", f, ct)
		}
	}
	for _, f := range []string{"/-/", "/-", "/-/nothing", "/-/static/missing.js"} {
		if w := get(t, s, f); w.Code != 404 {
			t.Errorf("%s got %d, want 404", f, w.Code)
		}
	}
}

func TestFolder(t *testing.T) {
	s := testServer(fakeBackend{pages: testPages})
	for _, target := range []string{"/work", "/work/", "/work/memories", "/work/notes/ideas/"} {
		wantPage(t, get(t, s, target))
	}
	w := get(t, s, "/-/api/page?path=work")
	got := wantJSON(t, w)
	if got.Kind != KindFolder || got.Title != "~/work" || len(got.Lines) != 2 || got.Lines[0].Path != "work/memories/fact.md" {
		t.Errorf("the content of work is %+v, want the folder with its lines", got)
	}
	// A line of a folder says so, and a line of a document leaves the mark out.
	if body := w.Body.String(); strings.Count(body, `"folder":true`) != 1 || strings.Contains(body, `"folder":false`) {
		t.Errorf("the JSON of work marks its folder lines wrong: %s", body)
	}
}

func TestRoot(t *testing.T) {
	s := testServer(fakeBackend{pages: testPages})
	wantPage(t, get(t, s, "/"))
	got := wantJSON(t, get(t, s, "/-/api/page?path="))
	if got.Kind != KindFolder || got.Title != "~" || len(got.Lines) != 1 || got.Lines[0].Kind != "levels" {
		t.Errorf("the content of the root is %+v, want the folder of the root", got)
	}
}

func TestSearchPassesThePrefix(t *testing.T) {
	var prefixes []bool
	s := testServer(fakeBackend{pages: testPages, prefixes: &prefixes})
	for _, tt := range []struct {
		query  string
		prefix bool
	}{
		{"q=fact", false},
		{"q=fact&prefix=1", true},
		{"prefix=1&q=fact", true},
		{"q=fact&prefix=0", false},
		{"q=fact&prefix=", false},
		{"q=fact&prefix=true", false},
	} {
		prefixes = nil
		if w := get(t, s, "/-/api/search?"+tt.query); w.Code != 200 {
			t.Fatalf("the search %s got %d %s", tt.query, w.Code, w.Body)
		}
		if len(prefixes) != 1 || prefixes[0] != tt.prefix {
			t.Errorf("the search %s asked the backend with the prefix %v, want %v", tt.query, prefixes, tt.prefix)
		}
	}
}

func TestSearch(t *testing.T) {
	var searches [][]string
	s := testServer(fakeBackend{pages: testPages, searches: &searches})
	wantPage(t, get(t, s, "/-/search"))
	wantPage(t, get(t, s, "/-/search?q=fact"))
	tests := []struct {
		q     string
		words []string
		hits  []string
	}{
		{"A fact.", []string{"A", "fact."}, []string{"work/memories/fact.md"}},
		{`"A fact."`, []string{"A fact."}, []string{"work/memories/fact.md"}},
		{`  note  `, []string{"note"}, []string{"work/notes/a b/c d.md"}},
		{`A "a b`, []string{"A", "a b"}, nil},
	}
	for _, tt := range tests {
		searches = nil
		w := get(t, s, "/-/api/search?q="+url.QueryEscape(tt.q))
		if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("the search %q got %d %s", tt.q, w.Code, w.Body)
		}
		var got Hits
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(searches) != 1 || !slices.Equal(searches[0], tt.words) {
			t.Errorf("the search %q asked the backend for %q, want %q", tt.q, searches, tt.words)
		}
		var paths []string
		for _, h := range got.Hits {
			paths = append(paths, h.Path)
		}
		if !slices.Equal(paths, tt.hits) {
			t.Errorf("the search %q found %v, want %v", tt.q, paths, tt.hits)
		}
	}
	// A search with no word asks the backend nothing, and finds nothing.
	searches = nil
	w := get(t, s, "/-/api/search?q=%20")
	if w.Code != 200 || len(searches) != 0 || !strings.Contains(w.Body.String(), `"hits":[]`) {
		t.Errorf("an empty search got %d %s, and asked the backend %d times", w.Code, w.Body, len(searches))
	}
}

// TestPort80 checks the Host check on port 80, which a browser leaves out of Host.
func TestPort80(t *testing.T) {
	h := (&Server{Backend: fakeBackend{}, Port: 80}).Handler()
	for host, want := range map[string]int{"localhost": 200, "127.0.0.1": 200, "[::1]": 200, "localhost:80": 200, "evil.example": 403, "localhost:6362": 403} {
		r := httptest.NewRequest("GET", "http://"+host+"/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("the host %s got %d, want %d", host, w.Code, want)
		}
	}
	// On another port, a host with no port is refused.
	r := httptest.NewRequest("GET", "http://localhost/", nil)
	r.Host = "localhost"
	w := httptest.NewRecorder()
	testServer(fakeBackend{}).Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("the host localhost on port 6362 got %d, want 403", w.Code)
	}
}

func TestVersion(t *testing.T) {
	s := &Server{Backend: fakeBackend{}, Port: 6362, Version: "memcore v1.2.3 (abcdef0)", Store: "0123456789abcdef"}
	r := httptest.NewRequest("GET", "/-/version", nil)
	r.Host = "localhost:6362"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	want := `{"version":"memcore v1.2.3 (abcdef0)","store":"0123456789abcdef"}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("GET /-/version = %d %s, want 200 %s", w.Code, w.Body.String(), want)
	}
}

func TestPaths(t *testing.T) {
	s := testServer(fakeBackend{pages: testPages})
	w := get(t, s, "/-/api/paths")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("the paths got %d %s", w.Code, w.Body)
	}
	var got Paths
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Paths) != len(testPages)-1 {
		t.Errorf("the answer lists %d paths, want %d: %s", len(got.Paths), len(testPages)-1, w.Body)
	}
	if !strings.Contains(w.Body.String(), `{"path":"work","folder":true}`) || !strings.Contains(w.Body.String(), `{"path":"work/memories/fact.md"}`) {
		t.Errorf("the answer marks the folders wrong: %s", w.Body)
	}
	// An empty store lists no path, as an empty list.
	if w := get(t, testServer(fakeBackend{}), "/-/api/paths"); !strings.Contains(w.Body.String(), `"paths":[]`) {
		t.Errorf("an empty store got %s", w.Body)
	}
	// The rules of every answer hold for the paths too.
	for _, tt := range []struct {
		site string
		want int
	}{{"same-origin", 200}, {"cross-site", 403}, {"same-site", 403}} {
		r := httptest.NewRequest("GET", "http://localhost:6362/-/api/paths", nil)
		r.Host = "localhost:6362"
		r.Header.Set("Sec-Fetch-Site", tt.site)
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tt.want || w.Header().Get("Content-Security-Policy") != CSP || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("a fetch of the paths from %s got %d, want %d, with the headers of the design", tt.site, w.Code, tt.want)
		}
	}
}

func TestReviewAnswer(t *testing.T) {
	review := Review{
		Waiting: []Waiting{{Path: "bin/check", Version: "0123456789ab", VersionID: "0123456789ab" + strings.Repeat("c", 52), PreviousPath: "bin/old", Header: "bin/check has a version that is not accepted: 0123456789ab",
			Notes: []string{"It sets the executable flag."}, OldName: "/dev/null", NewName: "bin/check@0123456789ab", New: "echo <b>\n", Diff: true}},
		Notices: []string{"The store has 1 conflicts:\n"},
	}
	w := get(t, testServer(fakeBackend{review: review}), "/-/api/review")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("the review got %d %s", w.Code, w.Body)
	}
	var got Review
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", review) {
		t.Errorf("the review is\n%#v\nwant\n%#v", got, review)
	}
	for _, field := range []string{`"path":`, `"version":`, `"version_id":`, `"previous_path":`, `"header":`, `"notes":`, `"old_name":`, `"new_name":`, `"old":`, `"new":`, `"diff":true`} {
		if !strings.Contains(w.Body.String(), field) {
			t.Errorf("the answer holds no %s: %s", field, w.Body)
		}
	}
	// Nil lists give empty lists, and a version with no note gives an empty list of notes.
	if w := get(t, testServer(fakeBackend{}), "/-/api/review"); strings.TrimSpace(w.Body.String()) != `{"waiting":[],"notices":[]}` {
		t.Errorf("an empty review got %s", w.Body)
	}
	if w := get(t, testServer(fakeBackend{review: Review{Waiting: []Waiting{{Path: "x"}}}}), "/-/api/review"); !strings.Contains(w.Body.String(), `"notes":[]`) {
		t.Errorf("a version with no note got %s", w.Body)
	}
}

func TestHistoryAPI(t *testing.T) {
	doc := strings.Repeat("d", 32)
	id := strings.Repeat("a", 64)
	p := "work #%?/memories/old.md"
	root, scope := "", "work #%?"
	text := "<script>alert(1)</script>\n"
	var queries []HistoryQuery
	s := testServer(fakeBackend{
		history:  History{Rows: []HistoryRow{{VersionID: id, DocID: doc, Path: p, Parents: []string{"known", "absent"}, MissingParent: true, MissingParentIDs: []string{"absent"}, ClockDiscrepancy: true, Action: "change"}}, CanRecurse: true},
		queries:  &queries,
		versions: map[string]HistoryVersion{id: {VersionID: id, DocID: doc, Path: p, Parents: []string{}, State: "readable", Text: &text}},
	})
	const list = "/-/api/history"
	const detail = list + "/version"
	for _, tt := range []struct {
		query string
		want  HistoryQuery
	}{
		{"?scope=", HistoryQuery{Scope: &root}},
		{"?scope=" + url.QueryEscape(scope) + "&recursive=1", HistoryQuery{Scope: &scope, Recursive: true}},
		{"?doc=" + doc, HistoryQuery{Doc: doc}},
		{"?path=" + url.QueryEscape(p), HistoryQuery{Path: p}},
	} {
		w := get(t, s, list+tt.query)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("history %s got %d: %s", tt.query, w.Code, w.Body)
		}
		var got History
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(w.Body.String(), `"missing_parent_ids":["absent"]`) || !strings.Contains(w.Body.String(), `"clock_discrepancy":true`) {
			t.Error(w.Body.String())
		}
		if !got.CanRecurse || len(got.Rows) != 1 || got.Rows[0].Path != p || got.Rows[0].VersionID != id || strings.Contains(w.Body.String(), `"text":`) {
			t.Errorf("the metadata answer is %s", w.Body)
		}
		if len(queries) != 1 {
			t.Fatalf("the backend received %d selectors, want one", len(queries))
		}
		q := queries[0]
		if q.Doc != tt.want.Doc || q.Path != tt.want.Path || q.Recursive != tt.want.Recursive || (q.Scope == nil) != (tt.want.Scope == nil) || (q.Scope != nil && *q.Scope != *tt.want.Scope) {
			t.Errorf("the query is %+v, want %+v", q, tt.want)
		}
		queries = nil
	}
	if w := get(t, testServer(fakeBackend{}), list+"?scope="); !strings.Contains(w.Body.String(), `"rows":[]`) {
		t.Errorf("an empty list gave %s", w.Body)
	}
	w := get(t, s, detail+"?id="+id)
	var got HistoryVersion
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil || got.Text == nil || *got.Text != text || strings.Contains(w.Body.String(), "<script>") {
		t.Errorf("the detail gave %d %s, decode error %v", w.Code, w.Body, err)
	}
	if w := get(t, s, detail+"?id="+strings.Repeat("b", 64)); w.Code != http.StatusNotFound {
		t.Errorf("an unknown version gave %d %s", w.Code, w.Body)
	}
	for _, target := range []string{
		list, list + "?scope=&scope=", list + "?scope=.&recursive=1", list + "?scope=/work", list + "?scope=work/",
		list + "?scope=work//notes", list + "?scope=%ZZ", list + "?scope=&unknown=1", list + "?scope=&recursive=2",
		list + "?doc=" + doc + "&recursive=1", list + "?path=notes/a.md&scope=", list + "?doc=abcdef",
		list + "?path=notes/../notes/a.md", list + "?path=", detail, detail + "?id=abc123",
		detail + "?id=" + strings.ToUpper(id), detail + "?id=" + id + "&id=" + id, detail + "?id=" + id + "&scope=",
	} {
		if w := get(t, s, target); w.Code != http.StatusBadRequest {
			t.Errorf("%s gave %d %s, want 400", target, w.Code, w.Body)
		}
	}
	if len(queries) != 0 {
		t.Errorf("malformed queries reached the backend: %+v", queries)
	}
	for _, target := range []string{"/-/history", "/-/history/", "/-/history/scope", "/-/history/scope/work%20%23%25%3F", "/-/history/doc/" + doc, "/-/history/version/" + id} {
		wantPage(t, get(t, s, target))
	}
	for _, target := range []string{
		"/-/unknown", list + "/", list + "/./version?id=" + id, list + "//version", "/-//api/history?scope=",
		"/-/api/./history?scope=", "/-/api/history/../page", "/-/api%2fhistory?scope=", detail + "/other",
		"/-/history/unknown", "/-/history/scope/", "/-/history/scope/../scope", "/-/history//scope", "/-/history/scope/x%2Fy",
		"/-/history/scope/%2E%2e", "/-/history/doc/abc", "/-/history/version/" + id + "/",
	} {
		w := get(t, s, target)
		if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" {
			t.Errorf("%s gave %d with Location %q, want a plain 404", target, w.Code, w.Header().Get("Location"))
		}
	}
	for _, tt := range []struct {
		method, host, site string
		want               int
	}{
		{"GET", "foreign.example:6362", "same-origin", 403},
		{"GET", "localhost:6362", "same-site", 403},
		{"GET", "localhost:6362", "cross-site", 403},
		{"POST", "localhost:6362", "same-origin", 405},
		{"GET", "localhost:6362", "same-origin", 200},
	} {
		r := httptest.NewRequest(tt.method, "http://"+tt.host+detail+"?id="+id, nil)
		r.Header.Set("Sec-Fetch-Site", tt.site)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tt.want || w.Header().Get("Content-Security-Policy") != CSP || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s from %s at %s gave %d and %v", tt.method, tt.site, tt.host, w.Code, w.Header())
		}
	}
	server := httptest.NewServer(s.Handler())
	defer server.Close()
	for _, target := range []string{list + "?scope=", detail + "?id=" + id} {
		r, err := http.NewRequest(http.MethodHead, server.URL+target, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "localhost:6362"
		resp, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" || len(body) != 0 {
			t.Errorf("HEAD %s gave %d %q and %v, read error %v", target, resp.StatusCode, body, resp.Header, err)
		}
	}
}

func TestReviewPage(t *testing.T) {
	s := testServer(fakeBackend{})
	w := get(t, s, "/-/review")
	wantInReview := []string{"ribbon-theme.css", "viewer.css", "ribbon-reader.css", "wiki.css"}
	rest := w.Body.String()
	for _, name := range wantInReview {
		var found bool
		_, rest, found = strings.Cut(rest, name)
		if !found {
			t.Fatalf("missing or misplaced %s", name)
		}
	}
	wantPage(t, w)
	if w.Header().Get("Content-Security-Policy") != CSP {
		t.Errorf("the review page carries the policy %q", w.Header().Get("Content-Security-Policy"))
	}
	for _, tt := range []struct {
		site, mode, dest string
		want             int
	}{
		{"cross-site", "cors", "empty", 403},
		{"same-site", "cors", "empty", 403},
		{"cross-site", "navigate", "document", 200},
	} {
		r := httptest.NewRequest("GET", "http://localhost:6362/-/review", nil)
		r.Host = "localhost:6362"
		r.Header.Set("Sec-Fetch-Site", tt.site)
		r.Header.Set("Sec-Fetch-Mode", tt.mode)
		r.Header.Set("Sec-Fetch-Dest", tt.dest)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tt.want {
			t.Errorf("a request of the review page from %s, %s, %s got %d, want %d", tt.site, tt.mode, tt.dest, w.Code, tt.want)
		}
	}
	// The answer of the review refuses another site too.
	r := httptest.NewRequest("GET", "http://localhost:6362/-/api/review", nil)
	r.Host = "localhost:6362"
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("a fetch of the review from another site got %d, want 403", w.Code)
	}
}

// rawServer returns a server of the fake backend with raw texts, the errors of three paths, and a record of the paths
// that reach the backend.
func rawServer(paths *[]string) *Server {
	return testServer(fakeBackend{
		raws: map[string]string{
			"work/memories/hostile.md": "<script>document.title = 'PWNED'</script>\n[[fact]]",
			"c#?%/memories/sharp.md":   "A sharp name.\n",
			"work/notes/a b/c d.md":    "A note.\n",
			"bin/empty":                "",
		},
		rawErrs: map[string]error{
			"bin/held":   fmt.Errorf("bin/held has a version that is not accepted: abc that changes it. memcore review shows it (%w)", ErrNoRaw),
			"bin/broken": errors.New("the store failed"),
		},
		rawPaths: paths,
	})
}

func TestRaw(t *testing.T) {
	var paths []string
	s := rawServer(&paths)
	tests := []struct {
		target string
		path   string // the path that the backend gets
		code   int
		body   string // the whole body of a 200, or a part of an error
	}{
		{"/-/raw/work/memories/hostile.md", "work/memories/hostile.md", 200, "<script>document.title = 'PWNED'</script>\n[[fact]]"},
		{"/-/raw/c%23%3F%25/memories/sharp.md", "c#?%/memories/sharp.md", 200, "A sharp name.\n"},
		{"/-/raw/work/notes/a%20b/c%20d.md", "work/notes/a b/c d.md", 200, "A note.\n"},
		{"/-/raw/bin/empty", "bin/empty", 200, ""},
		{"/-/raw/bin/missing", "bin/missing", 404, "no document at bin/missing"},
		{"/-/raw/bin/held", "bin/held", 409, "bin/held has a version that is not accepted"},
		{"/-/raw/bin/broken", "bin/broken", 500, "the store failed"},
	}
	for _, tt := range tests {
		paths = nil
		w := get(t, s, tt.target)
		if w.Code != tt.code {
			t.Errorf("%s got %d, want %d: %s", tt.target, w.Code, tt.code, w.Body)
		}
		if len(paths) != 1 || paths[0] != tt.path {
			t.Errorf("%s asked the backend for %q, want %q", tt.target, paths, tt.path)
		}
		if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
			t.Errorf("%s has the type %q, want text/plain; charset=utf-8", tt.target, ct)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") != CSP {
			t.Errorf("%s lacks the headers of every answer: %v", tt.target, w.Header())
		}
		if tt.code == 200 {
			if got := w.Body.String(); got != tt.body {
				t.Errorf("%s gave %q, want exactly %q", tt.target, got, tt.body)
			}
			if got := w.Header().Get("Content-Length"); got != fmt.Sprint(len(tt.body)) {
				t.Errorf("%s has the length %s, want %d", tt.target, got, len(tt.body))
			}
		} else if !strings.Contains(w.Body.String(), tt.body) {
			t.Errorf("%s gave %q, want the cause %q", tt.target, w.Body, tt.body)
		}
	}
	// An address that names no clean path gets a plain 404, with no redirect, and never reaches the backend.
	for _, target := range []string{"/-/raw", "/-/raw/", "/-/raw//bin/check", "/-/raw/bin//check", "/-/raw/bin/check/", "/-/raw/./bin/check", "/-/raw/bin/./check", "/-/raw/bin/../check", "/-/raw/..", "/-/raw/%2e%2e/bin/check", "/-/raw/bin/%2E/check"} {
		paths = nil
		w := get(t, s, target)
		if w.Code != 404 || w.Header().Get("Location") != "" {
			t.Errorf("%s got %d with Location %q, want a plain 404", target, w.Code, w.Header().Get("Location"))
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") != CSP {
			t.Errorf("%s lacks the headers of every answer: %v", target, w.Header())
		}
		if len(paths) != 0 {
			t.Errorf("%s asked the backend for %q", target, paths)
		}
	}
}

// TestRawHead checks a HEAD of the raw text on a real server: the headers and the length of a GET, and no body.
func TestRawHead(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := rawServer(nil)
	s.Port = ln.Addr().(*net.TCPAddr).Port
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	defer func() {
		ln.Close()
		<-done
	}()
	resp, err := http.Head("http://" + ln.Addr().String() + "/-/raw/c%23%3F%25/memories/sharp.md")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" || resp.ContentLength != int64(len("A sharp name.\n")) {
		t.Errorf("HEAD got %d %q with the length %d, want 200, text/plain and %d", resp.StatusCode, resp.Header.Get("Content-Type"), resp.ContentLength, len("A sharp name.\n"))
	}
	if len(body) != 0 {
		t.Errorf("HEAD gave a body: %q", body)
	}
}
