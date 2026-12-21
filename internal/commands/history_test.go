package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/wiki"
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

	for _, v := range []sqlstore.Version{move, flag, merge} {
		if got := historyT(t, "bin/run", v.ID); got != "" {
			t.Errorf("unchanged text printed %q", got)
		}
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
	old := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "old", Body: []byte("a\r\n\xff")})
	next := writeVersionT(t, s, sqlstore.Change{Parents: []string{old.ID}, Kind: "script", Name: "new", Body: []byte("a\r\n\xfe")})
	want := "--- bin/old@" + old.ID[:12] + "\n+++ bin/new@" + next.ID[:12] + "\n@@ -1,2 +1,2 @@\n a\r\n-\xff\n\\ No newline at end of file\n+\xfe\n\\ No newline at end of file\n"
	if got := historyT(t, "bin/new", next.ID); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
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
	if err := s.Purge(v1.Body, 1); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{v1.ID, v2.ID} {
		out, err := run(t, t.TempDir(), "", "history", "notes/draft.md", id)
		want := fmt.Sprintf("read the version %s: render %s: read the body %s: purged", v1.ID, v1.ID, v1.Body)
		if out != "" || !errors.Is(err, sqlstore.ErrPurged) || err.Error() != want {
			t.Errorf("%s printed %q with %v, want no output and %s", id, out, err, want)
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

func TestHistoryScope(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	main := filepath.Join(home, "dev", "app")
	gitDir := filepath.Join(main, ".git", "worktrees", "app-wt")
	writeT(t, gitDir, "commondir", "../..\n")
	wt := filepath.Join(home, "dev", "app-wt")
	writeT(t, wt, ".git", "gitdir: "+gitDir+"\n")
	outside := t.TempDir()

	body := []byte("#!/bin/sh\necho body\n")
	start := writeVersionT(t, s, sqlstore.Change{Level: "dev/app", Kind: "script", Name: "check", Body: body, Session: "private-session"})
	mode := writeVersionT(t, s, sqlstore.Change{Parents: []string{start.ID}, Level: start.Level, Kind: start.Kind, Name: start.Name, Body: body, Exec: true})
	move := writeVersionT(t, s, sqlstore.Change{Parents: []string{mode.ID}, Kind: mode.Kind, Name: "check\nnew", Body: body, Exec: true, Reason: "moved\n\x1b[31m"})
	forgot := writeVersionT(t, s, forgetChange(move))
	back := writeVersionT(t, s, nextChange(forgot, string(body)))
	left := writeVersionT(t, s, nextChange(back, "left\n"))
	right := writeVersionT(t, s, nextChange(back, "right\n"))
	merge := writeVersionT(t, s, sqlstore.Change{Parents: []string{left.ID, right.ID}, Kind: back.Kind, Name: back.Name, Body: body, Exec: true})
	reuse := writeVersionT(t, s, sqlstore.Change{Level: start.Level, Kind: start.Kind, Name: start.Name, Body: body})
	if reuse.Doc == start.Doc {
		t.Fatal("the second document must have its own id")
	}
	if err := s.Accept([]string{reuse.ID}); err != nil {
		t.Fatal(err)
	}
	child := writeVersionT(t, s, sqlstore.Change{Level: "dev/app/child", Kind: "note", Name: "topic/deep/my-note", Body: []byte("child\n")})
	conflict := newDoc(t, dir, "dev/app/bin/check", time.Unix(1, 0))
	if out, err := run(t, wt, "", "history", "dev/app/bin/check"); err == nil {
		t.Fatalf("history chose one document at a conflict of paths:\n%s", out)
	}

	for _, tc := range []struct {
		args []string
		cwd  string
		want []sqlstore.Version
	}{
		{[]string{"."}, wt, []sqlstore.Version{reuse, move, mode, start, conflict}},
		{[]string{"."}, outside, []sqlstore.Version{merge, right, left, back, forgot, move}},
		{[]string{"/"}, wt, []sqlstore.Version{merge, right, left, back, forgot, move}},
		{[]string{"dev/app/bin/"}, outside, []sqlstore.Version{reuse, move, mode, start, conflict}},
		{[]string{"/dev/app/bin/"}, outside, []sqlstore.Version{reuse, move, mode, start, conflict}},
		{[]string{"--recursive", "dev/app/"}, outside, []sqlstore.Version{child, reuse, move, mode, start, conflict}},
		{[]string{"dev/app/child/notes/topic/"}, outside, []sqlstore.Version{child}},
		{[]string{"dev/absent/notes/empty/"}, outside, nil},
	} {
		out, err := run(t, tc.cwd, "", append([]string{"history"}, tc.args...)...)
		if err != nil {
			t.Errorf("history %v: %v", tc.args, err)
			continue
		}
		if len(tc.want) == 0 {
			if out != "" {
				t.Errorf("history %v prints %q for an empty scope", tc.args, out)
			}
			continue
		}
		for i, line := range historyLines(t, out, len(tc.want)) {
			v := tc.want[i]
			if start := v.ID[:12] + " " + versionTime(v.Time) + " "; !strings.HasPrefix(line, start) {
				t.Errorf("the line %q does not start with %q", line, start)
			}
			wantIn(t, "scope history", line, "doc:"+v.Doc[:12])
			if strings.Contains(line, v.ID) || strings.Contains(line, v.Doc) {
				t.Errorf("scope history prints a full id in %q", line)
			}
			if strings.Contains(line, "private-session") || strings.Contains(line, "echo body") || strings.ContainsRune(line, '\x1b') {
				t.Errorf("scope history prints session, body or control text in %q", line)
			}
			if strings.Contains(line, ", held") != (v.ID == merge.ID || v.ID == conflict.ID) {
				t.Errorf("the held state is wrong in %q", line)
			}
			switch v.ID {
			case move.ID:
				wantIn(t, "scope history", line, "move", "dev/app/bin/check", `bin/check\nnew`, `moved\n\x1b[31m`, mode.ID[:12])
			case forgot.ID:
				wantIn(t, "scope history", line, "forget", move.ID[:12])
			case back.ID:
				wantIn(t, "scope history", line, "return", forgot.ID[:12])
			case mode.ID:
				wantIn(t, "scope history", line, "executable flag set", start.ID[:12])
			case merge.ID:
				wantIn(t, "scope history", line, "merge", left.ID[:12], right.ID[:12])
			}
		}
	}
	if _, err := run(t, filepath.Join(outside, "missing"), "", "history", "."); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("history . in a missing directory returns %v, want the directory error", err)
	}
	for _, args := range [][]string{
		{"--recursive", "bin/"}, {"--recursive", "--recursive", "/"}, {"--unknown", "/"},
		{"--since"}, {"--since", "0d", "/"}, {"--since", "-1d", "/"}, {"--since", "1h", "/"},
		{"--since", "106752d", "/"}, {"--since", "18446744073709551616d", "/"},
		{"--since", "1d", "--since", "2d", "/"}, {"--since", "1d", "bin/check"},
		{"dev//app/"}, {"dev/../app/"}, {"//"}, {"//dev/app/"}, {"dev/app/plans/sub/"}, {"/", start.ID},
	} {
		if out, err := run(t, outside, "", append([]string{"history"}, args...)...); err == nil {
			t.Errorf("history %v succeeded:\n%s", args, out)
		}
	}

	t.Run("since includes the boundary", func(t *testing.T) {
		now := time.Date(2026, 12, 15, 11, 12, 13, 42, time.FixedZone("Test", 2*60*60))
		setClock(t, now)
		boundary := now.Add(-24 * time.Hour)
		newDoc(t, dir, "since/memories/before.md", boundary.Add(-time.Nanosecond))
		at := newDoc(t, dir, "since/memories/at.md", boundary)
		after := newDoc(t, dir, "since/memories/after.md", boundary.Add(time.Nanosecond))
		lines := historyLines(t, historyT(t, "--since", "1d", "--recursive", "since/"), 2)
		wantIn(t, "after the boundary", lines[0], after.ID[:12], "2026-12-14T09:12:13Z")
		wantIn(t, "at the boundary", lines[1], at.ID[:12], "2026-12-14T09:12:13Z")
	})
}

func TestHistoryRowsUseFirstParent(t *testing.T) {
	first := sqlstore.Version{ID: "first", Fields: sqlstore.Fields{Kind: "script", Name: "check"}}
	second := sqlstore.Version{ID: "second", Fields: sqlstore.Fields{Kind: "script", Name: "other", Exec: true}}
	merge := sqlstore.Version{ID: strings.Repeat("a", 64), Fields: sqlstore.Fields{Doc: strings.Repeat("d", 32), Kind: first.Kind, Name: first.Name, Parents: []string{first.ID, second.ID}}}
	list := sqlstore.HistoryList{
		Versions: []sqlstore.Version{merge, first},
		Parents:  map[string]sqlstore.Version{first.ID: first, second.ID: second},
	}
	rows := historyRows(list)
	if r := rows[0]; r.Action != "revision" || r.Path != "bin/check" || len(r.From) != 0 || r.Executable != nil || !slices.Equal(r.Parents, merge.Parents) {
		t.Errorf("the merge row is %+v, want the first parent's path and mode with both parent ids", r)
	}
	line, err := json.Marshal(rows[1])
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, "the first version as JSON", string(line), `"parents":[]`)

	first.Time = 1
	first.Level = "outside"
	list.Parents[first.ID] = first
	list.Versions = []sqlstore.Version{merge}
	delete(list.Parents, second.ID)
	r := historyRows(list)[0]
	if !r.ClockDiscrepancy || !slices.Equal(r.From, []string{"outside/bin/check"}) || !slices.Equal(r.MissingParentIDs, []string{second.ID}) {
		t.Errorf("%+v", r)
	}
	checkLine := func(action string) {
		t.Helper()
		var out strings.Builder
		want := merge.ID + " 1970-01-01T00:00:00Z " + action + ", merge, missing parent, doc:dddddddddddd, parents first, second\n"
		if err := printScopeHistory(&out, historyRows(list), sqlstore.HistoryIDCollisions{}); err != nil || out.String() != want {
			t.Errorf("%v: got %q, want %q", err, out.String(), want)
		}
	}
	checkLine("move from \"outside/bin/check\" to \"bin/check\"")
	delete(list.Parents, first.ID)
	checkLine("change \"bin/check\"")
	r = historyRows(list)[0]
	if r.ClockDiscrepancy || !slices.Equal(r.MissingParentIDs, merge.Parents) {
		t.Errorf("%+v", r)
	}
	if r := historyRows(list)[0]; !r.MissingParent || !slices.Equal(r.Parents, merge.Parents) {
		t.Errorf("the merge row is %+v, want the missing-parent mark and both parent ids", r)
	}
}

func TestHistoryPrefixCollision(t *testing.T) {
	version := strings.Repeat("a", 64)
	parent := strings.Repeat("b", 64)
	uniqueParent := strings.Repeat("c", 64)
	doc := strings.Repeat("d", 32)
	rows := []wiki.HistoryRow{{VersionID: version, DocID: doc, Action: "revision", Path: "notes/draft.md", Parents: []string{parent, uniqueParent}}}
	collisions := sqlstore.HistoryIDCollisions{
		Versions:  map[string]bool{version[:12]: true, parent[:12]: true},
		Documents: map[string]bool{doc[:12]: true},
	}
	var out strings.Builder
	if err := printScopeHistory(&out, rows, collisions); err != nil {
		t.Fatal(err)
	}
	wantIn(t, "the line with collisions", out.String(), version+" ", `revision "notes/draft.md", merge, doc:`+doc, parent+", "+uniqueParent[:12]+"\n")
}

func TestHistoryVersionFlag(t *testing.T) {
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	first := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "abcdef", Body: []byte("first\n")})
	edit := writeVersionT(t, s, nextChange(first, "edit\n"))
	if historyT(t, "abcdef") != historyT(t, "memories/abcdef.md") {
		t.Error("a bare hex argument must remain a memory name")
	}
	for _, v := range []sqlstore.Version{first, edit} {
		if got, want := historyT(t, "--version", v.ID[:6]), historyT(t, "doc:"+v.Doc, v.ID); got != want {
			t.Errorf("the diff of %s is %q, want %q", v.ID, got, want)
		}
	}

	missing := strings.Repeat("d", 64)
	gap := sqlstore.Version{Fields: sqlstore.Fields{Doc: sqlstore.NewDocID(), Parents: []string{missing}, Kind: "note", Name: "gap", Body: sqlstore.BodyHash([]byte("missing body\n"))}, Machine: "elsewhere"}
	gap.ID = sqlstore.VersionID(gap.Fields)
	rows := sqlstore.RowSet{Versions: []sqlstore.Version{gap}}
	for _, n := range []int{1224, 1466} {
		// These two versions have a six-character prefix in common and different document ids.
		f := sqlstore.Fields{Doc: fmt.Sprintf("%032x", n+1), Kind: "memory", Name: fmt.Sprintf("collision-%d", n), Body: sqlstore.BodyHash([]byte("collision\n"))}
		v := sqlstore.Version{Fields: f, ID: sqlstore.VersionID(f), Machine: "elsewhere"}
		if !strings.HasPrefix(v.ID, "9eef8e") {
			t.Fatalf("the collision fixture has id %s", v.ID)
		}
		rows.Versions = append(rows.Versions, v)
	}
	if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "live/history", Rows: rows}}); err != nil {
		t.Fatal(err)
	}
	wantIn(t, "the incomplete history", historyT(t, "notes/"), gap.ID, "missing parent", missing)
	for _, args := range [][]string{{"--version", gap.ID}, {"doc:" + gap.Doc, gap.ID}, {"notes/gap.md"}} {
		if _, err := run(t, t.TempDir(), "", append([]string{"history"}, args...)...); !errors.Is(err, sqlstore.ErrNotFound) || !strings.Contains(err.Error(), "read the parent "+missing) {
			t.Errorf("history %v returns %v, want the missing-parent error", args, err)
		}
	}
	if _, err := run(t, t.TempDir(), "", "history", "--version", "9eef8e"); err == nil || !strings.Contains(err.Error(), "fits 2 versions") {
		t.Errorf("the ambiguous reference returns %v", err)
	}
	for _, args := range [][]string{
		{"--version"}, {"--version", "abcde"}, {"--version", strings.Repeat("0", 64)},
		{"--version", edit.ID, "/"}, {"--recursive", "--version", edit.ID}, {"--version", "--since", "1d"},
	} {
		if out, err := run(t, t.TempDir(), "", append([]string{"history"}, args...)...); err == nil {
			t.Errorf("history %v succeeded:\n%s", args, out)
		}
	}

	before, _, err := readStoreLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	historyT(t, "/")
	historyT(t, "--version", edit.ID)
	historyT(t, "memories/abcdef.md")
	after, bad, err := readStoreLog(dir)
	if err != nil || bad != 0 || len(after) != len(before)+3 {
		t.Fatalf("the three commands add %d events with %d broken lines: %v", len(after)-len(before), bad, err)
	}
	for i, want := range [][]string{nil, {"memories/abcdef.md"}, {"memories/abcdef.md"}} {
		e := after[len(before)+i]
		if e.Command != "history" || e.Outcome != "ok" || !slices.Equal(e.Paths, want) {
			t.Errorf("history event %d is %+v, want paths %v", i, e, want)
		}
	}
}
