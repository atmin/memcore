package commands

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"

	"github.com/atmin/memcore/internal/wiki"
)

// The files of the resident memcore, in the folder of the store.
const (
	serveLock  = "serve.lock"  // held by the one resident memcore of the store
	servePID   = "serve.pid"   // the process id of the resident memcore, for ui --stop
	serveError = "serve.error" // the cause when the resident memcore cannot listen, for ui
	portFile   = "port"        // one number: another port than 6362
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
// on ::1, until a signal ends it. It writes nothing to the store. It ends at once, with no error, when another
// resident memcore of the store runs. When another program holds the port, it writes the cause to serve.error in
// the folder of the store, and ends with that error. It never takes another port by itself.
func runSQLServe(env Env, args []string) error {
	if len(args) != 0 {
		return usageErr("usage: memcore serve, with " + storeSwitch + "=sqlite")
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	unlock, ok, err := lockStoreFile(dir, serveLock)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	port, err := wikiPort(dir)
	if err != nil {
		return serveFailed(dir, err)
	}
	lns, err := listenLoopback(port)
	if err != nil {
		return serveFailed(dir, err)
	}
	os.Remove(filepath.Join(dir, serveError))
	pid := filepath.Join(dir, servePID)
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
	s := &wiki.Server{Backend: WikiBackend(), Port: port, Version: residentVersion()}
	return s.Serve(lns...)
}

// residentVersion returns the version that the resident memcore reports at /-/version: the line of memcore version,
// with the commit of the build. A command compares it with its own.
func residentVersion() string {
	info, ok := debug.ReadBuildInfo()
	return strings.TrimSpace(versionLine(Version, info, ok))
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
	if err := os.WriteFile(filepath.Join(dir, serveError), []byte(cause.Error()+"\n"), 0o600); err != nil {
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
