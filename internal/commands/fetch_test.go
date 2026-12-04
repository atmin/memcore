package commands

import (
	"path/filepath"
	"testing"

	"github.com/atmin/memcore/internal/store"
)

// secondClone clones the remote into a new directory, as another machine would.
func secondClone(t *testing.T, remote string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "memory")
	gitT(t, t.TempDir(), "clone", "-q", remote, other)
	return other
}

// topicByHand writes a file into a topic folder of repo, writes the indexes on its path, and commits.
func topicByHand(t *testing.T, repo, file, content, message string) {
	t.Helper()
	writeT(t, repo, file, content)
	if err := store.WriteTopicIndex(repo, "dev/memories/t"); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"dev", ""} {
		if err := store.WriteIndex(repo, l); err != nil {
			t.Fatal(err)
		}
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", message)
}
