package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/atmin/memcore/internal/wiki"
)

// The files of the resident memcore, in the folder of the store.
const (
	serveLock  = "serve.lock"  // held by the one resident memcore of the store
	servePID   = "serve.pid"   // the process id of the resident memcore, for ui --stop
	serveError = "serve.error" // the cause when the resident memcore cannot listen, for ui
	portFile   = "port"        // one number: another port than 6362
	storeDB    = "memory.db"   // the database of the store, which sqlstore writes
)

// portVar is the variable that names another port than 6362. It wins over the file port of the store.
const portVar = "MEMCORE_PORT"

// serveSignals returns the channel that ends the resident memcore. Tests replace it.
var serveSignals = func() (<-chan os.Signal, func()) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	return c, func() { signal.Stop(c) }
}

// runSQLServe runs the resident memcore: it serves the wiki of the store on the port of the store, on 127.0.0.1 and
// on ::1, until a signal ends it. It writes nothing to the store. It ends at once, with no error, when the mark
// serve.stopped exists, or when a resident memcore of the store runs that it does not replace. It replaces one that
// reports another version. When another program holds the port, it writes the cause to serve.error in the folder
// of the store, and ends with that error. It never takes another port by itself.
func runSQLServe(env Env, args []string) error {
	if len(args) != 0 {
		return usageErr("usage: memcore serve, with " + storeSwitch + "=sqlite")
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if serveIsStopped(dir) {
		return nil
	}
	unlock, ok, err := lockStoreFile(dir, serveLock)
	if err != nil {
		return err
	}
	if !ok {
		if !replaceResident(dir) {
			return nil
		}
		if unlock, ok, err = lockStoreFile(dir, serveLock); err != nil || !ok {
			return err
		}
	}
	defer unlock()
	// A resident memcore that a crash ended leaves its process id. ui --stop waits for the new one.
	pid := filepath.Join(dir, servePID)
	if err := os.Remove(pid); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the old process id of the resident memcore: %w", err)
	}
	// ui --stop can write the mark while this start waits for the lock.
	if serveIsStopped(dir) {
		return nil
	}
	port, err := wikiPort(dir)
	if err != nil {
		return serveFailed(dir, err)
	}
	lns, err := listenLoopback(port)
	if err != nil {
		return serveFailed(dir, err)
	}
	os.Remove(filepath.Join(dir, serveError))
	if err := os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		closeAll(lns)
		return fmt.Errorf("write the process id of the resident memcore: %w", err)
	}
	defer os.Remove(pid)
	stop, done := serveSignals()
	defer done()
	go func() {
		<-stop
		closeAll(lns)
	}()
	s := &wiki.Server{Backend: WikiBackend(), Port: port, Version: residentVersion(), Store: storeID(dir)}
	return s.Serve(lns...)
}

// residentVersion returns the version that the resident memcore reports at /-/version: the line of memcore version,
// with the commit of the build. A command compares it with its own.
func residentVersion() string {
	info, ok := debug.ReadBuildInfo()
	return strings.TrimSpace(versionLine(Version, info, ok))
}

// storeID names the store in dir by a hash of its folder, which /-/version reports. A resident memcore of
// another store on the port then never passes for the one of this store.
func storeID(dir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	return hex.EncodeToString(sum[:8])
}

// serveIsStopped reports whether the mark serve.stopped exists in the folder of the store in dir.
func serveIsStopped(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, serveStopped))
	return err == nil
}

// replaceResident stops the resident memcore of the store in dir when it reports another version, and reports
// whether it stopped. It keeps one that reports this version, one that does not answer, and one of another store.
func replaceResident(dir string) bool {
	port, err := wikiPort(dir)
	if err != nil {
		return false
	}
	v, err := residentAt(port)
	if err != nil || v.Store != storeID(dir) || v.Version == residentVersion() {
		return false
	}
	stopped, err := stopResident(dir)
	return stopped && err == nil
}

// wikiPort returns the port of the wiki: MEMCORE_PORT, else the number in the file port of the store, else 6362.
func wikiPort(dir string) (int, error) {
	text, from := os.Getenv(portVar), portVar
	if text == "" {
		b, err := os.ReadFile(filepath.Join(dir, portFile))
		switch {
		case errors.Is(err, os.ErrNotExist):
			return wiki.Port, nil
		case err != nil:
			return 0, fmt.Errorf("read the file port of the store: %w", err)
		}
		text, from = string(b), filepath.Join(dir, portFile)
	}
	port, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%s holds %q, which is no port from 1 to 65535", from, strings.TrimSpace(text))
	}
	return port, nil
}

// listenLoopback listens on the port of 127.0.0.1 and of ::1, because localhost can resolve to either. A machine
// with no IPv6 loopback gets only 127.0.0.1. When another program holds the port, the error names the setting.
func listenLoopback(port int) ([]net.Listener, error) {
	held := func(err error) error {
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("another program holds the port %d of localhost, so the wiki does not run. The file %s in the folder of the store, or %s, names another port: %w", port, portFile, portVar, err)
		}
		return fmt.Errorf("listen on the port %d of localhost: %w", port, err)
	}
	v4, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, held(err)
	}
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	switch {
	case err == nil:
		return []net.Listener{v4, v6}, nil
	case errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPROTONOSUPPORT):
		return []net.Listener{v4}, nil
	}
	v4.Close()
	return nil, held(err)
}

// serveFailed writes the cause of a failed start to serve.error in the folder of the store, for ui to print, and
// returns it.
func serveFailed(dir string, cause error) error {
	// The rename shows ui the whole cause, or none.
	path := filepath.Join(dir, serveError)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(cause.Error()+"\n"), 0o600); err != nil {
		return fmt.Errorf("%w, and the cause was not written: %v", cause, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("%w, and the cause was not written: %v", cause, err)
	}
	return cause
}

// closeAll closes each listener.
func closeAll(lns []net.Listener) {
	for _, ln := range lns {
		ln.Close()
	}
}

// The marks of the resident memcore, in the folder of the store.
const (
	serveStarted = "serve.started" // the time of the last start in the background
	serveStopped = "serve.stopped" // ui --stop wrote it: no command starts the resident memcore
)

// serveEvery is the least time between two starts of the resident memcore by the commands, so a start that fails,
// as in a sandbox that forbids a local port, does not repeat at each command.
const serveEvery = 30 * time.Second

// residentWait is how long ui waits for the resident memcore to answer, and how long a stop waits for its end.
var residentWait = 5 * time.Second

// killResident ends the resident memcore with the process id pid. Tests replace it.
var killResident = func(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

// residentRuns reports whether a resident memcore of the store in dir runs: whether it holds serve.lock.
func residentRuns(dir string) bool {
	unlock, ok, err := lockStoreFile(dir, serveLock)
	if err != nil {
		return false
	}
	if ok {
		unlock()
		return false
	}
	return true
}

// residentAt returns the version and the store that the wiki on port reports at /-/version.
func residentAt(port int) (wiki.Version, error) {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+wiki.Prefix+"version", nil)
	if err != nil {
		return wiki.Version{}, fmt.Errorf("ask the wiki for its version: %w", err)
	}
	req.Host = net.JoinHostPort("localhost", strconv.Itoa(port))
	client := http.Client{Timeout: time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return wiki.Version{}, fmt.Errorf("ask the wiki for its version: %w", err)
	}
	defer resp.Body.Close()
	var v wiki.Version
	if resp.StatusCode != http.StatusOK {
		return wiki.Version{}, fmt.Errorf("ask the wiki for its version: the port %d answers %s", port, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&v); err != nil || v.Version == "" {
		return wiki.Version{}, fmt.Errorf("ask the wiki for its version: the port %d gives no version", port)
	}
	return v, nil
}

// stopResident ends the resident memcore of the store in dir, and waits until it ends. It reports false when none
// runs. It reads the process id only while the lock is held, and waits for one that is still starting. A new
// resident memcore removes a stale serve.pid before it reads anything, so a stale one ends no other process.
func stopResident(dir string) (bool, error) {
	if !residentRuns(dir) {
		return false, nil
	}
	pid, err := residentPID(dir)
	if err != nil || pid == 0 {
		return true, err
	}
	if err := killResident(pid); err != nil && !errors.Is(err, syscall.ESRCH) {
		return true, fmt.Errorf("stop the resident memcore %d: %w", pid, err)
	}
	for deadline := time.Now().Add(residentWait); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if !residentRuns(dir) {
			return true, nil
		}
	}
	return true, fmt.Errorf("the resident memcore %d did not end within %s", pid, residentWait)
}

// residentPID returns the process id of the resident memcore of the store in dir. It waits up to residentWait for
// one that holds the lock and has not yet written its process id. It returns 0 when the resident memcore ends first.
func residentPID(dir string) (int, error) {
	for deadline := time.Now().Add(residentWait); ; time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(dir, servePID))
		if err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil || pid <= 1 {
				return 0, fmt.Errorf("serve.pid holds %q, which is no process id", strings.TrimSpace(string(b)))
			}
			return pid, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return 0, fmt.Errorf("read the process id of the resident memcore: %w", err)
		}
		if !residentRuns(dir) {
			return 0, nil
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("the resident memcore wrote no process id within %s", residentWait)
		}
	}
}

// startResident starts the resident memcore of the store in dir in the background, and marks the time of the start.
func startResident(dir string) error {
	mark := filepath.Join(dir, serveStarted)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		return fmt.Errorf("mark the start of the resident memcore: %w", err)
	}
	now := time.Now()
	if err := os.Chtimes(mark, now, now); err != nil {
		return fmt.Errorf("mark the start of the resident memcore: %w", err)
	}
	return startStoreBackground(dir, "serve")
}

// autoServe starts the resident memcore in the background after a command of the store, when all of these hold:
//   - The command ended with no error, so a refusal leaves the folder of the store as it was.
//   - The command is not help, serve or sync, its arguments ask for no help, and it is not a late call.
//   - The folder of the store holds its database, memory.db, and no mark serve.stopped.
//   - No start happened less than serveEvery ago.
//
// The started serve ends at once when a resident memcore of this version runs, and replaces one of another version.
// autoServe sends no request, and never waits for the resident memcore. It reports nothing: a start that fails
// prints nothing.
func autoServe(command string, args []string, failed error) {
	if failed != nil || slices.Contains([]string{"help", "serve", "sync"}, command) || slices.Contains(args, "--help") || slices.Contains(args, "-h") || Late(command, args) {
		return
	}
	dir, err := storeDir()
	if err != nil {
		return
	}
	if info, err := os.Stat(filepath.Join(dir, storeDB)); err != nil || !info.Mode().IsRegular() {
		return
	}
	if serveIsStopped(dir) {
		return
	}
	// One call at a time checks and starts. A call that finds another call at it leaves the start to that call.
	unlock, ok, err := lockStoreFile(dir, "serve.schedule")
	if err != nil || !ok {
		return
	}
	defer unlock()
	if info, err := os.Stat(filepath.Join(dir, serveStarted)); err == nil && time.Since(info.ModTime()) < serveEvery {
		return
	}
	startResident(dir)
}
