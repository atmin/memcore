package sqlstore

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// conflictsOf returns the conflicts of s, and fails the test on an error.
func conflictsOf(t *testing.T, s *Store) []Conflict {
	t.Helper()
	cs, err := s.Conflicts()
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// headAt returns the head at a path of the root, and fails the test on an error.
func headAt(t *testing.T, s *Store, kind, name string) Version {
	t.Helper()
	h, err := s.Head("", kind, name)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// forget returns the change that forgets the document of v.
func forget(v Version) Change {
	return Change{Parents: []string{v.ID}, Level: v.Level, Kind: v.Kind, Name: v.Name, Forgotten: true}
}

// sortedIDs returns the ids of vs, sorted.
func sortedIDs(vs ...Version) []string {
	return slices.Sorted(slices.Values(ids(vs)))
}

func TestTwoChildrenAreAConflictOfHeads(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("memory", "fact", "1\n"))
	a := write(t, s, next(v1, "a\n"))
	if cs := conflictsOf(t, s); len(cs) != 0 {
		t.Fatalf("one chain has the conflicts %+v, want none", cs)
	}
	b := write(t, s, next(v1, "b\n"))
	cs := conflictsOf(t, s)
	if len(cs) != 1 || cs[0].Type != ConflictOfHeads || cs[0].Doc != v1.Doc || !reflect.DeepEqual(sortedIDs(cs[0].Heads...), sortedIDs(a, b)) {
		t.Errorf("the conflicts are %+v, want one conflict of heads of %s with %s and %s", cs, v1.Doc, a.ID, b.ID)
	}
	if got := sortedIDs(headsOf(t, s)...); !reflect.DeepEqual(got, sortedIDs(a, b)) {
		t.Errorf("the heads are %v, want %s and %s", got, a.ID, b.ID)
	}
}

func TestHeadNamesBothHeads(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("memory", "fact", "1\n"))
	if h := headAt(t, s, "memory", "fact"); h.ID != v1.ID {
		t.Errorf("Head returned %s, want %s", h.ID, v1.ID)
	}
	if _, err := s.Head("", "memory", "none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Head of an empty path returned %v, want ErrNotFound", err)
	}
	a := write(t, s, next(v1, "a\n"))
	b := write(t, s, next(v1, "b\n"))
	_, err := s.Head("", "memory", "fact")
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Type != ConflictOfHeads || !strings.Contains(err.Error(), a.ID) || !strings.Contains(err.Error(), b.ID) {
		t.Errorf("Head returned %v, want a conflict of heads that names %s and %s", err, a.ID, b.ID)
	}

	// A head that moved away still makes a conflict at the old path.
	moved := write(t, s, Change{Parents: []string{b.ID}, Kind: "memory", Name: "elsewhere", Body: []byte("b\n")})
	for _, name := range []string{"fact", "elsewhere"} {
		_, err := s.Head("", "memory", name)
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), a.ID) || !strings.Contains(err.Error(), moved.ID) {
			t.Errorf("Head of %s returned %v, want a conflict of heads that names %s and %s", name, err, a.ID, moved.ID)
		}
	}
}

func TestMergeOfThreeHeads(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("memory", "fact", "1\n"))
	a := write(t, s, next(v1, "a\n"))
	b := write(t, s, next(v1, "b\n"))
	c := write(t, s, next(v1, "c\n"))
	if cs := conflictsOf(t, s); len(cs) != 1 || len(cs[0].Heads) != 3 {
		t.Fatalf("the conflicts are %+v, want one conflict of three heads", cs)
	}
	merge := write(t, s, Change{Parents: []string{c.ID, a.ID, b.ID}, Kind: "memory", Name: "fact", Body: []byte("abc\n")})
	if !reflect.DeepEqual(merge.Parents, sortedIDs(a, b, c)) {
		t.Errorf("the merge has the parents %v, want %v", merge.Parents, sortedIDs(a, b, c))
	}
	if cs := conflictsOf(t, s); len(cs) != 0 {
		t.Errorf("the conflicts after the merge are %+v, want none", cs)
	}
	if h := headAt(t, s, "memory", "fact"); h.ID != merge.ID {
		t.Errorf("Head returned %s, want the merge %s", h.ID, merge.ID)
	}
}

func TestTwoDocumentsOnOnePath(t *testing.T) {
	s := newStore(t)
	a := write(t, s, first("memory", "fact", "a\n"))
	b := write(t, s, first("memory", "fact", "b\n"))
	write(t, s, first("note", "fact", "c\n"))
	write(t, s, Change{Doc: NewDocID(), Level: "dev", Kind: "memory", Name: "fact", Body: []byte("d\n")})

	cs := conflictsOf(t, s)
	if len(cs) != 1 || cs[0].Type != ConflictOfPaths || cs[0].Level != "" || cs[0].Kind != "memory" || cs[0].Name != "fact" ||
		!reflect.DeepEqual(sortedIDs(cs[0].Heads...), sortedIDs(a, b)) {
		t.Errorf("the conflicts are %+v, want one conflict of paths at the memory fact with %s and %s", cs, a.ID, b.ID)
	}
	_, err := s.Head("", "memory", "fact")
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Type != ConflictOfPaths || !strings.Contains(err.Error(), a.Doc) || !strings.Contains(err.Error(), b.Doc) {
		t.Errorf("Head returned %v, want a conflict of paths that names %s and %s", err, a.Doc, b.Doc)
	}

	write(t, s, forget(a))
	if cs := conflictsOf(t, s); len(cs) != 0 {
		t.Errorf("the conflicts after a forget are %+v, want none", cs)
	}
	if h := headAt(t, s, "memory", "fact"); h.ID != b.ID {
		t.Errorf("Head returned %s, want %s", h.ID, b.ID)
	}
}

func TestRecreateAfterMoveIsASecondDocument(t *testing.T) {
	s := newStore(t)
	const body = "---\ndescription: Read when you pay.\n---\n\nPay by card.\n"
	a1 := write(t, s, first("memory", "fact", body))
	a2 := write(t, s, Change{Parents: []string{a1.ID}, Kind: "memory", Name: "payments/fact", Body: []byte(body)})
	b1 := write(t, s, first("memory", "fact", body))

	if b1.Doc == a1.Doc || b1.ID == a1.ID || b1.Body != a1.Body {
		t.Errorf("the second creation is %+v, want a new document and version with the body of %+v", b1, a1)
	}
	db := outbox(t, s)
	if n := count(t, db, "version"); n != 3 {
		t.Errorf("the outbox holds %d versions, want 3", n)
	}
	if n := count(t, db, "content"); n != 1 {
		t.Errorf("the outbox holds %d bodies, want 1", n)
	}
	if h := headAt(t, s, "memory", "fact"); h.ID != b1.ID {
		t.Errorf("Head of the old path returned %s, want %s", h.ID, b1.ID)
	}
	if h := headAt(t, s, "memory", "payments/fact"); h.ID != a2.ID {
		t.Errorf("Head of the new path returned %s, want %s", h.ID, a2.ID)
	}
	if cs := conflictsOf(t, s); len(cs) != 0 {
		t.Errorf("the conflicts are %+v, want none", cs)
	}
}

func TestTwoNewDocumentsLinkToEachOther(t *testing.T) {
	s := newStore(t)
	a, b := NewDocID(), NewDocID()
	ca := Change{Doc: a, Kind: "note", Name: "a", Body: []byte("---\ndescription: Read when you read " + b + ".\n---\n")}
	cb := Change{Doc: b, Kind: "note", Name: "b", Body: []byte("---\ndescription: Read when you read " + a + ".\n---\n")}
	va := write(t, s, ca)
	vb := write(t, s, cb)
	again := write(t, s, ca)
	if va.Doc != a || vb.Doc != b || again.ID != va.ID {
		t.Errorf("the writes gave %s of %s, %s of %s, and %s again; want the documents %s and %s, and one version of %s",
			va.ID, va.Doc, vb.ID, vb.Doc, again.ID, a, b, a)
	}
	if n := count(t, outbox(t, s), "version"); n != 2 {
		t.Errorf("the outbox holds %d versions, want 2", n)
	}
	for _, tt := range []struct {
		name, links string
	}{{"a", b}, {"b", a}} {
		got, err := s.Render(headAt(t, s, "note", tt.name))
		if err != nil || !strings.Contains(string(got), tt.links) {
			t.Errorf("the note %s renders as %q, %v; want a link to %s", tt.name, got, err, tt.links)
		}
	}
}

func TestForgetEmptiesThePath(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("memory", "fact", "1\n"))
	gone := write(t, s, forget(v1))
	if gone.Doc != v1.Doc || gone.Body != "" || !gone.Forgotten {
		t.Errorf("the forget is %+v, want a forget of %s with no body", gone, v1.Doc)
	}
	if _, err := s.Head("", "memory", "fact"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Head of a forgotten path returned %v, want ErrNotFound", err)
	}
	if got := ids(headsOf(t, s)); !reflect.DeepEqual(got, []string{gone.ID}) {
		t.Errorf("the heads are %v, want the forget %s", got, gone.ID)
	}
	if got := historyOf(t, s, v1.Doc); !reflect.DeepEqual(got, []string{gone.ID, v1.ID}) {
		t.Errorf("the history is %v, want the forget and the first version", got)
	}
	if cs := conflictsOf(t, s); len(cs) != 0 {
		t.Errorf("the conflicts are %+v, want none", cs)
	}
}

func TestReturnOfAForgottenDocument(t *testing.T) {
	// forgotten writes a document at the memory fact for each body, then forgets each, and returns the forgets.
	forgotten := func(t *testing.T, s *Store, bodies ...string) []Version {
		t.Helper()
		var vs, out []Version
		for _, b := range bodies {
			vs = append(vs, write(t, s, first("memory", "fact", b)))
		}
		for _, v := range vs {
			out = append(out, write(t, s, forget(v)))
		}
		return out
	}
	back := Change{Kind: "memory", Name: "fact", Body: []byte("back\n")}

	t.Run("one forgotten document", func(t *testing.T) {
		s := newStore(t)
		gone := forgotten(t, s, "1\n")[0]
		v := write(t, s, back)
		if v.Doc != gone.Doc || !reflect.DeepEqual(v.Parents, []string{gone.ID}) {
			t.Errorf("a write without a document gave %s with the parents %v, want the document %s after the forget %s",
				v.Doc, v.Parents, gone.Doc, gone.ID)
		}
		if h := headAt(t, s, "memory", "fact"); h.ID != v.ID {
			t.Errorf("Head returned %s, want %s", h.ID, v.ID)
		}
	})

	t.Run("no forgotten document", func(t *testing.T) {
		s := newStore(t)
		v := write(t, s, back)
		if !hexID.MatchString(v.Doc) || len(v.Parents) != 0 {
			t.Errorf("a write without a document gave the document %q with the parents %v, want a new document id", v.Doc, v.Parents)
		}
		other := write(t, s, Change{Kind: "memory", Name: "other", Body: []byte("back\n")})
		if other.Doc == v.Doc {
			t.Errorf("two writes without a document gave one document %s", v.Doc)
		}
	})

	t.Run("a new document id at the path of a forgotten document", func(t *testing.T) {
		s := newStore(t)
		gone := forgotten(t, s, "1\n")[0]
		c := back
		c.Doc = NewDocID()
		v := write(t, s, c)
		if v.Doc != c.Doc || len(v.Parents) != 0 {
			t.Errorf("a write with a new document gave %s with the parents %v, want a first version of %s", v.Doc, v.Parents, c.Doc)
		}
		if got := sortedIDs(headsOf(t, s)...); !reflect.DeepEqual(got, sortedIDs(gone, v)) {
			t.Errorf("the heads are %v, want the forget %s and the new version %s", got, gone.ID, v.ID)
		}
	})

	t.Run("a body holds its own new document id", func(t *testing.T) {
		s := newStore(t)
		forgotten(t, s, "1\n")
		doc := NewDocID()
		body := "---\ndescription: Read when you follow the link to " + doc + ".\n---\n"
		write(t, s, Change{Doc: doc, Kind: "memory", Name: "fact", Body: []byte(body)})
		h := headAt(t, s, "memory", "fact")
		if h.Doc != doc {
			t.Errorf("Head returned a version of %s, want the new document %s", h.Doc, doc)
		}
		if got, err := s.Render(h); err != nil || !strings.Contains(string(got), doc) {
			t.Errorf("the head renders as %q, %v; want the link to %s", got, err, doc)
		}
	})

	t.Run("a forgotten document returns by its id at another path", func(t *testing.T) {
		s := newStore(t)
		gone := forgotten(t, s, "1\n")[0]
		v := write(t, s, Change{Doc: gone.Doc, Kind: "memory", Name: "other", Body: []byte("back\n")})
		if v.Doc != gone.Doc || !reflect.DeepEqual(v.Parents, []string{gone.ID}) {
			t.Errorf("a write that names %s gave %s with the parents %v, want the document after the forget %s", gone.Doc, v.Doc, v.Parents, gone.ID)
		}
		if _, err := s.Write(Change{Doc: v.Doc, Kind: "memory", Name: "third", Body: []byte("again\n")}); !errors.Is(err, ErrRefused) {
			t.Errorf("a write without parents that names a live document returned %v, want ErrRefused", err)
		}
	})

	t.Run("two forgotten documents", func(t *testing.T) {
		s := newStore(t)
		gone := forgotten(t, s, "a\n", "b\n")
		a, b := gone[0], gone[1]
		_, err := s.Write(back)
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), a.Doc) || !strings.Contains(err.Error(), b.Doc) {
			t.Errorf("a write without a document returned %v, want ErrRefused that names %s and %s", err, a.Doc, b.Doc)
		}
		c := back
		c.Doc = b.Doc
		v := write(t, s, c)
		if v.Doc != b.Doc || !reflect.DeepEqual(v.Parents, []string{b.ID}) {
			t.Errorf("a write that names %s gave %s with the parents %v, want the document after the forget %s", b.Doc, v.Doc, v.Parents, b.ID)
		}

		s = newStore(t)
		forgotten(t, s, "a\n", "b\n")
		c.Doc = NewDocID()
		v = write(t, s, c)
		if v.Doc != c.Doc || len(v.Parents) != 0 {
			t.Errorf("a write with a new document gave %s with the parents %v, want a first version of %s", v.Doc, v.Parents, c.Doc)
		}
	})

	t.Run("a repeated first write", func(t *testing.T) {
		s := newStore(t)
		c := first("memory", "fact", "1\n")
		v1 := write(t, s, c)
		gone := write(t, s, forget(v1))
		again := write(t, s, c)
		if again.ID != v1.ID {
			t.Errorf("the repeated first write gave %s, want the first version %s", again.ID, v1.ID)
		}
		if got := ids(headsOf(t, s)); !reflect.DeepEqual(got, []string{gone.ID}) {
			t.Errorf("the heads are %v, want the forget %s", got, gone.ID)
		}
	})

	t.Run("a live document holds the path", func(t *testing.T) {
		s := newStore(t)
		gone := write(t, s, first("memory", "fact", "a\n"))
		live := write(t, s, first("memory", "fact", "live\n"))
		gone = write(t, s, forget(gone))
		for _, c := range []Change{
			{Doc: gone.Doc, Kind: "memory", Name: "fact", Body: []byte("back\n")},
			{Parents: []string{gone.ID}, Kind: "memory", Name: "fact", Body: []byte("back\n")},
		} {
			if _, err := s.Write(c); !errors.Is(err, ErrRefused) {
				t.Errorf("a write with the document %q and the parents %v returned %v, want ErrRefused", c.Doc, c.Parents, err)
			}
		}
		if h := headAt(t, s, "memory", "fact"); h.ID != live.ID {
			t.Errorf("Head returned %s, want the live document %s", h.ID, live.ID)
		}
		// A write without a document starts a new document, and the forgotten one stays forgotten.
		v := write(t, s, back)
		if v.Doc == gone.Doc || v.Doc == live.Doc || len(v.Parents) != 0 {
			t.Errorf("a write without a document gave %s with the parents %v, want a new document", v.Doc, v.Parents)
		}
		// The forgotten document returns at another path.
		elsewhere := write(t, s, Change{Parents: []string{gone.ID}, Kind: "memory", Name: "other", Body: []byte("back\n")})
		if elsewhere.Doc != gone.Doc {
			t.Errorf("the return at another path belongs to %s, want %s", elsewhere.Doc, gone.Doc)
		}
	})
}

// purge marks hash as purged in the outbox or the copy of s.
func purge(t *testing.T, s *Store, file, hash string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(s.dir, file))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO purged (hash, time) VALUES (?, 1)`, hash); err != nil {
		t.Fatal(err)
	}
}

func TestPurgedHashHidesBodyAndSummary(t *testing.T) {
	const secret = "#!/bin/sh\n# Run when you leak.\necho secret\n"
	hash := BodyHash([]byte(secret))
	for _, tt := range []struct{ body, mark string }{
		{outboxFile, outboxFile},
		{outboxFile, copyFile},
		{copyFile, outboxFile},
		{copyFile, copyFile},
	} {
		s := newStore(t)
		var v Version
		if tt.body == outboxFile {
			v = write(t, s, first("script", "leak", secret))
		} else {
			v = Version{Fields: Fields{Doc: refDoc, Kind: "script", Name: "leak", Body: hash}, Machine: "m", Time: 1}
			v.ID = VersionID(v.Fields)
			fillCopy(t, s, []Version{v})
			db, err := sql.Open("sqlite", filepath.Join(s.dir, copyFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := insertBody(db, []byte(secret), "script", describe("script", []byte(secret))); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}
		if d, err := s.Description(hash, "script"); err != nil || d != "Run when you leak." {
			t.Fatalf("body in %s: the description is %q, %v; want the comment line", tt.body, d, err)
		}
		purge(t, s, tt.mark, hash)

		if b, err := s.Body(hash); !errors.Is(err, ErrPurged) {
			t.Errorf("body in %s, mark in %s: Body returned %q, %v; want ErrPurged", tt.body, tt.mark, b, err)
		}
		if d, err := s.Description(hash, "script"); !errors.Is(err, ErrPurged) {
			t.Errorf("body in %s, mark in %s: Description returned %q, %v; want ErrPurged", tt.body, tt.mark, d, err)
		}
		if b, err := s.Render(v); !errors.Is(err, ErrPurged) {
			t.Errorf("body in %s, mark in %s: Render returned %q, %v; want ErrPurged", tt.body, tt.mark, b, err)
		}
		if got := ids(headsOf(t, s)); !reflect.DeepEqual(got, []string{v.ID}) {
			t.Errorf("body in %s, mark in %s: the heads are %v, want the version %s", tt.body, tt.mark, got, v.ID)
		}
	}
}

func TestWriteRefusesAPurgedBody(t *testing.T) {
	const memory = "---\nname: leak\ndescription: Read when you leak.\nsessions: [a]\n---\n\nsecret\n"
	stored := storedBody("memory", []byte(memory))
	for _, file := range []string{outboxFile, copyFile} {
		s := newStore(t)
		purge(t, s, file, BodyHash(stored))
		if _, err := s.Write(first("memory", "leak", memory)); !errors.Is(err, ErrPurged) {
			t.Errorf("mark in %s: a write of the purged body returned %v, want ErrPurged", file, err)
		}
		v := write(t, s, first("memory", "leak", "clean\n"))
		if _, err := s.Write(next(v, string(stored))); !errors.Is(err, ErrPurged) {
			t.Errorf("mark in %s: a later version with the purged body returned %v, want ErrPurged", file, err)
		}
		if _, err := s.Write(forget(v)); err != nil {
			t.Errorf("mark in %s: a forget returned %v, want no error", file, err)
		}
		db := outbox(t, s)
		if n := count(t, db, "content WHERE hash = ?", BodyHash(stored)); n != 0 {
			t.Errorf("mark in %s: the outbox holds the purged body", file)
		}
	}
}

func TestTwoDocumentsWithThreeHeadsOnOnePath(t *testing.T) {
	s := newStore(t)
	a := write(t, s, first("memory", "fact", "a\n"))
	a1 := write(t, s, next(a, "a1\n"))
	a2 := write(t, s, next(a, "a2\n"))
	b := write(t, s, first("memory", "fact", "b\n"))

	cs := conflictsOf(t, s)
	if len(cs) != 2 || cs[0].Type != ConflictOfHeads || cs[0].Doc != a.Doc || cs[1].Type != ConflictOfPaths ||
		!reflect.DeepEqual(sortedIDs(cs[1].Heads...), sortedIDs(a1, a2, b)) {
		t.Errorf("the conflicts are %+v, want a conflict of heads of %s, and a conflict of paths with three heads", cs, a.Doc)
	}
	_, err := s.Head("", "memory", "fact")
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Type != ConflictOfPaths || !strings.Contains(err.Error(), "2 documents") {
		t.Errorf("Head returned %v, want a conflict of paths of 2 documents", err)
	}
}
