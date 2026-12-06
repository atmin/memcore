package commands

import (
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
)

// historyT runs history with the switch of the SQLite store, and fails the test on an error.
func historyT(t *testing.T, args ...string) string {
	t.Helper()
	out, err := run(t, t.TempDir(), "", append([]string{"history"}, args...)...)
	if err != nil {
		t.Fatalf("history %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// historyLines returns the lines of a print of history, and fails the test unless it holds n.
func historyLines(t *testing.T, out string, n int) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != n {
		t.Fatalf("history prints %d lines, want %d:\n%s", len(lines), n, out)
	}
	return lines
}

func TestHistoryNamesEachKindOfChange(t *testing.T) {
	s := openStoreT(t, storeEnv(t))
	script := "#!/bin/sh\n# Run when you start.\n"
	first := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "start", Body: []byte(script), Reason: "a start", Session: "claude:1"})
	edit := writeVersionT(t, s, sqlstore.Change{Parents: []string{first.ID}, Kind: "script", Name: "start", Body: []byte(script + "echo one\necho two\n")})
	move := writeVersionT(t, s, sqlstore.Change{Parents: []string{edit.ID}, Kind: "script", Name: "run", Body: []byte(script + "echo one\necho two\n")})
	flag := writeVersionT(t, s, sqlstore.Change{Parents: []string{move.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(script + "echo one\necho two\n")})
	gone := writeVersionT(t, s, sqlstore.Change{Parents: []string{flag.ID}, Kind: "script", Name: "run", Forgotten: true, Reason: "not needed"})
	back := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "run", Exec: true, Body: []byte(script + "echo three\n")})
	if back.Doc != first.Doc {
		t.Fatalf("the return wrote the document %s, want %s", back.Doc, first.Doc)
	}
	left := writeVersionT(t, s, sqlstore.Change{Parents: []string{back.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(script + "echo left\n")})
	right := writeVersionT(t, s, sqlstore.Change{Parents: []string{back.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(script + "echo right\n")})
	// The store sorts the parents of a version, so the first parent of the merge is the one with the smaller id.
	// The merge keeps its text, and so changes no line.
	kept := "echo left\n"
	if right.ID < left.ID {
		kept = "echo right\n"
	}
	merge := writeVersionT(t, s, sqlstore.Change{Parents: []string{left.ID, right.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(script + kept)})
	if merge.Parents[0] != min(left.ID, right.ID) {
		t.Fatalf("the merge has the parents %v, want them sorted", merge.Parents)
	}

	lines := historyLines(t, historyT(t, "bin/run"), 9)

	for _, tt := range []struct {
		v    sqlstore.Version
		want []string
	}{
		{merge, []string{"a merge of 2 parents", "no change of the text"}},
		{first, []string{"the first version", `for the reason "a start"`, "in the session claude:1"}},
		{edit, []string{"2 lines added and 0 removed"}},
		{move, []string{"a move from bin/start to bin/run"}},
		{flag, []string{"the executable flag set"}},
		{gone, []string{"a forget", `for the reason "not needed"`}},
		{back, []string{"a return", "3 lines added and 0 removed"}},
		{left, []string{"1 line added and 1 removed"}},
		{right, []string{"1 line added and 1 removed"}},
	} {
		i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, tt.v.ID[:12]+" ") })
		if i < 0 {
			t.Errorf("history has no line for %s:\n%s", tt.v.ID[:12], strings.Join(lines, "\n"))
			continue
		}
		l := lines[i]
		for _, w := range append(tt.want, versionTime(tt.v.Time), "on the machine "+tt.v.Machine) {
			if !strings.Contains(l, w) {
				t.Errorf("the line %q does not name %q", l, w)
			}
		}
	}
	if !strings.HasPrefix(lines[0], merge.ID[:12]) || !strings.HasPrefix(lines[8], first.ID[:12]) {
		t.Errorf("history does not list the newest first:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range lines[:8] {
		if strings.Contains(l, "in the session") {
			t.Errorf("the line %q names a session, and its version has none", l)
		}
	}
}

func TestHistoryOfOneVersion(t *testing.T) {
	s := openStoreT(t, storeEnv(t))
	v1 := writeVersionT(t, s, sqlstore.Change{Kind: "note", Name: "draft", Body: []byte("---\ndescription: Read when you need the draft.\n---\n\none\ntwo\n")})
	v2 := writeVersionT(t, s, nextChange(v1, "---\ndescription: Read when you need the draft.\n---\n\none\nthree\n"))
	gone := writeVersionT(t, s, forgetChange(v2))
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"notes/draft.md", v2.ID[:6]}, "--- notes/draft.md@" + v1.ID[:12] + "\n+++ notes/draft.md@" + v2.ID[:12] + "\n@@ -4,4 +4,4 @@\n ---\n \n one\n-two\n+three\n"},
		{[]string{"notes/draft.md@" + v2.ID[:6]}, "--- notes/draft.md@" + v1.ID[:12] + "\n+++ notes/draft.md@" + v2.ID[:12] + "\n@@ -4,4 +4,4 @@\n ---\n \n one\n-two\n+three\n"},
		{[]string{"notes/draft.md", v1.ID}, "--- /dev/null\n+++ notes/draft.md@" + v1.ID[:12] + "\n@@ -0,0 +1,7 @@\n+---\n+name: draft\n+description: Read when you need the draft.\n+---\n+\n+one\n+two\n"},
		{[]string{"notes/draft.md", gone.ID[:6]}, "--- notes/draft.md@" + v2.ID[:12] + "\n+++ /dev/null\n@@ -1,7 +0,0 @@\n----\n-name: draft\n-description: Read when you need the draft.\n----\n-\n-one\n-three\n"},
	} {
		if got := historyT(t, tt.args...); got != tt.want {
			t.Errorf("history %s prints\n%s\nwant\n%s", strings.Join(tt.args, " "), got, tt.want)
		}
	}
	for _, args := range [][]string{
		{"notes/draft.md", "abcde"},
		{"notes/draft.md", strings.Repeat("0", 64)},
		{"notes/draft.md@" + v1.ID[:6], v2.ID[:6]},
		{"notes/draft.md", v1.ID[:6], v2.ID[:6]},
		{},
	} {
		if out, err := run(t, t.TempDir(), "", append([]string{"history"}, args...)...); err == nil {
			t.Errorf("history %s succeeded:\n%s", strings.Join(args, " "), out)
		}
	}
}

func TestHistoryFindsADocument(t *testing.T) {
	const body = "---\ndescription: Read when you need the fact.\n---\n\n%s\n"
	fact := func(s string) []byte { return []byte(strings.Replace(body, "%s", s, 1)) }
	// ids returns the first 12 characters of the id of each version.
	ids := func(vs ...sqlstore.Version) []string {
		var out []string
		for _, v := range vs {
			out = append(out, v.ID[:12])
		}
		return out
	}
	// listed returns the first word of each line of a print of history.
	listed := func(out string) []string {
		var out2 []string
		for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			id, _, _ := strings.Cut(l, " ")
			out2 = append(out2, id)
		}
		return out2
	}
	equal := func(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

	t.Run("after a forget", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: fact("One.")})
		gone := writeVersionT(t, s, forgetChange(v1))
		if got := listed(historyT(t, "memories/fact.md")); !equal(got, ids(gone, v1)) {
			t.Errorf("history lists %v, want %v", got, ids(gone, v1))
		}
	})
	t.Run("after a second document took the path", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: fact("One.")})
		gone := writeVersionT(t, s, forgetChange(v1))
		other := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: fact("Other.")})
		if got := listed(historyT(t, "memories/fact.md")); !equal(got, ids(other)) {
			t.Errorf("history lists %v, want the second document %v", got, ids(other))
		}
		if got := listed(historyT(t, "doc:"+v1.Doc)); !equal(got, ids(gone, v1)) {
			t.Errorf("history of the first document by its id lists %v, want %v", got, ids(gone, v1))
		}
	})
	t.Run("a forgotten head at the path and a live head at another path", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: fact("One.")})
		gone := writeVersionT(t, s, forgetChange(v1))
		moved := writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Level: "dev", Kind: "memory", Name: "moved", Body: fact("One.")})
		for _, p := range []string{"memories/fact.md", "dev/memories/moved.md"} {
			got := listed(historyT(t, p))
			if len(got) != 3 || got[2] != v1.ID[:12] || !strings.Contains(strings.Join(got, ","), gone.ID[:12]) || !strings.Contains(strings.Join(got, ","), moved.ID[:12]) {
				t.Errorf("history %s lists %v, want the 3 versions of %s", p, got, v1.Doc)
			}
		}
	})
	t.Run("by its id", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: fact("One.")})
		for _, arg := range []string{"doc:" + v1.Doc, "doc:" + v1.Doc[:6]} {
			if got := listed(historyT(t, arg)); !equal(got, ids(v1)) {
				t.Errorf("history %s lists %v, want %v", arg, got, ids(v1))
			}
		}
	})
	t.Run("a path that ends in @ and hex", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "run@abcdef", Exec: true, Body: []byte("#!/bin/sh\nOne.\n")})
		v2 := writeVersionT(t, s, nextChange(v1, "#!/bin/sh\nTwo.\n"))
		if got := listed(historyT(t, "bin/run@abcdef")); !equal(got, ids(v2, v1)) {
			t.Errorf("history lists %v, want %v", got, ids(v2, v1))
		}
		if got := historyT(t, "bin/run@abcdef", v2.ID[:6]); !strings.Contains(got, "-One.\n+Two.\n") {
			t.Errorf("history of one version prints\n%s\nwant the changed line", got)
		}
	})
	t.Run("a path that a document left by a move", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: fact("One.")})
		writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "moved", Body: fact("One.")})
		if out, err := run(t, t.TempDir(), "", "history", "memories/fact.md"); err == nil || !strings.Contains(err.Error(), "no document at memories/fact.md") {
			t.Errorf("history of the old path returned %v, want no document\n%s", err, out)
		}
	})
}

func TestHistoryFindsAMemoryByItsName(t *testing.T) {
	s := openStoreT(t, storeEnv(t))
	v1 := writeVersionT(t, s, sqlstore.Change{Level: "work/shop", Kind: "memory", Name: "payments/fact", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	writeVersionT(t, s, nextChange(v1, "---\ndescription: Read when you need the fact.\n---\n\nTwo.\n"))
	if byName, byPath := historyT(t, "fact"), historyT(t, "work/shop/memories/payments/fact.md"); byName != byPath {
		t.Errorf("history by the name prints\n%s\nwant the print by the path\n%s", byName, byPath)
	}
	if byName, byPath := historyT(t, "fact", v1.ID[:8]), historyT(t, "work/shop/memories/payments/fact.md", v1.ID[:8]); byName != byPath {
		t.Errorf("history of a version by the name prints\n%s\nwant\n%s", byName, byPath)
	}
}
