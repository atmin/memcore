package commands

import (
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
