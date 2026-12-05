package commands

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
)

// TestEveryCommandRunsOnTheStore checks that a command runs on the store with no variable set: in MEMCORE_HOME,
// or in ~/.memcore without it.
func TestEveryCommandRunsOnTheStore(t *testing.T) {
	for _, tt := range []struct {
		name string
		home func(home string) string // the value of MEMCORE_HOME, or empty to unset it
	}{
		{"MEMCORE_HOME", func(string) string { return filepath.Join(t.TempDir(), "store") }},
		{"the default folder", func(string) string { return "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := newHome(t)
			dir := tt.home(home)
			t.Setenv("MEMCORE_HOME", dir)
			if dir == "" {
				os.Unsetenv("MEMCORE_HOME")
				dir = filepath.Join(home, ".memcore")
			}
			out, err := run(t, home, "", "orient")
			if err != nil {
				t.Fatalf("orient: %v\n%s", err, out)
			}
			if first, _, _ := strings.Cut(out, "\n"); !strings.Contains(first, tilde(dir)) {
				t.Errorf("orient names no store at %s in its first line %q", tilde(dir), first)
			}
			if e := lastStoreEvent(t, dir); e.Command != "orient" {
				t.Errorf("the use log of the store ends with %+v, want orient", e)
			}
			if out, err := run(t, home, "", "version"); err != nil || out != "memcore dev\n" {
				t.Errorf("version: %v, output %q", err, out)
			}
			if e := lastStoreEvent(t, dir); e.Command != "version" {
				t.Errorf("the use log of the store ends with %+v, want version", e)
			}
		})
	}
}

// TestTheGitCommandsAreUnknown checks that the commands of the git store are gone.
func TestTheGitCommandsAreUnknown(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	for _, name := range []string{"push", "inbox", "drop", "recover", "snapshot"} {
		t.Run(name, func(t *testing.T) {
			if err := Run(Env{Dir: home, In: strings.NewReader(""), Out: &strings.Builder{}, Err: &strings.Builder{}}, name, nil); !errors.Is(err, ErrUnknown) {
				t.Errorf("%s returns %v, want ErrUnknown", name, err)
			}
			if out, err := run(t, home, "", "help", name); err == nil {
				t.Errorf("help %s returns no error:\n%s", name, out)
			}
		})
	}
}

// TestNoHelpNamesTheGitStore checks that the help of each command describes only the store. The text of version
// names the commit of the source of memcore, which is no part of the store.
func TestNoHelpNamesTheGitStore(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	gitWords := regexp.MustCompile(`\b(commit|commits|committed|fold|folds|push|pushes|pushed|inbox)\b|memory repo`)
	texts := map[string]string{}
	list, err := run(t, home, "", "help")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, list)
	}
	texts["the list"] = list
	versionText := ""
	for _, c := range Table() {
		if c.Name == "version" {
			versionText = c.Text()
			continue
		}
		out, err := run(t, home, "", "help", c.Name)
		if err != nil {
			t.Fatalf("help %s: %v\n%s", c.Name, err, out)
		}
		texts[c.Name] = out
	}
	for name, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			if versionText != "" && strings.HasSuffix(line, versionText) {
				continue
			}
			if w := gitWords.FindString(line); w != "" {
				t.Errorf("the help of %s names %q: %q", name, w, line)
			}
		}
	}
}

// storeEvents reads the use log of the store in dir, and fails the test on a line that does not parse.
func storeEvents(t *testing.T, dir string) []Event {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, storeLogFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var all []Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("log line %q: %v", sc.Text(), err)
		}
		all = append(all, e)
	}
	return all
}

// lastStoreEvent returns the last event of the use log of the store in dir.
func lastStoreEvent(t *testing.T, dir string) Event {
	t.Helper()
	all := storeEvents(t, dir)
	if len(all) == 0 {
		t.Fatal("the use log of the store is empty")
	}
	return all[len(all)-1]
}

// noStoreLog checks that the folder of the store dir holds no use log.
func noStoreLog(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, storeLogFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the store folder holds a use log, or the check failed: %v", err)
	}
}

// logStore sets up a new home and a new store with the memory fact, and returns the home, the folder of the store
// and the working directory ~/dev/app. The import of the memory logs the first event.
func logStore(t *testing.T) (home, dir, work string) {
	t.Helper()
	home = newHome(t)
	dir = storeEnv(t)
	tree := t.TempDir()
	writeT(t, tree, "memories/fact.md", memoryText("fact", "Read when you need a fact.", "A fact."))
	importT(t, tree)
	work = mkdirT(t, filepath.Join(home, "dev", "app"))
	return home, dir, work
}

func TestAStoreCommandLogsAnEvent(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-1")
	tests := []struct {
		args    []string
		stdin   string
		outcome string
	}{
		{[]string{"orient"}, "", "ok"},
		{[]string{"show", "memories/fact.md"}, "", "ok"},
		{[]string{"history", "memories/fact.md"}, "", "ok"},
		{[]string{"search", "fact"}, "", "ok"},
		{[]string{"remember", "--new"}, memoryText("other", "Read when you need another fact.", "Another fact."), "ok"},
		{[]string{"revise", "fact", "--reason", "a test"}, memoryText("fact", "Read when you need a fact.", "A new fact."), "ok"},
		{[]string{"forget", "fact", "--reason", "a test"}, "", "ok"},
		{[]string{"purge", "memories/fact.md"}, "", "error"},
		{[]string{"move", "fact", "renamed", "--reason", "a test"}, "", "ok"},
		{[]string{"draft", "note", "idea", "--description", "Read when you have an idea."}, "", "ok"},
		{[]string{"post", "notes/none.md", "--as", "fable"}, "Is the idea good?", "error"},
		{[]string{"wait", "notes/none.md", "--as", "fable", "--limit", "1"}, "", "error"},
		{[]string{"stats"}, "", "ok"},
		{[]string{"reflect", "--list"}, "", "ok"},
		{[]string{"verify", "memories"}, "", "ok"},
		{[]string{"review"}, "", "ok"},
		{[]string{"accept", "abcdef123456"}, "", "error"},
		{[]string{"import"}, "", "error"},
		{[]string{"export"}, "", "error"},
		{[]string{"init", "--bad"}, "", "error"},
		{[]string{"join"}, "", "error"},
		{[]string{"help"}, "", "ok"},
		{[]string{"version"}, "", "ok"},
		{[]string{"ui", "--bad"}, "", "error"},
	}
	listed := map[string]bool{}
	for _, c := range storeCommands() {
		listed[c.Name] = true
	}
	for _, tt := range tests {
		delete(listed, tt.args[0])
	}
	if len(listed) != 0 {
		t.Fatalf("the table misses the commands %v", listed)
	}
	for _, tt := range tests {
		t.Run(tt.args[0], func(t *testing.T) {
			_, dir, work := logStore(t)
			out, err := run(t, work, tt.stdin, tt.args...)
			e := lastStoreEvent(t, dir)
			if e.Command != tt.args[0] || e.Outcome != tt.outcome {
				t.Errorf("event = %+v, want the command %s with the outcome %s (%v)\n%s", e, tt.args[0], tt.outcome, err, out)
			}
			if e.Agent != "claude" || e.Session != "s-1" || e.Level != "~/dev/app" {
				t.Errorf("agent %q, session %q, level %q; want claude, s-1 and ~/dev/app", e.Agent, e.Session, e.Level)
			}
			if _, terr := time.Parse(time.RFC3339, e.Time); terr != nil {
				t.Errorf("the time %q is not RFC 3339: %v", e.Time, terr)
			}
			if (tt.outcome == "error") != (e.Error != "") {
				t.Errorf("the error %q does not fit the outcome %s", e.Error, tt.outcome)
			}
		})
	}
}

func TestAStoreEventHoldsNoCommit(t *testing.T) {
	_, dir, work := logStore(t)
	if out, err := run(t, work, memoryText("other", "Read when you need another fact.", "Another fact."), "remember", "--new"); err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	e := lastStoreEvent(t, dir)
	if e.Commit != "" || e.Accepted != "" || e.Folded != nil || e.Pushed != nil || e.Dropped != nil || e.By != "" {
		t.Errorf("event = %+v, want no field of git", e)
	}
	log := readT(t, filepath.Join(dir, storeLogFile))
	for _, key := range []string{`"commit"`, `"accepted"`, `"folded"`, `"pushed"`, `"dropped"`, `"by"`} {
		if strings.Contains(log, key) {
			t.Errorf("the use log of the store holds the key %s:\n%s", key, log)
		}
	}
}

// wantPrivate checks that the file p has the mode 0600.
func wantPrivate(t *testing.T, p string) {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("%s has the mode %o, want 600", p, got)
	}
}

func TestTheStoreLogIsPrivate(t *testing.T) {
	_, dir, work := logStore(t)
	if out, err := run(t, work, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	wantPrivate(t, filepath.Join(dir, storeLogFile))
}

func TestAnExistingStoreLogBecomesPrivate(t *testing.T) {
	_, dir, work := logStore(t)
	p := filepath.Join(dir, storeLogFile)
	before := readT(t, p)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, work, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	wantPrivate(t, p)
	if got := readT(t, p); !strings.HasPrefix(got, before) || len(storeEvents(t, dir)) != 2 {
		t.Errorf("the use log is %q, want the line of before and one more", got)
	}
}

func TestAFailedStoreCommandLogsARedactedError(t *testing.T) {
	_, dir, work := logStore(t)
	in := "---\nname: leak\nthe secret-token-9917 sits here\n---\n\nBody.\n"
	if _, err := run(t, work, in, "remember"); err == nil {
		t.Fatal("remember of malformed input: no error")
	}
	e := lastStoreEvent(t, dir)
	if e.Outcome != "error" || !strings.Contains(e.Error, "frontmatter line 3") {
		t.Errorf("event = %+v, want the cause of the error", e)
	}
	// An argument that a usage error quotes stays, as on the git store.
	if _, err := run(t, work, "", "show", "memories/absent-7731.md"); err == nil {
		t.Fatal("show of an absent path: no error")
	}
	if e := lastStoreEvent(t, dir); e.Outcome != "error" || !strings.Contains(e.Error, "absent-7731") {
		t.Errorf("event = %+v, want the error with the path", e)
	}
	if strings.Contains(readT(t, filepath.Join(dir, storeLogFile)), "secret-token-9917") {
		t.Error("the use log of the store holds a part of standard input")
	}
}

func TestRememberOnTheStoreKeepsItsInputOutOfTheLog(t *testing.T) {
	_, dir, work := logStore(t)
	// A memory whose name is taken: the error names the memory, and the log does not.
	text := memoryText("fact", "Read when you need desc-token-4410.", "body-token-5521")
	out, err := run(t, work, text, "remember", "--new")
	if err == nil || !strings.Contains(err.Error(), "the name fact is taken") {
		t.Fatalf("remember of a taken name returns %v, want an error that names it\n%s", err, out)
	}
	e := lastStoreEvent(t, dir)
	if e.Command != "remember" || e.Outcome != "error" || !strings.Contains(e.Error, "[input]") {
		t.Errorf("event = %+v, want an error with [input] in place of the name", e)
	}
	if out, err := run(t, work, memoryText("new-fact", "Read when you need desc-token-4410.", "body-token-5521"), "remember", "--new"); err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	log := readT(t, filepath.Join(dir, storeLogFile))
	for _, token := range []string{"desc-token-4410", "body-token-5521"} {
		if strings.Contains(log, token) {
			t.Errorf("the use log of the store holds %q from standard input:\n%s", token, log)
		}
	}
}

func TestReviseOnTheStoreKeepsItsInputOutOfTheLog(t *testing.T) {
	_, dir, work := logStore(t)
	text := memoryText("fact", "Read when you need desc-token-4410.", "body-token-5521")
	// runRevise marks the name, the description and the type.
	e := &Event{}
	var out bytes.Buffer
	if err := runRevise(Env{Dir: work, In: strings.NewReader(text), Out: &out, Err: &out, Event: e}, []string{"fact", "--reason", "a test"}); err != nil {
		t.Fatalf("revise: %v\n%s", err, out.String())
	}
	if want := []string{"fact", "Read when you need desc-token-4410.", "feedback"}; !reflect.DeepEqual(e.inputs, want) {
		t.Errorf("revise marks %q as input, want %q", e.inputs, want)
	}
	// It marks the sessions of a note too, which a failed write of a session quotes.
	if out, err := run(t, work, "", "draft", "note", "idea", "--description", "Read when you have an idea."); err != nil {
		t.Fatalf("draft: %v\n%s", err, out)
	}
	note := "---\nname: idea\ndescription: \"Read when you have an idea.\"\nsessions:\n  - claude:sess-token-3301\n---\n\n# Idea\n"
	e = &Event{}
	out.Reset()
	if err := runRevise(Env{Dir: work, In: strings.NewReader(note), Out: &out, Err: &out, Event: e}, []string{"dev/app/notes/idea.md", "--reason", "a test"}); err != nil {
		t.Fatalf("revise of a note: %v\n%s", err, out.String())
	}
	if !slices.Contains(e.inputs, "claude:sess-token-3301") {
		t.Errorf("revise of a note marks %q as input, want its session", e.inputs)
	}
	// A failed revise logs no part of its input.
	bad := memoryText("fact", "Read when you need desc-token-4410.", "The key is "+"AKIA"+"IOSFODNN7EXAMPLE, body-token-5521.")
	if _, err := run(t, work, bad, "revise", "fact", "--reason", "a test"); err == nil {
		t.Fatal("revise of a secret: no error")
	}
	if e := lastStoreEvent(t, dir); e.Command != "revise" || e.Outcome != "error" {
		t.Errorf("event = %+v, want a failed revise", e)
	}
	log := readT(t, filepath.Join(dir, storeLogFile))
	for _, token := range []string{"desc-token-4410", "body-token-5521", "AKIA"} {
		if strings.Contains(log, token) {
			t.Errorf("the use log of the store holds %q from standard input:\n%s", token, log)
		}
	}
}

func TestSyncLogsNoEvent(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	syncStarts(t, nil)
	out, err := run(t, home, "", "sync")
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, out)
	}
	noStoreLog(t, dir)
}

func TestAnInternalSessionLogsNoStoreEvent(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	t.Setenv(internalEnv, "1")
	for _, args := range [][]string{{"orient"}, {"show", "memories/fact.md"}, {"show", "memories/absent.md"}} {
		run(t, home, "", args...)
	}
	noStoreLog(t, dir)
}

func TestAnInternalSessionStartsNoSync(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	connectedStore(t)
	starts := syncStarts(t, nil)
	t.Setenv(internalEnv, "1")
	if out, err := run(t, home, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	if len(*starts) != 0 {
		t.Errorf("orient in a session of a reflect pass started %v", *starts)
	}
}

func TestACommandWithoutAStoreFolderLogsNothing(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	for _, args := range [][]string{{"help"}, {"remember", "extra"}, {"init", "--bad"}} {
		run(t, home, "", args...)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the store folder exists, or the check failed: %v", err)
	}
}

func TestAFailedAppendOfTheStoreLogWarns(t *testing.T) {
	_, dir, work := logStore(t)
	p := filepath.Join(dir, storeLogFile)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	mkdirT(t, p) // a folder in place of the file fails the append
	out, err := run(t, work, "", "orient")
	if err != nil {
		t.Fatalf("orient returns %v, want the result of the command", err)
	}
	if !strings.Contains(out, "warning: open the use log of the store") {
		t.Errorf("orient prints no warning about the use log:\n%s", out)
	}
}

// headOf returns the head of the one document at a path of the store in dir.
func headOf(t *testing.T, dir, level, kind, name string) sqlstore.Version {
	t.Helper()
	return headT(t, openStoreT(t, dir), level, kind, name)
}

func TestStoreEventsNameTheirDocuments(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	tests := []struct {
		name  string
		args  func(t *testing.T, dir string) []string
		stdin string
		want  []string
	}{
		{"show", fixed("show", "memories/fact.md"), "", []string{"memories/fact.md"}},
		{"show of an index", fixed("show", "README.md"), "", []string{"README.md"}},
		{"show of an unclean path", fixed("show", "./memories//fact.md"), "", []string{"memories/fact.md"}},
		{"show of an absent path", fixed("show", "memories/absent.md"), "", []string{"memories/absent.md"}},
		{"history", fixed("history", "memories/fact.md"), "", []string{"memories/fact.md"}},
		{"history by doc", func(t *testing.T, dir string) []string {
			return []string{"history", "doc:" + headOf(t, dir, "", "memory", "fact").Doc}
		}, "", []string{"memories/fact.md"}},
		{"verify", fixed("verify", "memories/fact.md"), "", []string{"memories/fact.md"}},
		{"remember", fixed("remember", "--new"), memoryText("other", "Read when you need another fact.", "Another fact."), []string{"dev/app/memories/other.md"}},
		{"draft", fixed("draft", "note", "idea", "--description", "Read when you have an idea."), "", []string{"dev/app/notes/idea.md"}},
		{"revise", fixed("revise", "fact", "--reason", "a test"), memoryText("fact", "Read when you need a fact.", "A new fact."), []string{"memories/fact.md"}},
		{"forget", fixed("forget", "fact", "--reason", "a test"), "", []string{"memories/fact.md"}},
		{"move", fixed("move", "fact", "renamed", "--reason", "a test"), "", []string{"memories/fact.md", "memories/renamed.md"}},
		{"accept", func(t *testing.T, dir string) []string {
			if out, err := run(t, os.Getenv("HOME"), "", "draft", "skill", "tidy", "--description", "Read when you tidy."); err != nil {
				t.Fatalf("draft skill: %v\n%s", err, out)
			}
			return []string{"accept", headOf(t, dir, "", "skill", "tidy/SKILL.md").ID}
		}, "", []string{"skills/tidy/SKILL.md"}},
		{"purge", func(t *testing.T, dir string) []string {
			return []string{"purge", "doc:" + headOf(t, dir, "", "memory", "fact").Doc + "@" + headOf(t, dir, "", "memory", "fact").ID}
		}, "", []string{"memories/fact.md"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, dir, work := logStore(t)
			args := tt.args(t, dir)
			var asked string
			out, err := runWith(t, Env{Dir: work, In: strings.NewReader(tt.stdin), Confirm: answer(false, &asked)}, args...)
			e := lastStoreEvent(t, dir)
			if e.Command != args[0] || !reflect.DeepEqual(e.Paths, tt.want) {
				t.Errorf("%v (%v) logs %s with the paths %q, want %q\n%s", args, err, e.Command, e.Paths, tt.want, out)
			}
		})
	}
}

// fixed returns the arguments args for a row of a table.
func fixed(args ...string) func(*testing.T, string) []string {
	return func(*testing.T, string) []string { return args }
}

func TestAStoreWriteLogsItsVersions(t *testing.T) {
	_, dir, work := logStore(t)
	if out, err := run(t, work, memoryText("other", "Read when you need another fact.", "Another fact."), "remember", "--new"); err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	if e, h := lastStoreEvent(t, dir), headOf(t, dir, "dev/app", "memory", "other"); !reflect.DeepEqual(e.Made, []string{h.ID}) {
		t.Errorf("remember logs the versions %q, want [%s]", e.Made, h.ID)
	}
	if out, err := run(t, work, memoryText("fact", "Read when you need a fact.", "A new fact."), "revise", "fact", "--reason", "a test"); err != nil {
		t.Fatalf("revise: %v\n%s", err, out)
	}
	if e, h := lastStoreEvent(t, dir), headOf(t, dir, "", "memory", "fact"); !reflect.DeepEqual(e.Made, []string{h.ID}) {
		t.Errorf("revise logs the versions %q, want [%s]", e.Made, h.ID)
	}
	if out, err := run(t, work, "", "draft", "note", "idea", "--description", "Read when you have an idea."); err != nil {
		t.Fatalf("draft: %v\n%s", err, out)
	}
	if e, h := lastStoreEvent(t, dir), headOf(t, dir, "dev/app", "note", "idea"); !reflect.DeepEqual(e.Made, []string{h.ID}) {
		t.Errorf("draft logs the versions %q, want [%s]", e.Made, h.ID)
	}
	// A revise that changes nothing writes no version.
	if out, err := run(t, work, memoryText("fact", "Read when you need a fact.", "A new fact."), "revise", "fact", "--reason", "a test"); err != nil {
		t.Fatalf("revise: %v\n%s", err, out)
	}
	if e := lastStoreEvent(t, dir); e.Made != nil {
		t.Errorf("a revise that changes nothing logs the versions %q, want none", e.Made)
	}
}

// madeIDs returns the ids of the heads of the documents at the paths of the store in dir, sorted.
func headIDsAt(t *testing.T, dir string, paths ...string) []string {
	t.Helper()
	s := openStoreT(t, dir)
	var ids []string
	for _, p := range paths {
		level, kind, name, err := sqlstore.ParsePath(p)
		if err != nil {
			t.Fatal(err)
		}
		hs, err := s.HeadsAt([]string{level})
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hs {
			if h.Kind == kind && h.Name == name {
				ids = append(ids, h.ID)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

func TestAMoveLogsTheVersionOfEachRewrittenDocument(t *testing.T) {
	_, dir, work := logStore(t)
	if out, err := run(t, work, memoryText("pointer", "Read when you look for the fact.", "See [[fact]]."), "remember", "--at", "~", "--new"); err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	if out, err := run(t, work, "", "move", "fact", "renamed", "--reason", "a test"); err != nil {
		t.Fatalf("move: %v\n%s", err, out)
	}
	e := lastStoreEvent(t, dir)
	made := slices.Sorted(slices.Values(e.Made))
	if want := headIDsAt(t, dir, "memories/renamed.md", "memories/pointer.md"); len(want) != 2 || !reflect.DeepEqual(made, want) {
		t.Errorf("move logs the versions %q, want the heads %q of the moved and the rewritten document", e.Made, want)
	}
}

func TestAForgetOfASkillLogsTheVersionOfEachFile(t *testing.T) {
	_, dir, work := logStore(t)
	s := openStoreT(t, dir)
	skill := writeVersionT(t, s, sqlstore.Change{Kind: "skill", Name: "tidy/SKILL.md", Body: []byte("---\nname: tidy\ndescription: Read when you tidy.\n---\n\n# Tidy\n")})
	helper := writeVersionT(t, s, sqlstore.Change{Kind: "skill", Name: "tidy/steps.md", Body: []byte("# Steps\n")})
	s.Close()
	if out, err := run(t, work, "", "forget", "skills/tidy", "--reason", "a test"); err != nil {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	e := lastStoreEvent(t, dir)
	if len(e.Made) != 2 {
		t.Fatalf("forget of a skill logs the versions %q, want one for each of its 2 files", e.Made)
	}
	s = openStoreT(t, dir)
	for _, v := range []sqlstore.Version{skill, helper} {
		heads, err := docHeads(s, v.Doc)
		if err != nil {
			t.Fatal(err)
		}
		if len(heads) != 1 || !heads[0].Forgotten || !slices.Contains(e.Made, heads[0].ID) {
			t.Errorf("forget logs %q, want the forget %v of %s", e.Made, heads, v.Name)
		}
	}
}

func TestImportLogsNoVersion(t *testing.T) {
	_, dir, _ := logStore(t)
	if e := lastStoreEvent(t, dir); e.Command != "import" || e.Made != nil || e.Paths != nil {
		t.Errorf("import logs %+v, want no version and no path", e)
	}
}

func TestAStoreWriteLogsItsReason(t *testing.T) {
	_, dir, work := logStore(t)
	for _, c := range []struct {
		args  []string
		stdin string
	}{
		{[]string{"revise", "fact", "--reason", "reason-revise"}, memoryText("fact", "Read when you need a fact.", "A new fact.")},
		{[]string{"move", "fact", "renamed", "--reason", "reason-move"}, ""},
		{[]string{"forget", "renamed", "--reason", "reason-forget"}, ""},
	} {
		if out, err := run(t, work, c.stdin, c.args...); err != nil {
			t.Fatalf("%s: %v\n%s", c.args[0], err, out)
		}
		if e := lastStoreEvent(t, dir); e.Reason != "reason-"+c.args[0] {
			t.Errorf("%s logs the reason %q, want reason-%s", c.args[0], e.Reason, c.args[0])
		}
	}
}

func TestStoreOrientLogsItsWords(t *testing.T) {
	_, dir, work := logStore(t)
	if out, err := run(t, work, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	e := lastStoreEvent(t, dir)
	if e.Words["header"] == 0 || e.Words["~"] == 0 || e.Lines["~"] != 1 {
		t.Errorf("orient logs the words %v and the lines %v, want counts for the header and ~, and 1 line of ~", e.Words, e.Lines)
	}
}

func TestShowOfASessionLogsNoPath(t *testing.T) {
	_, dir, work := logStore(t)
	appendTranscript(t, dir, shopKey, shopHeader, "Plant the tomatoes.")
	if out, err := run(t, work, "", "show", "session:s1"); err != nil {
		t.Fatalf("show session: %v\n%s", err, out)
	}
	if e := lastStoreEvent(t, dir); e.Command != "show" || e.Paths != nil {
		t.Errorf("show of a session logs %+v, want no path", e)
	}
}

func TestShowByDocumentIDLogsThePathOfEachHead(t *testing.T) {
	_, dir, work := logStore(t)
	s := openStoreT(t, dir)
	v1 := headT(t, s, "", "memory", "fact")
	body := "---\ndescription: Read when you need a fact.\n---\n\nTwo.\n"
	writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "zeta", Body: []byte(body)})
	writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "alpha", Body: []byte(body)})
	writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "alpha", Body: []byte(body + "Three.\n")})
	s.Close()
	if out, err := run(t, work, "", "show", "doc:"+v1.Doc); err != nil {
		t.Fatalf("show: %v\n%s", err, out)
	}
	if e, want := lastStoreEvent(t, dir), []string{"memories/alpha.md", "memories/zeta.md"}; !reflect.DeepEqual(e.Paths, want) {
		t.Errorf("show by the document logs the paths %q, want %q", e.Paths, want)
	}
}

func TestShowOfAnOldVersionLogsItsPath(t *testing.T) {
	_, dir, work := logStore(t)
	v1 := headOf(t, dir, "", "memory", "fact")
	if out, err := run(t, work, "", "move", "fact", "renamed", "--reason", "a test"); err != nil {
		t.Fatalf("move: %v\n%s", err, out)
	}
	for _, c := range []struct{ arg, want string }{
		{"memories/renamed.md@" + v1.ID[:12], "memories/renamed.md"},
		{"doc:" + v1.Doc + "@" + v1.ID[:12], "memories/fact.md"},
	} {
		if out, err := run(t, work, "", "show", c.arg); err != nil {
			t.Fatalf("show %s: %v\n%s", c.arg, err, out)
		}
		if e := lastStoreEvent(t, dir); !reflect.DeepEqual(e.Paths, []string{c.want}) {
			t.Errorf("show %s logs the paths %q, want [%s]", c.arg, e.Paths, c.want)
		}
		hist := strings.Replace(c.arg, "@", " ", 1)
		if out, err := run(t, work, "", append([]string{"history"}, strings.Fields(hist)...)...); err != nil {
			t.Fatalf("history %s: %v\n%s", hist, err, out)
		}
		if e := lastStoreEvent(t, dir); !reflect.DeepEqual(e.Paths, []string{c.want}) {
			t.Errorf("history %s logs the paths %q, want [%s]", hist, e.Paths, c.want)
		}
	}
}

func TestShowOfAPathInConflictLogsThePath(t *testing.T) {
	_, dir, work := logStore(t)
	s := openStoreT(t, dir)
	v1 := headT(t, s, "", "memory", "fact")
	writeVersionT(t, s, nextChange(v1, "---\ndescription: Read when you need a fact.\n---\n\nTwo.\n"))
	writeVersionT(t, s, forgetChange(v1))
	s.Close()
	if out, err := run(t, work, "", "show", "memories/fact.md"); err != nil {
		t.Fatalf("show: %v\n%s", err, out)
	}
	if e := lastStoreEvent(t, dir); !reflect.DeepEqual(e.Paths, []string{"memories/fact.md"}) {
		t.Errorf("show of a path in conflict logs the paths %q, want [memories/fact.md]", e.Paths)
	}
}

func TestSearchLogsNoWord(t *testing.T) {
	_, dir, work := logStore(t)
	for _, args := range [][]string{{"search", "word-token-6620"}, {"search", "--memory", "word-token-6620"}, {"search", "--memory", "word-token-6620", "--bad"}, {"search", "--memory"}} {
		run(t, work, "", args...)
		if e := lastStoreEvent(t, dir); e.Command != "search" {
			t.Errorf("%v logs %+v, want an event of search", args, e)
		}
	}
	if log := readT(t, filepath.Join(dir, storeLogFile)); strings.Contains(log, "word-token-6620") {
		t.Errorf("the use log of the store holds a word of search:\n%s", log)
	}
}

func TestSearchLogsTheFoundDocuments(t *testing.T) {
	_, dir, work := logStore(t)
	tree := t.TempDir()
	writeT(t, tree, "memories/compost.md", memoryText("compost", "Read when you make compost.", "Turn it weekly."))
	writeT(t, tree, "memories/garden.md", memoryText("garden", "Read when you plant.", "The soil wants compost."))
	importT(t, tree)
	ids := map[string]string{}
	s := openStoreT(t, dir)
	heads, err := s.Heads()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range heads {
		if p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name); err == nil {
			ids[p] = v.Doc
		}
	}
	s.Close()
	for _, args := range [][]string{{"search", "--memory", "compost"}, {"search", "compost"}} {
		out, err := run(t, work, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		e := lastStoreEvent(t, dir)
		want := []string{ids["memories/compost.md"], ids["memories/garden.md"]}
		if !slices.Equal(e.Found, want) {
			t.Errorf("%v logs the found documents %q, want %q in the printed order\n%s", args, e.Found, want, out)
		}
		if len(e.Docs) != 0 {
			t.Errorf("%v logs the read documents %q, want none", args, e.Docs)
		}
	}
	run(t, work, "", "search", "--memory", "nothing-matches-this")
	if e := lastStoreEvent(t, dir); e.Found != nil {
		t.Errorf("a search with no match logs the found documents %q, want none", e.Found)
	}
	run(t, work, "", "search", "--transcripts", "compost")
	if e := lastStoreEvent(t, dir); e.Found != nil {
		t.Errorf("search --transcripts logs the found documents %q, want none", e.Found)
	}
}

func TestAStoreWriteLogsItsDocument(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		stdin string
	}{
		{[]string{"remember", "--new"}, memoryText("other", "Read when you need another fact.", "Another fact.")},
		{[]string{"revise", "fact", "--reason", "a test"}, memoryText("fact", "Read when you need a fact.", "A new fact.")},
		{[]string{"forget", "fact", "--reason", "a test"}, ""},
	} {
		t.Run(tt.args[0], func(t *testing.T) {
			_, dir, work := logStore(t)
			if out, err := run(t, work, tt.stdin, tt.args...); err != nil {
				t.Fatalf("%s: %v\n%s", tt.args[0], err, out)
			}
			e := lastStoreEvent(t, dir)
			s := openStoreT(t, dir)
			var want []string
			for _, id := range e.Made {
				vs, err := s.VersionsByPrefix(id)
				if err != nil || len(vs) != 1 {
					t.Fatalf("the version %s: %v, %v", id, vs, err)
				}
				want = append(want, vs[0].Doc)
			}
			if len(want) == 0 || !slices.Equal(e.Docs, want[:1]) {
				t.Errorf("%s logs the documents %v, want the document %v of its version", tt.args[0], e.Docs, want)
			}
		})
	}
}

func TestAnEventWithoutDocsLeavesTheFieldOut(t *testing.T) {
	_, dir, work := logStore(t)
	for _, args := range [][]string{{"orient"}, {"show", "README.md"}, {"search", "fact"}} {
		if out, err := run(t, work, "", args...); err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out)
		}
	}
	log := readT(t, filepath.Join(dir, storeLogFile))
	if strings.Contains(log, `"docs"`) {
		t.Errorf("an event without documents holds the key docs:\n%s", log)
	}
	b, err := json.Marshal(Event{Command: "orient", Outcome: "ok"})
	if err != nil || strings.Contains(string(b), "docs") {
		t.Errorf("an event without documents encodes as %s, %v", b, err)
	}
}
