package wiki

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeBackend answers from fixed pages, and records nothing.
type fakeBackend struct {
	pages map[string]Page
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
	tests := []struct {
		name    string
		method  string
		host    string
		headers map[string]string
		want    int
	}{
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
	s := testServer(fakeBackend{})
	h := s.Handler()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "http://"+tt.host+"/", nil)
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
				"Cross-Origin-Resource-Policy": "same-origin",
			}
			for k, v := range want {
				if got := w.Header().Get(k); got != v {
					t.Errorf("the header %s is %q, want %q", k, got, v)
				}
			}
			if tt.want == http.StatusMethodNotAllowed && w.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("the header Allow is %q, want GET, HEAD", w.Header().Get("Allow"))
			}
		})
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
