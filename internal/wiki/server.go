// Package wiki serves the memory of the SQLite store as a wiki in the default browser. The server only reads: it
// answers GET and HEAD, on a fixed port of loopback, with no token and no cookie. Five rules keep the pages of
// other sites out, and a strict Content Security Policy keeps the script of a hostile document from running. The
// package imports nothing of the commands: a Backend gives it the data.
package wiki

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atmin/git-ribbon/viewer"
)

// Port is the port of the wiki on every machine: MEMC on a phone keypad. A setting names another port.
const Port = 6362

// Prefix is the reserved prefix of the HTTP address. No document has a path under it, so the server keeps it for
// itself: memcore://app/<path> maps to /-/<path>.
const Prefix = "/-/"

// CSP is the Content Security Policy of every answer. A document can hold hostile text, so the page runs only its
// own scripts, loads no remote image, and sends nothing out.
const CSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

//go:embed static
var static embed.FS

// ErrNotFound marks an error of the backend for a path that holds nothing. The server answers it with 404.
var ErrNotFound = errors.New("not found")

// ErrNoRaw marks an error of the backend for a path whose document has no one version to give: a conflict, a held
// change, or a body that is purged or has not arrived. The server answers it with 409.
var ErrNoRaw = errors.New("no raw text")

// Backend gives the server the data of the store.
type Backend interface {
	// Page returns the content at the path p of the store, as the page shows it. p has no leading slash, and ""
	// is the root.
	Page(ctx context.Context, p string) (Page, error)
	// Search returns the documents that hold every word, without regard to case, the best first. A word may hold
	// spaces. With prefix, the last word also matches as a prefix.
	Search(ctx context.Context, words []string, prefix bool) ([]Hit, error)
	// Paths returns the path of each document that has a page, and of each level and topic folder, sorted.
	Paths(ctx context.Context) ([]Path, error)
	// Review returns what waits for the accept of the person, as memcore review prints it.
	Review(ctx context.Context) (Review, error)
	// History returns the metadata of the versions that the query selects.
	History(ctx context.Context, q HistoryQuery) (History, error)
	// HistoryVersion returns the state and available text of the version with a full id.
	HistoryVersion(ctx context.Context, id string) (HistoryVersion, error)
	// Raw returns the text of the one version of the document at the path p, as memcore show prints it. It returns
	// an error that wraps ErrNotFound for a path that holds no document, and ErrNoRaw for a document with no one
	// version to give.
	Raw(ctx context.Context, p string) (string, error)
}

// Review is the answer of /-/api/review: each held version, and the other blocks of memcore review.
type Review struct {
	Waiting []Waiting `json:"waiting"`
	Notices []string  `json:"notices"` // the text of each other block: the conflicts, the refused objects, the undelivered versions
}

// Waiting is one held version: a version of a skill, a script or a conventions file that no accept covers yet. It
// holds the two texts of its changed lines, not a diff, so the page computes the diff.
type Waiting struct {
	VersionID    string   `json:"version_id"`
	PreviousPath string   `json:"previous_path,omitempty"`
	Path         string   `json:"path"`    // the path of the document, with no leading slash; "" when the version has none
	Version      string   `json:"version"` // the first 12 characters of the id, for display
	Header       string   `json:"header"`  // the first line of the block, as memcore review prints it
	Notes        []string `json:"notes"`   // a line for each change that the changed lines do not show
	OldName      string   `json:"old_name"`
	NewName      string   `json:"new_name"`
	Old          string   `json:"old"`  // the accepted text, or "" when the diff starts from no text
	New          string   `json:"new"`  // the held text, or "" for a forget
	Diff         bool     `json:"diff"` // the page shows the changed lines; false when the body of the version is unreadable
}

// Paths is the answer of /-/api/paths: every path that Cmd+K finds.
type Paths struct {
	Paths []Path `json:"paths"`
}

// Path is the path of a document or a folder, with no leading slash.
type Path struct {
	Path   string `json:"path"`
	Folder bool   `json:"folder,omitempty"`
}

// Hits are the documents that a search found.
type Hits struct {
	Hits []Hit `json:"hits"`
}

// Hit is a document that holds every word of a search.
type Hit struct {
	Path string `json:"path"` // the path of the document, with no leading slash
	Text string `json:"text"` // the cut of the text that matches
}

// Page is the content of one path: a document, or the list of a folder.
type Page struct {
	Path  string  `json:"path"`             // the path, with no leading slash; "" for the root
	Kind  string  `json:"kind"`             // KindDocument or KindFolder
	DocID string  `json:"doc_id,omitempty"` // the id of the document when the path selects one
	Title string  `json:"title,omitempty"`  // the title of a folder, such as ~/dev
	Text  string  `json:"text"`             // the Markdown of a document, empty for a folder
	Raw   *string `json:"raw,omitempty"`    // the text of the one version of a document, as Raw gives it; nil when it has none or no valid UTF-8
	Lines []Line  `json:"lines,omitempty"`  // the lines of a folder
}

// The kinds of a page.
const (
	KindDocument = "document"
	KindFolder   = "folder"
)

// Line is one line of the list of a folder: a document or a folder below it.
type Line struct {
	Kind   string `json:"kind"` // the kind of the line in an index, such as memories or levels
	Name   string `json:"name"`
	Path   string `json:"path"`             // the path of the document or the folder, with no leading slash
	Text   string `json:"text"`             // the description
	Folder bool   `json:"folder,omitempty"` // the line names a folder, not a document
}

// Server serves the wiki on loopback. It writes nothing.
type Server struct {
	Backend Backend
	// Port is the port of the Host check. Serve takes it from the first listener when it is 0.
	Port int
	// Version is the version of memcore that serves, which /-/version reports. A command compares it with its own.
	Version string
	// Store names the store that the wiki serves, which /-/version reports. A command compares it with its own, so a
	// wiki of another store on the port never passes for its own.
	Store string
}

// Version is the answer of /-/version.
type Version struct {
	Version string `json:"version"`
	Store   string `json:"store"`
}

// Serve serves the wiki on each listener, and returns when one of them fails or closes.
func (s *Server) Serve(lns ...net.Listener) error {
	if len(lns) == 0 {
		return fmt.Errorf("serve the wiki: no listener")
	}
	if s.Port == 0 {
		addr, ok := lns[0].Addr().(*net.TCPAddr)
		if !ok {
			return fmt.Errorf("serve the wiki: %s is no TCP address", lns[0].Addr())
		}
		s.Port = addr.Port
	}
	// Go answers OPTIONS * before the handler by default, so that answer would skip the rules.
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, DisableGeneralOptionsHandler: true}
	done := make(chan error, len(lns))
	for _, ln := range lns {
		go func() { done <- srv.Serve(ln) }()
	}
	err := <-done
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return fmt.Errorf("serve the wiki: %w", err)
}

// Handler returns the routes of the wiki behind its rules, in the order of the design: the headers of every
// answer, the methods, the Host check, and the Sec-Fetch-Site check with its exception for a link. No rule sets
// a header of CORS, so a page of another origin reads no answer.
func (s *Server) Handler() http.Handler {
	return s.headers(s.methods(s.hosts(s.sites(s.routes()))))
}

// headers sets the headers of the design on every answer, a refusal too.
func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", CSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// methods answers every method but GET and HEAD with 405. The wiki only reads.
func (s *Server) methods(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "the wiki only reads: it answers GET and HEAD", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hosts refuses a request for another host. In DNS rebinding, a hostile name resolves to loopback, and its
// request carries that name.
func (s *Server) hosts(next http.Handler) http.Handler {
	port := strconv.Itoa(s.Port)
	allowed := []string{net.JoinHostPort("localhost", port), net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port)}
	if s.Port == 80 {
		// A browser leaves the default port of HTTP out of Host.
		allowed = append(allowed, "localhost", "127.0.0.1", "[::1]")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, a := range allowed {
			if strings.EqualFold(r.Host, a) {
				next.ServeHTTP(w, r)
				return
			}
		}
		http.Error(w, "the wiki answers only for localhost:"+port, http.StatusForbidden)
	})
}

// sites answers a request of the wiki itself, a typed address and a program, by Sec-Fetch-Site. It refuses a
// request of another site, and of another local server, unless it is a GET that loads a whole tab: a click on a
// link. The other page cannot read that tab.
func (s *Server) sites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "same-origin", "none":
			next.ServeHTTP(w, r)
			return
		case "cross-site", "same-site":
			if r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" {
				next.ServeHTTP(w, r)
				return
			}
		}
		http.Error(w, "the wiki answers no request of another site", http.StatusForbidden)
	})
}

// rawPrefix is the prefix of the HTTP address of the raw text of a document.
const rawPrefix = Prefix + "raw/"

// FileServerFS clears Cache-Control on errors. Keep the wiki's policy on those answers too.
type fileResponse struct{ http.ResponseWriter }

func (w fileResponse) WriteHeader(status int) {
	if status >= 400 {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.ResponseWriter.WriteHeader(status)
}

func staticFiles(files fs.FS) http.Handler {
	handler := http.StripPrefix(Prefix+"static/", http.FileServerFS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(fileResponse{w}, r)
	})
}

// routes serves the paths of the wiki. Each path outside the reserved prefix gets the page, which asks for the
// content of its path under the prefix. An address of the raw text that names no clean path gets a plain 404 before
// the mux, which would redirect it to a clean path.
func (s *Server) routes() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // the embedded folder always exists
	}
	mux := http.NewServeMux()
	assets := staticFiles(viewer.Assets)
	for _, name := range []string{
		"ribbon-theme.css", "viewer.css", "ribbon-reader.css", "ribbon-history.css", "ribbon-inspector.css",
		"viewer.js", "ribbon-reader.js", "ribbon-markdown.js", "ribbon-comparison.js", "ribbon-history.js", "ribbon-inspector.js",
	} {
		mux.Handle("GET "+Prefix+"static/"+name, assets)
	}
	mux.Handle("GET "+Prefix+"static/", staticFiles(files))
	mux.HandleFunc("GET "+Prefix+"api/page", func(w http.ResponseWriter, r *http.Request) {
		reply(w)(s.Backend.Page(r.Context(), r.URL.Query().Get("path")))
	})
	mux.HandleFunc("GET "+Prefix+"api/search", func(w http.ResponseWriter, r *http.Request) {
		words := Words(r.URL.Query().Get("q"))
		if len(words) == 0 {
			reply(w)(Hits{Hits: []Hit{}}, nil)
			return
		}
		hits, err := s.Backend.Search(r.Context(), words, r.URL.Query().Get("prefix") == "1")
		if hits == nil {
			hits = []Hit{}
		}
		reply(w)(Hits{Hits: hits}, err)
	})
	mux.HandleFunc("GET "+Prefix+"api/paths", func(w http.ResponseWriter, r *http.Request) {
		paths, err := s.Backend.Paths(r.Context())
		if paths == nil {
			paths = []Path{}
		}
		reply(w)(Paths{Paths: paths}, err)
	})
	mux.HandleFunc("GET "+Prefix+"api/review", func(w http.ResponseWriter, r *http.Request) {
		rv, err := s.Backend.Review(r.Context())
		if rv.Waiting == nil {
			rv.Waiting = []Waiting{}
		}
		if rv.Notices == nil {
			rv.Notices = []string{}
		}
		for i := range rv.Waiting {
			if rv.Waiting[i].Notes == nil {
				rv.Waiting[i].Notes = []string{}
			}
		}
		reply(w)(rv, err)
	})
	mux.HandleFunc("GET "+historyAPIPath, s.serveHistory)
	mux.HandleFunc("GET "+historyVersionAPI, s.serveHistoryVersion)
	mux.HandleFunc("GET "+rawPrefix+"{path...}", func(w http.ResponseWriter, r *http.Request) {
		text, err := s.Backend.Raw(r.Context(), r.PathValue("path"))
		if err != nil {
			reply(w)(nil, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(text)))
		if r.Method == http.MethodHead {
			return
		}
		io.WriteString(w, text)
	})
	mux.HandleFunc("GET "+Prefix+"version", func(w http.ResponseWriter, r *http.Request) {
		reply(w)(Version{Version: s.Version, Store: s.Store}, nil)
	})
	mux.HandleFunc("GET "+Prefix, http.NotFound)
	mux.HandleFunc("GET /-", http.NotFound)
	page, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic(err) // the embedded page always exists
	}
	mux.HandleFunc("GET "+Prefix+"search", func(w http.ResponseWriter, r *http.Request) {
		servePage(w, r, page)
	})
	mux.HandleFunc("GET "+Prefix+"review", func(w http.ResponseWriter, r *http.Request) {
		servePage(w, r, page)
	})
	historyPage := func(w http.ResponseWriter, r *http.Request) { servePage(w, r, page) }
	mux.HandleFunc("GET "+historyPagePath, historyPage)
	mux.HandleFunc("GET "+historyPagePath+"/{path...}", historyPage)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		servePage(w, r, page)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == strings.TrimSuffix(rawPrefix, "/") || strings.HasPrefix(r.URL.Path, rawPrefix)) && !cleanRaw(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		if !allowHistoryRoute(r.URL) {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// cleanRaw reports whether the address of a raw text names a path: one or more parts after the prefix, none of
// them empty, . or .., as the path of a document has them.
func cleanRaw(p string) bool {
	rest, ok := strings.CutPrefix(p, rawPrefix)
	if !ok || rest == "" {
		return false
	}
	for _, part := range strings.Split(rest, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// servePage sends the page of the wiki. It never redirects by the name of the path, as ServeFileFS does for a path
// that ends in /index.html, so a document of any name gets the page.
func servePage(w http.ResponseWriter, r *http.Request, page []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(page))
}

// reply returns a function that writes a value as JSON, or an error with its status.
func reply(w http.ResponseWriter) func(any, error) {
	return func(v any, err error) {
		switch {
		case errors.Is(err, ErrBadHistoryQuery):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, ErrNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
		case errors.Is(err, ErrNoRaw):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
	}
}

// Words splits the text of a search into its words, as search --memory takes them: a text in double quotes is one
// word with its spaces, and a quote with no end runs to the end of the text.
func Words(q string) []string {
	var words []string
	for {
		q = strings.TrimSpace(q)
		if q == "" {
			return words
		}
		if rest, ok := strings.CutPrefix(q, `"`); ok {
			phrase, after, _ := strings.Cut(rest, `"`)
			if phrase = strings.TrimSpace(phrase); phrase != "" {
				words = append(words, phrase)
			}
			q = after
			continue
		}
		i := strings.IndexAny(q, " \t\n\r\"")
		if i < 0 {
			return append(words, q)
		}
		words = append(words, q[:i])
		q = q[i:]
	}
}
