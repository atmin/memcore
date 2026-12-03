package commands

import (
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
)

// postStore sets up a new home and a new store with the note talk, and returns the home, the folder of the store
// and the path of the note.
func postStore(t *testing.T) (home, dir, note string) {
	t.Helper()
	home = newHome(t)
	dir = sqlEnv(t)
	if out, err := run(t, home, "", "draft", "note", "talk", "--description", "Read when you talk about the API."); err != nil {
		t.Fatalf("draft note: %v\n%s", err, out)
	}
	return home, dir, "notes/talk.md"
}

// storePostT posts text to a note as a participant, with more arguments, and fails the test on an error.
func storePostT(t *testing.T, dir, note, as, text string, more ...string) string {
	t.Helper()
	out, err := run(t, dir, text, append([]string{"post", note, "--as", as}, more...)...)
	if err != nil {
		t.Fatalf("post: %v\n%s", err, out)
	}
	return out
}

// noteHeads returns the heads of the note talk of the store in dir.
func noteHeads(t *testing.T, dir string) []sqlstore.Version {
	t.Helper()
	s := openSQL(t, dir)
	h := headT(t, s, "", "note", "talk")
	heads, err := docHeads(s, h.Doc)
	if err != nil {
		t.Fatal(err)
	}
	return heads
}

// postTime matches the time in the heading of a post.
var postTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}`)

func TestStorePostEqualsTheGitStore(t *testing.T) {
	home, repo, _ := newMemory(t)
	if out, err := run(t, home, "", "draft", "note", "talk", "--description", "Read when you talk about the API."); err != nil {
		t.Fatalf("draft note: %v\n%s", err, out)
	}
	sqlEnv(t)
	importT(t, repo)
	posts := []struct {
		text string
		args []string
	}{
		{"Is the API stable?", []string{"--as", "fable", "--to", "astra"}},
		{"Yes, since the last release.", []string{"--as", "astra", "--to", "fable", "--re", "1"}},
		{"Thanks.", []string{"--as", "fable"}},
	}
	var prints [2][]string
	for i, value := range []string{"", "sqlite"} {
		t.Setenv("MEMCORE_STORE", value)
		for _, p := range posts {
			prints[i] = append(prints[i], storePostT(t, home, "notes/talk.md", p.args[1], p.text, p.args[2:]...))
		}
	}
	if !reflect.DeepEqual(prints[0], prints[1]) {
		t.Errorf("post on the store prints %q, want the print of the git store %q", prints[1], prints[0])
	}
	want := postTime.ReplaceAllString(readT(t, filepath.Join(repo, "notes", "talk.md")), "TIME")
	if got := postTime.ReplaceAllString(showT(t, "notes/talk.md"), "TIME"); got != want {
		t.Errorf("the note of the store is\n%s\nwant the note of the git store\n%s", got, want)
	}
	if n := strings.Count(want, "\n## "); n != 3 {
		t.Errorf("the note holds %d posts, want 3", n)
	}
}

func TestStorePostWritesOneVersionAfterTheHead(t *testing.T) {
	home, dir, note := postStore(t)
	before := noteHeads(t, dir)
	if out := storePostT(t, home, note, "fable", "Is the API stable?"); out != "Posted 1 to notes/talk.md.\n" {
		t.Errorf("post prints %q", out)
	}
	after := noteHeads(t, dir)
	if len(after) != 1 || !reflect.DeepEqual(after[0].Parents, []string{before[0].ID}) {
		t.Fatalf("the heads after the post are %+v, want one version whose parent is %s", after, before[0].ID)
	}
	if after[0].Reason != "post 1 by fable" {
		t.Errorf("the reason of the version is %q, want post 1 by fable", after[0].Reason)
	}
	if got := showT(t, note); !strings.HasSuffix(got, "\n\nIs the API stable?\n") || !strings.Contains(got, "\n## 1 - fable - ") {
		t.Errorf("the note is\n%s\nwant the post at its end", got)
	}
	if out := storePostT(t, home, note, "astra", "Yes."); out != "Posted 2 to notes/talk.md.\n" {
		t.Errorf("the second post prints %q", out)
	}
	if n := versionCount(t, dir); n != 3 {
		t.Errorf("the store holds %d versions, want the draft and two posts", n)
	}
}

func TestStorePostAnswersAPost(t *testing.T) {
	home, _, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra", "--to", "orbit")
	storePostT(t, home, note, "astra", "Yes.", "--to", "fable", "--re", "1")
	got := showT(t, note)
	for _, want := range []string{" - to astra, orbit\n", " - to fable - re 1\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the note holds no %q:\n%s", want, got)
		}
	}
}

func TestStorePostRefusesBadInput(t *testing.T) {
	tests := []struct {
		name  string
		note  string
		stdin string
		args  []string
		want  string
	}{
		{"an empty text", "notes/talk.md", "  \n", nil, "the text of the post is empty"},
		{"a heading in the text", "notes/talk.md", "Hello.\n\n## 1 - astra - 2026-12-03 10:00\n\nHi.", nil, "line 3 of the text is a post heading"},
		{"an unknown --re", "notes/talk.md", "Hello.", []string{"--re", "4"}, "notes/talk.md holds no post 4, so --re 4 answers no post"},
		{"a --re below 1", "notes/talk.md", "Hello.", []string{"--re", "0"}, "--re names the number of a post"},
		{"no note", "memories/fact.md", "Hello.", nil, "memories/fact.md is no note"},
		{"a missing note", "notes/none.md", "Hello.", nil, "notes/none.md"},
		{"a bad participant", "notes/talk.md", "Hello.", []string{"--to", "Astra"}, `"Astra" is no participant name`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home, dir, _ := postStore(t)
			writeDoc(t, dir, "fact", "---\ndescription: Read when you need a fact.\n---\n\nA fact.\n")
			before := versionCount(t, dir)
			out, err := run(t, home, tt.stdin, append([]string{"post", tt.note, "--as", "fable"}, tt.args...)...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("post returns %v, want an error with %q\n%s", err, tt.want, out)
			}
			if n := versionCount(t, dir); n != before {
				t.Errorf("a refused post wrote %d versions", n-before)
			}
		})
	}
}

func TestStorePostRefusesASecret(t *testing.T) {
	home, dir, note := postStore(t)
	before := versionCount(t, dir)
	out, err := run(t, home, "The key is "+"AKIA"+"IOSFODNN7EXAMPLE.", "post", note, "--as", "fable")
	if err == nil || !strings.Contains(err.Error(), "likely secret") {
		t.Errorf("post of a secret returns %v, want a refusal\n%s", err, out)
	}
	if n := versionCount(t, dir); n != before {
		t.Errorf("a refused post wrote %d versions", n-before)
	}
}

func TestStorePostRefusesAFault(t *testing.T) {
	home, dir, note := postStore(t)
	before := versionCount(t, dir)
	out, err := run(t, home, "See [the plan](../plans/none.md).", "post", note, "--as", "fable")
	if err == nil || !strings.Contains(err.Error(), "1 faults, so post wrote nothing") || !strings.Contains(out, "fault:") {
		t.Errorf("post of a dead link returns %v, want a refusal\n%s", err, out)
	}
	if n := versionCount(t, dir); n != before {
		t.Errorf("a refused post wrote %d versions", n-before)
	}
}

func TestStorePostRefusesANoteInConflict(t *testing.T) {
	home, dir, note := postStore(t)
	s := openSQL(t, dir)
	v1 := headT(t, s, "", "note", "talk")
	b, err := s.Body(v1.Body)
	if err != nil {
		t.Fatal(err)
	}
	writeSQL(t, s, nextSQL(v1, string(b)+"\nOne.\n"))
	writeSQL(t, s, nextSQL(v1, string(b)+"\nTwo.\n"))
	s.Close()
	before := versionCount(t, dir)
	out, err := run(t, home, "Hello.", "post", note, "--as", "fable")
	if err == nil || !strings.Contains(err.Error(), "so post writes nothing") || !strings.Contains(err.Error(), "memcore revise") {
		t.Errorf("post to a note in conflict returns %v, want a refusal that names revise\n%s", err, out)
	}
	if n := versionCount(t, dir); n != before {
		t.Errorf("a refused post wrote %d versions", n-before)
	}
}

func TestStorePostRefusesAPurgedNote(t *testing.T) {
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?")
	s := openSQL(t, dir)
	h := headT(t, s, "", "note", "talk")
	if err := s.Purge(h.Body, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	s.Close()
	before := versionCount(t, dir)
	out, err := run(t, home, "Hello.", "post", note, "--as", "fable")
	if err == nil || !strings.Contains(err.Error(), "the body of notes/talk.md is purged") {
		t.Errorf("post to a purged note returns %v, want a refusal\n%s", err, out)
	}
	if n := versionCount(t, dir); n != before {
		t.Errorf("a refused post wrote %d versions", n-before)
	}
}

func TestStorePostRunsNoGit(t *testing.T) {
	home, dir, note := postStore(t)
	marker := markerGit(t)
	tmp := emptyTmp(t)
	storePostT(t, home, note, "fable", "Is the API stable?")
	if _, err := run(t, home, "", "post", note, "--as", "fable"); err == nil {
		t.Error("post of an empty text: no error")
	}
	if _, err := run(t, home, "See [the plan](../plans/none.md).", "post", note, "--as", "fable"); err == nil {
		t.Error("post of a dead link: no error")
	}
	wantNoGit(t, marker, tmp)
	if n := versionCount(t, dir); n != 2 {
		t.Errorf("the store holds %d versions, want the draft and one post", n)
	}
}

func TestStorePostKeepsItsTextOutOfTheLog(t *testing.T) {
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "text-token-2291 is fine.")
	// A refused post quotes no part of its text in the log either.
	if _, err := run(t, home, "text-token-2291\n\n## 1 - astra - 2026-12-03 10:00", "post", note, "--as", "fable"); err == nil {
		t.Fatal("post of a heading: no error")
	}
	if _, err := run(t, home, "text-token-2291 [x](../plans/none.md)", "post", note, "--as", "fable"); err == nil {
		t.Fatal("post of a dead link: no error")
	}
	if log := readT(t, filepath.Join(dir, storeLogFile)); strings.Contains(log, "text-token-2291") {
		t.Errorf("the use log of the store holds the text of a post:\n%s", log)
	}
}

func TestTwoStorePostsAtOnceGiveNoConflict(t *testing.T) {
	home, dir, note := postStore(t)
	var once sync.Once
	var wg sync.WaitGroup
	var second string
	var secondErr error
	old := workTreeOpened
	workTreeOpened = func() {
		once.Do(func() {
			wg.Add(1)
			go func() {
				defer wg.Done()
				second, secondErr = run(t, home, "Second.", "post", note, "--as", "astra")
			}()
			time.Sleep(200 * time.Millisecond) // the second post reaches the lock while the first holds its tree
		})
	}
	t.Cleanup(func() { workTreeOpened = old })
	first := storePostT(t, home, note, "fable", "First.")
	wg.Wait()
	if secondErr != nil {
		t.Fatalf("the second post: %v\n%s", secondErr, second)
	}
	if first != "Posted 1 to notes/talk.md.\n" || second != "Posted 2 to notes/talk.md.\n" {
		t.Errorf("the posts print %q and %q, want the numbers 1 and 2", first, second)
	}
	if heads := noteHeads(t, dir); len(heads) != 1 {
		t.Errorf("the note has %d heads after two posts at once, want 1", len(heads))
	}
	got := showT(t, note)
	if !strings.Contains(got, "\n## 1 - fable - ") || !strings.Contains(got, "\n## 2 - astra - ") {
		t.Errorf("the note is\n%s\nwant both posts", got)
	}
}

func TestStorePostFailsAfterItsWaitForTheLock(t *testing.T) {
	home, dir, note := postStore(t)
	old := postLockWait
	postLockWait = 50 * time.Millisecond
	t.Cleanup(func() { postLockWait = old })
	unlock, ok, err := lockStoreFile(dir, postLock)
	if err != nil || !ok {
		t.Fatalf("take the lock: %v, %v", ok, err)
	}
	defer unlock()
	before := versionCount(t, dir)
	out, err := run(t, home, "Hello.", "post", note, "--as", "fable")
	if err == nil || !strings.Contains(err.Error(), "another post writes to the store, so post wrote nothing") {
		t.Errorf("post while another holds the lock returns %v, want a refusal that names the other post\n%s", err, out)
	}
	if n := versionCount(t, dir); n != before {
		t.Errorf("a refused post wrote %d versions", n-before)
	}
}

func TestStorePostLogsItsVersion(t *testing.T) {
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?")
	e := lastStoreEvent(t, dir)
	heads := noteHeads(t, dir)
	if e.Command != "post" || !reflect.DeepEqual(e.Paths, []string{note}) || !reflect.DeepEqual(e.Made, []string{heads[0].ID}) {
		t.Errorf("event = %+v, want the path %s and the version %s", e, note, heads[0].ID)
	}
}

func TestStoreOrientLeavesOutPost(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	out, err := run(t, home, "", "orient")
	if err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	header, _, _ := strings.Cut(out, "Follow the voice skill")
	wantStoreCommands(t, header, storeCommandNames)
	if strings.Contains(out, "memcore post") {
		t.Errorf("orient lists post:\n%s", out)
	}
}

func TestStoreHelpListsPost(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	out, err := run(t, home, "", "help")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	if !strings.Contains(out, "  memcore post <note> --as <participant> [--to <participant>] [--re <number>] Appends a post that it reads from standard input to a note, and stores it.\n") {
		t.Errorf("help does not list post:\n%s", out)
	}
}

func TestStoreHelpOfPostNamesNoPush(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	for _, args := range [][]string{{"help", "post"}, {"post", "--help"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !strings.HasPrefix(out, "memcore post <note> --as <participant>") || !strings.Contains(out, "and stores it") {
			t.Errorf("%v prints\n%s\nwant the long help of post for the store", args, out)
		}
		for _, word := range []string{"push", "fold", "commit"} {
			if strings.Contains(strings.ToLower(out), word) {
				t.Errorf("%v names %q:\n%s", args, word, out)
			}
		}
	}
}
