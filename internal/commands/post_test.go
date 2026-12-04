package commands

import (
	"os"
	"path/filepath"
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
