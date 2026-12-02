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
