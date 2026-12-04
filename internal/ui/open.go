package ui

import (
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
)

// goos and command are the system and the start of a program; tests replace them.
var (
	goos    = runtime.GOOS
	command = exec.Command
)

// OpenExternal opens a link of the page in the default browser, as a target="_blank" link does in a browser.
// Only http, https and mailto links open, so a page never starts a local file or another scheme.
func OpenExternal(link string) error {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "mailto") {
		return fmt.Errorf("open %q: only http, https and mailto links open outside memcore", link)
	}
	opener := "xdg-open"
	if goos == "darwin" {
		opener = "open"
	}
	cmd := command(opener, link)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open %s with %s: %w", link, opener, err)
	}
	go cmd.Wait()
	return nil
}
