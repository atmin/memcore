package commands

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// shortPoll shortens the pause of wait for one test.
func shortPoll(t *testing.T) {
	t.Helper()
	was := waitPoll
	waitPoll = 10 * time.Millisecond
	t.Cleanup(func() { waitPoll = was })
}

// waitT runs wait, and fails the test on an error.
func waitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := run(t, dir, "", append([]string{"wait"}, args...)...)
	if err != nil {
		t.Fatalf("wait %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// storeFromPost returns the text of the note at rel of the store from the heading of the post with a number to the
// end, as show prints it.
func storeFromPost(t *testing.T, rel string, number int) string {
	t.Helper()
	text := showT(t, rel)
	for _, p := range store.Posts(text) {
		if p.Number == number {
			return strings.Join(strings.Split(text, "\n")[p.Line:], "\n")
		}
	}
	t.Fatalf("%s holds no post %d", rel, number)
	return ""
}

// storeMark returns the content of the file in which wait keeps the last heading that it printed, in the folder of
// the store dir.
func storeMark(t *testing.T, dir, participant, rel string) string {
	t.Helper()
	return readT(t, filepath.Join(dir, "waits", participant, filepath.FromSlash(rel)))
}

func TestStoreWaitPrintsAnUnreadPost(t *testing.T) {
	shortPoll(t)
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra")
	out := waitT(t, home, note, "--as", "astra")
	if want := storeFromPost(t, note, 1); out != want {
		t.Errorf("wait prints\n%q\nwant\n%q", out, want)
	}
	if mark := storeMark(t, dir, "astra", note); !strings.HasPrefix(mark, "## 1 - fable - ") {
		t.Errorf("the mark is %q, want the heading of post 1", mark)
	}
}

func TestStoreWaitBlocksUntilAPost(t *testing.T) {
	shortPoll(t)
	home, _, note := postStore(t)
	done := make(chan error, 1)
	go func() {
		time.Sleep(20 * waitPoll)
		_, err := run(t, home, "Is the API stable?", "post", note, "--as", "fable", "--to", "astra")
		done <- err
	}()
	out := waitT(t, home, note, "--as", "astra", "--limit", "30")
	if err := <-done; err != nil {
		t.Fatalf("post: %v", err)
	}
	if want := storeFromPost(t, note, 1); out != want {
		t.Errorf("wait prints\n%q\nwant the post that came while it waited\n%q", out, want)
	}
}

func TestStoreWaitEndsAtItsLimit(t *testing.T) {
	shortPoll(t)
	home, _, note := postStore(t)
	start := time.Now()
	out := waitT(t, home, note, "--as", "astra", "--limit", "1")
	if out != "No post for astra in 1 seconds. Run the command again to keep waiting.\n" {
		t.Errorf("wait prints %q, want the line of its limit", out)
	}
	if d := time.Since(start); d < time.Second {
		t.Errorf("wait returned after %v, before its limit", d)
	}
}

func TestStoreWaitSkipsAPostThatDoesNotAddressIt(t *testing.T) {
	shortPoll(t)
	home, _, note := postStore(t)
	storePostT(t, home, note, "fable", "A note to orbit.", "--to", "orbit")
	storePostT(t, home, note, "fable", "A note to nobody.")
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); !strings.HasPrefix(out, "No post for astra") {
		t.Errorf("wait prints %q, want no post", out)
	}
	storePostT(t, home, note, "fable", "Now astra.", "--to", "astra")
	// Every post since the last post of astra is unread, so wait prints all three.
	if out, want := waitT(t, home, note, "--as", "astra"), storeFromPost(t, note, 1); out != want {
		t.Errorf("wait prints\n%q\nwant\n%q", out, want)
	}
}

func TestStoreWaitAfterItsOwnPost(t *testing.T) {
	shortPoll(t)
	home, _, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra")
	storePostT(t, home, note, "astra", "Yes.", "--to", "fable")
	// The post of fable comes before the last post of astra, so it is read.
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); !strings.HasPrefix(out, "No post for astra") {
		t.Errorf("wait after its own post prints %q, want no post", out)
	}
	if out, want := waitT(t, home, note, "--as", "fable"), storeFromPost(t, note, 2); out != want {
		t.Errorf("wait of fable prints\n%q\nwant\n%q", out, want)
	}
}

func TestStoreWaitKeepsOneMarkForEachNote(t *testing.T) {
	shortPoll(t)
	home, dir, note := postStore(t)
	if out, err := run(t, home, "", "draft", "note", "other", "--description", "Read when you talk about another API."); err != nil {
		t.Fatalf("draft note: %v\n%s", err, out)
	}
	storePostT(t, home, note, "fable", "First.", "--to", "astra")
	storePostT(t, home, "notes/other.md", "fable", "Other.", "--to", "astra", "--to", "orbit")
	waitT(t, home, note, "--as", "astra")
	waitT(t, home, "notes/other.md", "--as", "astra")
	if a, b := storeMark(t, dir, "astra", note), storeMark(t, dir, "astra", "notes/other.md"); !strings.HasSuffix(a, " - to astra\n") || !strings.HasSuffix(b, " - to astra, orbit\n") {
		t.Errorf("the marks are %q and %q, want one heading for each note", a, b)
	}
	// A second wait on the first note finds no unread post.
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); !strings.HasPrefix(out, "No post for astra") {
		t.Errorf("a second wait prints %q, want no post", out)
	}
}

func TestStoreWaitKeepsItsMarkInTheStoreFolder(t *testing.T) {
	shortPoll(t)
	home := newHome(t)
	dir := storeEnv(t)
	if out, err := run(t, home, "", "draft", "note", "talk", "--description", "Read when you talk about the API."); err != nil {
		t.Fatalf("draft note: %v\n%s", err, out)
	}
	storePostT(t, home, "notes/talk.md", "fable", "Is the API stable?", "--to", "astra")
	waitT(t, home, "notes/talk.md", "--as", "astra")
	p := filepath.Join(dir, "waits", "astra", "notes", "talk.md")
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("the store folder holds no mark: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the mark has the mode %o, want 600", info.Mode().Perm())
	}
}

func TestStoreWaitWritesNoVersion(t *testing.T) {
	shortPoll(t)
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra")
	before := versionCount(t, dir)
	waitT(t, home, note, "--as", "astra")
	waitT(t, home, note, "--as", "astra", "--limit", "1")
	if n := versionCount(t, dir); n != before {
		t.Errorf("wait wrote %d versions", n-before)
	}
}

func TestStoreWaitRefusesANoteInConflict(t *testing.T) {
	shortPoll(t)
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra")
	s := openStoreT(t, dir)
	v := headT(t, s, "", "note", "talk")
	b, err := s.Body(v.Body)
	if err != nil {
		t.Fatal(err)
	}
	writeVersionT(t, s, nextChange(v, string(b)+"\nOne.\n"))
	writeVersionT(t, s, nextChange(v, string(b)+"\nTwo.\n"))
	s.Close()
	out, err := run(t, home, "", "wait", note, "--as", "astra", "--limit", "1")
	if err == nil || !strings.Contains(err.Error(), "notes/talk.md is in conflict") || !strings.Contains(err.Error(), "2 heads") || !strings.Contains(err.Error(), "memcore revise") {
		t.Errorf("wait on a note in conflict returns %v, want the error of the conflict\n%s", err, out)
	}
}

func TestStoreWaitOfANoteInAConflictOfPaths(t *testing.T) {
	shortPoll(t)
	home, dir, note := postStore(t)
	s := openStoreT(t, dir)
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "note", Name: "talk", Body: []byte("---\ndescription: Read when you talk.\n---\n\n# Talk\n")})
	s.Close()
	out, err := run(t, home, "", "wait", note, "--as", "astra", "--limit", "1")
	if err == nil || !strings.Contains(err.Error(), "a conflict of paths") || strings.Contains(err.Error(), "memcore revise") {
		t.Errorf("wait on a note in a conflict of paths returns %v, want the error of the conflict without revise\n%s", err, out)
	}
}

func TestStoreWaitOfAPurgedNote(t *testing.T) {
	shortPoll(t)
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra")
	s := openStoreT(t, dir)
	if err := s.Purge(headT(t, s, "", "note", "talk").Body, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	s.Close()
	out, err := run(t, home, "", "wait", note, "--as", "astra", "--limit", "1")
	if err == nil || !strings.Contains(err.Error(), "the body of notes/talk.md is purged") {
		t.Errorf("wait on a purged note returns %v, want an error that says so\n%s", err, out)
	}
}

func TestStoreWaitOfAMissingNote(t *testing.T) {
	shortPoll(t)
	home, dir, _ := postStore(t)
	for _, c := range []struct{ arg, want string }{
		{"notes/none.md", "no document at notes/none.md in the store"},
		{"memories/fact.md", "memories/fact.md is no note"},
		{"../x.md", "is not a path in the store"},
	} {
		out, err := run(t, home, "", "wait", c.arg, "--as", "astra", "--limit", "1")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("wait %s returns %v, want an error with %q\n%s", c.arg, err, c.want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "waits")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused wait wrote a mark, or the check failed: %v", err)
	}
}

func TestStoreWaitRunsNoGit(t *testing.T) {
	shortPoll(t)
	home, _, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra")
	marker := markerGit(t)
	tmp := emptyTmp(t)
	waitT(t, home, note, "--as", "astra")
	waitT(t, home, note, "--as", "astra", "--limit", "1")
	if _, err := run(t, home, "", "wait", "notes/none.md", "--as", "astra"); err == nil {
		t.Error("wait on a missing note: no error")
	}
	wantNoGit(t, marker, tmp)
}

func TestStoreWaitLogsItsNote(t *testing.T) {
	shortPoll(t)
	home, dir, note := postStore(t)
	storePostT(t, home, note, "fable", "Is the API stable?", "--to", "astra")
	waitT(t, home, note, "--as", "astra")
	if e := lastStoreEvent(t, dir); e.Command != "wait" || !reflect.DeepEqual(e.Paths, []string{note}) || e.Made != nil {
		t.Errorf("event = %+v, want the path %s and no version", e, note)
	}
}

func TestStoreHelpListsWait(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	out, err := run(t, home, "", "help")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	if !strings.Contains(out, "  memcore wait <note> --as <participant> [--limit <seconds>] Blocks until a post of a note addresses the participant, then prints each unread post.\n") {
		t.Errorf("help does not list wait:\n%s", out)
	}
	wantStoreCommands(t, out, storeHelpNames)
	if len(storeHelpNames) != 24 {
		t.Errorf("help lists %d commands, want 24", len(storeHelpNames))
	}
	orient, err := run(t, home, "", "orient")
	if err != nil {
		t.Fatalf("orient: %v\n%s", err, orient)
	}
	if strings.Contains(orient, "memcore wait") {
		t.Errorf("orient lists wait:\n%s", orient)
	}
}

func TestStoreHelpOfWaitNamesNoCommit(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	for _, args := range [][]string{{"help", "wait"}, {"wait", "--help"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !strings.HasPrefix(out, "memcore wait <note> --as <participant> [--limit <seconds>]") || !strings.Contains(out, "head of the note in the store") {
			t.Errorf("%v prints\n%s\nwant the long help of wait for the store", args, out)
		}
		for _, word := range []string{"commit", "main"} {
			if strings.Contains(strings.ToLower(out), word) {
				t.Errorf("%v names %q:\n%s", args, word, out)
			}
		}
	}
}
