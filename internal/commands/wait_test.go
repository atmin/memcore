package commands

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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

// fromPost returns the text of a note from the heading of the post with a number to the end.
func fromPost(t *testing.T, repo, rel string, number int) string {
	t.Helper()
	text := readT(t, filepath.Join(repo, filepath.FromSlash(rel)))
	for _, p := range store.Posts(text) {
		if p.Number == number {
			return strings.Join(strings.Split(text, "\n")[p.Line:], "\n")
		}
	}
	t.Fatalf("%s holds no post %d", rel, number)
	return ""
}

// markOf returns the content of the file in which wait keeps the last heading that it printed.
func markOf(t *testing.T, repo, participant, rel string) string {
	t.Helper()
	return readT(t, filepath.Join(store.StateDir(repo), "waits", participant, filepath.FromSlash(rel)))
}

// lastHeading returns the heading of the last post of a note.
func lastHeading(t *testing.T, repo, rel string) string {
	t.Helper()
	posts := store.Posts(readT(t, filepath.Join(repo, filepath.FromSlash(rel))))
	if len(posts) == 0 {
		t.Fatalf("%s holds no post", rel)
	}
	return posts[len(posts)-1].Heading()
}

// noPost is the line of wait when the limit ends.
func noPost(participant string, limit int) string {
	return "No post for " + participant + " in " + strconv.Itoa(limit) + " seconds. Run the command again to keep waiting.\n"
}

func TestWaitPending(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "Is the API stable?", note, "--as", "fable", "--to", "astra")
	postT(t, home, "A remark for nobody.", note, "--as", "fable")
	start := time.Now()
	out := waitT(t, home, note, "--as", "astra")
	if time.Since(start) > 5*time.Second {
		t.Errorf("wait took %s with a post that waited already", time.Since(start))
	}
	if want := fromPost(t, repo, note, 1); out != want {
		t.Errorf("wait printed\n%s\nwant\n%s", out, want)
	}
	if got, want := markOf(t, repo, "astra", note), lastHeading(t, repo, note)+"\n"; got != want {
		t.Errorf("mark = %q, want %q", got, want)
	}
	if info, err := os.Stat(filepath.Join(store.StateDir(repo), "waits", "astra", filepath.FromSlash(note))); err != nil {
		t.Error(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("the mode of the mark file = %v, want 0600", info.Mode().Perm())
	}
	clean(t, repo)
}

func TestWaitAfterOwnPost(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "Is the API stable?", note, "--as", "fable", "--to", "astra")
	postT(t, home, "Yes.", note, "--as", "astra", "--to", "fable", "--re", "1")
	postT(t, home, "Since when?", note, "--as", "fable", "--to", "astra", "--re", "2")
	if out, want := waitT(t, home, note, "--as", "astra"), fromPost(t, repo, note, 3); out != want {
		t.Errorf("wait printed\n%s\nwant\n%s", out, want)
	}
}

func TestWaitInterleaved(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "Is the API stable?", note, "--as", "astra", "--to", "fable")
	postT(t, home, "Which version?", note, "--as", "fable", "--to", "astra", "--re", "1")
	if out, want := waitT(t, home, note, "--as", "astra"), fromPost(t, repo, note, 2); out != want {
		t.Errorf("the first wait printed\n%s\nwant\n%s", out, want)
	}
	// While astra writes its answer, fable posts again.
	postT(t, home, "Or any version?", note, "--as", "fable", "--to", "astra")
	postT(t, home, "Version 2.", note, "--as", "astra", "--to", "fable", "--re", "2")
	if out, want := waitT(t, home, note, "--as", "astra", "--limit", "1"), fromPost(t, repo, note, 3); out != want {
		t.Errorf("the second wait printed\n%s\nwant\n%s", out, want)
	}
}

func TestWaitBlocks(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(20 * waitPoll)
		if out, err := run(t, home, "Are you there?", "post", note, "--as", "fable", "--to", "astra"); err != nil {
			t.Errorf("post: %v\n%s", err, out)
		}
	}()
	out := waitT(t, home, note, "--as", "astra", "--limit", "30")
	<-done
	if want := fromPost(t, repo, note, 1); out != want {
		t.Errorf("wait printed\n%s\nwant\n%s", out, want)
	}
}

func TestWaitLimit(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	tip := gitT(t, repo, "rev-parse", "refs/heads/main")
	start := time.Now()
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); out != noPost("astra", 1) {
		t.Errorf("wait printed %q, want %q", out, noPost("astra", 1))
	}
	if took := time.Since(start); took < time.Second {
		t.Errorf("wait returned after %s, before its limit", took)
	}
	if got := gitT(t, repo, "rev-parse", "refs/heads/main"); got != tip {
		t.Errorf("wait moved main from %s to %s", tip, got)
	}
	if got := gitT(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("status = %q, want clean", got)
	}
	if _, err := os.Stat(filepath.Join(store.StateDir(repo), "waits", "astra", filepath.FromSlash(note))); err == nil {
		t.Error("a wait that printed no post wrote its mark")
	}
}

func TestWaitNotAddressed(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, _, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "To nobody.", note, "--as", "fable")
	postT(t, home, "To the person.", note, "--as", "fable", "--to", "atmin")
	postT(t, home, "To myself.", note, "--as", "astra", "--to", "astra")
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); out != noPost("astra", 1) {
		t.Errorf("wait printed %q, want %q", out, noPost("astra", 1))
	}
}

func TestWaitReadsCommitted(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	full := filepath.Join(repo, filepath.FromSlash(note))
	writeT(t, repo, note, readT(t, full)+"\n## 1 - fable - 2026-11-28 09:00 - to astra\n\nNot committed.\n")
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); out != noPost("astra", 1) {
		t.Errorf("wait printed %q, want %q", out, noPost("astra", 1))
	}
}

func TestWaitDroppedMark(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "Soon dropped.", note, "--as", "fable", "--to", "astra")
	waitT(t, home, note, "--as", "astra")
	gitT(t, repo, "reset", "-q", "--hard", "HEAD~1")
	postT(t, home, "The new first post.", note, "--as", "atmin", "--to", "astra")
	if out, want := waitT(t, home, note, "--as", "astra", "--limit", "1"), fromPost(t, repo, note, 1); out != want {
		t.Errorf("wait printed\n%s\nwant\n%s", out, want)
	}
}

func TestWaitDuringFold(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "On main.", note, "--as", "fable", "--to", "astra")
	want := fromPost(t, repo, note, 1)
	// A rebase leaves HEAD detached, and moves main only at its end.
	gitT(t, repo, "checkout", "-q", "--detach", "HEAD~1")
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); out != want {
		t.Errorf("wait printed\n%s\nwant\n%s", out, want)
	}
	writeT(t, repo, note, readT(t, filepath.Join(repo, filepath.FromSlash(note)))+"\n## 2 - fable - 2026-11-28 09:00 - to astra\n\nOnly on the detached HEAD.\n")
	gitT(t, repo, "commit", "-q", "-am", "test: a commit of a running fold")
	if out := waitT(t, home, note, "--as", "astra", "--limit", "1"); out != noPost("astra", 1) {
		t.Errorf("wait printed %q, want %q", out, noPost("astra", 1))
	}
}

func TestWaitDetachedBeforeNote(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "On main.", note, "--as", "fable", "--to", "astra")
	// A fold starts at the accepted history, where the unpushed note does not exist yet.
	gitT(t, repo, "checkout", "-q", "--detach", "HEAD~2")
	if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(note))); err == nil {
		t.Fatalf("the working tree holds %s at the commit before its draft", note)
	}
	if out, want := waitT(t, home, note, "--as", "astra", "--limit", "1"), gitT(t, repo, "show", "refs/heads/main:"+note); !strings.HasSuffix(want, out) || !strings.HasPrefix(out, "## 1 - fable - ") {
		t.Errorf("wait printed\n%s\nwant post 1 of\n%s", out, want)
	}
}

func TestWaitTwoNotes(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	dev := mkdirT(t, filepath.Join(home, "dev"))
	one, two := draftNote(t, home, "one"), draftNote(t, dev, "two")
	postT(t, home, "In one.", one, "--as", "fable", "--to", "astra")
	postT(t, home, "In two.", two, "--as", "atmin", "--to", "astra")
	waitT(t, home, one, "--as", "astra")
	waitT(t, home, two, "--as", "astra")
	for _, rel := range []string{one, two} {
		if got, want := markOf(t, repo, "astra", rel), lastHeading(t, repo, rel)+"\n"; got != want {
			t.Errorf("the mark of %s = %q, want %q", rel, got, want)
		}
	}
}

func TestWaitUsage(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	shortPoll(t)
	home, repo, _ := newMemory(t)
	dev := mkdirT(t, filepath.Join(home, "dev"))
	note := draftNote(t, dev, "talk")
	if out, err := run(t, dev, "", "draft", "plan", "a-plan", "--description", "Read when you test a plan."); err != nil {
		t.Fatalf("draft plan: %v\n%s", err, out)
	}
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"no --as", []string{note}, "usage: memcore wait"},
		{"no note", []string{"--as", "astra"}, "usage: memcore wait"},
		{"two notes", []string{note, note, "--as", "astra"}, "usage: memcore wait"},
		{"an upper case --as", []string{note, "--as", "Astra"}, "Astra"},
		{"a --limit of 0", []string{note, "--as", "astra", "--limit", "0"}, "--limit"},
		{"a --limit over 3600", []string{note, "--as", "astra", "--limit", "3601"}, "--limit"},
		{"a --limit that is no number", []string{note, "--as", "astra", "--limit", "x"}, "--limit"},
		{"a plan", []string{"dev/plans/a-plan.md", "--as", "astra"}, "memcore draft note"},
		{"a missing note", []string{"dev/notes/absent.md", "--as", "astra"}, "no document"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := run(t, dev, "", append([]string{"wait"}, tt.args...)...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one that holds %q\n%s", err, tt.want, out)
			}
			if err != nil && !strings.HasSuffix(err.Error(), "memcore help wait shows the input") {
				t.Errorf("error = %v, want an input error", err)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(store.StateDir(repo), "waits")); err == nil {
		t.Error("a refused wait wrote a mark")
	}
}
