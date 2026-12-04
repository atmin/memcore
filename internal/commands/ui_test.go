package commands

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/wiki"
)

// residentInProcess makes each start of serve run in the test process, on the port of MEMCORE_PORT, and makes
// killResident end it. It returns the number of starts so far. The cleanup ends every serve that still runs.
func residentInProcess(t *testing.T) func() int {
	t.Helper()
	var mu sync.Mutex
	var stops []chan os.Signal
	var dones []chan error
	oldStart, oldSignals, oldKill := startStoreBackground, serveSignals, killResident
	serveSignals = func() (<-chan os.Signal, func()) {
		mu.Lock()
		defer mu.Unlock()
		stop := make(chan os.Signal, 1)
		stops = append(stops, stop)
		return stop, func() {}
	}
	startStoreBackground = func(dir string, args ...string) error {
		if len(args) == 0 || args[0] != "serve" {
			return nil
		}
		done := make(chan error, 1)
		mu.Lock()
		dones = append(dones, done)
		mu.Unlock()
		go func() {
			done <- Run(Env{Dir: dir, In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, "serve", nil)
		}()
		return nil
	}
	killResident = func(int) error {
		mu.Lock()
		defer mu.Unlock()
		for _, stop := range stops {
			select {
			case stop <- os.Interrupt:
			default:
			}
		}
		return nil
	}
	t.Cleanup(func() {
		killResident(0)
		mu.Lock()
		all := dones
		mu.Unlock()
		for _, done := range all {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("a serve did not end within 10s")
			}
		}
		startStoreBackground, serveSignals, killResident = oldStart, oldSignals, oldKill
	})
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(dones)
	}
}

// browserOpens replaces openBrowser, and returns the addresses that it opened.
func browserOpens(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	old := openBrowser
	openBrowser = func(link string) error {
		opened = append(opened, link)
		return nil
	}
	t.Cleanup(func() { openBrowser = old })
	return &opened
}

// uiStore returns a new store with one document, on a free port of MEMCORE_PORT, with no agent set.
func uiStore(t *testing.T) (string, string, int) {
	t.Helper()
	home := newHome(t)
	dir := storeEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	port := freePort(t)
	t.Setenv("MEMCORE_PORT", strconv.Itoa(port))
	t.Setenv("CLAUDECODE", "")
	return home, dir, port
}

func TestUIOpensRoot(t *testing.T) {
	home, dir, port := uiStore(t)
	starts := residentInProcess(t)
	opened := browserOpens(t)
	if err := os.WriteFile(filepath.Join(dir, serveStopped), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("http://localhost:%d/", port)
	for i := range 2 {
		out, err := run(t, home, "", "ui")
		if err != nil {
			t.Fatalf("ui %d: %v\n%s", i+1, err, out)
		}
		if out != "Opened "+want+"\n" {
			t.Errorf("ui %d printed %q, want Opened %s", i+1, out, want)
		}
	}
	if len(*opened) != 2 || (*opened)[0] != want || (*opened)[1] != want {
		t.Errorf("ui opened %q, want %s twice", *opened, want)
	}
	if n := starts(); n != 1 {
		t.Errorf("two runs of ui started the resident memcore %d times, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(dir, serveStopped)); !os.IsNotExist(err) {
		t.Errorf("ui left the mark serve.stopped: %v", err)
	}
	if code, _ := getWiki(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), port, "/memory/memories/fact.md"); code != 200 {
		t.Errorf("the page of the document answered %d, want 200", code)
	}
	t.Setenv("CLAUDECODE", "1")
	if _, err := run(t, home, "", "ui"); err == nil || !strings.Contains(err.Error(), "CLAUDECODE") {
		t.Errorf("ui by an agent: error = %v, want a refusal that names CLAUDECODE", err)
	}
}

func TestUIPortHeld(t *testing.T) {
	home, dir, port := uiStore(t)
	residentInProcess(t)
	opened := browserOpens(t)
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, err = run(t, home, "", "ui")
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("another program holds the port %d", port)) || !strings.Contains(err.Error(), "MEMCORE_PORT") {
		t.Errorf("ui on a held port: error = %v, want the cause and the setting", err)
	}
	if len(*opened) != 0 {
		t.Errorf("ui on a held port opened %q", *opened)
	}
	if residentRuns(dir) {
		t.Error("a resident memcore runs after it failed to listen")
	}
}

func TestUIStop(t *testing.T) {
	home, dir, _ := uiStore(t)
	starts := residentInProcess(t)
	browserOpens(t)
	if out, err := run(t, home, "", "ui"); err != nil {
		t.Fatalf("ui: %v\n%s", err, out)
	}
	out, err := run(t, home, "", "ui", "--stop")
	if err != nil || out != "Stopped the wiki. No command starts it again until memcore ui.\n" {
		t.Errorf("ui --stop = %q, %v", out, err)
	}
	if residentRuns(dir) {
		t.Error("the resident memcore runs after ui --stop")
	}
	if _, err := os.Stat(filepath.Join(dir, serveStopped)); err != nil {
		t.Errorf("ui --stop wrote no mark serve.stopped: %v", err)
	}
	os.Remove(filepath.Join(dir, serveStarted)) // outside the wait of 30 seconds
	if out, err := run(t, home, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	if n := starts(); n != 1 {
		t.Errorf("a command after ui --stop started the resident memcore: %d starts, want 1", n)
	}
	out, err = run(t, home, "", "ui", "--stop")
	if err != nil || out != "The wiki does not run. No command starts it until memcore ui.\n" {
		t.Errorf("a second ui --stop = %q, %v", out, err)
	}
	for _, args := range [][]string{{"ui", "--stop", "--stop"}, {"ui", "--stop", "dev"}, {"ui", "dev", "notes"}} {
		if _, err := run(t, home, "", args...); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: error = %v, want the usage", args, err)
		}
	}
}

func TestUIOtherStore(t *testing.T) {
	home, _, port := uiStore(t)
	residentInProcess(t)
	opened := browserOpens(t)
	// The wiki of another store, of this version, holds the port.
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	other := &wiki.Server{Backend: WikiBackend(), Port: port, Version: residentVersion(), Store: storeID(t.TempDir())}
	go other.Serve(ln)
	defer ln.Close()
	_, err = run(t, home, "", "ui")
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("another program holds the port %d", port)) {
		t.Errorf("ui with the wiki of another store on the port: error = %v, want the held port", err)
	}
	if len(*opened) != 0 {
		t.Errorf("ui opened %q, the wiki of another store", *opened)
	}
}

func TestUIOpensAddress(t *testing.T) {
	home, dir, port := uiStore(t)
	starts := residentInProcess(t)
	opened := browserOpens(t)
	base := fmt.Sprintf("http://localhost:%d", port)
	for _, tt := range []struct{ addr, want string }{
		{"memory/memories/fact.md", "/memory/memories/fact.md"},
		{"/memory/memories/fact.md", "/memory/memories/fact.md"},
		{"memcore:///memory/memories/fact.md", "/memory/memories/fact.md"},
		{"memcore://app", "/"},
		{"memcore://app/search", "/-/search"},
		{"app", "/app"},
	} {
		*opened = nil
		out, err := run(t, home, "", "ui", tt.addr)
		if err != nil || len(*opened) != 1 || (*opened)[0] != base+tt.want || out != "Opened "+base+tt.want+"\n" {
			t.Errorf("ui %s opened %q and printed %q, %v, want %s", tt.addr, *opened, out, err, base+tt.want)
		}
	}
	if code, _ := getWiki(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), port, "/memory/memories/fact.md"); code != 200 {
		t.Errorf("the page of the document answered %d, want 200", code)
	}
	// An address with another host opens nothing, and removes no mark.
	if _, err := run(t, home, "", "ui", "--stop"); err != nil {
		t.Fatal(err)
	}
	*opened = nil
	before := starts()
	_, err := run(t, home, "", "ui", "memcore://memory/memories/fact.md")
	if err == nil || !strings.Contains(err.Error(), "memcore:///memory/memories/fact.md") {
		t.Errorf("ui with another host: error = %v, want one that names memcore:///memory/memories/fact.md", err)
	}
	if len(*opened) != 0 || starts() != before {
		t.Errorf("ui with another host opened %q and started %d times", *opened, starts()-before)
	}
	if _, err := os.Stat(filepath.Join(dir, serveStopped)); err != nil {
		t.Errorf("ui with another host removed the mark serve.stopped: %v", err)
	}
}
