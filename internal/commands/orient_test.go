package commands

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/store"
)

// remember runs remember in dir and fails the test on an error.
func remember(t *testing.T, dir, name, description string) {
	t.Helper()
	if out, err := run(t, dir, memoryText(name, description, "A fact."), "remember"); err != nil {
		t.Fatalf("remember %s: %v\n%s", name, err, out)
	}
}

// shortVoice is a voice skill for tests that compare whole prints. With it, the print does not change with the
// shipped voice.
const shortVoice = `---
name: voice
description: "Sets how to write."
---

# Voice

## Always

1. Use plain words.

## Talking

1. Start with the answer.

## Writing

1. Keep only the current truth.
`

// fitLevel returns a level for TestFit with n memories, each with a description of about 70 bytes, and some notes.
func fitLevel(level string, n, notes int) levelPart {
	l := levelPart{title: title(level), documents: n + notes}
	for i := range n {
		p := path.Join(level, "memories", fmt.Sprintf("m%02d.md", i))
		l.lines = append(l.lines, fmt.Sprintf("- %s: Read when you work on part %d of %s, which takes a long description.", p, i, title(level)))
		l.short = append(l.short, "- "+p)
	}
	if notes > 0 {
		l.count = fmt.Sprintf("%d notes: memcore show %s lists them.", notes, path.Join(level, "README.md"))
	}
	return l
}

func TestFit(t *testing.T) {
	o := orientText{
		header: strings.Repeat("The header of orient. ", 24) + "\n",
		levels: []levelPart{fitLevel("b", 10, 0), fitLevel("a", 20, 2), fitLevel("", 4, 3)},
	}
	notice := func(left string) string {
		return "Run memcore orient before you act. This print leaves out " + left + ", to fit the output limit of Claude Code hooks.\n\n"
	}
	full, _, _ := o.full()
	tests := []struct {
		name     string
		limit    int
		short    []string // the titles of the shortened levels
		start    string   // the start of the print
		replaced []string // the lines of the replaced levels
	}{
		{"a print that fits", len(full), nil, full, nil},
		{"the largest level goes short first", len(full) - 1, []string{"~/a"}, notice("the descriptions of ~/a"), nil},
		{"two levels go short", 2000, []string{"~/b", "~/a"}, notice("the descriptions of ~/b and ~/a"), nil},
		{"a level is replaced", 1200, []string{"~/b", "~/a", "~"}, notice("the descriptions of ~/b and ~, and the lines of ~/a"), []string{"~/a: 22 documents, which memcore orient lists."}},
		{"a header longer than the limit", 400, []string{"~/b", "~/a", "~"}, hookFallback, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, words, short := o.fit(tt.limit)
			if len(text) > tt.limit {
				t.Errorf("print of %d bytes, over the limit of %d", len(text), tt.limit)
			}
			if !slices.Equal(short, tt.short) {
				t.Errorf("short = %v, want %v", short, tt.short)
			}
			if !strings.HasPrefix(text, tt.start) {
				t.Errorf("print =\n%s\nwant a start of\n%s", text, tt.start)
			}
			sum := 0
			for _, n := range words {
				sum += n
			}
			if sum != len(strings.Fields(text)) {
				t.Errorf("words = %v, %d in all, want the %d words of the print", words, sum, len(strings.Fields(text)))
			}
			if tt.start == hookFallback {
				if text != hookFallback {
					t.Errorf("print = %q, want only the fixed text", text)
				}
				return
			}
			for _, l := range o.levels {
				i := slices.IndexFunc(tt.replaced, func(r string) bool { return strings.HasPrefix(r, l.title+": ") })
				switch {
				case i >= 0:
					if !strings.Contains(text, "\n"+tt.replaced[i]+"\n") || strings.Contains(text, l.short[0]) {
						t.Errorf("print =\n%s\nwant only the line %q for %s", text, tt.replaced[i], l.title)
					}
				case slices.Contains(tt.short, l.title):
					if !strings.Contains(text, l.block(l.short)) {
						t.Errorf("print =\n%s\nwant each path of %s without its text", text, l.title)
					}
				default:
					if !strings.Contains(text, l.block(l.lines)) {
						t.Errorf("print =\n%s\nwant the whole of %s", text, l.title)
					}
				}
			}
		})
	}
}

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
	home := newHome(t)
	dir := storeEnv(t)
	importT(t, plainTree(t))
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
	if len(storeCommandNames) != 18 || strings.Join(listed, ",") != strings.Join(want, ",") {
		t.Errorf("the print lists the commands %v, want the %d commands %v:\n%s", listed, len(want), want, print)
	}
	gitOnly := regexp.MustCompile(`\b(push|recover|drop)\b`)
	for _, line := range strings.Split(print, "\n") {
		if gitOnly.MatchString(line) {
			t.Errorf("a line names a command of the git store alone: %q", line)
		}
	}
}

func TestHelpListsTheCommandsOfTheStore(t *testing.T) {
	home := newHome(t)
	storeEnv(t)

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
	storeEnv(t)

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

func TestOrientTellsTheAgentWhenToCapture(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	importT(t, plainTree(t))
	withoutGit(t)

	out := mustOrient(t, home)

	first := "When the person corrects you or settles a choice, check whether future sessions need the rule. A correction needs no mark; a fix for this task alone needs no memory. Keep the person's conditions.\n"
	second := "If a config or spec holds the rule, use that source. Otherwise, run memcore search --memory and read likely matches. Leave correct memories unchanged. Revise a memory only within its scope, or remember one fact. A new memory stays at this project's level, unless the person states a wider scope. Save before continuing.\n"
	for _, p := range []string{first, second} {
		if n := strings.Count(out, p); n != 1 {
			t.Errorf("orient prints the paragraph %d times, want once: %q\n%s", n, p, out)
		}
	}
	voice := strings.Index(out, "Follow the voice skill")
	if i, j := strings.Index(out, first), strings.Index(out, second); i < 0 || j < 0 || voice < 0 || !(i < j && j < voice) {
		t.Errorf("orient prints the paragraphs at %d and %d and the voice at %d, want them in that order:\n%s", i, j, voice, out)
	}
	if strings.Contains(out, "future sessions will need, check where it belongs") {
		t.Errorf("orient still prints the sentence about a settled choice:\n%s", out)
	}
}

func TestOrientWithoutAVoiceSkill(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	importT(t, writeTree(t, eachKind[:1]))
	withoutGit(t)

	out := mustOrient(t, home)

	if !strings.Contains(out, "The store holds no voice skill at skills/voice/SKILL.md.") || strings.Contains(out, "## Always") {
		t.Errorf("orient without a voice skill prints\n%s", out)
	}
}

func TestOrientFromAWorktreeWithoutGit(t *testing.T) {
	home := newHome(t)
	// The layout of git by hand: a main checkout, a worktree of it, and a repo with a separate git folder.
	main := mkdirT(t, filepath.Join(home, "dev", "app"))
	wtGit := mkdirT(t, filepath.Join(main, ".git", "worktrees", "app-wt"))
	writeT(t, wtGit, "commondir", "../..\n")
	worktree := filepath.Join(home, "dev", "app-wt")
	writeT(t, worktree, ".git", "gitdir: "+wtGit+"\n")
	sub := mkdirT(t, filepath.Join(worktree, "src"))
	separate := mkdirT(t, filepath.Join(home, "dev", "sep"))
	writeT(t, separate, ".git", "gitdir: "+mkdirT(t, filepath.Join(t.TempDir(), "sep.git"))+"\n")
	plain := mkdirT(t, filepath.Join(home, "dev", "plain", "sub"))
	want := []string{"dev/app", "dev/app", "dev/app", "dev/sep", "dev/plain/sub"}
	withoutGit(t)

	for i, dir := range []string{sub, worktree, main, separate, plain} {
		got, err := levelOf(dir, home)
		if err != nil || got != want[i] {
			t.Errorf("the level of %s is %q, %v; want %q", dir, got, err, want[i])
		}
	}
	if _, err := levelOf(t.TempDir(), home); !errors.Is(err, store.ErrOutsideHome) {
		t.Errorf("a folder outside home gives %v, want %v", err, store.ErrOutsideHome)
	}

	storeEnv(t)
	importT(t, writeTree(t, []treeFile{{"dev/app/memories/fact.md", "dev/app", "memory", "fact", false, "---\nname: fact\ndescription: Read when you need the fact.\n---\n"}}))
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

func TestReadsLeaveATreeUntouched(t *testing.T) {
	home := newHome(t)
	tree := mkdirT(t, filepath.Join(home, "memory"))
	for _, f := range eachKind {
		writeFile(t, tree, f.path, f.body, f.exec)
	}
	writeT(t, tree, "README.md", "# ~\n")
	dir := storeEnv(t)
	importT(t, tree)
	s := openStoreT(t, dir)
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
	storeEnv(t)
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
	storeEnv(t)
	dir := connectedStore(t)
	ageVersions(t, dir, time.Now().Add(-59*time.Minute))
	if line := undeliveredLine(mustOrient(t, home)); line != "" {
		t.Errorf("orient prints %q for versions of the last hour, want no line", line)
	}
}

func TestOrientIsQuietWithoutABucketFile(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	ageVersions(t, dir, time.Now().Add(-2*time.Hour))
	if line := undeliveredLine(mustOrient(t, home)); line != "" {
		t.Errorf("orient on a store without a bucket file prints %q, want no line", line)
	}
}
