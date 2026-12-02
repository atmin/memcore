package sqlstore

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// marks returns the undelivered rows of s, as "table key", sorted.
func marks(t *testing.T, s *Store) []string {
	t.Helper()
	return texts(t, s.db, `SELECT tbl || ' ' || key FROM undelivered ORDER BY tbl, key`)
}

// clearMarks removes every mark of s, as a delivery does.
func clearMarks(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.db.Exec(`DELETE FROM undelivered`); err != nil {
		t.Fatal(err)
	}
}

// sortedTexts returns the texts, sorted.
func sortedTexts(texts ...string) []string {
	return slices.Sorted(slices.Values(texts))
}

// dump returns every row of table in s, each as the text of its columns, sorted.
func dump(t *testing.T, s *Store, table string) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT * FROM ` + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%v", values))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestWriteMarksItsRows(t *testing.T) {
	s := newStore(t)
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{"claude:1", "codex:2"}
	v1 := write(t, s, c)
	v2 := write(t, s, next(v1, "2\n"))
	gone := write(t, s, forget(v2))
	want := sortedTexts(
		"version "+v1.ID, "version "+v2.ID, "version "+gone.ID,
		"content "+v1.Body, "content "+v2.Body,
		"provenance "+v1.Doc+" claude:1", "provenance "+v1.Doc+" codex:2",
	)
	if got := marks(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("the marks are %v, want %v", got, want)
	}

	// A new version of a stored body marks only its version.
	clearMarks(t, s)
	other := write(t, s, first("note", "other", "1\n"))
	if got, want := marks(t, s), sortedTexts("version "+other.ID); !reflect.DeepEqual(got, want) {
		t.Errorf("a new version of a stored body marks %v, want %v", got, want)
	}
}

func TestARepeatedWriteMarksNothing(t *testing.T) {
	s := newStore(t)
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{"claude:1"}
	v := write(t, s, c)
	clearMarks(t, s)
	if again := write(t, s, c); again.ID != v.ID {
		t.Fatalf("the repeated write gave %s, want %s", again.ID, v.ID)
	}
	if got := marks(t, s); len(got) != 0 {
		t.Errorf("a repeated write marks %v, want nothing", got)
	}

	// A new session of a repeated write is marked.
	c.Sessions = []string{"claude:1", "claude:2"}
	write(t, s, c)
	if got, want := marks(t, s), []string{"provenance " + v.Doc + " claude:2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("a repeated write with a new session marks %v, want %v", got, want)
	}
}

func TestAddSessionsMarksNewSessions(t *testing.T) {
	s := newStore(t)
	doc := NewDocID()
	if err := s.AddSessions(doc, []string{"claude:1", "codex:1"}); err != nil {
		t.Fatal(err)
	}
	if got, want := marks(t, s), []string{"provenance " + doc + " claude:1", "provenance " + doc + " codex:1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the marks are %v, want %v", got, want)
	}
	clearMarks(t, s)
	if err := s.AddSessions(doc, []string{"codex:1", "claude:2"}); err != nil {
		t.Fatal(err)
	}
	if got, want := marks(t, s), []string{"provenance " + doc + " claude:2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the marks after a second add are %v, want %v", got, want)
	}
}

func TestWriteRefusesABodyOverTheLimit(t *testing.T) {
	s := newStore(t)
	full := strings.Repeat("a", maxBody)
	v := write(t, s, first("script", "full", full))
	if b, err := s.Body(v.Body); err != nil || len(b) != maxBody {
		t.Fatalf("the body of %d bytes reads back with %d bytes, %v", maxBody, len(b), err)
	}
	for _, c := range []Change{
		first("script", "over", full+"a"),
		next(v, full+"b"),
	} {
		if _, err := s.Write(c); !errors.Is(err, ErrRefused) {
			t.Errorf("a body of %d bytes returned %v, want ErrRefused", len(c.Body), err)
		}
	}
	if n := count(t, dbOf(t, s), "version"); n != 1 {
		t.Errorf("the store holds %d versions, want 1", n)
	}
	if n := count(t, dbOf(t, s), "content"); n != 1 {
		t.Errorf("the store holds %d bodies, want 1", n)
	}
}

// reasonFor returns the length of a reason that makes the record of v hold exactly maxRecord bytes.
func reasonFor(t *testing.T, v Version) int {
	t.Helper()
	for n := maxRecord - recordLen("version", versionFields(v)); n > 0; n-- {
		v.Reason = strings.Repeat("r", n)
		if recordLen("version", versionFields(v)) == maxRecord {
			return n
		}
	}
	t.Fatal("no reason fills the record")
	return 0
}

func TestWriteRefusesAVersionRecordOverTheLimit(t *testing.T) {
	s := newStore(t)
	c := first("memory", "fact", "1\n")
	// A write takes the time of the clock, which has 19 digits in nanoseconds until the year 2286.
	n := reasonFor(t, Version{Fields: Fields{Doc: c.Doc, Kind: c.Kind, Name: c.Name, Body: BodyHash(c.Body)}, Machine: s.Machine(), Time: 1e18})

	c.Reason = strings.Repeat("r", n+1)
	if _, err := s.Write(c); !errors.Is(err, ErrRefused) {
		t.Errorf("a record of %d bytes returned %v, want ErrRefused", maxRecord+1, err)
	}
	if n := count(t, dbOf(t, s), "version"); n != 0 {
		t.Errorf("the store holds %d versions, want none", n)
	}
	c.Reason = strings.Repeat("r", n)
	v := write(t, s, c)
	if got := recordLen("version", versionFields(v)); got != maxRecord {
		t.Errorf("the stored record holds %d bytes, want %d", got, maxRecord)
	}
}

func TestAddSessionsRefusesASessionOverTheLimit(t *testing.T) {
	s := newStore(t)
	doc := NewDocID()
	n := maxRecord - recordLen("provenance", sessionFields(doc, ""))
	for recordLen("provenance", sessionFields(doc, strings.Repeat("s", n))) > maxRecord {
		n--
	}
	full, over := strings.Repeat("s", n), strings.Repeat("s", n+1)
	if got := recordLen("provenance", sessionFields(doc, full)); got != maxRecord {
		t.Fatalf("the full session makes a record of %d bytes, want %d", got, maxRecord)
	}

	if err := s.AddSessions(doc, []string{"claude:1", over}); !errors.Is(err, ErrRefused) {
		t.Errorf("AddSessions of a record of %d bytes returned %v, want ErrRefused", maxRecord+1, err)
	}
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{over}
	if _, err := s.Write(c); !errors.Is(err, ErrRefused) {
		t.Errorf("a write with a session of a record of %d bytes returned %v, want ErrRefused", maxRecord+1, err)
	}
	if n := count(t, dbOf(t, s), "provenance"); n != 0 {
		t.Errorf("provenance holds %d rows, want none", n)
	}
	if err := s.AddSessions(doc, []string{full}); err != nil {
		t.Errorf("AddSessions of a record of %d bytes returned %v", maxRecord, err)
	}
}

func TestRebuildKeepsTheSyncTables(t *testing.T) {
	s := newStore(t)
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{"claude:1"}
	v := write(t, s, c)
	for _, q := range []string{
		`INSERT INTO outgoing (name, bytes) VALUES ('a', x'00')`,
		`INSERT INTO outgoing_row (name, tbl, key) VALUES ('a', 'version', '` + v.ID + `')`,
		`INSERT INTO ingested (name) VALUES ('live/b')`,
		`INSERT INTO ingested_body (name, hash) VALUES ('live/b', '` + v.Body + `')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	tables := []string{"undelivered", "outgoing", "outgoing_row", "ingested", "ingested_body"}
	before := map[string][]string{}
	for _, table := range tables {
		before[table] = dump(t, s, table)
	}
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		got := dump(t, s, table)
		if len(got) == 0 || !reflect.DeepEqual(got, before[table]) {
			t.Errorf("after a rebuild, the table %s holds %v, want %v", table, got, before[table])
		}
	}
}

// ingestNames counts the objects of the tests, so each gets its own name.
var ingestNames int

// object returns an object of a fetch with rows, under a new name.
func object(rows RowSet) IngestObject {
	ingestNames++
	return IngestObject{Name: fmt.Sprintf("live/%064x", ingestNames), Rows: rows}
}

// ingest runs one pass with objects, and fails the test on an error.
func ingest(t *testing.T, s *Store, objects ...IngestObject) {
	t.Helper()
	if err := s.IngestPass(objects); err != nil {
		t.Fatalf("IngestPass: %v", err)
	}
}

// isIngested reports whether s records the object name as ingested.
func isIngested(t *testing.T, s *Store, name string) bool {
	t.Helper()
	got, err := s.Ingested([]string{name})
	if err != nil {
		t.Fatal(err)
	}
	return got[name]
}

// storedRow returns the stored row of the version id.
func storedRow(t *testing.T, s *Store, id string) Version {
	t.Helper()
	v, ok, err := versionByID(s.db, id)
	if err != nil || !ok {
		t.Fatalf("find the version %s: %v, %v", id, ok, err)
	}
	return v
}

func TestIngestMergesTheSmallerTuple(t *testing.T) {
	const m1, m2 = "11111111111111111111111111111111", "22222222222222222222222222222222"
	f := Fields{Doc: refDoc, Kind: "memory", Name: "fact", Body: helloHash}
	row := func(time int64, machine, session, reason string) Version {
		return Version{ID: VersionID(f), Fields: f, Time: time, Machine: machine, Session: session, Reason: reason}
	}
	tests := []struct {
		name           string
		smaller, other Version
	}{
		{"the smaller time", row(1, m2, "b", "b"), row(2, m1, "a", "a")},
		{"the smaller machine", row(1, m1, "b", "b"), row(1, m2, "a", "a")},
		{"the smaller session", row(1, m1, "a", "b"), row(1, m1, "b", "a")},
		{"an absent session", row(1, m1, "", "b"), row(1, m1, "a", "a")},
		{"the smaller reason", row(1, m1, "a", "a"), row(1, m1, "a", "b")},
		{"an absent reason", row(1, m1, "a", ""), row(1, m1, "a", "a")},
	}
	for _, tt := range tests {
		for _, order := range [][2]Version{{tt.smaller, tt.other}, {tt.other, tt.smaller}} {
			s := newStore(t)
			ingest(t, s, object(RowSet{Versions: []Version{order[0]}}))
			ingest(t, s, object(RowSet{Versions: []Version{order[1]}}))
			if got := storedRow(t, s, tt.smaller.ID); !reflect.DeepEqual(got, tt.smaller) {
				t.Errorf("%s: after %+v and %+v the row is %+v, want %+v", tt.name, order[0], order[1], got, tt.smaller)
			}
		}
		// Both rows in one pass.
		s := newStore(t)
		ingest(t, s, object(RowSet{Versions: []Version{tt.other}}), object(RowSet{Versions: []Version{tt.smaller}}))
		if got := storedRow(t, s, tt.smaller.ID); !reflect.DeepEqual(got, tt.smaller) {
			t.Errorf("%s: after one pass the row is %+v, want %+v", tt.name, got, tt.smaller)
		}
	}
}

// purgeTime returns the time of the purge of hash in s, and -1 when s holds none.
func purgeTime(t *testing.T, s *Store, hash string) int64 {
	t.Helper()
	var n int64
	found, err := queryOne(s.db, &n, `SELECT time FROM purged WHERE hash = ?`, hash)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		return -1
	}
	return n
}

func TestIngestKeepsTheSmallerPurgeTime(t *testing.T) {
	s := newStore(t)
	for _, tt := range []struct{ time, want int64 }{{5, 5}, {3, 3}, {9, 3}, {3, 3}} {
		ingest(t, s, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: tt.time}}}))
		if got := purgeTime(t, s, secretHash); got != tt.want {
			t.Errorf("after a purge at %d, the purge time is %d, want %d", tt.time, got, tt.want)
		}
	}
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 2}}}), object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}}))
	if got := purgeTime(t, s, secretHash); got != 1 {
		t.Errorf("after one pass with two purges, the purge time is %d, want 1", got)
	}
}

// secretRows returns a version of the body secret\n of the kind script, and its body.
func secretRows() RowSet {
	v := rowVersion(Fields{Doc: refDoc, Kind: "script", Name: "leak", Body: secretHash}, "", "", 1)
	return RowSet{Bodies: [][]byte{[]byte("secret\n")}, Versions: []Version{v}}
}

func TestIngestAppliesPurgesFirst(t *testing.T) {
	// The body comes before its purge, in one pass.
	s := newStore(t)
	ingest(t, s, object(secretRows()), object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}}))
	if n := count(t, s.db, "content"); n != 0 {
		t.Errorf("the store holds %d bodies, want none", n)
	}
	if n := count(t, s.db, "summary"); n != 0 {
		t.Errorf("the store holds %d summaries, want none", n)
	}
	if n := count(t, s.db, "version"); n != 1 {
		t.Errorf("the store holds %d versions, want the version of the purged body", n)
	}

	// The body came in an earlier pass: the purge removes it and its summary.
	s = newStore(t)
	ingest(t, s, object(secretRows()))
	if n := count(t, s.db, "content"); n != 1 {
		t.Fatalf("the store holds %d bodies, want 1", n)
	}
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}}))
	if n := count(t, s.db, "content WHERE hash = ?", secretHash); n != 0 {
		t.Errorf("the purge left the body")
	}
	if n := count(t, s.db, "summary WHERE hash = ?", secretHash); n != 0 {
		t.Errorf("the purge left the summary of the body")
	}
}

func TestIngestRefusesAPurgedBody(t *testing.T) {
	s := newStore(t)
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}}))
	ingest(t, s, object(secretRows()), object(RowSet{Bodies: [][]byte{[]byte("hello\n")}}))
	if got := texts(t, s.db, `SELECT hash FROM content`); !reflect.DeepEqual(got, []string{helloHash}) {
		t.Errorf("the store holds the bodies %v, want only %s", got, helloHash)
	}
	if _, err := s.Body(secretHash); !errors.Is(err, ErrPurged) {
		t.Errorf("Body of the purged hash returned %v, want ErrPurged", err)
	}
}

func TestIngestDoesNotRecordAnObjectWithAPurgedBody(t *testing.T) {
	s := newStore(t)
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}}))
	rows := secretRows()
	rows.Bodies = append(rows.Bodies, []byte("hello\n"))
	rows.Sessions = []Provenance{{Doc: refDoc, Session: "claude:1"}}
	dirty, clean := object(rows), object(RowSet{Bodies: [][]byte{[]byte("bye\n")}})
	ingest(t, s, dirty, clean)
	if isIngested(t, s, dirty.Name) {
		t.Errorf("the object with a purged body is recorded as ingested")
	}
	if !isIngested(t, s, clean.Name) {
		t.Errorf("the clean object is not recorded as ingested")
	}
	// The other rows of the object are in the store.
	if n := count(t, s.db, "content WHERE hash = ?", helloHash); n != 1 {
		t.Errorf("the other body of the object is not in the store")
	}
	if n := count(t, s.db, "version"); n != 1 {
		t.Errorf("the store holds %d versions, want the version of the object", n)
	}
	if got := sessionsOf(t, s, refDoc); !reflect.DeepEqual(got, []string{"claude:1"}) {
		t.Errorf("the sessions are %v, want the session of the object", got)
	}
	if got := texts(t, s.db, `SELECT name || ' ' || hash FROM ingested_body`); !reflect.DeepEqual(got, []string{clean.Name + " " + byeHash}) {
		t.Errorf("ingested_body holds %v, want only the body of the clean object", got)
	}
}

func TestANewPurgeForgetsTheObjectsOfItsBody(t *testing.T) {
	s := newStore(t)
	held, other := object(secretRows()), object(RowSet{Bodies: [][]byte{[]byte("hello\n")}})
	ingest(t, s, held, other)
	if !isIngested(t, s, held.Name) || !isIngested(t, s, other.Name) {
		t.Fatalf("the objects are not recorded as ingested")
	}
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}}))
	if isIngested(t, s, held.Name) {
		t.Errorf("the object of the purged body is still recorded as ingested")
	}
	if !isIngested(t, s, other.Name) {
		t.Errorf("the other object is no longer recorded as ingested")
	}
	if n := count(t, s.db, "ingested_body WHERE name = ?", held.Name); n != 0 {
		t.Errorf("ingested_body holds %d rows of the forgotten object, want none", n)
	}

	// An object that arrives again after the purge is not recorded.
	ingest(t, s, held)
	if isIngested(t, s, held.Name) {
		t.Errorf("the object of the purged body is recorded again")
	}
}

// dumpAll returns every row of every table of s.
func dumpAll(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, table := range texts(t, s.db, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`) {
		out[table] = dump(t, s, table)
	}
	return out
}

func TestIngestIsOneTransaction(t *testing.T) {
	s := newStore(t)
	write(t, s, first("memory", "local", "local\n"))
	ingest(t, s, object(RowSet{Bodies: [][]byte{[]byte("bye\n")}}))
	before := dumpAll(t, s)

	wrong := rowVersion(Fields{Doc: refDoc, Kind: "memory", Name: "fact", Body: helloHash}, "", "", 1)
	wrong.ID = refOther
	err := s.IngestPass([]IngestObject{
		object(RowSet{Purges: []Purge{{Hash: byeHash, Time: 1}}, Sessions: []Provenance{{Doc: refDoc, Session: "claude:1"}}}),
		object(secretRows()),
		object(RowSet{Bodies: [][]byte{[]byte("hello\n")}, Versions: []Version{wrong}}),
	})
	if !errors.Is(err, ErrRefused) {
		t.Errorf("a pass with a wrong version id returned %v, want ErrRefused", err)
	}
	if after := dumpAll(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("the refused pass changed the store:\n%v\nwant\n%v", after, before)
	}
}

func TestIngestMarksNothing(t *testing.T) {
	s := newStore(t)
	rows := secretRows()
	rows.Sessions = []Provenance{{Doc: refDoc, Session: "claude:1"}}
	rows.Purges = []Purge{{Hash: byeHash, Time: 1}}
	ingest(t, s, object(rows))
	if got := marks(t, s); len(got) != 0 {
		t.Errorf("a pass marks %v, want nothing", got)
	}
}

func TestIngestKeepsTheHeadTable(t *testing.T) {
	c := chain()
	for _, order := range [][]int{{2, 1, 0}, {2, 0, 1}, {1, 2, 0}, {0, 2, 1}} {
		s := newStore(t)
		for _, n := range order {
			ingest(t, s, object(RowSet{Versions: []Version{c[n]}}))
			wantDerivedTables(t, s, fmt.Sprintf("the pass of %d in the order %v", n, order))
		}
		if got := headTable(t, s); len(got) != 1 || got[0].Version != c[2].ID {
			t.Errorf("the order %v gives the heads %+v, want only %s", order, got, c[2].ID)
		}

		// The same versions in one pass.
		s = newStore(t)
		var objects []IngestObject
		for _, n := range order {
			objects = append(objects, object(RowSet{Versions: []Version{c[n]}}))
		}
		ingest(t, s, objects...)
		wantDerivedTables(t, s, fmt.Sprintf("one pass in the order %v", order))
	}
}

// wantRebuiltSummary checks that the table summary of s equals the table that Rebuild makes.
func wantRebuiltSummary(t *testing.T, s *Store, after string) {
	t.Helper()
	got := summaryTable(t, s)
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	if want := summaryTable(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("after %s, the table summary is %v, want the rebuilt %v", after, got, want)
	}
}

func TestIngestKeepsTheSummaryTable(t *testing.T) {
	const script = "#!/bin/sh\n# Run when you check.\n"
	const memory = "---\ndescription: Read when you test.\n---\n\nText.\n"
	scriptHash, memoryHash := BodyHash([]byte(script)), BodyHash([]byte(memory))
	asScript := rowVersion(Fields{Doc: refDoc, Kind: "script", Name: "check", Exec: true, Body: scriptHash}, "", "", 1)
	asSkill := rowVersion(Fields{Doc: refOther[:32], Kind: "skill", Name: "check/check.sh", Body: scriptHash}, "", "", 2)
	fact := rowVersion(Fields{Doc: refDoc[1:] + "0", Kind: "memory", Name: "fact", Body: memoryHash}, "", "", 3)
	tests := []struct {
		name   string
		passes []RowSet
		want   int // the count of summaries at the end
	}{
		{"a body before its version", []RowSet{{Bodies: [][]byte{[]byte(memory)}}, {Versions: []Version{fact}}}, 1},
		{"a version before its body", []RowSet{{Versions: []Version{fact}}, {Bodies: [][]byte{[]byte(memory)}}}, 1},
		{"a version and its body in one pass", []RowSet{{Versions: []Version{fact}, Bodies: [][]byte{[]byte(memory)}}}, 1},
		{"one body under two kinds, the body first", []RowSet{{Bodies: [][]byte{[]byte(script)}}, {Versions: []Version{asScript}}, {Versions: []Version{asSkill}}}, 2},
		{"one body under two kinds, the body last", []RowSet{{Versions: []Version{asScript, asSkill}}, {Bodies: [][]byte{[]byte(script)}}}, 2},
		{"a purge", []RowSet{{Versions: []Version{asScript, fact}, Bodies: [][]byte{[]byte(script), []byte(memory)}}, {Purges: []Purge{{Hash: scriptHash, Time: 1}}}}, 1},
		{"a purge before the body", []RowSet{{Purges: []Purge{{Hash: scriptHash, Time: 1}}}, {Versions: []Version{asScript}, Bodies: [][]byte{[]byte(script)}}}, 0},
	}
	for _, tt := range tests {
		s := newStore(t)
		for i, rows := range tt.passes {
			ingest(t, s, object(rows))
			wantRebuiltSummary(t, s, fmt.Sprintf("%s, the pass %d", tt.name, i+1))
		}
		if n := len(summaryTable(t, s)); n != tt.want {
			t.Errorf("%s: the table summary holds %d rows, want %d", tt.name, n, tt.want)
		}
	}

	// A fetched version without its body, then a local write of the body under another kind, then the body.
	s := newStore(t)
	ingest(t, s, object(RowSet{Versions: []Version{asScript}}))
	write(t, s, Change{Doc: refOther[:32], Kind: "skill", Name: "check/check.sh", Body: []byte(script)})
	wantRebuiltSummary(t, s, "a local write of the body of a fetched version")
	ingest(t, s, object(RowSet{Bodies: [][]byte{[]byte(script)}}))
	wantRebuiltSummary(t, s, "a fetch of a body that a local write stored")
	if n := len(summaryTable(t, s)); n != 2 {
		t.Errorf("the table summary holds %d rows, want 2", n)
	}

	// A local write, and then a version of another kind with the same body.
	s = newStore(t)
	write(t, s, Change{Doc: refDoc, Kind: "script", Name: "check", Exec: true, Body: []byte(script)})
	ingest(t, s, object(RowSet{Versions: []Version{asSkill}}))
	wantRebuiltSummary(t, s, "a fetched kind of a local body")
	if n := len(summaryTable(t, s)); n != 2 {
		t.Errorf("the table summary holds %d rows, want 2", n)
	}
}

func TestIngestedVersionHashesToItsID(t *testing.T) {
	s := newStore(t)
	v := rowVersion(Fields{Doc: refDoc, Parents: []string{refOther, refV1}, Level: "dev", Kind: "memory", Name: "fact", Body: helloHash}, "", "", 1)
	noID := v
	noID.ID = ""
	ingest(t, s, object(RowSet{Versions: []Version{noID}}))
	if got := storedRow(t, s, VersionID(v.Fields)); !reflect.DeepEqual(got.Fields, v.Fields) {
		t.Errorf("the stored row has the fields %+v, want %+v", got.Fields, v.Fields)
	}
	wrong := v
	wrong.ID = refV1
	if err := s.IngestPass([]IngestObject{object(RowSet{Versions: []Version{wrong}})}); !errors.Is(err, ErrRefused) {
		t.Errorf("a version whose id is not the hash of its fields returned %v, want ErrRefused", err)
	}
	if n := count(t, s.db, "version WHERE id = ?", refV1); n != 0 {
		t.Errorf("the store holds the version under the wrong id")
	}
}
