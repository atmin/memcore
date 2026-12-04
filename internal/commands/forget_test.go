package commands

import (
	"fmt"
	"testing"
)

// commitByHand writes files into the repo and commits them, as the person would.
func commitByHand(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		writeT(t, repo, p, content)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "test: files by hand")
}

// topicReadme returns the index of a topic folder as a person starts it: a frontmatter, and no body.
func topicReadme(name, description string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: %q\n---\n", name, description)
}
