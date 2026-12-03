package commands

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// indexesLine starts the index part of the print of orient.
const indexesLine = "The indexes, from the working directory to the root."

// indexPart returns the print of orient from the line that starts the indexes on, and fails the test when the
// print has no such line.
func indexPart(t *testing.T, out string) string {
	t.Helper()
	i := strings.Index(out, indexesLine)
	if i < 0 {
		t.Fatalf("orient prints no line %q:\n%s", indexesLine, out)
	}
	return out[i:]
}

// withoutGit points PATH at an empty folder until the end of the test, so that a run of git fails.
func withoutGit(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func TestOrientIndexesEqualTheGitStore(t *testing.T) {
	home, repo := gitStoreTree(t)
	dirs := []string{home, filepath.Join(home, "dev"), filepath.Join(home, "dev", "app"), mkdirT(t, filepath.Join(home, "dev", "app", "src", "deep"))}
	gitOrient := map[string]string{}
	for _, dir := range dirs {
		out, err := run(t, dir, "", "orient")
		if err != nil {
			t.Fatalf("orient with the git store from %s: %v\n%s", dir, err, out)
		}
		gitOrient[dir] = strings.ReplaceAll(indexPart(t, out), " [unreviewed]", "")
	}
	sqlEnv(t)
	importT(t, repo)
	withoutGit(t)

	for _, dir := range dirs {
		out, err := run(t, dir, "", "orient")
		if err != nil {
			t.Fatalf("orient with the SQLite store from %s: %v\n%s", dir, err, out)
		}
		if got := indexPart(t, out); got != gitOrient[dir] {
			t.Errorf("orient from %s prints the indexes\n%s\nwant the indexes of the git store\n%s", dir, got, gitOrient[dir])
		}
	}
	deep := indexPart(t, mustOrient(t, dirs[3]))
	for _, title := range []string{"\n~/dev/app\n", "\n~/dev\n", "\n~\n", "1 plan and 1 note: memcore show dev/app/README.md lists them."} {
		if !strings.Contains(deep, title) {
			t.Errorf("orient from a folder inside a repo does not print %q:\n%s", title, deep)
		}
	}
}

// mustOrient runs orient in dir, and fails the test on an error.
func mustOrient(t *testing.T, dir string) string {
	t.Helper()
	out, err := run(t, dir, "", "orient")
	if err != nil {
		t.Fatalf("orient from %s: %v\n%s", dir, err, out)
	}
	return out
}

func TestOrientListsTheCommandsOfTheStore(t *testing.T) {
	home, repo, _ := newMemory(t)
	dir := sqlEnv(t)
	importT(t, repo)
	withoutGit(t)

	out := mustOrient(t, home)

	first, _, _ := strings.Cut(out, "\n")
	if !strings.Contains(first, tilde(dir)) {
		t.Errorf("the first line %q does not name the folder of the store %s", first, tilde(dir))
	}
	header, _, _ := strings.Cut(out, "Follow the voice skill")
	wantStoreCommands(t, header, storeCommandNames)
	if strings.Contains(out, "[unreviewed]") {
		t.Errorf("orient prints the label [unreviewed]:\n%s", out)
	}
	for _, want := range []string{"Follow the voice skill in every reply and every document:", "\n## Always\n", "\n## Talking\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("orient does not print %q:\n%s", want, out)
		}
	}
	for _, name := range []string{"show", "history", "import", "export"} {
		h, err := run(t, home, "", "help", name)
		if err != nil || !strings.HasPrefix(h, "memcore "+name) {
			t.Errorf("help %s prints %q, %v; want the help of the command", name, h, err)
		}
	}
}

// wantStoreCommands checks that print lists the commands want of the store, in order, and that no line names a
// command of the git store alone, such as push or ui.
func wantStoreCommands(t *testing.T, print string, want []string) {
	t.Helper()
	var listed []string
	for _, line := range strings.Split(print, "\n") {
		if rest, ok := strings.CutPrefix(line, "  memcore "); ok {
			name, _, _ := strings.Cut(rest, " ")
			listed = append(listed, name)
		}
	}
	if len(storeCommandNames) != 17 || strings.Join(listed, ",") != strings.Join(want, ",") {
		t.Errorf("the print lists the commands %v, want the %d commands %v:\n%s", listed, len(want), want, print)
	}
	gitOnly := regexp.MustCompile(`\b(push|recover|drop|ui)\b`)
	for _, line := range strings.Split(print, "\n") {
		if gitOnly.MatchString(line) {
			t.Errorf("a line names a command of the git store alone: %q", line)
		}
	}
}

func TestHelpListsTheCommandsOfTheStore(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)

	out, err := run(t, home, "", "help")

	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	wantStoreCommands(t, out, storeHelpNames)
}

func TestHelpOfAWriteCommandIsTheLongText(t *testing.T) {
	home := newHome(t)
	writes := []string{"remember", "revise", "forget", "move", "draft", "verify"}
	long := map[string]string{}
	for _, name := range writes {
		out, err := run(t, home, "", "help", name)
		if err != nil {
			t.Fatalf("help %s with the git store: %v\n%s", name, err, out)
		}
		long[name] = out
	}
	sqlEnv(t)

	for _, name := range writes {
		for _, args := range [][]string{{"help", name}, {name, "--help"}, {name, "-h"}} {
			if out, err := run(t, home, "", args...); err != nil || out != long[name] {
				t.Errorf("%s prints %q, %v; want the long text %q", strings.Join(args, " "), out, err, long[name])
			}
		}
		// An input that no command accepts: an argument too many, or too few.
		args := []string{name, "x"}
		if name == "draft" || name == "verify" {
			args = []string{name}
		}
		if _, err := run(t, home, "", args...); err == nil || !strings.HasSuffix(err.Error(), "; memcore help "+name+" shows the input") {
			t.Errorf("%s returns %v, want the pointer to the help", strings.Join(args, " "), err)
		}
	}
	if _, err := os.Stat(os.Getenv("MEMCORE_HOME")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the help opened the store, or the check failed: %v", err)
	}
}

func TestOrientWithoutAVoiceSkill(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	importT(t, writeTree(t, eachKind[:1]))
	withoutGit(t)

	out := mustOrient(t, home)

	if !strings.Contains(out, "The store holds no voice skill at skills/voice/SKILL.md.") || strings.Contains(out, "## Always") {
		t.Errorf("orient without a voice skill prints\n%s", out)
	}
}

func TestOrientFromAWorktreeWithoutGit(t *testing.T) {
	home := newHome(t)
	main := mkdirT(t, filepath.Join(home, "dev", "app"))
	gitT(t, main, "init", "-q", "-b", "main")
	writeT(t, main, "a.txt", "a\n")
	gitT(t, main, "add", "-A")
	gitT(t, main, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "test: a commit")
	worktree := filepath.Join(home, "dev", "app-wt")
	gitT(t, main, "worktree", "add", "-q", worktree)
	sub := mkdirT(t, filepath.Join(worktree, "src"))
	separate := mkdirT(t, filepath.Join(home, "dev", "sep"))
	gitT(t, separate, "init", "-q", "--separate-git-dir", filepath.Join(t.TempDir(), "sep.git"))
	plain := mkdirT(t, filepath.Join(home, "dev", "plain", "sub"))
	var want []string
	for _, dir := range []string{sub, worktree, main, separate, plain} {
		level, err := store.Level(dir, home)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, level)
	}
	if want[0] != "dev/app" || want[3] != "dev/sep" || want[4] != "dev/plain/sub" {
		t.Fatalf("the git store gives the levels %v", want)
	}
	withoutGit(t)

	for i, dir := range []string{sub, worktree, main, separate, plain} {
		got, err := levelOf(dir, home)
		if err != nil || got != want[i] {
			t.Errorf("the level of %s is %q, %v; want %q as the git store gives", dir, got, err, want[i])
		}
	}
	if _, err := levelOf(t.TempDir(), home); !errors.Is(err, store.ErrOutsideHome) {
		t.Errorf("a folder outside home gives %v, want %v", err, store.ErrOutsideHome)
	}

	sqlEnv(t)
	importT(t, writeTree(t, []sqlFile{{"dev/app/memories/fact.md", "dev/app", "memory", "fact", false, "---\nname: fact\ndescription: Read when you need the fact.\n---\n"}}))
	if out := mustOrient(t, sub); !strings.Contains(out, "\n~/dev/app\n- dev/app/memories/fact.md: Read when you need the fact.\n") {
		t.Errorf("orient from a worktree does not print the index of its main checkout:\n%s", out)
	}
}

// treeBytes returns each file and folder under root with its mode, and the bytes of each file.
func treeBytes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out[rel] = info.Mode().String()
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] += "\n" + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReadsLeaveAGitRepoUntouched(t *testing.T) {
	home := newHome(t)
	tree := mkdirT(t, filepath.Join(home, "memory"))
	for _, f := range eachKind {
		writeFile(t, tree, f.path, f.body, f.exec)
	}
	writeT(t, tree, "README.md", "# ~\n")
	gitT(t, tree, "init", "-q", "-b", "main")
	gitT(t, tree, "add", "-A")
	gitT(t, tree, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "test: a tree")
	dir := sqlEnv(t)
	importT(t, tree)
	s := openSQL(t, dir)
	h, err := s.Head("", "memory", "greet")
	if err != nil {
		t.Fatal(err)
	}
	before := treeBytes(t, tree)
	withoutGit(t)

	for _, args := range [][]string{
		{"orient"},
		{"show", "memories/greet.md"},
		{"show", "memories/greet.md@" + h.ID[:6]},
		{"show", "README.md"},
		{"history", "memories/greet.md"},
		{"history", "memories/greet.md", h.ID[:6]},
	} {
		if out, err := run(t, tree, "", args...); err != nil {
			t.Errorf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}

	after := treeBytes(t, tree)
	if len(after) != len(before) {
		t.Errorf("the repo holds %d files and folders after the reads, and %d before", len(after), len(before))
	}
	for p, b := range before {
		if after[p] != b {
			t.Errorf("the reads changed %s", p)
		}
	}
}

func TestSwitchOffKeepsTheGitReads(t *testing.T) {
	home, repo, _ := newMemory(t)
	remember(t, home, "fact", "Read when you need the fact.")
	file, err := os.ReadFile(filepath.Join(repo, "memories", "fact.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "git", "SQLite"} {
		t.Setenv("MEMCORE_STORE", value)
		t.Setenv("MEMCORE_HOME", filepath.Join(t.TempDir(), "store"))

		if out := mustOrient(t, home); !strings.HasPrefix(out, "memcore keeps the long-term memory of your agents, in "+tilde(repo)+".") || !strings.Contains(out, "  memcore remember") {
			t.Errorf("MEMCORE_STORE=%q: orient does not print the git store:\n%s", value, out)
		}
		if out, err := run(t, home, "", "show", "memories/fact.md"); err != nil || out != string(file) {
			t.Errorf("MEMCORE_STORE=%q: show prints %q, %v; want the file of the git store", value, out, err)
		}
		var out bytes.Buffer
		if err := Run(Env{Dir: home, In: strings.NewReader(""), Out: &out, Err: &out}, "history", []string{"memories/fact.md"}); !errors.Is(err, ErrUnknown) {
			t.Errorf("MEMCORE_STORE=%q: history returns %v, want %v", value, err, ErrUnknown)
		}
		if _, err := os.Stat(os.Getenv("MEMCORE_HOME")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("MEMCORE_STORE=%q: the store folder exists, or the check failed: %v", value, err)
		}
	}
}

func TestOrientCountsAsTheGitStore(t *testing.T) {
	home, repo, _ := newMemory(t)
	doc := func(name string) string {
		return "---\nname: " + name + "\ndescription: Read when you need " + name + ".\n---\n"
	}
	for _, p := range []string{"plans/a.md", "plans/x/README.md", "plans/x/b.md", "notes/n.md", "notes/.hidden/c.md", "notes/t/d.md"} {
		writeT(t, repo, "dev/"+p, doc(strings.TrimSuffix(filepath.Base(p), ".md")))
	}
	writeT(t, repo, "dev/notes/t/README.md", "---\nname: t\ndescription: Read when you need t.\n---\n\n# notes/t in ~/dev\n")
	writeT(t, repo, "dev/README.md", "# ~/dev\n")
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "test: plans and notes")
	dev := mkdirT(t, filepath.Join(home, "dev"))
	want := strings.ReplaceAll(indexPart(t, mustOrient(t, dev)), " [unreviewed]", "")
	if !strings.Contains(want, "2 plans and 2 notes: memcore show dev/README.md lists them.") {
		t.Fatalf("the git store counts\n%s\nwant 2 plans and 2 notes", want)
	}
	dir := sqlEnv(t)
	importT(t, repo)
	withoutGit(t)

	if got := indexPart(t, mustOrient(t, dev)); got != want {
		t.Errorf("orient counts\n%s\nwant the counts of the git store\n%s", got, want)
	}

	s := openSQL(t, dir)
	n, err := s.Head("dev", "note", "n")
	if err != nil {
		t.Fatal(err)
	}
	writeSQL(t, s, nextSQL(n, doc("n")+"\nOne head.\n"))
	writeSQL(t, s, nextSQL(n, doc("n")+"\nAnother head.\n"))
	writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev", Kind: "note", Name: "n", Body: []byte(doc("n") + "\nA second document.\n")})
	if got := indexPart(t, mustOrient(t, dev)); got != want {
		t.Errorf("orient with three heads at one note path counts\n%s\nwant one note there\n%s", got, want)
	}
}

// ageVersions sets the time of every version of the store in dir to at.
func ageVersions(t *testing.T, dir string, at time.Time) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE version SET time = ?`, at.UnixNano()); err != nil {
		t.Fatal(err)
	}
}

// undeliveredLine returns the line of orient that names undelivered versions, or the empty text.
func undeliveredLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "undelivered") {
			return line
		}
	}
	return ""
}

func TestOrientNamesOldUndeliveredVersions(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	dir := connectedStore(t)
	writeDoc(t, dir, "other", "other\n")
	old := time.Now().Add(-2 * time.Hour)
	ageVersions(t, dir, old)
	line := undeliveredLine(mustOrient(t, home))
	want := fmt.Sprintf("2 versions are undelivered since %s: see sync.log in %s.", old.Local().Format(undeliveredTime), dir)
	if line != want {
		t.Errorf("orient prints the line %q, want %q", line, want)
	}
}

func TestOrientIsQuietWithinAnHour(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	dir := connectedStore(t)
	ageVersions(t, dir, time.Now().Add(-59*time.Minute))
	if line := undeliveredLine(mustOrient(t, home)); line != "" {
		t.Errorf("orient prints %q for versions of the last hour, want no line", line)
	}
}

func TestOrientIsQuietWithoutABucketFile(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	ageVersions(t, dir, time.Now().Add(-2*time.Hour))
	if line := undeliveredLine(mustOrient(t, home)); line != "" {
		t.Errorf("orient on a store without a bucket file prints %q, want no line", line)
	}
}
