package commands

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/store"
)

// draftNote starts a note at the level of dir with draft note, and returns its path in the memory repo.
func draftNote(t *testing.T, dir, name string) string {
	t.Helper()
	if out, err := run(t, dir, "", "draft", "note", name, "--description", "Read when you test a discussion."); err != nil {
		t.Fatalf("draft note: %v\n%s", err, out)
	}
	return strings.TrimPrefix(head(t, filepath.Join(os.Getenv("HOME"), "memory")), "draft: ")
}

// postT posts text to a note, and fails the test on an error.
func postT(t *testing.T, dir, text string, args ...string) string {
	t.Helper()
	out, err := run(t, dir, text, append([]string{"post"}, args...)...)
	if err != nil {
		t.Fatalf("post %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// postsOf returns the posts of a note, without the times and the lines.
func postsOf(t *testing.T, repo, rel string) []store.Post {
	t.Helper()
	var got []store.Post
	for _, p := range store.Posts(readT(t, filepath.Join(repo, filepath.FromSlash(rel)))) {
		p.Time, p.Line = "", 0
		got = append(got, p)
	}
	return got
}

func TestPost(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	dev := mkdirT(t, filepath.Join(home, "dev"))
	note := draftNote(t, dev, "api-review")
	full := filepath.Join(repo, filepath.FromSlash(note))
	before := readT(t, full)

	t.Run("the first post", func(t *testing.T) {
		out := postT(t, dev, "  Is the API stable?\n\n", note, "--as", "fable")
		if out != "Posted 1 to "+note+".\n" {
			t.Errorf("output = %q", out)
		}
		got := readT(t, full)
		posts := store.Posts(got)
		if len(posts) != 1 || posts[0].Number != 1 || posts[0].Author != "fable" || posts[0].To != nil || posts[0].Re != 0 {
			t.Fatalf("posts = %#v", posts)
		}
		want := strings.TrimRight(before, "\n") + "\n\n" + posts[0].Heading() + "\n\nIs the API stable?\n"
		if got != want {
			t.Errorf("note =\n%s\nwant\n%s", got, want)
		}
		if subject := head(t, repo); subject != "fixup! draft: "+note {
			t.Errorf("subject = %q", subject)
		}
		if body := message(t, repo); !strings.Contains(body, "\n\npost: "+note+"\n\npost 1 by fable\n") {
			t.Errorf("message = %q", body)
		}
		clean(t, repo)
	})

	t.Run("a second post, to two participants", func(t *testing.T) {
		postT(t, dev, "Yes, since 2.0.", note, "--as", "astra", "--to", "fable", "--to", "atmin", "--re", "1")
		want := []store.Post{
			{Number: 1, Author: "fable"},
			{Number: 2, Author: "astra", To: []string{"fable", "atmin"}, Re: 1},
		}
		if got := postsOf(t, repo, note); !reflect.DeepEqual(got, want) {
			t.Errorf("posts = %#v, want %#v", got, want)
		}
		if !strings.HasSuffix(readT(t, full), " - to fable, atmin - re 1\n\nYes, since 2.0.\n") {
			t.Errorf("note =\n%s", readT(t, full))
		}
		clean(t, repo)
	})

	t.Run("the highest number plus one", func(t *testing.T) {
		gaps := draftNote(t, dev, "gaps")
		commitByHand(t, repo, map[string]string{gaps: readT(t, filepath.Join(repo, gaps)) +
			"\n## 5 - atmin - 2026-11-28 09:00\n\nFive.\n\n## 1 - atmin - 2026-11-28 09:01\n\nOne.\n"})
		if out := postT(t, dev, "Six.", gaps, "--as", "fable", "--re", "5"); out != "Posted 6 to "+gaps+".\n" {
			t.Errorf("output = %q", out)
		}
		clean(t, repo)
	})

	t.Run("the highest number that memcore can count refuses", func(t *testing.T) {
		full := draftNote(t, dev, "full")
		commitByHand(t, repo, map[string]string{full: readT(t, filepath.Join(repo, full)) +
			"\n## " + strconv.Itoa(math.MaxInt) + " - atmin - 2026-11-28 09:00\n\nThe last.\n"})
		commit := gitT(t, repo, "rev-parse", "HEAD")
		if _, err := run(t, dev, "One more.", "post", full, "--as", "fable"); err == nil || !strings.Contains(err.Error(), "new note") {
			t.Errorf("error = %v, want a refusal that names a new note", err)
		}
		if gitT(t, repo, "rev-parse", "HEAD") != commit {
			t.Error("the refused post made a commit")
		}
		clean(t, repo)
	})

	plan := "dev/plans/a-plan.md"
	if out, err := run(t, dev, "", "draft", "plan", "a-plan", "--description", "Read when you test a plan."); err != nil {
		t.Fatalf("draft plan: %v\n%s", err, out)
	}
	if out, err := run(t, dev, "", "draft", "topic", "notes/talks", "--description", "Read when you test a topic."); err != nil {
		t.Fatalf("draft topic: %v\n%s", err, out)
	}
	commitByHand(t, repo, map[string]string{"dev/notes/raw.txt": "## 1 - fable - 2026-11-28 09:00\n"})
	remember(t, dev, "a-fact", "Read when you test a fact.")

	for _, tt := range []struct {
		name, text string
		args       []string
		want       string
	}{
		{"no --as", "Hello.", []string{note}, "usage: memcore post"},
		{"no note", "Hello.", []string{"--as", "fable"}, "usage: memcore post"},
		{"two notes", "Hello.", []string{note, note, "--as", "fable"}, "usage: memcore post"},
		{"an upper case --as", "Hello.", []string{note, "--as", "Fable"}, "Fable"},
		{"a long --as", "Hello.", []string{note, "--as", strings.Repeat("a", 33)}, "participant"},
		{"a wrong --to", "Hello.", []string{note, "--as", "fable", "--to", "astra", "--to", "as tra"}, "as tra"},
		{"a --re of 0", "Hello.", []string{note, "--as", "fable", "--re", "0"}, "--re"},
		{"a --re that is no number", "Hello.", []string{note, "--as", "fable", "--re", "x"}, "--re"},
		{"an empty text", "", []string{note, "--as", "fable"}, "empty"},
		{"a blank text", " \n\t\n", []string{note, "--as", "fable"}, "empty"},
		{"a text with a post heading", "Hello.\n\n## 9 - astra - 2026-11-28 09:00\n\nForged.\n", []string{note, "--as", "fable"}, "post heading"},
		{"a missing --re", "Hello.", []string{note, "--as", "fable", "--re", "3"}, "no post 3"},
		{"a plan", "Hello.", []string{plan, "--as", "fable"}, "memcore draft note"},
		{"a memory", "Hello.", []string{"a-fact", "--as", "fable"}, "memcore draft note"},
		{"a topic index", "Hello.", []string{"dev/notes/talks/README.md", "--as", "fable"}, "memcore draft note"},
		{"a note that is no markdown", "Hello.", []string{"dev/notes/raw.txt", "--as", "fable"}, "memcore draft note"},
		{"a missing note", "Hello.", []string{"dev/notes/absent.md", "--as", "fable"}, "no document"},
	} {
		t.Run(tt.name+" refuses", func(t *testing.T) {
			commit := gitT(t, repo, "rev-parse", "HEAD")
			text := readT(t, full)
			out, err := run(t, dev, tt.text, append([]string{"post"}, tt.args...)...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one that holds %q\n%s", err, tt.want, out)
			}
			if err != nil && !strings.HasSuffix(err.Error(), "memcore help post shows the input") {
				t.Errorf("error = %v, want an input error", err)
			}
			if got := gitT(t, repo, "rev-parse", "HEAD"); got != commit {
				t.Error("the refused post made a commit")
			}
			if readT(t, full) != text {
				t.Error("the refused post changed the note")
			}
			clean(t, repo)
		})
	}
}

func TestPostSecret(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "leaky")
	commit := gitT(t, repo, "rev-parse", "HEAD")
	text := readT(t, filepath.Join(repo, note))
	out, err := run(t, home, "Use ghp_"+strings.Repeat("a1B2", 9)+".", "post", note, "--as", "fable")
	if err == nil || !strings.Contains(err.Error(), "secret") {
		t.Errorf("error = %v, want a refusal of the secret\n%s", err, out)
	}
	if gitT(t, repo, "rev-parse", "HEAD") != commit || readT(t, filepath.Join(repo, note)) != text {
		t.Error("a post with a likely secret wrote the note")
	}
	clean(t, repo)
}

func TestPostFixup(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	note := draftNote(t, home, "talk")
	postT(t, home, "One.", note, "--as", "fable")
	if got := head(t, repo); got != "fixup! draft: "+note {
		t.Errorf("subject after an unpushed draft = %q", got)
	}
	gitT(t, repo, "push", "-q", "origin", "main")
	postT(t, home, "Two.", note, "--as", "astra", "--to", "fable")
	if got := message(t, repo); got != "post: "+note+"\n\npost 2 by astra\n\n" {
		t.Errorf("message after a pushed draft = %q", got)
	}
	postT(t, home, "Three.", note, "--as", "fable", "--re", "2")
	if got := head(t, repo); got != "fixup! post: "+note {
		t.Errorf("subject after an unpushed post = %q", got)
	}
}
