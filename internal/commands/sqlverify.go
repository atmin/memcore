package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"

	"github.com/atmin/memcore/internal/guards"
)

// runSQLVerify checks a document of the SQLite store, or every document under a folder of the store, for dead
// references and forbidden words, and prints the faults and the warnings as runVerify does. The argument is a
// path of the store, and "." or "./" names the whole store. It reads no path on disk, and runs no git.
func runSQLVerify(env Env, args []string) error {
	if len(args) != 1 {
		return usageErr("usage: memcore verify <path>")
	}
	p := "."
	if path.Clean(filepath.ToSlash(args[0])) != "." {
		var err error
		if p, err = cleanPath(args[0]); err != nil {
			return err
		}
	}
	env.event().Paths = []string{p}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	w, err := openWorkTree(s, "")
	if err != nil {
		return err
	}
	defer w.close()
	// A path under a file is no path of the store either.
	if _, err := os.Stat(filepath.Join(w.dir, filepath.FromSlash(p))); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return inputErrf("%s is no path of the store: verify checks a document, a level folder or a kind folder of the store", args[0])
	} else if err != nil {
		return fmt.Errorf("find %s: %w", p, err)
	}
	r, err := guards.Verify(w.dir, p)
	if err != nil {
		return err
	}
	for _, f := range r.Faults {
		fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
	}
	for _, f := range r.Warnings {
		fmt.Fprintf(env.Out, "%s:%d: warning: %s\n", f.Path, f.Line, f.Message)
	}
	if len(r.Faults) > 0 {
		return fmt.Errorf("%d faults", len(r.Faults))
	}
	noun := "warnings"
	if len(r.Warnings) == 1 {
		noun = "warning"
	}
	fmt.Fprintf(env.Out, "No faults, %d %s.\n", len(r.Warnings), noun)
	return nil
}
