package commands

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
)

// caseHome is a home and a store that the write commands built: memories at three levels and in a topic, a plan,
// notes, a script, a helper, a skill, a conventions file and a glossary. ~/dev/app is a repo.
type caseHome struct {
	home, store string
}

// caseBase builds a caseHome once for the cases of one test, which copy it.
func caseBase(t *testing.T) caseHome {
	t.Helper()
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	home := newHome(t)
	dir := filepath.Join(t.TempDir(), "store")
	initT(t, dir)
	dev := mkdirT(t, filepath.Join(home, "dev"))
	app := mkdirT(t, filepath.Join(dev, "app"))
	mkdirT(t, filepath.Join(app, ".git"))
	cmd := func(dir string, stdin string, args ...string) {
		t.Helper()
		if out, err := run(t, dir, stdin, args...); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	remember(t, home, "person", "Read when you need a fact about the person.")
	remember(t, dev, "small-commits", "Read before you commit: one change per commit.")
	remember(t, app, "tests-before-code", "Read before you write code: the tests come first.")
	cmd(app, "", "draft", "topic", "memories/payments", "--description", "Read when you pay.")
	cmd(app, "", "draft", "topic", "memories/payments/cards", "--description", "Read when you pay by card.")
	cmd(app, memoryText("card-limits", "Read when a card payment fails.", "A limit."), "remember", "--topic", "payments/cards")
	cmd(app, memoryText("refunds", "Read when you refund a payment.", "A refund."), "remember", "--topic", "payments")
	cmd(app, "", "draft", "plan", "checkout", "--description", "Read when you build the checkout.")
	cmd(app, "", "draft", "topic", "notes/incidents", "--description", "Read when you look into an incident.")
	cmd(app, "", "draft", "note", "outage", "--description", "Read when the service is down.", "--topic", "incidents")
	cmd(dev, "", "draft", "note", "slow-search", "--description", "Read when search is slow.")
	cmd(dev, "", "draft", "script", "start-stack", "--description", "Run when you start the stack.")
	cmd(dev, "", "draft", "helper", "lib.sh")
	cmd(app, "", "draft", "skill", "deploy", "--description", "Use when you deploy.")
	cmd(app, "", "draft", "conventions")
	cmd(home, "", "draft", "glossary")
	return caseHome{home: home, store: dir}
}

// storeCase is one input of a write command, with a text that its print or its error holds.
type storeCase struct {
	name  string
	dir   string // the working directory, relative to home
	stdin string
	args  []string
	setup func(t *testing.T, home, store string) // changes the store before the command
	want  string
	// before runs after setup, before the command.
	before func(t *testing.T, home string)
	// stdinOf names a document of the store, after before ran: the text that show prints, with the replacements
	// of replace, is the standard input in place of stdin.
	stdinOf string
	replace []string
}

// caseRun is the result of a store case.
type caseRun struct {
	home, store string
	out         string
	err         error
}

// runCase runs c on a copy of base, and checks that the print or the error holds the text of c.
func runCase(t *testing.T, base caseHome, c storeCase) caseRun {
	t.Helper()
	home, dir := t.TempDir(), filepath.Join(t.TempDir(), "store")
	copyDir(t, base.home, home)
	copyDir(t, base.store, dir)
	t.Setenv("HOME", home)
	t.Setenv("MEMCORE_HOME", dir)
	if c.setup != nil {
		c.setup(t, home, dir)
	}
	if c.before != nil {
		c.before(t, home)
	}
	stdin := c.stdin
	if c.stdinOf != "" {
		stdin = strings.NewReplacer(c.replace...).Replace(showT(t, c.stdinOf))
	}
	out, err := run(t, filepath.Join(home, filepath.FromSlash(c.dir)), stdin, c.args...)
	if all := out + errText(err); !strings.Contains(all, c.want) {
		t.Errorf("%s: the print and the error\n%s\nhold no %q", c.name, all, c.want)
	}
	return caseRun{home: home, store: dir, out: out, err: err}
}

// errText returns the text of err, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// putT writes body as the new head of the document at path p in the store dir, past the checks of the commands.
func putT(t *testing.T, dir, p, body string) {
	t.Helper()
	level, kind, name, err := sqlstore.ParsePath(p)
	if err != nil {
		t.Fatal(err)
	}
	s := openStoreT(t, dir)
	defer s.Close()
	c := sqlstore.Change{Level: level, Kind: kind, Name: name, Body: []byte(body), Reason: "A test."}
	head, err := s.Head(level, kind, name)
	switch {
	case err == nil:
		c.Doc, c.Parents = head.Doc, []string{head.ID}
	case errors.Is(err, sqlstore.ErrNotFound):
		c.Doc = sqlstore.NewDocID()
	default:
		t.Fatal(err)
	}
	if _, err := s.Write(c); err != nil {
		t.Fatal(err)
	}
}

// copyDir copies the folder src into dst, with the modes of its files and its links.
func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm())
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}
