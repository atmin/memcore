package archive

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// newArchive opens an archive in a new temporary directory, and closes it at the end of the test.
func newArchive(t *testing.T) *Archive {
	t.Helper()
	a, err := Open(filepath.Join(t.TempDir(), "memcore"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// mainHeader is the header of an invented session of Claude Code.
var mainHeader = Header{Agent: "claude", Session: "s-111", Dir: "/work/garden"}

// says returns the lines of a conversation, one for each text, at times one minute apart.
func says(texts ...string) []Line {
	var lines []Line
	for i, text := range texts {
		who := "you"
		if i%2 == 1 {
			who = "agent"
		}
		lines = append(lines, Line{Time: "2026-11-02T10:0" + string(rune('0'+i%10)) + ":00Z", Who: who, Text: text})
	}
	return lines
}

// appendOK appends lines, and fails the test on an error.
func appendOK(t *testing.T, a *Archive, key string, h Header, lines []Line, state *SourceFile) int {
	t.Helper()
	n, err := a.Append(key, h, lines, state)
	if err != nil {
		t.Fatalf("append %s: %v", key, err)
	}
	return n
}

// transcripts returns every transcript whose session starts with prefix, and fails the test on an error.
func transcripts(t *testing.T, a *Archive, prefix string) []Transcript {
	t.Helper()
	ts, err := a.Transcripts(prefix)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// linesOf returns the lines of the transcript with key, and fails the test when no transcript holds key.
func linesOf(t *testing.T, a *Archive, key string) []Line {
	t.Helper()
	for _, tr := range transcripts(t, a, key) {
		if tr.Key == key {
			lines, err := a.Lines(tr.ID)
			if err != nil {
				t.Fatal(err)
			}
			return lines
		}
	}
	t.Fatalf("no transcript holds the key %s", key)
	return nil
}

// keys returns the keys of every transcript of the session prefix.
func keys(t *testing.T, a *Archive, prefix string) []string {
	t.Helper()
	var out []string
	for _, tr := range transcripts(t, a, prefix) {
		out = append(out, tr.Key)
	}
	return out
}

// search runs a search, and fails the test on an error.
func search(t *testing.T, a *Archive, words ...string) []Hit {
	t.Helper()
	hits, err := a.Search(words, 20, Header{})
	if err != nil {
		t.Fatalf("search %q: %v", words, err)
	}
	return hits
}

// texts returns the text of each hit.
func texts(hits []Hit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.Text)
	}
	return out
}

func TestOpenCreatesTheFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "memcore")
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "archive.db")); err != nil {
		t.Fatalf("Open made no file archive.db: %v", err)
	}
	var tables []string
	rows, err := a.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('transcript', 'line', 'line_fts', 'source_file') ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	if want := []string{"line", "line_fts", "source_file", "transcript"}; !reflect.DeepEqual(tables, want) {
		t.Errorf("the archive holds the tables %v, want %v", tables, want)
	}
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("hello"), nil)
	a.Close()
	// A second open keeps the rows.
	a, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if got := linesOf(t, a, "claude/p/s-111.jsonl"); !reflect.DeepEqual(got, says("hello")) {
		t.Errorf("after a second open, the lines are %v", got)
	}
}

func TestAppendStoresTheHeaderAndTheLines(t *testing.T) {
	a := newArchive(t)
	h := Header{Agent: "codex", Session: "s-222", Parent: "s-200", Dir: "/work/shed", Source: "exec"}
	lines := []Line{{Time: "2026-11-02T10:00:00Z", Who: "parent", Text: "Count the pots."}, {Time: "2026-11-02T10:01:00Z", Who: "call", Text: "exec: ls pots"}}
	if n := appendOK(t, a, "codex/p/s-200/subagents/s-222.jsonl", h, lines, nil); n != 2 {
		t.Errorf("Append added %d lines, want 2", n)
	}
	ts := transcripts(t, a, "s-222")
	if len(ts) != 1 {
		t.Fatalf("got %d transcripts, want 1", len(ts))
	}
	want := Transcript{ID: ts[0].ID, Key: "codex/p/s-200/subagents/s-222.jsonl", Header: h, Lines: 2}
	if !reflect.DeepEqual(ts[0], want) {
		t.Errorf("the transcript is %+v, want %+v", ts[0], want)
	}
	if got := linesOf(t, a, want.Key); !reflect.DeepEqual(got, lines) {
		t.Errorf("the lines are %v, want %v", got, lines)
	}
}

func TestAppendOfAPrefixAddsOnlyTheRest(t *testing.T) {
	a := newArchive(t)
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one", "two"), nil)
	if n := appendOK(t, a, key, mainHeader, says("one", "two", "three", "four"), nil); n != 2 {
		t.Errorf("Append added %d lines, want 2", n)
	}
	if got := linesOf(t, a, key); !reflect.DeepEqual(got, says("one", "two", "three", "four")) {
		t.Errorf("the lines are %v", got)
	}
	if ts := transcripts(t, a, "s-111"); len(ts) != 1 || ts[0].Lines != 4 {
		t.Errorf("the transcripts are %+v, want one with 4 lines", ts)
	}
}

func TestAppendOfTheSameLinesAddsNothing(t *testing.T) {
	a := newArchive(t)
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one", "two"), nil)
	if n := appendOK(t, a, key, mainHeader, says("one", "two"), nil); n != 0 {
		t.Errorf("Append added %d lines, want 0", n)
	}
	if got := keys(t, a, "s-111"); !reflect.DeepEqual(got, []string{key}) {
		t.Errorf("the keys are %v, want only %s", got, key)
	}
	if got := linesOf(t, a, key); len(got) != 2 {
		t.Errorf("the transcript holds %d lines, want 2", len(got))
	}
}

func TestAppendOfFewerLinesAddsNothing(t *testing.T) {
	a := newArchive(t)
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one", "two", "three"), nil)
	if n := appendOK(t, a, key, mainHeader, says("one"), nil); n != 0 {
		t.Errorf("Append added %d lines, want 0", n)
	}
	if got := keys(t, a, "s-111"); !reflect.DeepEqual(got, []string{key}) {
		t.Errorf("the keys are %v, want only %s", got, key)
	}
}

func TestAReplayAfterASecondTranscriptGrewAddsNothing(t *testing.T) {
	a := newArchive(t)
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one", "two"), nil)
	appendOK(t, a, key, mainHeader, says("one", "other"), nil)
	appendOK(t, a, key, mainHeader, says("one", "other", "more"), nil)
	for _, lines := range [][]Line{says("one", "other"), says("one", "other", "more"), says("one", "two"), says("one")} {
		if n := appendOK(t, a, key, mainHeader, lines, nil); n != 0 {
			t.Errorf("a replay of %d lines added %d, want 0", len(lines), n)
		}
	}
	if got := keys(t, a, "s-111"); len(got) != 2 {
		t.Errorf("the keys are %v, want 2", got)
	}
}

func TestAppendThatFitsNoCandidateMakesASecondTranscript(t *testing.T) {
	a := newArchive(t)
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one", "two"), nil)
	if n := appendOK(t, a, key, mainHeader, says("one", "other"), nil); n != 2 {
		t.Errorf("Append added %d lines, want 2", n)
	}
	got := keys(t, a, "s-111")
	if len(got) != 2 || got[0] != key {
		t.Fatalf("the keys are %v, want %s and a second one", got, key)
	}
	second := got[1]
	hash, ok := strings.CutPrefix(second, "claude/p/s-111.")
	hash, ok2 := strings.CutSuffix(hash, ".jsonl")
	if !ok || !ok2 || len(hash) != 64 || strings.Trim(hash, "0123456789abcdef") != "" {
		t.Errorf("the second key is %s, want claude/p/s-111.<SHA-256>.jsonl", second)
	}
	if lines := linesOf(t, a, key); !reflect.DeepEqual(lines, says("one", "two")) {
		t.Errorf("the first transcript is %v, want it unchanged", lines)
	}
	if lines := linesOf(t, a, second); !reflect.DeepEqual(lines, says("one", "other")) {
		t.Errorf("the second transcript is %v", lines)
	}
}

func TestAppendExtendsTheSecondTranscript(t *testing.T) {
	a := newArchive(t)
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one", "two"), nil)
	appendOK(t, a, key, mainHeader, says("one", "other"), nil)
	if n := appendOK(t, a, key, mainHeader, says("one", "other", "more"), nil); n != 1 {
		t.Errorf("Append added %d lines, want 1", n)
	}
	got := keys(t, a, "s-111")
	if len(got) != 2 {
		t.Fatalf("the keys are %v, want 2", got)
	}
	if lines := linesOf(t, a, got[1]); !reflect.DeepEqual(lines, says("one", "other", "more")) {
		t.Errorf("the second transcript is %v", lines)
	}
	// A key with a hash of git, as an import keeps it, is a candidate too.
	appendOK(t, a, "claude/p/s-333.0a1b2c3d.jsonl", Header{Agent: "claude", Session: "s-333"}, says("x"), nil)
	if n := appendOK(t, a, "claude/p/s-333.jsonl", Header{Agent: "claude", Session: "s-333"}, says("x", "y"), nil); n != 1 {
		t.Errorf("Append added %d lines, want 1", n)
	}
	if got := keys(t, a, "s-333"); !reflect.DeepEqual(got, []string{"claude/p/s-333.0a1b2c3d.jsonl"}) {
		t.Errorf("the keys are %v, want only the imported one", got)
	}
}

func TestAChangedHeaderMakesASecondTranscript(t *testing.T) {
	a := newArchive(t)
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one"), nil)
	moved := mainHeader
	moved.Dir = "/work/barn"
	if n := appendOK(t, a, key, moved, says("one", "two"), nil); n != 2 {
		t.Errorf("Append added %d lines, want 2", n)
	}
	ts := transcripts(t, a, "s-111")
	if len(ts) != 2 || ts[0].Dir != "/work/garden" || ts[1].Dir != "/work/barn" {
		t.Errorf("the transcripts are %+v, want the first one and a second with the new directory", ts)
	}
}

func TestAppendStoresTheStateOfTheSourceFile(t *testing.T) {
	a := newArchive(t)
	if _, ok, err := a.SourceFile("h1"); err != nil || ok {
		t.Fatalf("SourceFile of an unknown file = %v, %v, want none", ok, err)
	}
	key := "claude/p/s-111.jsonl"
	appendOK(t, a, key, mainHeader, says("one"), &SourceFile{PathHash: "h1", Size: 10, MTime: 20, Partial: true})
	got, ok, err := a.SourceFile("h1")
	if err != nil || !ok {
		t.Fatalf("SourceFile = %v, %v", ok, err)
	}
	if want := (SourceFile{PathHash: "h1", Size: 10, MTime: 20, Partial: true, Key: key}); got != want {
		t.Errorf("the state is %+v, want %+v", got, want)
	}
	// A new state replaces the old one, also when it adds no line.
	appendOK(t, a, key, mainHeader, says("one"), &SourceFile{PathHash: "h1", Size: 11, MTime: 21})
	if got, _, _ := a.SourceFile("h1"); got.Size != 11 || got.MTime != 21 || got.Partial {
		t.Errorf("the state is %+v, want the new one", got)
	}
	// A file that gives no transcript keeps a state too.
	if err := a.SetSourceFile(SourceFile{PathHash: "h2", Size: 5, MTime: 6}); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := a.SourceFile("h2"); !ok || got != (SourceFile{PathHash: "h2", Size: 5, MTime: 6}) {
		t.Errorf("the state of an empty file is %+v, %v", got, ok)
	}
}

func TestAFailedAppendLeavesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The second line fails its indexing, after the first line is in the index.
	calls := 0
	failIndex = func() error {
		if calls++; calls == 2 {
			return errors.New("the index fails")
		}
		return nil
	}
	t.Cleanup(func() { failIndex = nil })
	if _, err := a.Append("claude/p/s-111.jsonl", mainHeader, says("lantern", "lantern lamp"), &SourceFile{PathHash: "h1", Size: 1, MTime: 2}); err == nil {
		t.Fatal("Append succeeded, want the error of the index")
	}
	a.Close()
	failIndex = nil
	a, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, table := range []string{"transcript", "line", "line_fts", "source_file"} {
		var n int
		if err := a.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("the table %s holds %d rows after a failed append, want 0", table, n)
		}
	}
	// The index itself, read without the table line, holds no entry of the first line.
	var indexed int
	if err := a.db.QueryRow(`SELECT count(*) FROM line_fts WHERE line_fts MATCH 'lantern'`).Scan(&indexed); err != nil {
		t.Fatal(err)
	}
	if indexed != 0 {
		t.Errorf("the index holds %d entries of lantern after a failed append, want 0", indexed)
	}
	if _, err := a.db.Exec(`INSERT INTO line_fts (line_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("the index does not fit the lines after a failed append: %v", err)
	}
	if hits := search(t, a, "lantern"); len(hits) != 0 {
		t.Errorf("the search finds %v after a failed append", texts(hits))
	}
}

func TestSearchFindsAWordAfterItsAppend(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("plant the tomatoes", "done"), nil)
	hits := search(t, a, "tomatoes")
	if len(hits) != 1 {
		t.Fatalf("the search finds %d lines, want 1", len(hits))
	}
	want := Hit{Key: "claude/p/s-111.jsonl", Header: mainHeader, Line: says("plant the tomatoes")[0]}
	if hits[0] != want {
		t.Errorf("the hit is %+v, want %+v", hits[0], want)
	}
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("plant the tomatoes", "done", "water the beans"), nil)
	if got := texts(search(t, a, "beans")); !reflect.DeepEqual(got, []string{"water the beans"}) {
		t.Errorf("after a second append, the search finds %v", got)
	}
}

func TestSearchNeedsEveryWord(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("red apples", "green apples", "red pears"), nil)
	if got := texts(search(t, a, "red", "apples")); !reflect.DeepEqual(got, []string{"red apples"}) {
		t.Errorf("the search finds %v, want only red apples", got)
	}
	if _, err := a.Search(nil, 20, Header{}); err == nil {
		t.Error("a search of no word succeeded, want an error")
	}
	if _, err := a.Search([]string{" "}, 20, Header{}); err == nil {
		t.Error("a search of a blank word succeeded, want an error")
	}
}

func TestSearchFindsAPhrase(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("the old barn door", "the door of the old barn"), nil)
	if got := texts(search(t, a, "old barn door")); !reflect.DeepEqual(got, []string{"the old barn door"}) {
		t.Errorf("the phrase finds %v, want only the old barn door", got)
	}
	if got := search(t, a, "old", "barn", "door"); len(got) != 2 {
		t.Errorf("the three words find %v, want both lines", texts(got))
	}
}

func TestSearchTakesAQuoteAndAnOperatorAsText(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says(`he said "stop" twice`, "do NOT stop", "cats OR dogs", "near the gate", "star* gazing"), nil)
	cases := []struct {
		words []string
		want  []string
	}{
		{[]string{`"stop"`}, []string{`he said "stop" twice`, "do NOT stop"}},
		{[]string{`said "stop`}, []string{`he said "stop" twice`}},
		{[]string{"NOT"}, []string{"do NOT stop"}},
		{[]string{"cats OR dogs"}, []string{"cats OR dogs"}},
		{[]string{"OR"}, []string{"cats OR dogs"}},
		{[]string{"NEAR(gate)"}, nil},
		{[]string{"near", "gate"}, []string{"near the gate"}},
		{[]string{"star*"}, []string{"star* gazing"}},
		{[]string{"text:stop"}, nil},
		{[]string{"-", "stop"}, []string{`he said "stop" twice`, "do NOT stop"}},
	}
	for _, c := range cases {
		hits, err := a.Search(c.words, 20, Header{})
		if err != nil {
			t.Errorf("search %q: %v", c.words, err)
			continue
		}
		got := texts(hits)
		if len(got) != len(c.want) {
			t.Errorf("search %q finds %v, want %v", c.words, got, c.want)
			continue
		}
		for _, w := range c.want {
			found := false
			for _, g := range got {
				found = found || g == w
			}
			if !found {
				t.Errorf("search %q finds %v, want %v", c.words, got, c.want)
			}
		}
	}
}

func TestSearchFoldsTheCaseOfCyrillic(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("Посади ДОМАТИТЕ утре"), nil)
	for _, word := range []string{"доматите", "ДОМАТИТЕ", "Доматите", "посади"} {
		if got := search(t, a, word); len(got) != 1 {
			t.Errorf("search %q finds %d lines, want 1", word, len(got))
		}
	}
}

func TestSearchReturnsASharedLineOnce(t *testing.T) {
	first := "claude/p/s-111.jsonl"
	second := "claude/p/s-222.jsonl"
	line := says("plant the tomatoes")
	other := func(change func(*Line)) []Line {
		l := line[0]
		change(&l)
		return []Line{l}
	}
	resumed := Header{Agent: "claude", Session: "s-111", Parent: "p-9", Dir: "/work/shed", Source: "cli"}
	cases := []struct {
		name   string
		second Header
		lines  []Line
		want   int
	}{
		{"an equal line of a resumed session", resumed, line, 1},
		{"another time", mainHeader, other(func(l *Line) { l.Time = "2026-11-03T10:00:00Z" }), 2},
		{"another speaker", mainHeader, other(func(l *Line) { l.Who = "agent" }), 2},
		{"another session", Header{Agent: "claude", Session: "s-222", Dir: "/work/garden"}, line, 2},
		{"another agent", Header{Agent: "codex", Session: "s-111", Dir: "/work/garden"}, line, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newArchive(t)
			appendOK(t, a, first, mainHeader, line, nil)
			appendOK(t, a, second, c.second, c.lines, nil)
			hits := search(t, a, "tomatoes")
			if len(hits) != c.want {
				t.Fatalf("the search finds %d lines, want %d: %+v", len(hits), c.want, hits)
			}
			if c.want == 1 {
				want := Hit{Key: first, Header: mainHeader, Line: line[0]}
				if hits[0] != want {
					t.Errorf("the hit is %+v, want the first transcript's %+v", hits[0], want)
				}
			}
		})
	}
}

func TestSearchLimitCountsDistinctLines(t *testing.T) {
	a := newArchive(t)
	var dense, weak []string
	for i := range 15 {
		dense = append(dense, "compost compost "+string(rune('a'+i)))
	}
	for i := range 10 {
		weak = append(weak, "compost heap number "+string(rune('a'+i))+" with more words")
	}
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says(append(append([]string{}, dense...), weak...)...), nil)
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says(dense...), nil)
	got := texts(search(t, a, "compost"))
	if len(got) != 20 {
		t.Fatalf("the search finds %d lines, want 20: %v", len(got), got)
	}
	seen := map[string]bool{}
	for i, text := range got {
		if seen[text] {
			t.Errorf("the search returns %q twice: %v", text, got)
		}
		seen[text] = true
		if dense := strings.HasPrefix(text, "compost compost "); dense != (i < 15) {
			t.Errorf("hit %d is %q, want the 15 dense lines first: %v", i, text, got)
		}
	}
}

func TestSearchOrdersTheBestFirst(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says(
		"a long line about many things, among them a compost heap, the weather, the fence and the gate",
		"compost compost compost",
		"compost heap",
	), nil)
	got := texts(search(t, a, "compost"))
	if len(got) != 3 || got[0] != "compost compost compost" || got[2] != says("a long line about many things, among them a compost heap, the weather, the fence and the gate")[0].Text {
		t.Errorf("the order is %v, want the densest line first and the longest last", got)
	}
	hits, err := a.Search([]string{"compost"}, 2, Header{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Errorf("a search with the limit 2 finds %d lines", len(hits))
	}
}

func TestTranscriptsByAPrefixOfTheSession(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/abc-1.jsonl", Header{Agent: "claude", Session: "abc-1"}, says("one"), nil)
	appendOK(t, a, "claude/p/abd-2.jsonl", Header{Agent: "claude", Session: "abd-2"}, says("two"), nil)
	appendOK(t, a, "codex/p/abc-3.jsonl", Header{Agent: "codex", Session: "abc-3"}, says("three"), nil)
	appendOK(t, a, "claude/p/x%_-4.jsonl", Header{Agent: "claude", Session: "x%_-4"}, says("four"), nil)
	cases := []struct {
		id   string
		want []string
	}{
		{"ab", []string{"claude/p/abc-1.jsonl", "claude/p/abd-2.jsonl", "codex/p/abc-3.jsonl"}},
		{"abc", []string{"claude/p/abc-1.jsonl", "codex/p/abc-3.jsonl"}},
		{"abc-3", []string{"codex/p/abc-3.jsonl"}},
		{"claude/p/abc-1.jsonl", []string{"claude/p/abc-1.jsonl"}},
		{"x%", []string{"claude/p/x%_-4.jsonl"}},
		{"%", nil},
		{"_", nil},
		{"zzz", nil},
	}
	for _, c := range cases {
		if got := keys(t, a, c.id); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Transcripts(%q) = %v, want %v", c.id, got, c.want)
		}
	}
}

func TestTheIndexBuildsAgainFromTheLines(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("the scarecrow stands", "in the field"), nil)
	if _, err := a.db.Exec(`INSERT INTO line_fts (line_fts) VALUES ('delete-all')`); err != nil {
		t.Fatal(err)
	}
	if got := search(t, a, "scarecrow"); len(got) != 0 {
		t.Fatalf("the emptied index finds %v", texts(got))
	}
	if _, err := a.db.Exec(`INSERT INTO line_fts (line_fts) VALUES ('rebuild')`); err != nil {
		t.Fatal(err)
	}
	if got := texts(search(t, a, "scarecrow")); !reflect.DeepEqual(got, []string{"the scarecrow stands"}) {
		t.Errorf("the rebuilt index finds %v", got)
	}
}

func TestParseReadsATrimmedTranscript(t *testing.T) {
	trimmed := `{"agent":"claude","session":"s-111","dir":"/work/garden"}
{"time":"2026-11-02T10:00:00Z","who":"you","text":"one"}
{"time":"2026-11-02T10:01:00Z","who":"agent","text":"two"}
`
	h, lines, err := Parse([]byte(trimmed))
	if err != nil {
		t.Fatal(err)
	}
	if h != mainHeader {
		t.Errorf("the header is %+v", h)
	}
	if !reflect.DeepEqual(lines, says("one", "two")) {
		t.Errorf("the lines are %v", lines)
	}
	for _, bad := range []string{"", "{}\n", "not json\n", `{"agent":"claude"}` + "\n" + "not json\n", `{"agent":"claude"}` + "\n"} {
		if _, _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) succeeded, want an error", bad)
		}
	}
}

// lastLines returns each last line of a, and fails the test on an error.
func lastLines(t *testing.T, a *Archive) []LastLine {
	t.Helper()
	ls, err := a.LastLines()
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

func TestLastLinesGivesTheTimeOfTheLastLine(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, says("one", "two", "three"), nil)
	other := Header{Agent: "codex", Session: "s-222", Dir: "/work/shed"}
	appendOK(t, a, "codex/shed/s-222.jsonl", other, says("only"), nil)
	got := lastLines(t, a)
	if len(got) != 2 {
		t.Fatalf("LastLines returned %d transcripts, want 2: %+v", len(got), got)
	}
	want := []struct{ key, time string }{
		{"claude/garden/s-111.jsonl", "2026-11-02T10:02:00Z"},
		{"codex/shed/s-222.jsonl", "2026-11-02T10:00:00Z"},
	}
	for i, w := range want {
		if got[i].Key != w.key || got[i].Time != w.time {
			t.Errorf("LastLines[%d] is %s at %q, want %s at %q", i, got[i].Key, got[i].Time, w.key, w.time)
		}
	}
	if got[0].Header != mainHeader || got[0].Lines != 3 {
		t.Errorf("LastLines[0] holds the header %+v and %d lines, want %+v and 3", got[0].Header, got[0].Lines, mainHeader)
	}
}

func TestLastLinesAfterAnAppend(t *testing.T) {
	a := newArchive(t)
	lines := says("one", "two", "three")
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, lines[:1], nil)
	if got := lastLines(t, a); len(got) != 1 || got[0].Time != lines[0].Time {
		t.Fatalf("LastLines before the append is %+v, want one transcript at %s", got, lines[0].Time)
	}
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, lines, nil)
	if got := lastLines(t, a); len(got) != 1 || got[0].Time != lines[2].Time || got[0].Lines != 3 {
		t.Errorf("LastLines after the append is %+v, want one transcript of 3 lines at %s", got, lines[2].Time)
	}
}

func TestLastLinesSkipsALineWithNoTime(t *testing.T) {
	a := newArchive(t)
	lines := says("one", "two")
	lines = append(lines, Line{Who: "agent", Text: "no time"})
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, lines, nil)
	untimed := Header{Agent: "claude", Session: "s-333"}
	appendOK(t, a, "claude/garden/s-333.jsonl", untimed, []Line{{Who: "you", Text: "no time at all"}}, nil)
	got := lastLines(t, a)
	if len(got) != 2 || got[0].Time != lines[1].Time || got[1].Time != "" {
		t.Errorf("LastLines is %+v, want the time %s, then no time", got, lines[1].Time)
	}
}

func TestLastLinesOfAnEmptyArchive(t *testing.T) {
	if got := lastLines(t, newArchive(t)); len(got) != 0 {
		t.Errorf("LastLines of an empty archive is %+v, want none", got)
	}
}

// whole returns the transcript with key and its lines, and fails the test on an error.
func whole(t *testing.T, a *Archive, key string) (Transcript, []Line, bool) {
	t.Helper()
	tr, lines, ok, err := a.Whole(key)
	if err != nil {
		t.Fatal(err)
	}
	return tr, lines, ok
}

func TestWholeReturnsTheHeaderAndTheLines(t *testing.T) {
	a := newArchive(t)
	lines := says("one", "two", "three")
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, lines, nil)
	tr, got, ok := whole(t, a, "claude/garden/s-111.jsonl")
	if !ok {
		t.Fatal("Whole found no transcript")
	}
	if tr.Key != "claude/garden/s-111.jsonl" || tr.Header != mainHeader || tr.Lines != 3 {
		t.Errorf("Whole returned %+v, want the key, the header %+v and 3 lines", tr, mainHeader)
	}
	if !reflect.DeepEqual(got, lines) {
		t.Errorf("Whole returned the lines %+v, want %+v", got, lines)
	}
}

func TestWholeOfAMissingKey(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, says("one"), nil)
	if tr, lines, ok := whole(t, a, "claude/garden/s-999.jsonl"); ok || tr.Key != "" || lines != nil {
		t.Errorf("Whole of a missing key returned %+v, %+v, %v; want nothing", tr, lines, ok)
	}
}

func TestWholeTakesNoPrefixOfASession(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, says("one"), nil)
	for _, key := range []string{"s-1", "s-111", "claude/garden/s-11"} {
		if _, _, ok := whole(t, a, key); ok {
			t.Errorf("Whole(%q) found a transcript, want none", key)
		}
	}
}

func TestWholeOfARemovedFamily(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/garden/s-111.jsonl", mainHeader, says("one"), nil)
	if _, err := a.Remove("claude/garden/s-111.jsonl", 1); err != nil {
		t.Fatal(err)
	}
	if tr, lines, ok := whole(t, a, "claude/garden/s-111.jsonl"); ok || lines != nil {
		t.Errorf("Whole of a removed family returned %+v, %+v; want nothing", tr, lines)
	}
}

// skipArchive returns an archive with a line holding "compost" in a session, a subagent of it, another session, and a
// session of another agent with the same id.
func skipArchive(t *testing.T) *Archive {
	t.Helper()
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-111.jsonl", mainHeader, says("compost of the session"), nil)
	appendOK(t, a, "claude/p/s-111/subagents/agent-a1.jsonl", Header{Agent: "claude", Session: "a1", Parent: "s-111", Dir: "/work/garden"}, says("compost of the subagent"), nil)
	appendOK(t, a, "claude/p/s-222.jsonl", Header{Agent: "claude", Session: "s-222", Dir: "/work/garden"}, says("compost of another session"), nil)
	appendOK(t, a, "codex/s-111.jsonl", Header{Agent: "codex", Session: "s-111", Dir: "/work/garden"}, says("compost of codex"), nil)
	return a
}

func TestSearchSkipsASessionAndItsSubagents(t *testing.T) {
	a := skipArchive(t)
	hits, err := a.Search([]string{"compost"}, 20, Header{Agent: "claude", Session: "s-111"})
	if err != nil {
		t.Fatal(err)
	}
	got := texts(hits)
	slices.Sort(got)
	if want := []string{"compost of another session", "compost of codex"}; !slices.Equal(got, want) {
		t.Errorf("the search that skips claude s-111 finds %q, want %q", got, want)
	}
	hits, err = a.Search([]string{"compost"}, 1, Header{Agent: "claude", Session: "s-111"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Session == "s-111" && hits[0].Agent == "claude" || hits[0].Parent == "s-111" {
		t.Errorf("the search with the limit 1 finds %+v, want one line of another session", hits)
	}
}

func TestSearchSkipsNothingWithoutASession(t *testing.T) {
	a := skipArchive(t)
	for _, skip := range []Header{{}, {Agent: "claude"}} {
		hits, err := a.Search([]string{"compost"}, 20, skip)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 4 {
			t.Errorf("the search that skips %+v finds %q, want all 4 lines", skip, texts(hits))
		}
	}
}
