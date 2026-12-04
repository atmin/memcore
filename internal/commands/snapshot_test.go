package commands

import (
	"encoding/json"
	"testing"

	"github.com/atmin/memcore/internal/store"
)

// said returns a line of a Claude Code transcript in which the person says text, in dir.
func said(session, dir, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "user", "timestamp": "2026-11-04T10:00:00Z", "sessionId": session, "cwd": dir,
		"message": map[string]any{"role": "user", "content": text},
	})
	return string(b) + "\n"
}

// branchFile returns a file of the transcripts branch, or "" when the branch lacks it.
func branchFile(t *testing.T, repo, path string) string {
	t.Helper()
	out, err := store.Git(repo, "show", "transcripts:"+path)
	if err != nil {
		return ""
	}
	return out
}

// gitStdinT runs git in dir with stdin, and fails the test on an error.
func gitStdinT(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	out, err := store.GitStdin(dir, stdin, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
