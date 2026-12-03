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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/store"
)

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
	dir = sqlEnv(t)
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
		{[]string{"verify", "memories"}, "", "ok"},
		{[]string{"review"}, "", "ok"},
		{[]string{"accept", "abcdef123456"}, "", "error"},
		{[]string{"import"}, "", "error"},
		{[]string{"export"}, "", "error"},
		{[]string{"init"}, "", "error"},
		{[]string{"join"}, "", "error"},
		{[]string{"help"}, "", "ok"},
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
	// runSQLRevise marks the name, the description and the type, as runRevise does.
	e := &Event{}
	var out bytes.Buffer
	if err := runSQLRevise(Env{Dir: work, In: strings.NewReader(text), Out: &out, Err: &out, Event: e}, []string{"fact", "--reason", "a test"}); err != nil {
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
	if err := runSQLRevise(Env{Dir: work, In: strings.NewReader(note), Out: &out, Err: &out, Event: e}, []string{"dev/app/notes/idea.md", "--reason", "a test"}); err != nil {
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
	dir := sqlEnv(t)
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
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	t.Setenv(internalEnv, "1")
	for _, args := range [][]string{{"orient"}, {"show", "memories/fact.md"}, {"show", "memories/absent.md"}} {
		run(t, home, "", args...)
	}
	noStoreLog(t, dir)
}

func TestAnInternalSessionStartsNoSync(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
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
	dir := sqlEnv(t)
	for _, args := range [][]string{{"help"}, {"remember", "extra"}, {"init"}} {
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

func TestAGitCommandLogsToTheRepoWithTheSwitchOn(t *testing.T) {
	home, repo, _ := newMemory(t)
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	if out, err := run(t, home, "", "version"); err != nil {
		t.Fatalf("version: %v\n%s", err, out)
	}
	if e := last(t, repo); e.Command != "version" || e.Outcome != "ok" {
		t.Errorf("the last event of the memory repo is %+v, want version", e)
	}
	noStoreLog(t, dir)
}

func TestTheStoreLogReadsAsTheGitLog(t *testing.T) {
	dir := t.TempDir()
	e := &Event{Time: "2026-12-03T10:00:00Z", Command: "orient", Outcome: "ok", Level: "~/dev", Words: map[string]int{"header": 3}}
	if err := appendStoreEvent(dir, e); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, storeLogFile), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("not an event\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	got, broken, err := readStoreLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	if broken != 1 || len(got) != 1 || !reflect.DeepEqual(got[0], *e) {
		t.Errorf("readStoreLog = %+v, %d broken; want [%+v] and 1 broken", got, broken, *e)
	}
	repo := t.TempDir()
	writeT(t, repo, filepath.Join(".git", "memcore", "log.jsonl"), readT(t, filepath.Join(dir, storeLogFile)))
	if store.StateDir(repo) != filepath.Join(repo, ".git", "memcore") {
		t.Fatalf("the state folder of a repo is %s", store.StateDir(repo))
	}
	fromRepo, repoBroken, err := readLog(repo)
	if err != nil || repoBroken != broken || !reflect.DeepEqual(fromRepo, got) {
		t.Errorf("readLog = %+v, %d, %v; want the events of readStoreLog", fromRepo, repoBroken, err)
	}
	if none, n, err := readStoreLog(t.TempDir()); err != nil || none != nil || n != 0 {
		t.Errorf("readStoreLog of a folder without a log = %v, %d, %v; want nothing", none, n, err)
	}
}
