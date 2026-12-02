package commands

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestLineChanges(t *testing.T) {
	for _, tt := range []struct {
		name, old, new string
		added, removed int
		diff           string // the unified diff of a.md and b.md
	}{
		{"equal texts", "a\nb\n", "a\nb\n", 0, 0, ""},
		{"two empty texts", "", "", 0, 0, ""},
		{"from nothing", "", "a\nb\n", 2, 0, "--- a.md\n+++ b.md\n@@ -0,0 +1,2 @@\n+a\n+b\n"},
		{"to nothing", "a\n", "", 0, 1, "--- a.md\n+++ b.md\n@@ -1 +0,0 @@\n-a\n"},
		{"one changed line", "a\nb\nc\n", "a\nB\nc\n", 1, 1, "--- a.md\n+++ b.md\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n"},
		{"an added line at the end", "a\n", "a\nb\n", 1, 0, "--- a.md\n+++ b.md\n@@ -1 +1,2 @@\n a\n+b\n"},
		{"a missing final newline", "a\nb", "a\nb\n", 1, 1, "--- a.md\n+++ b.md\n@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n"},
		{
			"two hunks",
			"1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n",
			"0\n1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n",
			1, 1,
			"--- a.md\n+++ b.md\n@@ -1,3 +1,4 @@\n+0\n 1\n 2\n 3\n@@ -9,4 +10,3 @@\n 9\n 10\n 11\n-12\n",
		},
		{
			"changes 6 lines apart in one hunk",
			"1\n2\n3\n4\n5\n6\n7\n8\n",
			"x\n2\n3\n4\n5\n6\n7\ny\n",
			2, 2,
			"--- a.md\n+++ b.md\n@@ -1,8 +1,8 @@\n-1\n+x\n 2\n 3\n 4\n 5\n 6\n 7\n-8\n+y\n",
		},
		{
			"changes 7 lines apart in two hunks",
			"1\n2\n3\n4\n5\n6\n7\n8\n9\n",
			"x\n2\n3\n4\n5\n6\n7\n8\ny\n",
			2, 2,
			"--- a.md\n+++ b.md\n@@ -1,4 +1,4 @@\n-1\n+x\n 2\n 3\n 4\n@@ -6,4 +6,4 @@\n 6\n 7\n 8\n-9\n+y\n",
		},
		{
			"near changes in one hunk",
			"1\n2\n3\n4\n5\n6\n7\n8\n",
			"1\nx\n3\n4\n5\n6\ny\n8\n",
			2, 2,
			"--- a.md\n+++ b.md\n@@ -1,8 +1,8 @@\n 1\n-2\n+x\n 3\n 4\n 5\n 6\n-7\n+y\n 8\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, b := splitLines(tt.old), splitLines(tt.new)
			added, removed := countChanges(lineChanges(a, b))
			if added != tt.added || removed != tt.removed {
				t.Errorf("the change adds %d lines and removes %d, want %d and %d", added, removed, tt.added, tt.removed)
			}
			if got := unified("a.md", "b.md", a, b); got != tt.diff {
				t.Errorf("the diff is\n%s\nwant\n%s", got, tt.diff)
			}
		})
	}
}

func TestLineChangesKeepEveryLine(t *testing.T) {
	old := strings.Repeat("a\nb\nc\n", 50)
	new := strings.ReplaceAll(old, "b\n", "x\nb\n")
	ops := lineChanges(splitLines(old), splitLines(new))
	var a, b strings.Builder
	for _, op := range ops {
		if op.kind != '+' {
			a.WriteString(op.text)
		}
		if op.kind != '-' {
			b.WriteString(op.text)
		}
	}
	if a.String() != old || b.String() != new {
		t.Errorf("the line changes do not give back both texts")
	}
	if added, removed := countChanges(ops); added != 50 || removed != 0 {
		t.Errorf("the change adds %d lines and removes %d, want 50 and 0", added, removed)
	}
}

func TestLineChangesOfLargeTexts(t *testing.T) {
	numbered := func(prefix string, n int) []string {
		lines := make([]string, n)
		for i := range lines {
			lines[i] = prefix + strconv.Itoa(i) + "\n"
		}
		return lines
	}
	for _, tt := range []struct {
		name           string
		a, b           []string
		added, removed int
	}{
		{"a first version of 20,000 lines", nil, numbered("a", 20000), 20000, 0},
		{"a forget of 20,000 lines", numbered("a", 20000), nil, 0, 20000},
		{"20,000 lines that all change", numbered("a", 20000), numbered("b", 20000), 20000, 20000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)

			ops := lineChanges(tt.a, tt.b)

			runtime.ReadMemStats(&after)
			if added, removed := countChanges(ops); added != tt.added || removed != tt.removed {
				t.Errorf("the change adds %d lines and removes %d, want %d and %d", added, removed, tt.added, tt.removed)
			}
			var a, b []string
			for _, op := range ops {
				if op.kind != '+' {
					a = append(a, op.text)
				}
				if op.kind != '-' {
					b = append(b, op.text)
				}
			}
			if strings.Join(a, "") != strings.Join(tt.a, "") || strings.Join(b, "") != strings.Join(tt.b, "") {
				t.Errorf("the line changes do not give back both texts")
			}
			if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 256 {
				t.Errorf("the line changes allocate %d MB, want 256 MB or less", mb)
			}
		})
	}
}
