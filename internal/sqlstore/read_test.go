package sqlstore

import (
	"errors"
	"path/filepath"
	"reflect"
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
