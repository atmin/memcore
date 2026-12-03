package sqlstore

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// accept accepts the versions vs in s, and fails the test on an error.
func accept(t *testing.T, s *Store, vs ...Version) {
	t.Helper()
	if err := s.Accept(ids(vs)); err != nil {
		t.Fatalf("Accept: %v", err)
	}
}

// shownAt returns the shown version at a path of the root, and fails the test on an error.
func shownAt(t *testing.T, s *Store, kind, name string) Version {
	t.Helper()
	v, err := s.Shown("", kind, name)
	if err != nil {
		t.Fatalf("Shown %s %s: %v", kind, name, err)
	}
	return v
}

// wantNotShown checks that no version is shown at a path of the root.
func wantNotShown(t *testing.T, s *Store, kind, name string) {
	t.Helper()
	if v, err := s.Shown("", kind, name); !errors.Is(err, ErrNotFound) {
		t.Errorf("Shown %s %s returned %s, %v; want ErrNotFound", kind, name, v.ID, err)
	}
}

// acceptedConflictsOf returns the conflicts of accepted versions of s, and fails the test on an error.
func acceptedConflictsOf(t *testing.T, s *Store) []Conflict {
	t.Helper()
	cs, err := s.AcceptedConflicts()
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// shownIDs returns the sorted ids of the shown versions of the root.
func shownIDs(t *testing.T, s *Store) []string {
	t.Helper()
	vs, err := s.ShownAt([]string{""})
	if err != nil {
		t.Fatal(err)
	}
	return sortedIDs(vs...)
}

// acceptOf returns an accept row of the version v by another machine.
func acceptOf(v Version, machine string, time int64) Acceptance {
	return Acceptance{Version: v.ID, Machine: machine, Time: time}
}

func TestAcceptMakesAVersionShown(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("skill", "check/SKILL.md", "---\ndescription: Read when you check.\n---\n"))
	wantNotShown(t, s, "skill", "check/SKILL.md")
	if got := shownIDs(t, s); len(got) != 0 {
		t.Errorf("ShownAt lists %v before the accept, want nothing", got)
	}
	accept(t, s, v)
	if got := shownAt(t, s, "skill", "check/SKILL.md"); got.ID != v.ID {
		t.Errorf("Shown returned %s, want %s", got.ID, v.ID)
	}
	if got := shownIDs(t, s); !reflect.DeepEqual(got, []string{v.ID}) {
		t.Errorf("ShownAt lists %v, want %s", got, v.ID)
	}
}

func TestAcceptRefusesAKindThatDoesNotWait(t *testing.T) {
	for _, kind := range []string{"memory", "note", "plan", "glossary", "topic"} {
		s := newStore(t)
		name := "fact"
		if kind == "topic" {
			name = "memories/fact"
		}
		v := write(t, s, first(kind, name, "1\n"))
		if err := s.Accept([]string{v.ID}); !errors.Is(err, ErrRefused) {
			t.Errorf("an accept of a %s returned %v, want ErrRefused", kind, err)
		}
	}
}

func TestAcceptRefusesAnUnknownVersion(t *testing.T) {
	s := newStore(t)
	if err := s.Accept([]string{refOther}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an accept of an unknown version returned %v, want ErrNotFound", err)
	}
}

func TestAcceptOfAMixedBatchAcceptsNothing(t *testing.T) {
	s := newStore(t)
	skill := write(t, s, first("skill", "check/SKILL.md", "skill\n"))
	script := write(t, s, first("script", "check", "#!/bin/sh\n"))
	memory := write(t, s, first("memory", "fact", "1\n"))
	clearMarks(t, s)
	for _, batch := range [][]string{{skill.ID, memory.ID, script.ID}, {skill.ID, refOther}} {
		if err := s.Accept(batch); err == nil {
			t.Errorf("the batch %v is accepted, want a refusal", batch)
		}
		for _, table := range []string{"accept", "accepted", "undelivered"} {
			if rows := dump(t, s, table); len(rows) != 0 {
				t.Errorf("after the refused batch %v, the table %s holds %v, want nothing", batch, table, rows)
			}
		}
	}
}

func TestAcceptTwiceChangesNothing(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("script", "check", "#!/bin/sh\n"))
	accept(t, s, v)
	if got := marks(t, s); !slices.Contains(got, "accept "+v.ID) {
		t.Errorf("the marks after an accept are %v, want the accept of %s", got, v.ID)
	}
	clearMarks(t, s)
	before := dumpAll(t, s)
	accept(t, s, v)
	if after := dumpAll(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("a second accept changed the store from %v to %v", before, after)
	}
}

func TestAcceptOfAnOlderVersionKeepsTheNewerAccepted(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("script", "check", "1\n"))
	v2 := write(t, s, Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Body: []byte("2\n")})
	accept(t, s, v2)
	accept(t, s, v1)
	if got := shownAt(t, s, "script", "check"); got.ID != v2.ID {
		t.Errorf("Shown returned %s, want the newer %s", got.ID, v2.ID)
	}
	if cs := acceptedConflictsOf(t, s); len(cs) != 0 {
		t.Errorf("the accepted conflicts are %+v, want none", cs)
	}
}

func TestAKindThatDoesNotWaitShowsItsHead(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("memory", "fact", "1\n"))
	v2 := write(t, s, next(v1, "2\n"))
	g := write(t, s, first("glossary", "", "words\n"))
	if got := shownAt(t, s, "memory", "fact"); got.ID != v2.ID {
		t.Errorf("Shown returned %s, want the head %s", got.ID, v2.ID)
	}
	if got := shownIDs(t, s); !reflect.DeepEqual(got, sortedIDs(v2, g)) {
		t.Errorf("ShownAt lists %v, want the heads %v", got, sortedIDs(v2, g))
	}
	if vs, err := s.Unaccepted(); err != nil || len(vs) != 0 {
		t.Errorf("Unaccepted returned %v, %v; want nothing", ids(vs), err)
	}
}

func TestAForgetOfAKindThatWaitsKeepsTheAcceptedShown(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("script", "check", "#!/bin/sh\n"))
	accept(t, s, v)
	gone := write(t, s, forget(v))
	if got := shownAt(t, s, "script", "check"); got.ID != v.ID {
		t.Errorf("Shown after a forget returned %s, want the accepted %s", got.ID, v.ID)
	}
	if got, err := s.Unaccepted(); err != nil || !reflect.DeepEqual(ids(got), []string{gone.ID}) {
		t.Errorf("Unaccepted returned %v, %v; want the forget %s", ids(got), err, gone.ID)
	}
	accept(t, s, gone)
	wantNotShown(t, s, "script", "check")
	if got, err := s.Unaccepted(); err != nil || len(got) != 0 {
		t.Errorf("Unaccepted after the accept returned %v, %v; want nothing", ids(got), err)
	}
}

// twoAccepted writes a script with two children of its first version, and accepts both children.
func twoAccepted(t *testing.T, s *Store) (v1, a, b Version) {
	t.Helper()
	v1 = write(t, s, first("script", "check", "1\n"))
	a = write(t, s, Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Body: []byte("a\n")})
	b = write(t, s, Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Body: []byte("b\n")})
	accept(t, s, a, b)
	return v1, a, b
}

func TestTwoAcceptedVersionsWithNoOrderAreAConflict(t *testing.T) {
	s := newStore(t)
	v1, a, b := twoAccepted(t, s)
	cs := acceptedConflictsOf(t, s)
	if len(cs) != 1 || cs[0].Type != ConflictOfAcceptedVersions || cs[0].Doc != v1.Doc || !reflect.DeepEqual(sortedIDs(cs[0].Heads...), sortedIDs(a, b)) {
		t.Errorf("the accepted conflicts are %+v, want one conflict of the accepted versions %s and %s", cs, a.ID, b.ID)
	}
	_, err := s.Shown("", "script", "check")
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Type != ConflictOfAcceptedVersions || !reflect.DeepEqual(sortedIDs(ce.Heads...), sortedIDs(a, b)) {
		t.Errorf("Shown returned %v, want a conflict of the accepted versions %s and %s", err, a.ID, b.ID)
	}
}

func TestTwoAcceptedDocumentsOnOnePathAreAConflict(t *testing.T) {
	s := newStore(t)
	a := write(t, s, first("script", "check", "a\n"))
	b := write(t, s, first("script", "check", "b\n"))
	accept(t, s, a, b)
	cs := acceptedConflictsOf(t, s)
	if len(cs) != 1 || cs[0].Type != ConflictOfAcceptedPaths || cs[0].Kind != "script" || cs[0].Name != "check" ||
		!reflect.DeepEqual(sortedIDs(cs[0].Heads...), sortedIDs(a, b)) {
		t.Errorf("the accepted conflicts are %+v, want one conflict of accepted paths at the script check", cs)
	}
	_, err := s.Shown("", "script", "check")
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Type != ConflictOfAcceptedPaths {
		t.Errorf("Shown returned %v, want a conflict of accepted paths", err)
	}
	// The accept of a forget of one of them ends the conflict.
	accept(t, s, write(t, s, forget(a)))
	if cs := acceptedConflictsOf(t, s); len(cs) != 0 {
		t.Errorf("the accepted conflicts after an accepted forget are %+v, want none", cs)
	}
	if got := shownAt(t, s, "script", "check"); got.ID != b.ID {
		t.Errorf("Shown returned %s, want %s", got.ID, b.ID)
	}
}

func TestAnAcceptOfADescendantEndsTheConflict(t *testing.T) {
	s := newStore(t)
	_, a, b := twoAccepted(t, s)
	m := write(t, s, Change{Parents: []string{a.ID, b.ID}, Kind: "script", Name: "check", Body: []byte("m\n")})
	accept(t, s, m)
	if cs := acceptedConflictsOf(t, s); len(cs) != 0 {
		t.Errorf("the accepted conflicts after the accept of the merge are %+v, want none", cs)
	}
	if got := shownAt(t, s, "script", "check"); got.ID != m.ID {
		t.Errorf("Shown returned %s, want the merge %s", got.ID, m.ID)
	}
}

func TestConflictsDoesNotListAnAcceptedConflict(t *testing.T) {
	s := newStore(t)
	_, a, b := twoAccepted(t, s)
	m := write(t, s, Change{Parents: []string{a.ID, b.ID}, Kind: "script", Name: "check", Body: []byte("m\n")})
	if cs := conflictsOf(t, s); len(cs) != 0 {
		t.Errorf("Conflicts lists %+v, want none", cs)
	}
	if cs := acceptedConflictsOf(t, s); len(cs) != 1 {
		t.Errorf("AcceptedConflicts lists %+v, want the conflict of %s and %s", cs, a.ID, b.ID)
	}
	if h := headAt(t, s, "script", "check"); h.ID != m.ID {
		t.Errorf("Head returned %s, want the merge %s", h.ID, m.ID)
	}
}

func TestAnAcceptRowSyncs(t *testing.T) {
	a, b := newStore(t), newStore(t)
	v := write(t, a, first("script", "check", "#!/bin/sh\n# Run when you check.\n"))
	accept(t, a, v)
	var plain []byte
	if _, err := a.TakeOutgoing(func(p []byte) ([]byte, string, error) {
		plain = append(plain, p...)
		return p, "an object", nil
	}); err != nil {
		t.Fatal(err)
	}
	rows := decode(t, plain)
	if len(rows.Accepts) != 1 || rows.Accepts[0].Version != v.ID || rows.Accepts[0].Machine != a.Machine() {
		t.Fatalf("the delivered rows hold the accepts %+v, want the accept of %s by %s", rows.Accepts, v.ID, a.Machine())
	}
	ingest(t, b, object(rows))
	if got := shownAt(t, b, "script", "check"); got.ID != v.ID {
		t.Errorf("Shown on the other machine returned %s, want %s", got.ID, v.ID)
	}
	if got, want := dump(t, b, "accept"), dump(t, a, "accept"); !reflect.DeepEqual(got, want) {
		t.Errorf("the other machine holds the accepts %v, want %v", got, want)
	}
	if got := marks(t, b); len(got) != 0 {
		t.Errorf("the ingest marks %v, want nothing", got)
	}
}

func TestAnAcceptBeforeItsVersion(t *testing.T) {
	s := newStore(t)
	v := rowVersion(Fields{Doc: refDoc, Kind: "script", Name: "check", Body: helloHash}, "", "", 1)
	ingest(t, s, object(RowSet{Accepts: []Acceptance{acceptOf(v, rowsMachine, 2)}}))
	wantNotShown(t, s, "script", "check")
	ingest(t, s, object(RowSet{Bodies: [][]byte{[]byte("hello\n")}, Versions: []Version{v}}))
	if got := shownAt(t, s, "script", "check"); got.ID != v.ID {
		t.Errorf("Shown after the version arrived returned %s, want %s", got.ID, v.ID)
	}
}

func TestALateAncestorChangesTheAcceptedVersion(t *testing.T) {
	var c []Version
	var parents []string
	for i, body := range []string{"1\n", "2\n", "3\n"} {
		v := rowVersion(Fields{Doc: refDoc, Parents: parents, Kind: "script", Name: "check", Body: BodyHash([]byte(body))}, "", "", int64(i+1))
		c = append(c, v)
		parents = []string{v.ID}
	}
	s := newStore(t)
	ingest(t, s, object(RowSet{Versions: []Version{c[0], c[2]}, Accepts: []Acceptance{acceptOf(c[0], rowsMachine, 4), acceptOf(c[2], rowsMachine, 5)}}))
	if cs := acceptedConflictsOf(t, s); len(cs) != 1 || !reflect.DeepEqual(sortedIDs(cs[0].Heads...), sortedIDs(c[0], c[2])) {
		t.Errorf("without the middle version, the accepted conflicts are %+v, want one of %s and %s", cs, c[0].ID, c[2].ID)
	}
	ingest(t, s, object(RowSet{Versions: []Version{c[1]}}))
	if cs := acceptedConflictsOf(t, s); len(cs) != 0 {
		t.Errorf("after the middle version, the accepted conflicts are %+v, want none", cs)
	}
	if got := shownAt(t, s, "script", "check"); got.ID != c[2].ID {
		t.Errorf("Shown returned %s, want %s", got.ID, c[2].ID)
	}
}

func TestTheSmallerAcceptWins(t *testing.T) {
	const m1, m2 = "11111111111111111111111111111111", "22222222222222222222222222222222"
	v := rowVersion(Fields{Doc: refDoc, Kind: "script", Name: "check", Body: helloHash}, "", "", 1)
	tests := []struct {
		name           string
		smaller, other Acceptance
	}{
		{"the smaller time", acceptOf(v, m2, 1), acceptOf(v, m1, 2)},
		{"the smaller machine", acceptOf(v, m1, 1), acceptOf(v, m2, 1)},
	}
	for _, tt := range tests {
		for _, order := range [][2]Acceptance{{tt.smaller, tt.other}, {tt.other, tt.smaller}} {
			s := newStore(t)
			ingest(t, s, object(RowSet{Versions: []Version{v}, Accepts: []Acceptance{order[0]}}))
			ingest(t, s, object(RowSet{Accepts: []Acceptance{order[1]}}))
			want := []string{"[" + v.ID + " " + tt.smaller.Machine + " " + strconv.FormatInt(tt.smaller.Time, 10) + "]"}
			if got := dump(t, s, "accept"); !reflect.DeepEqual(got, want) {
				t.Errorf("%s, in the order %v: the table accept holds %v, want %v", tt.name, order, got, want)
			}
		}
		// One object with both rows encodes the smaller one.
		if got := decode(t, EncodeRows(RowSet{Accepts: []Acceptance{tt.other, tt.smaller}})).Accepts; !reflect.DeepEqual(got, []Acceptance{tt.smaller}) {
			t.Errorf("%s: the rows encode the accepts %+v, want %+v", tt.name, got, tt.smaller)
		}
	}
}

func TestMarkAllMarksTheAccepts(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("script", "check", "#!/bin/sh\n"))
	accept(t, s, v)
	clearMarks(t, s)
	if err := s.MarkAll(); err != nil {
		t.Fatal(err)
	}
	if got := marks(t, s); !slices.Contains(got, "accept "+v.ID) {
		t.Errorf("the marks after MarkAll are %v, want the accept of %s", got, v.ID)
	}
}

func TestRebuildBuildsTheAcceptedTable(t *testing.T) {
	s := newStore(t)
	_, a, b := twoAccepted(t, s)
	m := write(t, s, Change{Parents: []string{a.ID, b.ID}, Kind: "script", Name: "check", Body: []byte("m\n")})
	other := write(t, s, first("skill", "check/SKILL.md", "skill\n"))
	accept(t, s, other)
	accept(t, s, write(t, s, forget(other)))
	write(t, s, first("conventions", "", "rules\n"))
	before := dump(t, s, "accepted")
	if len(before) != 3 {
		t.Fatalf("the table accepted holds %v, want the two accepted children and the accepted forget", before)
	}
	if _, err := s.db.Exec(`DELETE FROM accepted`); err != nil {
		t.Fatal(err)
	}
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	if got := dump(t, s, "accepted"); !reflect.DeepEqual(got, before) {
		t.Errorf("the rebuilt table accepted holds %v, want %v", got, before)
	}
	accept(t, s, m)
	before = dump(t, s, "accepted")
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	if got := dump(t, s, "accepted"); !reflect.DeepEqual(got, before) || len(got) != 2 {
		t.Errorf("after a second rebuild, the table accepted holds %v, want %v", got, before)
	}
}

func TestALocalWriteAfterItsAcceptShowsTheVersion(t *testing.T) {
	s := newStore(t)
	c := Change{Doc: refDoc, Kind: "script", Name: "check", Body: []byte("hello\n")}
	f := Fields{Doc: refDoc, Kind: "script", Name: "check", Body: helloHash}
	ingest(t, s, object(RowSet{Accepts: []Acceptance{{Version: VersionID(f), Machine: rowsMachine, Time: 1}}}))
	v := write(t, s, c)
	if v.ID != VersionID(f) {
		t.Fatalf("the write made %s, want %s", v.ID, VersionID(f))
	}
	if got := shownAt(t, s, "script", "check"); got.ID != v.ID {
		t.Errorf("Shown after the local write returned %s, want %s", got.ID, v.ID)
	}
}

func TestAcceptedOfListsTheAcceptedVersionsOfADocument(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("script", "check", "1\n"))
	if as, err := s.AcceptedOf(v1.Doc); err != nil || len(as) != 0 {
		t.Errorf("AcceptedOf before an accept returned %v, %v; want nothing", as, err)
	}
	accept(t, s, v1)
	moved := write(t, s, Change{Parents: []string{v1.ID}, Kind: "script", Name: "run", Body: []byte("1\n")})
	if as, err := s.AcceptedOf(v1.Doc); err != nil || !reflect.DeepEqual(sortedIDs(as...), sortedIDs(v1)) {
		t.Errorf("AcceptedOf after an unaccepted move returned %v, %v; want %s", as, err, v1.ID)
	}
	accept(t, s, moved)
	if as, err := s.AcceptedOf(v1.Doc); err != nil || !reflect.DeepEqual(sortedIDs(as...), sortedIDs(moved)) {
		t.Errorf("AcceptedOf after the accept of the move returned %v, %v; want %s", as, err, moved.ID)
	}

	_, a, b := twoAccepted(t, s)
	if as, err := s.AcceptedOf(a.Doc); err != nil || !reflect.DeepEqual(sortedIDs(as...), sortedIDs(a, b)) {
		t.Errorf("AcceptedOf of a conflict returned %v, %v; want %s and %s", as, err, a.ID, b.ID)
	}
}

func TestAcceptedListsEveryAcceptedVersion(t *testing.T) {
	s := newStore(t)
	if vs, err := s.Accepted(); err != nil || len(vs) != 0 {
		t.Errorf("Accepted of an empty store returned %v, %v", vs, err)
	}
	dev := write(t, s, Change{Doc: NewDocID(), Level: "dev", Kind: "script", Name: "run", Body: []byte("run\n")})
	write(t, s, first("memory", "fact", "A fact.\n"))
	_, a, b := twoAccepted(t, s)
	accept(t, s, dev)

	vs, err := s.Accepted()

	if err != nil || !reflect.DeepEqual(sortedIDs(vs...), sortedIDs(dev, a, b)) {
		t.Errorf("Accepted returned %v, %v; want %s, %s and %s", vs, err, dev.ID, a.ID, b.ID)
	}
}
