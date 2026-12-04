package commands

import (
	"fmt"
	"strings"
	"testing"
)

func memoryText(name, description, body string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: %q\ntype: feedback\nsessions: []\n---\n\n%s\n", name, description, body)
}

// head returns the subject of the last commit.
func head(t *testing.T, repo string) string {
	t.Helper()
	return strings.TrimSpace(gitT(t, repo, "log", "-1", "--format=%s"))
}

func clean(t *testing.T, repo string) {
	t.Helper()
	if got := strings.TrimSpace(gitT(t, repo, "status", "--porcelain")); got != "" {
		t.Errorf("status = %q, want clean", got)
	}
}

func TestBudgetWarning(t *testing.T) {
	tests := []struct {
		level string
		n     int
		want  string
	}{
		{"", 40, ""},
		{"dev/app", 40, ""},
		{"", 41, "warning: ~ has 41 lines in orient, over the budget of 40: merge or move memories to fit"},
		{"dev/app", 41, "warning: ~/dev/app has 41 lines in orient, over the budget of 40: merge or move memories to fit"},
	}
	for _, tt := range tests {
		if got := budgetWarning(tt.level, tt.n); got != tt.want {
			t.Errorf("budgetWarning(%q, %d) = %q, want %q", tt.level, tt.n, got, tt.want)
		}
	}
}
