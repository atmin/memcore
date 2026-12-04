package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// exclude makes git ignore the patterns in the memory repo alone, through .git/info/exclude.
func exclude(t *testing.T, repo string, patterns ...string) {
	t.Helper()
	writeT(t, repo, ".git/info/exclude", strings.Join(patterns, "\n")+"\n")
}

// survives fails the test unless the file still holds its content.
func survives(t *testing.T, repo, rel, content string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(rel)))
	if err != nil || string(b) != content {
		t.Errorf("the ignored file %s holds %q, %v; want %q", rel, b, err, content)
	}
}

// gone fails the test when the path exists.
func gone(t *testing.T, repo, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(rel))); err == nil {
		t.Errorf("%s is still there", rel)
	}
}
