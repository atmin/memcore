// Package wiki serves the memory of the SQLite store as a wiki in the default browser. The server only reads: it
// answers GET and HEAD, on a fixed port of loopback, with no token and no cookie. Five rules keep the pages of
// other sites out, and a strict Content Security Policy keeps the script of a hostile document from running. The
// package imports nothing of the commands: a Backend gives it the data.
package wiki

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Port is the port of the wiki on every machine: MEMC on a phone keypad. A setting names another port.
const Port = 6362

// Prefix is the reserved prefix of the HTTP address. No document has a path under it, so the server keeps it for
// itself: memcore://app/<path> maps to /-/<path>.
const Prefix = "/-/"

// CSP is the Content Security Policy of every answer. A document can hold hostile text, so the page runs only its
// own scripts, loads no remote image, and sends nothing out.
const CSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// ErrNotFound marks an error of the backend for a path that holds nothing. The server answers it with 404.
var ErrNotFound = errors.New("not found")

// Backend gives the server the data of the store.
type Backend interface {
	// Page returns the content at the path p of the store, as the page shows it. p has no leading slash, and ""
	// is the root.
	Page(ctx context.Context, p string) (Page, error)
}

// Page is the content of one path: a document, or the list of a folder.
type Page struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// Server serves the wiki on loopback. It writes nothing.
type Server struct {
	Backend Backend
	// Port is the port of the Host check. Serve takes it from the first listener when it is 0.
	Port int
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

// routes serves the paths of the wiki.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "memcore")
	})
	return mux
}
