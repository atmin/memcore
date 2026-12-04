package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// freePort returns a port that no program holds now. The tests of the resident memcore never take port 6362.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startServe runs serve in the test process, on a free port that MEMCORE_PORT names, and returns the port and a
// function that ends it and returns its error.
func startServe(t *testing.T) (int, func() error) {
	t.Helper()
	port := freePort(t)
	t.Setenv("MEMCORE_PORT", strconv.Itoa(port))
	stop := make(chan os.Signal, 1)
	old := serveSignals
	serveSignals = func() (<-chan os.Signal, func()) { return stop, func() {} }
	t.Cleanup(func() { serveSignals = old })
	done := make(chan error, 1)
	go func() {
		_, err := run(t, t.TempDir(), "", "serve")
		done <- err
	}()
	waitServe(t, port, done)
	var once bool
	end := func() error {
		if once {
			return nil
		}
		once = true
		stop <- os.Interrupt
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			t.Fatal("serve did not end")
			return nil
		}
	}
	t.Cleanup(func() { end() })
	return port, end
}

// waitServe waits until the wiki answers on port, or fails the test when serve ends first.
func waitServe(t *testing.T, port int, done chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("serve ended before it answered: %v", err)
		default:
		}
		if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/-/version", port)); err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("serve did not answer within 10 seconds")
}

// getWiki sends a GET with the Host of localhost to addr, and returns the status and the body.
func getWiki(t *testing.T, addr string, port int, target string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("GET", "http://"+addr+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = net.JoinHostPort("localhost", strconv.Itoa(port))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s of %s: %v", target, addr, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

func TestServeListens(t *testing.T) {
	wikiTree(t)
	port, end := startServe(t)
	addrs := []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	if ln, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		ln.Close()
		addrs = append(addrs, net.JoinHostPort("::1", strconv.Itoa(port)))
	}
	for _, addr := range addrs {
		if code, body := getWiki(t, addr, port, "/work/memories/fact.md"); code != 200 || !strings.Contains(body, "/-/static/wiki.js") {
			t.Errorf("the page of %s got %d:\n%s", addr, code, body)
		}
		code, body := getWiki(t, addr, port, "/-/api/page?path=work/memories/fact.md")
		if code != 200 || !strings.Contains(body, "A fact.") {
			t.Errorf("the content of %s got %d:\n%s", addr, code, body)
		}
		code, body = getWiki(t, addr, port, "/-/version")
		var v struct{ Version string }
		if err := json.Unmarshal([]byte(body), &v); code != 200 || err != nil || v.Version != residentVersion() {
			t.Errorf("the version of %s got %d %q, want %q", addr, code, body, residentVersion())
		}
	}
	dir, err := storeDir()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := os.ReadFile(filepath.Join(dir, servePID))
	if err != nil || strings.TrimSpace(string(pid)) != strconv.Itoa(os.Getpid()) {
		t.Errorf("serve.pid holds %q, %v, want %d", pid, err, os.Getpid())
	}
	if err := end(); err != nil {
		t.Errorf("serve ended with %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, servePID)); !os.IsNotExist(err) {
		t.Errorf("serve.pid stays after the end: %v", err)
	}
}

// TestServeOnce checks that a second resident memcore of one store ends at once, and leaves the first.
func TestServeOnce(t *testing.T) {
	wikiTree(t)
	port, _ := startServe(t)
	done := make(chan error, 1)
	go func() {
		_, err := run(t, t.TempDir(), "", "serve")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the second serve ended with %v, want no error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second serve did not end")
	}
	if code, _ := getWiki(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), port, "/-/version"); code != 200 {
		t.Errorf("the first serve got %d after the second ended", code)
	}
}

func TestServePortHeld(t *testing.T) {
	dir := wikiTree(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	t.Setenv("MEMCORE_PORT", strconv.Itoa(port))
	_, err = run(t, t.TempDir(), "", "serve")
	if err == nil || !strings.Contains(err.Error(), "another program holds the port "+strconv.Itoa(port)) {
		t.Fatalf("serve on a held port ended with %v, want the cause", err)
	}
	cause, err := os.ReadFile(filepath.Join(dir, serveError))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"another program holds the port " + strconv.Itoa(port), "MEMCORE_PORT", "port"} {
		if !strings.Contains(string(cause), want) {
			t.Errorf("serve.error lacks %q:\n%s", want, cause)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, servePID)); !os.IsNotExist(err) {
		t.Errorf("a serve that does not listen wrote serve.pid: %v", err)
	}
}

func TestWikiPort(t *testing.T) {
	tests := []struct {
		name, env, file string
		want            int
		err             string
	}{
		{"the default", "", "", 6362, ""},
		{"the file", "", "7001\n", 7001, ""},
		{"the variable wins", "7002", "7001", 7002, ""},
		{"a bad file", "", "port", 0, "no port"},
		{"a bad variable", "70000", "", 0, "no port"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("MEMCORE_PORT", tt.env)
			if tt.file != "" {
				if err := os.WriteFile(filepath.Join(dir, "port"), []byte(tt.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := wikiPort(dir)
			if got != tt.want || (tt.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.err)) {
				t.Errorf("wikiPort = %d, %v, want %d and %q", got, err, tt.want, tt.err)
			}
		})
	}
}

// TestServeStartsNoSync checks that serve, which a command starts in the background, starts no sync and appends no
// event to the use log.
func TestServeStartsNoSync(t *testing.T) {
	newHome(t)
	t.Setenv("MEMCORE_STORE", "sqlite")
	dir := connectedStore(t)
	starts := syncStarts(t, nil)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("MEMCORE_PORT", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	if _, err := run(t, t.TempDir(), "", "serve"); err == nil {
		t.Fatal("serve on a held port ended with no error")
	}
	if len(*starts) != 0 {
		t.Errorf("serve started %q", *starts)
	}
	if b, err := os.ReadFile(filepath.Join(dir, storeLogFile)); err == nil && strings.Contains(string(b), `"serve"`) {
		t.Errorf("serve appended an event to the use log:\n%s", b)
	}
}
