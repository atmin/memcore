package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
)

// parityBase builds a home with gitStoreTree, which the cases of one parity test copy. A commit of the git store
// can start an automatic repack in the background, which writes into a repo while a test copies or removes it.
// So git makes no automatic repack for the rest of the test. store.Git drops GIT_CONFIG_COUNT, and keeps the
// global configuration file.
func parityBase(t *testing.T) string {
	t.Helper()
	config := t.TempDir()
	writeT(t, config, "gitconfig", "[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(config, "gitconfig"))
	home, _ := gitStoreTree(t)
	return home
}

// parityCase is one input of a write command, which a parity test runs on the git store and on the SQLite store.
type parityCase struct {
	name  string
	dir   string // the working directory, relative to home
	stdin string
	args  []string
	setup func(t *testing.T, home, repo string) // changes the memory repo, and commits, before the import
	want  string                                // a text that the print or the error holds
	// before runs on each store after the import, before the command, with the switch of that store.
	before func(t *testing.T, home string)
	// stdinOf names a file of the git repo, after before ran: its text, with the replacements of replace, is
	// the standard input in place of stdin.
	stdinOf string
	replace []string
}

// parityRun is the result of a parity case.
type parityRun struct {
	home, repo string
	out        string // the print of the command, equal on both stores
	err        error  // the error of the command of the SQLite store
}

// parity runs c on a copy of base, a home of gitStoreTree: first on the git store, and then on the SQLite store, which holds an
// import of the memory repo from before the command. It checks that both print the same text and return the same
// error, and that the tree of the store equals the documents of the git repo.
func parity(t *testing.T, base string, c parityCase) parityRun {
	t.Helper()
	home := t.TempDir()
	copyTree(t, base, home)
	t.Setenv("HOME", home)
	repo := filepath.Join(home, "memory")
	if c.setup != nil {
		c.setup(t, home, repo)
	}
	dir := filepath.Join(home, filepath.FromSlash(c.dir))
	t.Setenv("MEMCORE_HOME", filepath.Join(t.TempDir(), "store"))
	t.Setenv("MEMCORE_STORE", "sqlite")
	importT(t, repo)

	t.Setenv("MEMCORE_STORE", "")
	if c.before != nil {
		c.before(t, home)
	}
	stdin := c.stdin
	if c.stdinOf != "" {
		stdin = strings.NewReplacer(c.replace...).Replace(readT(t, filepath.Join(repo, filepath.FromSlash(c.stdinOf))))
	}
	gitOut, gitErr := run(t, dir, stdin, c.args...)
	t.Setenv("MEMCORE_STORE", "sqlite")
	if c.before != nil {
		c.before(t, home)
	}
	sqlOut, sqlErr := run(t, dir, stdin, c.args...)

	if sqlOut != gitOut {
		t.Errorf("%s: the SQLite store prints\n%s\nwant the print of the git store\n%s", c.name, sqlOut, gitOut)
	}
	if errText(sqlErr) != errText(gitErr) {
		t.Errorf("%s: the SQLite store returns %q, want the error of the git store %q", c.name, errText(sqlErr), errText(gitErr))
	}
	if all := sqlOut + errText(sqlErr); !strings.Contains(all, c.want) {
		t.Errorf("%s: the print and the error\n%s\nhold no %q", c.name, all, c.want)
	}
	wantStoreEqualsRepo(t, repo)
	return parityRun{home: home, repo: repo, out: sqlOut, err: sqlErr}
}

// acceptAll accepts each head of the store of MEMCORE_HOME that waits for an accept.
func acceptAll(t *testing.T) {
	t.Helper()
	s := openSQL(t, os.Getenv("MEMCORE_HOME"))
	us, err := s.Unaccepted()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, u := range us {
		ids = append(ids, u.ID)
	}
	if len(ids) > 0 {
		if err := s.Accept(ids); err != nil {
			t.Fatal(err)
		}
	}
}

// errText returns the text of err, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// wantStoreEqualsRepo checks that the export of the store equals the documents of the git repo. A level index
// and a topic index compare by the print of show, as the plan sqlite-writes names. The git store indexes the files
// of its tree, so the store first accepts each head that waits, as the person does after a review.
func wantStoreEqualsRepo(t *testing.T, repo string) {
	t.Helper()
	acceptAll(t)
	exported := treeFiles(t, exportT(t))
	docs := treeDocuments(t, repo)
	for p, kind := range docs {
		want := readT(t, filepath.Join(repo, filepath.FromSlash(p)))
		if kind == "index" || kind == "topic" {
			if got := showT(t, p); got != want {
				t.Errorf("show %s prints\n%s\nwant the file of the git repo\n%s", p, got, want)
			}
			if _, ok := exported[p]; kind == "topic" && !ok {
				t.Errorf("the export holds no %s", p)
			}
			continue
		}
		info, err := os.Stat(filepath.Join(repo, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		mode := "-rw-r--r--"
		if info.Mode()&0o111 != 0 {
			mode = "-rwxr-xr-x"
		}
		if got := exported[p]; got != mode+"\n"+want {
			t.Errorf("the export holds %s as\n%q\nwant the file of the git repo\n%q", p, got, mode+"\n"+want)
		}
	}
	for p := range exported {
		if _, ok := docs[p]; !ok {
			t.Errorf("the export holds %s, which the git repo does not", p)
		}
	}
}

// markerGit puts a git on PATH that writes a marker file and fails, and returns the path of the marker.
func markerGit(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "git-ran")
	writeT(t, bin, "git", "#!/bin/sh\necho \"$@\" >> '"+marker+"'\nexit 1\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return marker
}

// wantNoGit checks that no git ran, and that the temporary folder holds nothing.
func wantNoGit(t *testing.T, marker, tmp string) {
	t.Helper()
	if b, err := os.ReadFile(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a command ran git, or the check failed: %v\n%s", err, b)
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("the temporary folder holds %v, %v; want nothing", entries, err)
	}
}

// emptyTmp points TMPDIR at a new empty folder, and returns it.
func emptyTmp(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	return tmp
}

func TestRememberEqualsTheGitStore(t *testing.T) {
	base := parityBase(t)
	manyMemories := func(t *testing.T, home, repo string) {
		for i := range 40 {
			// A memory with a session: the store prints no empty session list, as the plan sqlite-writes names.
			text := strings.Replace(memoryText(fmt.Sprintf("m%02d", i), fmt.Sprintf("Read when you need fact %d.", i), "A fact."),
				"sessions: []\n", "sessions:\n  - claude:s1\n", 1)
			writeT(t, repo, fmt.Sprintf("memories/m%02d.md", i), text)
		}
		gitT(t, repo, "add", "-A")
		gitT(t, repo, "commit", "-q", "-m", "test: many memories")
	}
	for _, c := range []parityCase{
		{name: "a plain memory", dir: "dev/app", stdin: memoryText("branch-names", "Read before you name a branch.", "A fact."), args: []string{"remember"}, want: "Remembered dev/app/memories/branch-names.md."},
		{name: "--at", dir: "dev/app", stdin: memoryText("editor", "Read when you choose an editor.", "A fact."), args: []string{"remember", "--at", "~"}, want: "Remembered memories/editor.md."},
		{name: "--topic", dir: "dev/app", stdin: memoryText("chargebacks", "Read when a customer disputes a charge.", "See [[refunds]]."), args: []string{"remember", "--topic", "payments"}, want: "Remembered dev/app/memories/payments/chargebacks.md."},
		{name: "a nested --topic", dir: "dev/app", stdin: memoryText("card-fees", "Read when a card fee looks wrong.", "A fee."), args: []string{"remember", "--topic", "payments/cards"}, want: "Remembered dev/app/memories/payments/cards/card-fees.md."},
		{name: "a missing topic", dir: "dev/app", stdin: memoryText("taxes", "Read when you compute a tax.", "A tax."), args: []string{"remember", "--topic", "taxes"}, want: "no topic folder memories/taxes"},
		{name: "a taken name", dir: "dev", stdin: memoryText("tests-before-code", "Read when you plan a test.", "A fact."), args: []string{"remember"}, want: "the name tests-before-code is taken by dev/app/memories/tests-before-code.md"},
		{name: "a near-duplicate", dir: "dev/app", stdin: memoryText("tests-first", "Read before you write code: tests come first.", "A fact."), args: []string{"remember"}, want: "near-duplicates exist"},
		{name: "--new", dir: "dev/app", stdin: memoryText("tests-first", "Read before you write code: tests come first.", "A fact."), args: []string{"remember", "--new"}, want: "Remembered dev/app/memories/tests-first.md."},
		{name: "a secret", dir: "dev/app", stdin: memoryText("keyed", "Read when you deploy the shop.", "The key is "+"AKIA"+"IOSFODNN7EXAMPLE."), args: []string{"remember"}, want: "likely secret"},
		{name: "a dead link", dir: "dev/app", stdin: memoryText("linked", "Read when you look for the outage.", "See [the outage](../notes/none.md)."), args: []string{"remember"}, want: "1 faults, so remember wrote nothing"},
		{name: "a link to an index", dir: "dev/app", stdin: memoryText("indexed", "Read when you look for the notes.", "See [the level](../README.md) and [incidents](../notes/incidents/README.md)."), args: []string{"remember"}, want: "Remembered dev/app/memories/indexed.md."},
		{name: "a dead reference", dir: "dev/app", stdin: memoryText("referenced", "Read when you look for a fact.", "See [[no-such-memory]]."), args: []string{"remember"}, want: "faults, so remember wrote nothing"},
		{name: "a description without a moment", dir: "dev", stdin: memoryText("plain", "Some fact about searching.", "A fact."), args: []string{"remember"}, want: "warning: "},
		{name: "a level over the budget", dir: "", stdin: memoryText("one-more", "Read when you need one more fact.", "A fact."), args: []string{"remember"}, setup: manyMemories, want: "warning: ~ has 44 lines in orient, over the budget of 40"},
		{name: "a wrong flag", dir: "dev/app", stdin: memoryText("flagged", "Read when you test a flag.", "A fact."), args: []string{"remember", "--nope"}, want: "flag provided but not defined: -nope"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := parity(t, base, c)
			if r.out == "" && r.err == nil {
				t.Errorf("remember printed nothing")
			}
		})
	}
}

func TestRememberWarnsAboutTheSizeOfOrient(t *testing.T) {
	for _, over := range []int{0, 1} {
		t.Run(fmt.Sprintf("%d over the limit", over), func(t *testing.T) {
			home := newHome(t)
			dir := sqlEnv(t)
			importT(t, writeTree(t, eachKind))
			s := openSQL(t, dir)
			before, err := sqlOrientation(s, home)
			if err != nil {
				t.Fatal(err)
			}
			text, _, _ := before.full()
			const prefix = "Read when you need the big fact "
			n := hookBytes + over - len(text) - len("- memories/big.md: "+prefix) - 1
			description := prefix + strings.Repeat("x", n)

			out, err := run(t, home, memoryText("big", description, "A fact."), "remember")

			if err != nil {
				t.Fatalf("remember: %v\n%s", err, out)
			}
			after, err := sqlOrientation(s, home)
			if err != nil {
				t.Fatal(err)
			}
			full, _, _ := after.full()
			if len(full) != hookBytes+over {
				t.Fatalf("orient prints %d bytes after remember, want %d", len(full), hookBytes+over)
			}
			if got := mustOrient(t, home); got != full {
				t.Errorf("orient prints\n%s\nwant the text that remember measures\n%s", got, full)
			}
			warning := fmt.Sprintf("warning: orient in ~ prints %d bytes, over the 9500 that the SessionStart hook shows in full: merge or move memories to fit\n", len(full))
			if has := strings.Contains(out, warning); has != (over == 1) {
				t.Errorf("remember printed\n%s\nwant the warning %v", out, over == 1)
			}
		})
	}
}

func TestRememberRecordsTheSession(t *testing.T) {
	for _, session := range []string{"abc", ""} {
		t.Run("session "+session, func(t *testing.T) {
			t.Setenv("CLAUDE_CODE_SESSION_ID", session)
			home := newHome(t)
			dir := sqlEnv(t)
			out, err := run(t, home, memoryText("fact", "Read when you need the fact.", "A fact."), "remember")
			if err != nil || out != "Remembered memories/fact.md.\n" {
				t.Fatalf("remember: %v\n%s", err, out)
			}
			s := openSQL(t, dir)
			h := headT(t, s, "", "memory", "fact")
			want := []string{"claude:abc"}
			if session == "" {
				want = nil
			}
			if got := sessionsOf(t, s, h.Doc); !reflect.DeepEqual(got, want) {
				t.Errorf("the sessions are %v, want %v", got, want)
			}
			if h.Session != strings.Join(want, "") || h.Reason != "remember: memories/fact.md" {
				t.Errorf("the version has the session %q and the reason %q", h.Session, h.Reason)
			}
			shown := showT(t, "memories/fact.md")
			if hasList := strings.Contains(shown, "sessions:\n  - claude:abc\n"); hasList != (session != "") {
				t.Errorf("show prints\n%s", shown)
			}
		})
	}
}

func TestRememberAfterAForget(t *testing.T) {
	home := newHome(t)
	s := openSQL(t, sqlEnv(t))
	v := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(memoryBody("Read when you need the fact.", "Old."))})
	gone := writeSQL(t, s, forgetSQL(v))

	out, err := run(t, home, memoryText("fact", "Read when you need the fact.", "New."), "remember")

	if err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	h := headT(t, s, "", "memory", "fact")
	if h.Doc != v.Doc || !reflect.DeepEqual(h.Parents, []string{gone.ID}) {
		t.Errorf("the memory has the head %+v, want a child of the forget %s", h, gone.ID)
	}
}

func TestRememberRefusesAStoreInConflict(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	v := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
	writeSQL(t, s, nextSQL(v, "a\n"))
	writeSQL(t, s, nextSQL(v, "b\n"))
	n := versionCount(t, dir)

	out, err := run(t, home, memoryText("fact", "Read when you need the fact.", "A fact."), "remember")

	if err == nil || !strings.Contains(err.Error(), "the store has 1 conflicts, so remember writes nothing") {
		t.Errorf("remember in a store in conflict: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
}

func TestRememberRunsNoGit(t *testing.T) {
	home := newHome(t)
	app := mkdirT(t, filepath.Join(home, "dev", "app"))
	gitT(t, app, "init", "-q", "-b", "main")
	sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	tmp := emptyTmp(t)
	marker := markerGit(t)

	for _, c := range []struct {
		stdin string
		args  []string
		ok    bool
	}{
		{memoryText("fact", "Read when you need the fact.", "A fact."), []string{"remember"}, true},
		{memoryText("deploys", "Read when you deploy the app.", "A fact."), []string{"remember", "--at", "~"}, true},
		{memoryText("fact", "Read when you need another fact.", "A fact."), []string{"remember"}, false},
	} {
		out, err := run(t, app, c.stdin, c.args...)
		if (err == nil) != c.ok {
			t.Errorf("%v: %v\n%s", c.args, err, out)
		}
	}
	wantNoGit(t, marker, tmp)
	if got := showT(t, "dev/app/memories/fact.md"); !strings.Contains(got, "A fact.") {
		t.Errorf("show of the memory prints %q", got)
	}
}
