package sqlstore

import (
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/store"
)

// next returns the change of a version that follows parent, at the same path, with body.
func next(parent Version, body string) Change {
	return Change{Parents: []string{parent.ID}, Level: parent.Level, Kind: parent.Kind, Name: parent.Name, Exec: parent.Exec, Body: []byte(body)}
}

// headsOf returns the heads of s, and fails the test on an error.
func headsOf(t *testing.T, s *Store) []Version {
	t.Helper()
	hs, err := s.Heads()
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

// ids returns the ids of versions.
func ids(vs []Version) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.ID)
	}
	return out
}

// historyOf returns the ids of the history of doc, and fails the test on an error.
func historyOf(t *testing.T, s *Store, doc string) []string {
	t.Helper()
	h, err := s.History(doc)
	if err != nil {
		t.Fatal(err)
	}
	return ids(h)
}

func TestSecondVersionReplacesTheHead(t *testing.T) {
	s := newStore(t)
	a1 := write(t, s, first("memory", "a", "a1\n"))
	b1 := write(t, s, first("memory", "b", "b1\n"))
	if got, want := ids(headsOf(t, s)), []string{a1.ID, b1.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads are %v, want %v", got, want)
	}
	a2 := write(t, s, next(a1, "a2\n"))
	if got, want := ids(headsOf(t, s)), []string{a2.ID, b1.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads after the second version are %v, want %v", got, want)
	}
	if got, want := historyOf(t, s, a1.Doc), []string{a2.ID, a1.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the history is %v, want %v", got, want)
	}
}

func TestHistoryOrder(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("note", "n", "1\n"))
	v2 := write(t, s, next(v1, "2\n"))
	left := write(t, s, next(v2, "left\n"))
	right := write(t, s, next(v2, "right\n"))
	merge := write(t, s, Change{Parents: []string{left.ID, right.ID}, Kind: "note", Name: "n", Body: []byte("merge\n")})
	v4 := write(t, s, next(merge, "4\n"))
	write(t, s, first("note", "other", "1\n"))

	want := []string{v4.ID, merge.ID, right.ID, left.ID, v2.ID, v1.ID}
	if got := historyOf(t, s, v1.Doc); !reflect.DeepEqual(got, want) {
		t.Errorf("the history is %v, want %v", got, want)
	}
	if _, err := s.History(NewDocID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("the history of an unknown document returned %v, want ErrNotFound", err)
	}
}

func TestScopeHistory(t *testing.T) {
	s := newStore(t)
	root := write(t, s, first("memory", "root", "purge this body\n"))
	if err := s.Purge(root.Body, root.Time+1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Body(root.Body); !errors.Is(err, ErrPurged) {
		t.Fatalf("read the purged body: %v", err)
	}

	out := timed(refDoc, nil, "away", "fact", "1\n", 1)
	in := timed(out.Doc, []string{out.ID}, "bin", `plan%_/fact`, "1\n", 2)
	left := timed(out.Doc, []string{in.ID}, "bin", `plan%_/fact`, "left\n", 3)
	right := timed(out.Doc, []string{out.ID}, "away", "fact", "right\n", 3)
	merged := timed(out.Doc, []string{left.ID, right.ID}, "away", "fact", "merge\n", 4)
	unrelated := timed(out.Doc, []string{merged.ID}, "away", "fact", "later\n", 5)
	reused := timed(NewDocID(), nil, in.Level, in.Name, "new document\n", 6)
	missing := timed(NewDocID(), []string{strings.Repeat("d", 64)}, in.Level, `plan%_/deep/other`, "missing parent\n", 6)
	topic := timed(NewDocID(), nil, in.Level, `memories/plan%_/deep`, "topic index\n", 7)
	topic.Kind = "topic"
	topic.ID = VersionID(topic.Fields)
	sibling := timed(NewDocID(), nil, in.Level, `plan%_more/fact`, "sibling folder\n", 8)
	wildcard := timed(NewDocID(), nil, in.Level, `planabcX/fact`, "wildcard folder\n", 9)
	child := timed(NewDocID(), nil, "bin/child", "fact", "child level\n", 10)
	siblingLevel := timed(NewDocID(), nil, "bind", "fact", "sibling level\n", 11)
	escapedLevel := timed(NewDocID(), nil, "+bin", "fact", "level with a plus\n", 12)
	insertAll(t, s, out, in, left, right, merged, unrelated, reused, missing, topic, sibling, wildcard, child, siblingLevel, escapedLevel)

	older := write(t, s, first("script", "check", "before\n"))
	accepted := write(t, s, first("script", "accepted", "accepted\n"))
	if err := s.Accept([]string{accepted.ID}); err != nil {
		t.Fatal(err)
	}
	held := write(t, s, next(older, "after\n"))

	ties := []string{reused.ID, missing.ID}
	slices.Sort(ties)
	folderIDs := append([]string{topic.ID}, ties...)
	folderIDs = append(folderIDs, merged.ID, left.ID, in.ID)
	levelIDs := append([]string{wildcard.ID, sibling.ID}, folderIDs...)
	moveParents := []Version{out, in, left, right}
	for _, tc := range []struct {
		name, level, folder string
		recursive           bool
		want                []string
		parents             []Version
		held                string
	}{
		{name: "root", want: []string{held.ID, accepted.ID, older.ID, root.ID}, parents: []Version{older}, held: held.ID},
		{name: "escaped level", level: "bin", want: levelIDs, parents: moveParents},
		{name: "leading plus", level: "+bin", want: []string{escapedLevel.ID}},
		{name: "child level", level: "bin", recursive: true, want: append([]string{child.ID}, levelIDs...), parents: moveParents},
		{name: "folder", level: "bin", folder: `+bin/memories/plan%_`, want: folderIDs, parents: moveParents},
		{name: "nested topic", level: "bin", folder: `+bin/memories/plan%_/deep`, want: []string{topic.ID, missing.ID}},
		{name: "empty", level: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.ScopeHistory(tc.level, tc.folder, tc.recursive)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(ids(got.Versions), tc.want) {
				t.Errorf("the versions are %v, want %v", ids(got.Versions), tc.want)
			}
			wantParents := make(map[string]Version)
			for _, v := range tc.parents {
				wantParents[v.ID] = v
			}
			if !reflect.DeepEqual(got.Parents, wantParents) {
				t.Errorf("the immediate parents are %+v, want %+v", got.Parents, wantParents)
			}
			wantHeld := make(map[string]bool)
			if tc.held != "" {
				wantHeld[tc.held] = true
			}
			if !reflect.DeepEqual(got.Held, wantHeld) {
				t.Errorf("the held heads are %v, want %v", got.Held, wantHeld)
			}
		})
	}

	t.Run("bounded query count", func(t *testing.T) {
		// The table above exercises the public method and its transaction. Count its queries through the helper.
		for _, tc := range []struct {
			level, folder string
			recursive     bool
		}{
			{level: "bind"},
			{recursive: true},
			{level: "bin", folder: `+bin/memories/plan%_`},
		} {
			q := &countHistoryQueries{querier: s.db}
			if _, err := readScopeHistory(q, tc.level, tc.folder, tc.recursive); err != nil {
				t.Fatal(err)
			}
			if q.count != 2 {
				t.Errorf("the scope at level %q with folder %q uses %d queries, want 2", tc.level, tc.folder, q.count)
			}
		}
	})
}

type countHistoryQueries struct {
	querier
	count int
}

func TestScopeHistoryPrefixCollisions(t *testing.T) {
	s := newStore(t)
	sharedVersion := strings.Repeat("a", 12)
	sharedDoc := strings.Repeat("b", 12)
	first := timed(sharedDoc+strings.Repeat("0", 20), nil, "scope", "fact", "first\n", 1)
	first.ID = sharedVersion + strings.Repeat("0", 52)
	next := timed(first.Doc, []string{first.ID}, first.Level, first.Name, "next\n", 2)
	other := timed(sharedDoc+strings.Repeat("1", 20), nil, "outside", "fact", "other\n", 3)
	other.ID = sharedVersion + strings.Repeat("1", 52)
	unique := timed(NewDocID(), nil, "scope", "unique", "one\n", 4)
	uniqueNext := timed(unique.Doc, []string{unique.ID}, unique.Level, unique.Name, "two\n", 5)
	insertAll(t, s, first, next, other, unique, uniqueNext)

	list, collisions, err := s.ScopeHistoryWithCollisions("scope", "", false, 12)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{uniqueNext.ID, unique.ID, next.ID, first.ID}; !slices.Equal(ids(list.Versions), want) {
		t.Errorf("the versions are %v, want %v", ids(list.Versions), want)
	}
	if want := (HistoryIDCollisions{Versions: map[string]bool{sharedVersion: true}, Documents: map[string]bool{sharedDoc: true}}); !reflect.DeepEqual(collisions, want) {
		t.Errorf("the colliding prefixes are %+v, want %+v", collisions, want)
	}
}

func (q *countHistoryQueries) Query(query string, args ...any) (*sql.Rows, error) {
	q.count++
	return q.querier.Query(query, args...)
}

func TestRowsOfAnotherMachine(t *testing.T) {
	s := newStore(t)
	theirs := Version{ID: refV1, Fields: Fields{Doc: refDoc, Kind: "memory", Name: "atanas", Body: helloHash}, Machine: "elsewhere", Time: 1}
	other := Fields{Doc: "ffeeddccbbaa99887766554433221100", Kind: "memory", Name: "other", Body: helloHash}
	fetched(t, s, []Version{theirs, {ID: VersionID(other), Fields: other, Machine: "elsewhere", Time: 2}}, "hello\n")

	local := write(t, s, Change{Parents: []string{refV1}, Kind: "memory", Name: "atanas", Body: []byte("bye\n")})
	if local.Doc != refDoc {
		t.Errorf("the version after a fetched version belongs to %s, want %s", local.Doc, refDoc)
	}
	if got, want := ids(headsOf(t, s)), []string{local.ID, VersionID(other)}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads are %v, want %v", got, want)
	}
	if got, want := historyOf(t, s, refDoc), []string{local.ID, refV1}; !reflect.DeepEqual(got, want) {
		t.Errorf("the history is %v, want %v", got, want)
	}
	for hash, want := range map[string]string{helloHash: "hello\n", local.Body: "bye\n"} {
		got, err := s.Body(hash)
		if err != nil || string(got) != want {
			t.Errorf("Body(%s) = %q, %v; want %q", hash, got, err, want)
		}
	}
	if _, err := s.Body(BodyHash([]byte("none"))); !errors.Is(err, ErrNotFound) {
		t.Errorf("Body of an unknown hash returned %v, want ErrNotFound", err)
	}
}

func TestVersionInsertedTwiceKeepsTheSmallerTuple(t *testing.T) {
	s := newStore(t)
	local := write(t, s, Change{Doc: refDoc, Kind: "memory", Name: "atanas", Body: []byte("hello\n"), Reason: "local", Session: "claude:1"})
	theirs := local
	theirs.Reason, theirs.Machine, theirs.Session, theirs.Time = "theirs", "elsewhere", "codex:2", 1
	fetched(t, s, []Version{theirs}, "hello\n")
	later := local
	later.Reason, later.Machine, later.Session, later.Time = "later", "elsewhere", "", 2
	fetched(t, s, []Version{later})

	// The fetched row has the smaller time, so it wins over the local row, and over the later row.
	if got := headsOf(t, s); len(got) != 1 || !reflect.DeepEqual(got[0], theirs) {
		t.Errorf("the heads are %+v, want the row of the smaller tuple %+v", got, theirs)
	}
	h, err := s.History(refDoc)
	if err != nil || len(h) != 1 || !reflect.DeepEqual(h[0], theirs) {
		t.Errorf("the history is %+v, %v; want the row of the smaller tuple %+v", h, err, theirs)
	}
}

func TestReopenedStoreReadsItsRows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	v := write(t, s, first("memory", "a", "hello\n"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := headsOf(t, s); len(got) != 1 || !reflect.DeepEqual(got[0], v) {
		t.Errorf("the heads of the reopened store are %+v, want %+v", got, v)
	}
	if b, err := s.Body(v.Body); err != nil || string(b) != "hello\n" {
		t.Errorf("the body of the reopened store is %q, %v; want hello", b, err)
	}
}

func TestMoveKeepsOneBodyAndRendersTheName(t *testing.T) {
	s := newStore(t)
	const text = "---\ndescription: Read when you pay.\ntype: project\nsessions:\n  - claude:1\n---\n\nPay by card.\n"
	v1 := write(t, s, first("memory", "fact", strings.Replace(text, "---\n", "---\nname: fact\n", 1)))
	moved := strings.Replace(strings.Replace(text, "---\n", "---\nname: charge\n", 1), "claude:1", "claude:2", 1)
	v2 := write(t, s, Change{Parents: []string{v1.ID}, Level: "dev/app", Kind: "memory", Name: "payments/charge", Body: []byte(moved)})

	if v2.Body != v1.Body || v2.Doc != v1.Doc {
		t.Errorf("the move has the body %s of the document %s, want the body %s of %s", v2.Body, v2.Doc, v1.Body, v1.Doc)
	}
	if n := count(t, dbOf(t, s), "content"); n != 1 {
		t.Errorf("content holds %d bodies, want 1", n)
	}
	if got := headsOf(t, s); len(got) != 1 || got[0].ID != v2.ID {
		t.Errorf("the heads are %v, want only the move %s", ids(got), v2.ID)
	}
	for _, tt := range []struct {
		v    Version
		want string
	}{
		{v1, "---\nname: fact\ndescription: Read when you pay.\ntype: project\n---\n\nPay by card.\n"},
		{v2, "---\nname: charge\ndescription: Read when you pay.\ntype: project\n---\n\nPay by card.\n"},
	} {
		got, err := s.Render(tt.v)
		if err != nil || string(got) != tt.want {
			t.Errorf("Render(%s %s) = %q, %v; want %q", tt.v.Level, tt.v.Name, got, err, tt.want)
		}
	}
}

func TestRenderOfEachKind(t *testing.T) {
	tests := []struct {
		kind, name, body, want string
	}{
		{"memory", "fact", "---\nname: old\ndescription: Read when.\ntype: user\nsessions: [a]\n---\n\nText.\n", "---\nname: fact\ndescription: Read when.\ntype: user\n---\n\nText.\n"},
		{"memory", "payments/fact", "---\ndescription: Read when.\n---\n", "---\nname: fact\ndescription: Read when.\n---\n"},
		{"plan", "sqlite-store", "---\nname: x\ndescription: Read when.\n---\n# Plan\n", "---\nname: sqlite-store\ndescription: Read when.\n---\n# Plan\n"},
		{"note", "topic/a note", "---\ndescription: Read when.\n---\n", "---\nname: \"a note\"\ndescription: Read when.\n---\n"},
		{"note", "crlf", "---\r\nname: x\r\ndescription: Read when.\r\n---\r\n", "---\r\nname: crlf\r\ndescription: Read when.\r\n---\r\n"},
		{"memory", "plain", "No frontmatter.\n", "No frontmatter.\n"},
		{"memory", "open", "---\nname: open\n", "---\nname: open\n"},
		{"skill", "voice/SKILL.md", "---\nname: voice\ndescription: Use when.\n---\n", "---\nname: voice\ndescription: Use when.\n---\n"},
		{"skill", "voice/check.sh", "#!/bin/sh\necho\n", "#!/bin/sh\necho\n"},
		{"script", "greet", "#!/bin/sh\n# Run when you greet.\necho hello\n", "#!/bin/sh\n# Run when you greet.\necho hello\n"},
		{"script", "front", "---\nname: x\n---\n", "---\nname: x\n---\n"},
		{"topic", "payments", "---\nname: payments\ndescription: Read when.\n---\n", "---\nname: payments\ndescription: Read when.\n---\n"},
		{"conventions", "conventions", "# Conventions\n", "# Conventions\n"},
		{"glossary", "glossary", "# Glossary\n", "# Glossary\n"},
	}
	s := newStore(t)
	for _, tt := range tests {
		v := write(t, s, first(tt.kind, tt.name, tt.body))
		got, err := s.Render(v)
		if err != nil || string(got) != tt.want {
			t.Errorf("Render(%s %s) = %q, %v; want %q", tt.kind, tt.name, got, err, tt.want)
		}
	}

	v := write(t, s, first("memory", "gone", "gone\n"))
	forget := write(t, s, Change{Parents: []string{v.ID}, Kind: "memory", Name: "gone", Forgotten: true})
	if _, err := s.Render(forget); !errors.Is(err, ErrNotFound) {
		t.Errorf("Render of a forget returned %v, want ErrNotFound", err)
	}
}

func TestRenderQuotesANameThatIsNoPlainString(t *testing.T) {
	tests := []struct {
		name, want string
	}{
		{"fact", "fact"},
		{"tests-before-code", "tests-before-code"},
		{"v1.2_draft", "v1.2_draft"},
		{"001", `"001"`},
		{"2026-review", `"2026-review"`},
		{"1e3", `"1e3"`},
		{"true", `"true"`},
		{"False", `"False"`},
		{"null", `"null"`},
		{"yes", `"yes"`},
		{"off", `"off"`},
		{"n", `"n"`},
		{"a note", `"a note"`},
		{"a: b", `"a: b"`},
		{"-x", `"-x"`},
		{`say "hi"`, `"say \"hi\""`},
	}
	s := newStore(t)
	for _, tt := range tests {
		v := write(t, s, first("note", "topic/"+tt.name, "---\ndescription: Read when.\n---\n"))
		got, err := s.Render(v)
		if err != nil {
			t.Fatal(err)
		}
		if want := "---\nname: " + tt.want + "\ndescription: Read when.\n---\n"; string(got) != want {
			t.Errorf("Render of the name %q = %q, want %q", tt.name, got, want)
		}
		fm, _, err := store.ParseFrontmatter(strings.NewReader(string(got)))
		if err != nil || fm.Values["name"] != tt.name {
			t.Errorf("the rendered name %q reads back as %q, %v", tt.name, fm.Values["name"], err)
		}
	}
}

func TestRenderedBodyStoresTheSameBody(t *testing.T) {
	s := newStore(t)
	for _, body := range []string{
		"---\n\nname: blank\ndescription: Read when.\n---\n\nText.\n",
		"---\nname: blank\n\ndescription: Read when.\n---\n",
		"---\nname: blank\nsessions: []\n\ndescription: Read when.\n---\n",
		"---\nname: blank\nsessions: [a]\n\ndescription: Read when.\n---\n",
		"---\nname: blank\n\nsessions:\n  - a\n\n  - b\n\ndescription: Read when.\n---\n",
		"---\ndescription: Read when.\n\n---\n",
	} {
		v := write(t, s, first("memory", "blank", body))
		rendered, err := s.Render(v)
		if err != nil {
			t.Fatal(err)
		}
		if got := StoredHash("memory", rendered); got != v.Body {
			t.Errorf("the rendered %q of %q stores the body %s, want %s", rendered, body, got, v.Body)
		}
	}
}

func TestVersionsByPrefix(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("script", "check", "1\n"))
	v2 := write(t, s, Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Body: []byte("2\n")})
	for _, v := range []Version{v1, v2} {
		for _, n := range []int{6, 12, 64} {
			got, err := s.VersionsByPrefix(v.ID[:n])
			if err != nil || len(got) != 1 || got[0].ID != v.ID {
				t.Errorf("VersionsByPrefix of %d characters of %s returned %v, %v", n, v.ID, got, err)
			}
		}
	}
	if got, err := s.VersionsByPrefix(""); err != nil || len(got) != 2 {
		t.Errorf("VersionsByPrefix of no characters returned %v, %v; want both versions", got, err)
	}
	other := "0"
	if v1.ID[0] == '0' || v2.ID[0] == '0' {
		other = "f"
		if v1.ID[0] == 'f' || v2.ID[0] == 'f' {
			other = "8"
		}
	}
	if got, err := s.VersionsByPrefix(other + "00000"); err != nil || len(got) != 0 {
		t.Errorf("VersionsByPrefix of an unknown prefix returned %v, %v; want none", got, err)
	}
}

// timed returns a version of doc that follows parents, at a level and a name, with a write time.
func timed(doc string, parents []string, level, name, body string, at int64) Version {
	f := Fields{Doc: doc, Parents: parents, Level: level, Kind: "memory", Name: name, Body: BodyHash([]byte(body))}
	if body == "" {
		f.Forgotten, f.Body = true, ""
	}
	v := Version{Fields: f, Machine: "elsewhere", Time: at}
	v.ID = VersionID(f)
	return v
}

// headsAsOf returns the ids of the heads of levels at the time at, and fails the test on an error.
func headsAsOf(t *testing.T, s *Store, levels []string, at int64) []string {
	t.Helper()
	hs, err := s.HeadsAsOf(levels, at)
	if err != nil {
		t.Fatal(err)
	}
	return ids(hs)
}

func TestHeadsAsOfATime(t *testing.T) {
	s := newStore(t)
	c := chain() // three versions, written at the times 1, 2 and 3
	insertAll(t, s, c...)
	for _, tc := range []struct {
		at   int64
		want []string
	}{
		{1, []string{c[0].ID}},
		{2, []string{c[1].ID}},
		{3, []string{c[2].ID}},
		{10, []string{c[2].ID}},
	} {
		if got := headsAsOf(t, s, []string{""}, tc.at); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("the heads at %d are %v, want %v", tc.at, got, tc.want)
		}
	}
}

func TestHeadsAsOfBeforeTheFirstVersion(t *testing.T) {
	s := newStore(t)
	insertAll(t, s, chain()...)
	if got := headsAsOf(t, s, []string{""}, 0); len(got) != 0 {
		t.Errorf("the heads before the first version are %v, want none", got)
	}
}

func TestHeadsAsOfReturnsAForget(t *testing.T) {
	s := newStore(t)
	v1 := timed(refDoc, nil, "", "fact", "1\n", 1)
	gone := timed(refDoc, []string{v1.ID}, "", "fact", "", 2)
	insertAll(t, s, v1, gone)
	hs, err := s.HeadsAsOf([]string{""}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(hs) != 1 || hs[0].ID != gone.ID || !hs[0].Forgotten {
		t.Errorf("the heads after a forget are %+v, want only the forget %s", hs, gone.ID)
	}
	if got, want := headsAsOf(t, s, []string{""}, 1), []string{v1.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads before the forget are %v, want %v", got, want)
	}
}

func TestHeadsAsOfKeepsTheGivenLevels(t *testing.T) {
	s := newStore(t)
	root := timed(refDoc, nil, "", "root", "r\n", 1)
	dev := timed("11112222333344445555666677778888", nil, "dev", "dev", "d\n", 1)
	app := timed("99990000aaaabbbbccccddddeeeeffff", nil, "dev/app", "app", "a\n", 1)
	other := timed("0123456789abcdef0123456789abcdef", nil, "other", "other", "o\n", 1)
	insertAll(t, s, root, dev, app, other)
	if got, want := headsAsOf(t, s, []string{"", "dev", "dev/app"}, 1), []string{root.ID, dev.ID, app.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads of three levels are %v, want %v", got, want)
	}
	if got := headsAsOf(t, s, nil, 1); len(got) != 0 {
		t.Errorf("the heads of no level are %v, want none", got)
	}
	// A move to another level leaves the old level with no head of the document.
	moved := timed(refDoc, []string{root.ID}, "other", "root", "r\n", 2)
	insertAll(t, s, moved)
	if got, want := headsAsOf(t, s, []string{""}, 2), []string(nil); !reflect.DeepEqual(got, want) {
		t.Errorf("the heads of the root after a move are %v, want none", got)
	}
	if got, want := headsAsOf(t, s, []string{""}, 1), []string{root.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads of the root before the move are %v, want %v", got, want)
	}
}

func TestHeadsAsOfReturnsBothHeadsOfAConflict(t *testing.T) {
	s := newStore(t)
	v1 := timed(refDoc, nil, "", "fact", "1\n", 1)
	left := timed(refDoc, []string{v1.ID}, "", "fact", "left\n", 2)
	right := timed(refDoc, []string{v1.ID}, "", "fact", "right\n", 3)
	insertAll(t, s, v1, left, right)
	want := []string{right.ID, left.ID} // the newest first
	if got := headsAsOf(t, s, []string{""}, 3); !reflect.DeepEqual(got, want) {
		t.Errorf("the heads of a conflict are %v, want %v", got, want)
	}
	if got, want := headsAsOf(t, s, []string{""}, 2), []string{left.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads before the second branch are %v, want %v", got, want)
	}
}

func TestHeadsAsOfCountsAVersionOfAnotherMachineFromItsWriteTime(t *testing.T) {
	s := newStore(t)
	local := write(t, s, first("memory", "fact", "1\n"))
	// A version of another machine arrives now, with a write time after the local one.
	theirs := timed(local.Doc, []string{local.ID}, "", "fact", "2\n", local.Time+5)
	fetched(t, s, []Version{theirs}, "2\n")
	if got, want := headsAsOf(t, s, []string{""}, local.Time+4), []string{local.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads before the write time of the fetched version are %v, want %v", got, want)
	}
	if got, want := headsAsOf(t, s, []string{""}, local.Time+5), []string{theirs.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("the heads at the write time of the fetched version are %v, want %v", got, want)
	}
}

func TestHeadsAsOfNowEqualsHeadsAt(t *testing.T) {
	s := newStore(t)
	a1 := write(t, s, first("memory", "a", "a1\n"))
	write(t, s, next(a1, "a2\n"))
	b1 := write(t, s, first("note", "b", "b1\n"))
	write(t, s, next(b1, "left\n"))
	write(t, s, next(b1, "right\n"))
	c1 := write(t, s, Change{Doc: NewDocID(), Level: "dev", Kind: "memory", Name: "c", Body: []byte("c1\n")})
	write(t, s, Change{Parents: []string{c1.ID}, Level: "dev", Kind: "memory", Name: "c", Forgotten: true})
	write(t, s, Change{Doc: NewDocID(), Level: "other", Kind: "memory", Name: "d", Body: []byte("d1\n")})
	levels := []string{"", "dev"}
	want, err := s.HeadsAt(levels)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.HeadsAsOf(levels, math.MaxInt64)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the heads as of now are %+v, want the heads of HeadsAt %+v", got, want)
	}
}
