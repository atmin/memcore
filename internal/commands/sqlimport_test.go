package commands

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
)

// sqlEnv turns the switch of the SQLite store on, and points the store at a new temporary folder, which it
// returns.
func sqlEnv(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "store")
	t.Setenv("MEMCORE_STORE", "sqlite")
	t.Setenv("MEMCORE_HOME", dir)
	return dir
}

// openSQL opens the store in dir for a test to read, and closes it at the end of the test.
func openSQL(t *testing.T, dir string) *sqlstore.Store {
	t.Helper()
	s, err := sqlstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// importT imports tree into the store, and fails the test on an error.
func importT(t *testing.T, tree string) string {
	t.Helper()
	out, err := run(t, tree, "", "import", tree)
	if err != nil {
		t.Fatalf("import: %v\n%s", err, out)
	}
	return out
}

// reportCount returns the count of the line "<label>: <count>" of a report.
func reportCount(t *testing.T, out, label string) int {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, label+": "); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				t.Fatalf("the line %q holds no count", line)
			}
			return n
		}
	}
	t.Fatalf("the report has no line %q:\n%s", label, out)
	return 0
}

// wantCounts checks the counts of a report.
func wantCounts(t *testing.T, out string, want map[string]int) {
	t.Helper()
	for label, n := range want {
		if got := reportCount(t, out, label); got != n {
			t.Errorf("%s: %d, want %d\n%s", label, got, n, out)
		}
	}
}

// sqlFile is a file of a tree, and the document that it holds.
type sqlFile struct {
	path, level, kind, name string
	exec                    bool
	body                    string
}

// eachKind is a tree with one document of each kind, with a topic folder and a level with a + folder.
var eachKind = []sqlFile{
	{"memories/greet.md", "", "memory", "greet", false, "---\nname: greet\ndescription: Read when you greet.\ntype: user\nsessions:\n  - claude:1\n---\n\nhello\n"},
	{"dev/app/plans/release.md", "dev/app", "plan", "release", false, "---\nname: release\ndescription: Read when you release.\nsessions: []\n---\n\n# Release\n"},
	{"dev/app/notes/payments/spike.md", "dev/app", "note", "payments/spike", false, "---\nname: spike\ndescription: Read when you measure.\n---\n\n# Spike\n"},
	{"dev/app/notes/payments/README.md", "dev/app", "topic", "notes/payments", false, "---\nname: payments\ndescription: Read when you pay.\n---\n\n# notes/payments in ~/dev/app\n"},
	{"skills/voice/SKILL.md", "", "skill", "voice/SKILL.md", false, "---\nname: voice\ndescription: Read before you write.\n---\n\n# Voice\n"},
	{"+bin/bin/stack", "bin", "script", "stack", true, "#!/bin/sh\n# Run when you start the stack.\nset -eu\n"},
	{"+bin/bin/lib.py", "bin", "script", "lib.py", false, "def f():\n    pass\n"},
	{"dev/app/conventions.md", "dev/app", "conventions", "", false, "# Conventions\n"},
	{"glossary.md", "", "glossary", "", false, "# Glossary\n"},
}

// writeTree writes files into a new temporary folder, with the two level indexes of a memory repo, and returns
// the folder.
func writeTree(t *testing.T, files []sqlFile) string {
	t.Helper()
	tree := t.TempDir()
	writeT(t, tree, "README.md", "# ~\n")
	writeT(t, tree, "dev/app/README.md", "# ~/dev/app\n")
	for _, f := range files {
		writeFile(t, tree, f.path, f.body, f.exec)
	}
	return tree
}

// writeFile writes one file of a tree, executable or not.
func writeFile(t *testing.T, tree, rel, body string, exec bool) {
	t.Helper()
	writeT(t, tree, rel, body)
	mode := os.FileMode(0o644)
	if exec {
		mode = 0o755
	}
	if err := os.Chmod(filepath.Join(tree, filepath.FromSlash(rel)), mode); err != nil {
		t.Fatal(err)
	}
}

// versionCount returns the count of the versions of every document of the store in dir.
func versionCount(t *testing.T, dir string) int {
	t.Helper()
	s := openSQL(t, dir)
	heads, err := s.Heads()
	if err != nil {
		t.Fatal(err)
	}
	n, seen := 0, map[string]bool{}
	for _, h := range heads {
		if seen[h.Doc] {
			continue
		}
		seen[h.Doc] = true
		vs, err := s.History(h.Doc)
		if err != nil {
			t.Fatal(err)
		}
		n += len(vs)
	}
	return n
}

// headT returns the head at a path of the store, and fails the test on an error.
func headT(t *testing.T, s *sqlstore.Store, level, kind, name string) sqlstore.Version {
	t.Helper()
	h, err := s.Head(level, kind, name)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// storeCommandNames are the commands of the SQLite store that orient lists, in its order.
var storeCommandNames = []string{"orient", "show", "history", "search", "remember", "revise", "forget", "purge", "move", "draft", "verify", "review", "accept", "import", "export", "init", "join"}

// storeHelpNames are the commands of the SQLite store that help lists, in its order: those of orient, and the
// rare ones after draft.
var storeHelpNames = []string{"orient", "show", "history", "search", "remember", "revise", "forget", "purge", "move", "draft", "post", "wait", "stats", "reflect", "verify", "review", "ui", "accept", "import", "export", "init", "join"}

func TestSwitchOffHidesTheCommands(t *testing.T) {
	_, repo, _ := newMemory(t)
	for _, c := range Table() {
		if c.Name == "import" || c.Name == "export" {
			t.Errorf("the command table holds %s", c.Name)
		}
	}
	print := func(args ...string) string {
		t.Helper()
		out, err := run(t, repo, "", args...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out)
		}
		return out
	}
	for _, value := range []string{"", "git", "SQLite"} {
		t.Setenv("MEMCORE_STORE", value)
		t.Setenv("MEMCORE_HOME", filepath.Join(t.TempDir(), "store"))
		for _, name := range []string{"import", "export"} {
			err := Run(Env{Dir: repo, In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}, name, []string{repo})
			if !errors.Is(err, ErrUnknown) {
				t.Errorf("MEMCORE_STORE=%q: %s returns %v, want ErrUnknown", value, name, err)
			}
		}
		if _, err := os.Stat(os.Getenv("MEMCORE_HOME")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("MEMCORE_STORE=%q: the store folder exists, or the check failed: %v", value, err)
		}
	}
	t.Setenv("MEMCORE_STORE", "")
	help, orient := print("help"), print("orient")
	sqlEnv(t)
	for _, name := range []string{"help", "orient"} {
		got := print(name)
		for _, c := range storeCommandNames {
			if !strings.Contains(got, "  memcore "+c) {
				t.Errorf("%s with the switch does not list %s:\n%s", name, c, got)
			}
		}
	}
	for _, out := range []string{help, orient} {
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Fields(line); len(f) > 0 && (f[0] == "import" || f[0] == "export" || strings.Contains(line, "memcore import") || strings.Contains(line, "memcore export")) {
				t.Errorf("help or orient names a command of the SQLite store: %q", line)
			}
		}
	}
}

// entry is the state of one path of a folder: its mode, and its bytes or the target of its link.
type entry struct {
	mode fs.FileMode
	data string
}

// snapshotOf returns the state of every path under dir, with .git.
func snapshotOf(t *testing.T, dir string) map[string]entry {
	t.Helper()
	out := map[string]entry{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		e := entry{mode: info.Mode()}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			e.data, err = os.Readlink(p)
		case info.Mode().IsRegular():
			var b []byte
			b, err = os.ReadFile(p)
			e.data = string(b)
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = e
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestImportLeavesAGitRepoUntouched(t *testing.T) {
	_, repo, _ := newMemory(t)
	writeT(t, repo, "memories/greet.md", eachKind[0].body)
	writeT(t, repo, "dev/app/notes/spike.md", eachKind[2].body)
	writeT(t, repo, ".DS_Store", "leftover")
	writeT(t, repo, "notes.txt", "no document")
	if _, err := os.Stat(filepath.Join(repo, ".git", "HEAD")); err != nil {
		t.Fatalf("the memory repo is no git repo: %v", err)
	}
	// A git on the PATH that records each call, so a call of git by the import shows.
	bin := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")
	writeT(t, bin, "git", "#!/bin/sh\necho \"$@\" >> '"+calls+"'\nexit 1\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := snapshotOf(t, repo)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MEMCORE_REPO", repo)
	dir := sqlEnv(t)

	out := importT(t, repo)

	wantCounts(t, out, map[string]int{"first versions": 3, "skipped files": 2, "leftovers": 1})
	if b, err := os.ReadFile(calls); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the import ran git, or the check failed: %v\n%s", err, b)
	}
	after := snapshotOf(t, repo)
	for p, e := range before {
		if a, ok := after[p]; !ok {
			t.Errorf("the import removed %s", p)
		} else if a != e {
			t.Errorf("the import changed %s", p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("the import added %s", p)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.db")); err != nil {
		t.Errorf("the import made no store in MEMCORE_HOME: %v", err)
	}
}

func TestImportSkipsTheLeftovers(t *testing.T) {
	sqlEnv(t)
	tree := writeTree(t, eachKind[:1])
	for _, rel := range []string{
		".DS_Store",
		"dev/app/.DS_Store",
		"memories/._greet.md",
		"memories/greet.md~",
		"memories/.greet.md.swp",
		"memories/#greet.md#",
		"memories/greet.md.orig",
		".idea/workspace.xml",
		"dev/.vscode/settings.json",
		"Thumbs.db",
	} {
		writeT(t, tree, rel, "leftover")
	}
	out := importT(t, tree)
	wantCounts(t, out, map[string]int{"first versions": 1, "skipped files": 0, "leftovers": 10})
	for _, word := range []string{"DS_Store", "greet.md", "idea", "vscode", "Thumbs"} {
		if strings.Contains(out, word) {
			t.Errorf("the report names the leftover %s:\n%s", word, out)
		}
	}
}

func TestImportOfEachKind(t *testing.T) {
	home := newHome(t)
	t.Setenv("MEMCORE_STORE", "sqlite")
	t.Setenv("MEMCORE_HOME", "")
	tree := writeTree(t, eachKind)

	out := importT(t, tree)

	wantCounts(t, out, map[string]int{"first versions": len(eachKind), "new versions": 0, "unchanged files": 0,
		"skipped files": 0, "leftovers": 0, "level indexes": 2, "kept documents": 0})
	s := openSQL(t, filepath.Join(home, ".memcore"))
	for _, f := range eachKind {
		h := headT(t, s, f.level, f.kind, f.name)
		if h.Exec != f.exec {
			t.Errorf("%s: the executable flag is %v, want %v", f.path, h.Exec, f.exec)
		}
		if want := sqlstore.StoredHash(f.kind, []byte(f.body)); h.Body != want {
			t.Errorf("%s: the body is %s, want %s", f.path, h.Body, want)
		}
		b, err := s.Render(h)
		if err != nil {
			t.Fatal(err)
		}
		if f.kind != "memory" && f.kind != "plan" && f.kind != "note" && string(b) != f.body {
			t.Errorf("%s: the store renders %q, want %q", f.path, b, f.body)
		}
	}
	h := headT(t, s, "", "memory", "greet")
	if got, err := s.Sessions(h.Doc); err != nil || !reflect.DeepEqual(got, []string{"claude:1"}) {
		t.Errorf("the sessions of greet are %v, %v, want [claude:1]", got, err)
	}
	h = headT(t, s, "dev/app", "plan", "release")
	if got, err := s.Sessions(h.Doc); err != nil || len(got) != 0 {
		t.Errorf("the sessions of release are %v, %v, want none", got, err)
	}
}

func TestSecondImportWritesNothing(t *testing.T) {
	dir := sqlEnv(t)
	tree := writeTree(t, eachKind)
	importT(t, tree)
	n := versionCount(t, dir)

	out := importT(t, tree)

	wantCounts(t, out, map[string]int{"first versions": 0, "new versions": 0, "unchanged files": len(eachKind), "kept documents": 0})
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions after the second import, want %d", got, n)
	}
}

func TestImportOfAChangedFile(t *testing.T) {
	for _, c := range []struct {
		what                    string
		level, kind, name, path string
		change                  func(t *testing.T, tree string)
	}{
		{"the body", "", "memory", "greet", "memories/greet.md", func(t *testing.T, tree string) {
			writeFile(t, tree, "memories/greet.md", strings.Replace(eachKind[0].body, "hello", "hello again", 1), false)
		}},
		{"the executable flag", "bin", "script", "lib.py", "+bin/bin/lib.py", func(t *testing.T, tree string) {
			writeFile(t, tree, "+bin/bin/lib.py", eachKind[6].body, true)
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			dir := sqlEnv(t)
			tree := writeTree(t, eachKind)
			importT(t, tree)
			s := openSQL(t, dir)
			old := headT(t, s, c.level, c.kind, c.name)
			c.change(t, tree)

			out := importT(t, tree)

			wantCounts(t, out, map[string]int{"first versions": 0, "new versions": 1, "unchanged files": len(eachKind) - 1})
			h := headT(t, s, c.level, c.kind, c.name)
			if !reflect.DeepEqual(h.Parents, []string{old.ID}) || h.Doc != old.Doc {
				t.Errorf("the new head %s of %s has the parents %v in %s, want [%s] in %s", h.ID, c.path, h.Parents, h.Doc, old.ID, old.Doc)
			}
		})
	}
}

func TestImportOfNewSessionsOnly(t *testing.T) {
	dir := sqlEnv(t)
	tree := writeTree(t, eachKind)
	importT(t, tree)
	s := openSQL(t, dir)
	old := headT(t, s, "", "memory", "greet")
	writeFile(t, tree, "memories/greet.md", strings.Replace(eachKind[0].body, "  - claude:1\n", "  - claude:1\n  - codex:2\n", 1), false)

	out := importT(t, tree)

	wantCounts(t, out, map[string]int{"first versions": 0, "new versions": 0, "unchanged files": len(eachKind)})
	if h := headT(t, s, "", "memory", "greet"); h.ID != old.ID {
		t.Errorf("the head of greet is %s, want %s", h.ID, old.ID)
	}
	if got, err := s.Sessions(old.Doc); err != nil || !reflect.DeepEqual(got, []string{"claude:1", "codex:2"}) {
		t.Errorf("the sessions of greet are %v, %v, want [claude:1 codex:2]", got, err)
	}
}

func TestImportReportsWhatItSkips(t *testing.T) {
	dir := sqlEnv(t)
	tree := writeTree(t, eachKind[:1])
	writeT(t, tree, ".gitignore", ".DS_Store\n")
	writeT(t, tree, "notes.txt", "no document")
	writeT(t, tree, "memories/fact.txt", "no document")
	writeT(t, tree, "bin/sub/tool", "#!/bin/sh\n")
	if err := os.Symlink("greet.md", filepath.Join(tree, "memories", "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("memories", filepath.Join(tree, "dev", "linked")); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, tree, "", "import", tree)

	if err != nil {
		t.Fatalf("import: %v, want no error\n%s", err, out)
	}
	wantCounts(t, out, map[string]int{"first versions": 1, "skipped files": 6})
	for _, line := range []string{
		"skipped .gitignore: ",
		"skipped notes.txt: ",
		"skipped memories/fact.txt: ",
		"skipped bin/sub/tool: ",
		"skipped memories/link.md: a symbolic link",
		"skipped dev/linked: a symbolic link",
	} {
		if !strings.Contains(out, "\n"+line) && !strings.HasPrefix(out, line) {
			t.Errorf("the report has no line %q:\n%s", line, out)
		}
	}
	if _, err := openSQL(t, dir).Head("", "memory", "link"); !errors.Is(err, sqlstore.ErrNotFound) {
		t.Errorf("the head of the link is %v, want ErrNotFound", err)
	}
}

func TestImportNeverForgets(t *testing.T) {
	dir := sqlEnv(t)
	tree := writeTree(t, eachKind)
	importT(t, tree)
	if err := os.Remove(filepath.Join(tree, "glossary.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(tree, "skills")); err != nil {
		t.Fatal(err)
	}

	out := importT(t, tree)

	wantCounts(t, out, map[string]int{"unchanged files": len(eachKind) - 2, "kept documents": 2})
	s := openSQL(t, dir)
	headT(t, s, "", "glossary", "")
	headT(t, s, "", "skill", "voice/SKILL.md")
}

func TestImportRefusesAStoreInsideItsTree(t *testing.T) {
	tree := writeTree(t, eachKind[:1])
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(tree, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEMCORE_STORE", "sqlite")
	before := snapshotOf(t, tree)
	for _, dir := range []string{tree, filepath.Join(tree, "store"), filepath.Join(link, "a", "store")} {
		t.Setenv("MEMCORE_HOME", dir)
		if out, err := run(t, tree, "", "import", tree); err == nil {
			t.Errorf("MEMCORE_HOME=%s: the import succeeded:\n%s", dir, out)
		}
	}
	// In the first case the tree is the folder of the store, so the refused import logs its event there.
	if err := os.Remove(filepath.Join(tree, storeLogFile)); err != nil {
		t.Fatal(err)
	}
	if after := snapshotOf(t, tree); !reflect.DeepEqual(after, before) {
		t.Errorf("a refused import changed its tree")
	}
}

func TestImportSkipsAPathInConflict(t *testing.T) {
	for _, c := range []struct {
		what   string
		forget bool // each head of the conflict is a forget
	}{
		{"two live heads", false},
		{"two forgotten heads", true},
	} {
		t.Run(c.what, func(t *testing.T) {
			dir := sqlEnv(t)
			tree := writeTree(t, eachKind)
			importT(t, tree)
			s := openSQL(t, dir)
			old := headT(t, s, "", "glossary", "")
			for _, body := range []string{"# One\n", "# Two\n"} {
				v, err := s.Write(sqlstore.Change{Parents: []string{old.ID}, Kind: "glossary", Body: []byte(body)})
				if err != nil {
					t.Fatal(err)
				}
				if c.forget {
					if _, err := s.Write(sqlstore.Change{Parents: []string{v.ID}, Kind: "glossary", Forgotten: true}); err != nil {
						t.Fatal(err)
					}
				}
			}
			n := versionCount(t, dir)
			writeFile(t, tree, "glossary.md", "# Three\n", false)

			out := importT(t, tree)

			wantCounts(t, out, map[string]int{"first versions": 0, "new versions": 0, "skipped files": 1})
			if !strings.Contains(out, "skipped glossary.md: a conflict of heads") {
				t.Errorf("the report names no conflict of glossary.md:\n%s", out)
			}
			if got := versionCount(t, dir); got != n {
				t.Errorf("the store holds %d versions after the import, want %d", got, n)
			}
		})
	}
}

// shownT returns the shown version at a path of the store, and fails the test on an error.
func shownT(t *testing.T, s *sqlstore.Store, level, kind, name string) sqlstore.Version {
	t.Helper()
	v, err := s.Shown(level, kind, name)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestImportAcceptsASkillAndAScript(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openSQL(t, dir)
	for _, f := range eachKind {
		if !sqlstore.Waits(f.kind) {
			continue
		}
		if h, v := headT(t, s, f.level, f.kind, f.name), shownT(t, s, f.level, f.kind, f.name); v.ID != h.ID {
			t.Errorf("%s: the shown version is %s, want the imported head %s", f.path, v.ID, h.ID)
		}
	}
	if vs, err := s.Unaccepted(); err != nil || len(vs) != 0 {
		t.Errorf("after the import, Unaccepted returned %d versions, %v; want none", len(vs), err)
	}
}

func TestImportAcceptsAnUnchangedUnacceptedHead(t *testing.T) {
	dir := sqlEnv(t)
	const body = "#!/bin/sh\n# Run when you check.\n"
	s := openSQL(t, dir)
	v, err := s.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "bin", Kind: "script", Name: "check", Exec: true, Body: []byte(body)})
	if err != nil {
		t.Fatal(err)
	}
	tree := writeTree(t, []sqlFile{{"+bin/bin/check", "bin", "script", "check", true, body}})

	out := importT(t, tree)

	wantCounts(t, out, map[string]int{"first versions": 0, "new versions": 0, "unchanged files": 1})
	if got := shownT(t, s, "bin", "script", "check"); got.ID != v.ID {
		t.Errorf("the shown version is %s, want the unchanged head %s", got.ID, v.ID)
	}
}

func TestImportRefusesTheFilesFolder(t *testing.T) {
	dir := sqlEnv(t)
	files := filepath.Join(dir, "files")
	writeFile(t, files, "skills/voice/SKILL.md", "---\ndescription: Read before you write.\n---\n", false)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(files, link); err != nil {
		t.Fatal(err)
	}
	trees := []string{files, filepath.Join(files, "skills"), link, filepath.Join(link, "skills")}
	if _, err := os.Stat(filepath.Join(dir, "FILES")); err == nil {
		// The file system ignores case, so another spelling names the folder files too.
		trees = append(trees, filepath.Join(dir, "FILES"), filepath.Join(dir, "Files", "Skills"))
	}
	for _, tree := range trees {
		if out, err := run(t, t.TempDir(), "", "import", tree); err == nil || !strings.Contains(err.Error(), "files") {
			t.Errorf("the import of %s returned %v, want a refusal that names the folder files\n%s", tree, err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.db")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused import opened the store, or the check failed: %v", err)
	}
}

func TestImportRefusesAnAgent(t *testing.T) {
	dir := sqlEnv(t)
	tree := writeTree(t, eachKind)
	t.Setenv("CLAUDECODE", "1")
	if out, err := run(t, tree, "", "import", tree); !errors.Is(err, guards.ErrNoPerson) {
		t.Errorf("an agent's import returned %v, want ErrNoPerson\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.db")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an agent opened the store, or the check failed: %v", err)
	}
}

func TestExportAfterImportIsTheSameTree(t *testing.T) {
	sqlEnv(t)
	files := slices.Clone(eachKind)
	for i, f := range files {
		if f.kind == "plan" {
			files[i].body = "---\nname: release\ndescription: Read when you release.\n---\n\n# Release\n" // no empty session list
		}
	}
	tree := writeTree(t, files)
	importT(t, tree)

	dst := exportT(t)

	got := exportedFiles(t, dst)
	if len(got) != len(files) {
		t.Errorf("the export holds %d files, want %d", len(got), len(files))
	}
	for _, f := range files {
		mode, ok := got[f.path]
		if !ok {
			t.Errorf("the export misses %s", f.path)
			continue
		}
		if want := exportedFiles(t, tree)[f.path]; mode != want {
			t.Errorf("%s: the mode is %v, want %v", f.path, mode, want)
		}
		if data := readT(t, filepath.Join(dst, filepath.FromSlash(f.path))); data != f.body {
			t.Errorf("%s: the export holds %q, want %q", f.path, data, f.body)
		}
	}
}

// TestImportRefusesReservedPath checks that import skips a document under -/, the prefix that the wiki keeps for
// itself, and imports the others.
func TestImportRefusesReservedPath(t *testing.T) {
	newHome(t)
	dir := sqlEnv(t)
	tree := t.TempDir()
	writeT(t, tree, "-/memories/hidden.md", memoryText("hidden", "Read when you need a hidden fact.", "A hidden fact."))
	writeT(t, tree, "work/memories/fact.md", memoryText("fact", "Read when you need a fact.", "A fact."))
	out := importT(t, tree)
	wantCounts(t, out, map[string]int{"first versions": 1, "skipped files": 1})
	if !strings.Contains(out, "-/memories/hidden.md") || !strings.Contains(out, "-/") {
		t.Errorf("the report names no skip of -/memories/hidden.md:\n%s", out)
	}
	hs, err := openSQL(t, dir).Heads()
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hs {
		if h.Level == "-" {
			t.Errorf("the store holds %s %s at the level -", h.Kind, h.Name)
		}
	}
}
