package commands

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/ui"
	"github.com/atmin/memcore/internal/wiki"
)

// openBrowser opens an address in the default browser. Tests replace it.
var openBrowser = ui.OpenExternal

// runSQLUI opens the wiki of the store in the default browser. It removes the mark serve.stopped, starts the
// resident memcore when none of this version runs, waits until it answers, and opens the address, or the root. The
// address is a path as show takes it, a path with a leading slash, or an address of the scheme memcore. When the resident
// memcore cannot listen, it prints the cause and the setting. With --stop, it stops the resident memcore, and
// writes the mark, so no command starts it until the next memcore ui. Only the person runs it.
func runSQLUI(env Env, args []string) error {
	const usage = "usage: memcore ui [<address>] | --stop | --install | --uninstall, with " + storeSwitch + "=sqlite"
	flags := flag.NewFlagSet("ui", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	stop := flags.Bool("stop", false, "stop the resident memcore")
	install := flags.Bool("install", false, "write the application of the wiki, which claims the scheme memcore")
	uninstall := flags.Bool("uninstall", false, "remove the application of the wiki")
	pos, err := parseInterleaved(flags, args)
	if err != nil || len(pos) > 1 || ((*stop || *install || *uninstall) && len(args) != 1) {
		return usageErr(usage)
	}
	if err := guards.Agent(); err != nil {
		return err
	}
	switch {
	case *install:
		return installWikiApp(env)
	case *uninstall:
		return uninstallApp(env)
	}
	addr := ""
	if len(pos) == 1 {
		addr = pos[0]
	}
	target, err := wiki.Address(addr)
	if err != nil {
		return err
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if *stop {
		return stopWiki(env, dir)
	}
	base, err := ensureResident(dir)
	if err != nil {
		return err
	}
	link := base + target
	if err := openBrowser(link); err != nil {
		return err
	}
	fmt.Fprintf(env.Out, "Opened %s\n", link)
	return nil
}

// stopWiki writes the mark serve.stopped, and stops the resident memcore of the store in dir.
func stopWiki(env Env, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create the store folder: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, serveStopped), nil, 0o600); err != nil {
		return fmt.Errorf("mark the stop of the wiki: %w", err)
	}
	stopped, err := stopResident(dir)
	if err != nil {
		return err
	}
	if stopped {
		fmt.Fprintln(env.Out, "Stopped the wiki. No command starts it again until memcore ui.")
	} else {
		fmt.Fprintln(env.Out, "The wiki does not run. No command starts it until memcore ui.")
	}
	return nil
}

// ensureResident makes a resident memcore of this version serve the store in dir, and returns the base of its
// address, as http://localhost:6362. It removes the mark serve.stopped. It replaces a resident memcore of another
// version. A start by ui ignores the wait of serveEvery, because the person asked for it.
func ensureResident(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create the store folder: %w", err)
	}
	if err := os.Remove(filepath.Join(dir, serveStopped)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("remove the mark of the stop of the wiki: %w", err)
	}
	port, err := wikiPort(dir)
	if err != nil {
		return "", err
	}
	base := fmt.Sprintf("http://localhost:%d", port)
	own := wiki.Version{Version: residentVersion(), Store: storeID(dir)}
	if residentRuns(dir) {
		if v, err := residentAt(port); err == nil && v == own {
			return base, nil
		}
	}
	// The started serve replaces a resident memcore of another version, and ends when one of this version runs.
	if err := os.Remove(filepath.Join(dir, serveError)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("remove the old cause of the wiki: %w", err)
	}
	if err := startResident(dir); err != nil {
		return "", err
	}
	// Only an answer of this store and this version counts: a wiki of another store can hold the port.
	for deadline := time.Now().Add(residentWait); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if v, err := residentAt(port); err == nil && v == own {
			return base, nil
		}
		if b, err := os.ReadFile(filepath.Join(dir, serveError)); err == nil && strings.TrimSpace(string(b)) != "" {
			return "", errors.New(strings.TrimSpace(string(b)))
		}
	}
	return "", fmt.Errorf("the wiki does not answer on the port %d after %s: run memcore serve with %s=sqlite at a terminal to see its error", port, residentWait, storeSwitch)
}
