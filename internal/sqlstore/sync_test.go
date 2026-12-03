package sqlstore

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sealed"
)

func TestPurgeRemovesTheBody(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "fact", "an invented fact\n"))
	write(t, s, first("note", "copy", "an invented fact\n"))
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"content", "summary"} {
		if n := count(t, s.db, table+" WHERE hash = ?", v.Body); n != 0 {
			t.Errorf("%s holds %d rows of the body", table, n)
		}
	}
	if _, err := s.Body(v.Body); !errors.Is(err, ErrPurged) {
		t.Errorf("Body returned %v, want ErrPurged", err)
	}
}

func TestPurgeBeforeTheBodyArrives(t *testing.T) {
	s := newStore(t)
	rows := secretRows()
	v := rows.Versions[0]
	// An incomplete fetch can bring the version before the object with its body.
	ingest(t, s, object(RowSet{Versions: rows.Versions}))
	if got := storedRow(t, s, v.ID); !reflect.DeepEqual(got, v) {
		t.Fatalf("the stored version is %+v, want %+v", got, v)
	}
	if _, err := s.Body(v.Body); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the body before its arrival returned %v, want ErrNotFound", err)
	}
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	if got, want := marks(t, s), []string{"purged " + v.Body}; !reflect.DeepEqual(got, want) {
		t.Errorf("marks are %v, want %v", got, want)
	}
	late := object(RowSet{Bodies: rows.Bodies})
	dirty, _, err := s.IngestPass([]IngestObject{late})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dirty, []string{late.Name}) || isIngested(t, s, late.Name) {
		t.Errorf("the late object was not refused: dirty objects are %v", dirty)
	}
	for _, table := range []string{"content", "summary"} {
		if n := count(t, s.db, table+" WHERE hash = ?", v.Body); n != 0 {
			t.Errorf("%s holds %d rows of the body", table, n)
		}
	}
	if _, err := s.Body(v.Body); !errors.Is(err, ErrPurged) {
		t.Errorf("the late body returned %v, want ErrPurged", err)
	}
	if got := storedRow(t, s, v.ID); !reflect.DeepEqual(got, v) {
		t.Errorf("the purge changed the version: %+v", got)
	}
}

func TestPurgeKeepsTheVersionRows(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "fact", "a fact\n"))
	write(t, s, next(v, "a later fact\n"))
	before := dumpAll(t, s)
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"version", "head", "parent", "provenance"} {
		if got := dump(t, s, table); !reflect.DeepEqual(got, before[table]) {
			t.Errorf("purge changed %s", table)
		}
	}
}

func TestPurgeMarksItsRow(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "fact", "a fact\n"))
	clearMarks(t, s)
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	if got, want := marks(t, s), []string{"purged " + v.Body}; !reflect.DeepEqual(got, want) {
		t.Errorf("marks are %v, want %v", got, want)
	}
	take(t, s)
	if got := allRows(outgoingRows(t, s)); !sameRows(got, RowSet{Purges: []Purge{{Hash: v.Body, Time: 7}}}) {
		t.Errorf("outgoing rows are %+v", got)
	}
}

func TestPurgeEmptiesTheOutgoingTable(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "fact", "a fact\n"))
	kept := write(t, s, first("note", "kept", "a kept fact\n"))
	take(t, s)
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"outgoing", "outgoing_row"} {
		if n := count(t, s.db, table); n != 0 {
			t.Errorf("%s holds %d rows", table, n)
		}
	}
	want := sortedTexts("version "+v.ID, "version "+kept.ID, "content "+kept.Body, "purged "+v.Body)
	if got := marks(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("marks are %v, want %v", got, want)
	}
}

func TestPurgeForgetsTheObjectsOfTheBody(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "fact", "a fact\n"))
	for _, name := range []string{"live/one", "archive/two"} {
		ingest(t, s, IngestObject{Name: name, Rows: RowSet{Bodies: [][]byte{[]byte("a fact\n")}}})
	}
	ingest(t, s, IngestObject{Name: "live/kept", Rows: RowSet{Bodies: [][]byte{[]byte("kept\n")}}})
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, s.db, "SELECT name FROM ingested ORDER BY name"); !reflect.DeepEqual(got, []string{"live/kept"}) {
		t.Errorf("ingested holds %v", got)
	}
	if n := count(t, s.db, "ingested_body WHERE hash = ?", v.Body); n != 0 {
		t.Errorf("ingested_body holds %d rows of the purged body", n)
	}
}

func TestPurgeIsOneTransaction(t *testing.T) {
	for _, table := range []string{"purged", "content", "summary", "outgoing", "ingested", "undelivered", "meta"} {
		t.Run(table, func(t *testing.T) {
			s := newStore(t)
			v := write(t, s, first("memory", "fact", "a fact\n"))
			ingest(t, s, object(RowSet{Bodies: [][]byte{[]byte("a fact\n")}}))
			take(t, s)
			op := "DELETE"
			if table == "purged" || table == "undelivered" || table == "meta" {
				op = "INSERT"
			}
			if _, err := s.db.Exec("CREATE TRIGGER fail_purge BEFORE " + op + " ON " + table + " BEGIN SELECT RAISE(ABORT, 'test failure'); END"); err != nil {
				t.Fatal(err)
			}
			before := dumpAll(t, s)
			meta := dump(t, s, "meta")
			if err := s.Purge(v.Body, 7); err == nil {
				t.Fatal("purge passed a failed statement")
			}
			if !reflect.DeepEqual(dumpAll(t, s), before) || !reflect.DeepEqual(dump(t, s, "meta"), meta) {
				t.Fatal("a failed purge changed rows")
			}
		})
	}
}

func TestPurgeOfAPurgedHashChangesNothing(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "fact", "a fact\n"))
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	take(t, s)
	before := dumpAll(t, s)
	if err := s.Purge(v.Body, 1); !errors.Is(err, ErrPurged) {
		t.Errorf("a repeated purge returned %v, want ErrPurged", err)
	}
	if !reflect.DeepEqual(dumpAll(t, s), before) || purgeTime(t, s, v.Body) != 7 {
		t.Fatal("a repeated purge changed rows")
	}
}

// purgeMarker repeats at each 512 bytes, so a page border cannot hide all its copies.
const purgeMarker = "invented-motif!!"

func markedBody() string {
	return strings.Repeat(purgeMarker+strings.Repeat(".", 512-len(purgeMarker)), 128)
}

func filesWith(t *testing.T, dir string, marker []byte) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.Contains(b, marker) {
				found = append(found, entry.Name())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestNoFileOfTheStoreHoldsAPurgedBody(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("script", "motif", markedBody()))
	if got := filesWith(t, s.dir, []byte(purgeMarker)); len(got) == 0 {
		t.Fatal("the control found no marker before the purge")
	}
	if err := s.Purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	if got := filesWith(t, s.dir, []byte(purgeMarker)); len(got) != 0 {
		t.Fatalf("the marker remains in %v", got)
	}
}

func TestAnIngestedPurgeLeavesNoBytes(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("script", "motif", markedBody()))
	if len(filesWith(t, s.dir, []byte(purgeMarker))) == 0 {
		t.Fatal("the control found no marker")
	}
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: v.Body, Time: 7}}}))
	if got := filesWith(t, s.dir, []byte(purgeMarker)); len(got) != 0 {
		t.Fatalf("the marker remains in %v", got)
	}
}

func TestNoFileHoldsADroppedOutgoingObject(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprint(remote), func(t *testing.T) {
			s := newStore(t)
			v := write(t, s, first("script", "motif", markedBody()))
			key, err := sealed.NewDataKey(1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
				b, err := sealed.SealRows(key, plain)
				return b, sealed.Name(b), err
			}); err != nil {
				t.Fatal(err)
			}
			b := allOutgoing(t, s)[0].Bytes
			marker := b[len(b)/2 : len(b)/2+32]
			if len(filesWith(t, s.dir, marker)) == 0 {
				t.Fatal("the control found no sealed bytes")
			}
			if remote {
				ingest(t, s, object(RowSet{Purges: []Purge{{Hash: v.Body, Time: 7}}}))
			} else if err := s.Purge(v.Body, 7); err != nil {
				t.Fatal(err)
			}
			if got := filesWith(t, s.dir, marker); len(got) != 0 {
				t.Fatalf("the sealed bytes remain in %v", got)
			}
		})
	}
}

// holdRead pins a snapshot in a second connection until the returned function runs.
func holdRead(t *testing.T, s *Store) func() {
	t.Helper()
	db := dbOf(t, s)
	if _, err := db.Exec("BEGIN"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM content").Scan(&n); err != nil {
		t.Fatal(err)
	}
	// One connection keeps the test's shorter busy timeout for the checkpoint.
	s.db.SetMaxOpenConns(1)
	if _, err := s.db.Exec("PRAGMA busy_timeout(1)"); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := db.Exec("ROLLBACK"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestACleanupThatIsBusyStaysPending(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprint(remote), func(t *testing.T) {
			s := newStore(t)
			v := write(t, s, first("script", "motif", markedBody()))
			release := holdRead(t, s)
			defer release()
			var err error
			if remote {
				_, _, err = s.IngestPass([]IngestObject{object(RowSet{Purges: []Purge{{Hash: v.Body, Time: 7}}})})
			} else {
				err = s.Purge(v.Body, 7)
			}
			if err == nil {
				t.Fatal("a busy cleanup reported success")
			}
			if count(t, s.db, "meta WHERE key = 'scrub pending'") != 1 {
				t.Fatal("a busy cleanup lost its pending key")
			}
			if _, err := s.Body(v.Body); !errors.Is(err, ErrPurged) {
				t.Errorf("a busy cleanup undid the purge: %v", err)
			}
		})
	}
}

func TestAPendingCleanupRunsAtTheNextOpen(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("script", "motif", markedBody()))
	// Commit only the transaction, as when a process stops before its cleanup.
	if err := s.purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	if count(t, s.db, "meta WHERE key = 'scrub pending'") != 1 {
		t.Fatal("the transaction left no pending key")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if count(t, reopened.db, "meta WHERE key = 'scrub pending'") != 0 {
		t.Fatal("Open left the pending key")
	}
	if got := filesWith(t, s.dir, []byte(purgeMarker)); len(got) != 0 {
		t.Fatalf("Open left the marker in %v", got)
	}
}

func TestACleanupKeepsTheKeyOfALaterPurge(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "first", "a fact\n"))
	later := write(t, s, first("script", "later", markedBody()))
	if err := s.purge(v.Body, 7); err != nil {
		t.Fatal(err)
	}
	var token string
	if err := s.db.QueryRow("SELECT value FROM meta WHERE key = 'scrub pending'").Scan(&token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("VACUUM"); err != nil {
		t.Fatal(err)
	}
	other, err := openFile(filepath.Join(s.dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := (&Store{db: other}).purge(later.Body, 8); err != nil {
		t.Fatal(err)
	}
	if err := s.finishScrub(token); err != nil {
		t.Fatal(err)
	}
	var nextToken string
	if err := s.db.QueryRow("SELECT value FROM meta WHERE key = 'scrub pending'").Scan(&nextToken); err != nil {
		t.Fatal("the earlier cleanup removed the later key:", err)
	}
	if nextToken == token {
		t.Fatal("the later purge reused the earlier key")
	}
	if err := s.scrub(); err != nil {
		t.Fatal(err)
	}
	if got := filesWith(t, s.dir, []byte(purgeMarker)); len(got) != 0 {
		t.Fatalf("the later cleanup left the marker in %v", got)
	}
}

func TestVersionsOfBody(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "fact", "a fact\n"))
	c := next(v, "a fact\n")
	c.Reason = "keep the reason"
	second := write(t, s, c)
	other := write(t, s, first("note", "copy", "a fact\n"))
	write(t, s, first("note", "different", "another fact\n"))
	want := []Version{v, second, other}
	slices.SortFunc(want, func(a, b Version) int { return strings.Compare(a.ID, b.ID) })
	for _, purged := range []bool{false, true} {
		if purged {
			if err := s.Purge(v.Body, 7); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.VersionsOfBody(v.Body)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("VersionsOfBody returned %+v, %v; want %+v", got, err, want)
		}
	}
}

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
	if _, _, err := s.IngestPass(objects); err != nil {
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
	_, ok := got[name]
	return ok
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
	_, _, err := s.IngestPass([]IngestObject{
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
	if _, _, err := s.IngestPass([]IngestObject{object(RowSet{Versions: []Version{wrong}})}); !errors.Is(err, ErrRefused) {
		t.Errorf("a version whose id is not the hash of its fields returned %v, want ErrRefused", err)
	}
	if n := count(t, s.db, "version WHERE id = ?", refV1); n != 0 {
		t.Errorf("the store holds the version under the wrong id")
	}
}

// plainSeal seals nothing: the object is the plain bytes, under their hash.
func plainSeal(plain []byte) ([]byte, string, error) {
	return bytes.Clone(plain), BodyHash(plain), nil
}

// take runs TakeOutgoing with plainSeal, and fails the test on an error.
func take(t *testing.T, s *Store) int {
	t.Helper()
	n, err := s.TakeOutgoing(plainSeal)
	if err != nil {
		t.Fatalf("TakeOutgoing: %v", err)
	}
	return n
}

// allOutgoing returns the outgoing objects of s, in the order of their build.
func allOutgoing(t *testing.T, s *Store) []Object {
	t.Helper()
	rows, err := s.db.Query(`SELECT name, bytes FROM outgoing ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []Object
	for rows.Next() {
		var o Object
		if err := rows.Scan(&o.Name, &o.Bytes); err != nil {
			t.Fatal(err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// outgoingRows returns the decoded rows of each outgoing object of s, which plainSeal sealed.
func outgoingRows(t *testing.T, s *Store) []RowSet {
	t.Helper()
	objects := allOutgoing(t, s)
	var out []RowSet
	for _, o := range objects {
		if o.Name != BodyHash(o.Bytes) {
			t.Errorf("the outgoing object %s has bytes of another hash", o.Name)
		}
		out = append(out, decode(t, o.Bytes))
	}
	return out
}

// allRows returns the rows of sets in one set.
func allRows(sets []RowSet) RowSet {
	var out RowSet
	for _, rs := range sets {
		out.Bodies = append(out.Bodies, rs.Bodies...)
		out.Purges = append(out.Purges, rs.Purges...)
		out.Sessions = append(out.Sessions, rs.Sessions...)
		out.Versions = append(out.Versions, rs.Versions...)
	}
	return out
}

func TestTakeOutgoingClearsTheMarks(t *testing.T) {
	s := newStore(t)
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{"claude:1"}
	v1 := write(t, s, c)
	v2 := write(t, s, next(v1, "2\n"))
	if n := take(t, s); n != 1 {
		t.Fatalf("TakeOutgoing built %d objects, want 1", n)
	}
	if got := marks(t, s); len(got) != 0 {
		t.Errorf("the marks after TakeOutgoing are %v, want none", got)
	}
	want := RowSet{
		Bodies:   [][]byte{[]byte("1\n"), []byte("2\n")},
		Sessions: []Provenance{{Doc: v1.Doc, Session: "claude:1"}},
		Versions: []Version{v1, v2},
	}
	sets := outgoingRows(t, s)
	if len(sets) != 1 || !sameRows(sets[0], want) {
		t.Errorf("the outgoing rows are %+v, want %+v", sets, want)
	}
	objects := allOutgoing(t, s)
	wantRows := sortedTexts(
		objects[0].Name+" version "+v1.ID, objects[0].Name+" version "+v2.ID,
		objects[0].Name+" content "+v1.Body, objects[0].Name+" content "+v2.Body,
		objects[0].Name+" provenance "+v1.Doc+" claude:1",
	)
	if got := texts(t, s.db, `SELECT name || ' ' || tbl || ' ' || key FROM outgoing_row ORDER BY 1`); !reflect.DeepEqual(got, wantRows) {
		t.Errorf("outgoing_row holds %v, want %v", got, wantRows)
	}

	// A second delivery finds no mark.
	if n := take(t, s); n != 0 {
		t.Errorf("a second TakeOutgoing built %d objects, want none", n)
	}
	// A later write goes into the next object.
	v3 := write(t, s, next(v2, "3\n"))
	if n := take(t, s); n != 1 {
		t.Fatalf("TakeOutgoing after a write built %d objects, want 1", n)
	}
	if sets := outgoingRows(t, s); len(sets) != 2 || !sameRows(sets[1], RowSet{Bodies: [][]byte{[]byte("3\n")}, Versions: []Version{v3}}) {
		t.Errorf("the outgoing rows are %+v, want a second object with the version %s", sets, v3.ID)
	}
	if err := s.DropOutgoing(objects[0].Name); err != nil {
		t.Fatal(err)
	}
	if sets := outgoingRows(t, s); len(sets) != 1 || len(sets[0].Versions) != 1 || sets[0].Versions[0].ID != v3.ID {
		t.Errorf("after DropOutgoing, the outgoing rows are %+v, want only the object of %s", sets, v3.ID)
	}
	if n := count(t, s.db, "outgoing_row WHERE name = ?", objects[0].Name); n != 0 {
		t.Errorf("outgoing_row holds %d rows of the dropped object, want none", n)
	}
}

func TestTakeOutgoingWithNoMarkWritesNothing(t *testing.T) {
	s := newStore(t)
	called := false
	n, err := s.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
		called = true
		return plainSeal(plain)
	})
	if err != nil || n != 0 || called {
		t.Errorf("TakeOutgoing of an empty store returned %d, %v, and called seal: %v; want nothing", n, err, called)
	}
	if n := count(t, s.db, "outgoing"); n != 0 {
		t.Errorf("outgoing holds %d objects, want none", n)
	}
}

func TestTakeOutgoingBuildsOneObjectInEachTransaction(t *testing.T) {
	s := newStore(t)
	var vs []Version
	for _, name := range []string{"a", "b"} {
		vs = append(vs, write(t, s, first("script", name, strings.Repeat(name, 20<<20))))
	}
	calls := 0
	failure := errors.New("the seal failed")
	var kept []byte
	_, err := s.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
		if calls++; calls == 2 {
			return nil, "", failure
		}
		kept = bytes.Clone(plain)
		return plainSeal(plain)
	})
	if !errors.Is(err, failure) || calls != 2 {
		t.Fatalf("TakeOutgoing returned %v after %d seals, want the failure of the second seal", err, calls)
	}
	objects := allOutgoing(t, s)
	if len(objects) != 1 || !bytes.Equal(objects[0].Bytes, kept) {
		t.Fatalf("the outgoing table holds %d objects after the failed seal, want the first object", len(objects))
	}
	first := decode(t, objects[0].Bytes)
	if len(first.Bodies) != 1 {
		t.Fatalf("the first object holds %d bodies, want 1", len(first.Bodies))
	}
	hash := BodyHash(first.Bodies[0])
	if n := count(t, s.db, "outgoing_row WHERE name = ? AND tbl = 'content' AND key = ?", objects[0].Name, hash); n != 1 {
		t.Errorf("outgoing_row holds %d rows of the first body, want 1", n)
	}
	var wantMarks []string
	for _, v := range vs {
		if v.Body != hash {
			wantMarks = append(wantMarks, "content "+v.Body)
		}
		wantMarks = append(wantMarks, "version "+v.ID)
	}
	if got := marks(t, s); !reflect.DeepEqual(got, sortedTexts(wantMarks...)) {
		t.Errorf("the marks after the failed seal are %v, want %v", got, sortedTexts(wantMarks...))
	}
}

// mixedStore returns a store with bodies, sessions, purges, versions, a mark whose row is gone, and a purged body,
// and the exportable rows of its marks.
func mixedStore(t *testing.T) (*Store, RowSet) {
	t.Helper()
	s := newStore(t)
	var rs RowSet
	for i, name := range []string{"a", "b", "c", "d", "e"} {
		body := strings.Repeat(name, (i+1)<<10)
		c := first("memory", name, body)
		c.Sessions = []string{"claude:" + name, "codex:" + name}
		v := write(t, s, c)
		rs.Bodies = append(rs.Bodies, []byte(body))
		rs.Sessions = append(rs.Sessions, Provenance{Doc: v.Doc, Session: "claude:" + name}, Provenance{Doc: v.Doc, Session: "codex:" + name})
		rs.Versions = append(rs.Versions, v)
	}
	leak := write(t, s, first("script", "leak", "secret\n"))
	rs.Versions = append(rs.Versions, leak)
	purge(t, s, leak.Body)
	if _, err := s.db.Exec(`INSERT INTO undelivered (tbl, key) VALUES ('purged', ?)`, leak.Body); err != nil {
		t.Fatal(err)
	}
	rs.Purges = append(rs.Purges, Purge{Hash: leak.Body, Time: 1})
	if _, err := s.db.Exec(`INSERT INTO undelivered (tbl, key) VALUES ('version', ?)`, refOther); err != nil {
		t.Fatal(err)
	}
	return s, rs
}

// withCut sets the size at which a delivery cuts to n for the test.
func withCut(t *testing.T, n int) {
	t.Helper()
	old := objectCut
	objectCut = n
	t.Cleanup(func() { objectCut = old })
}

// sealedPlains runs TakeOutgoing with plainSeal, and returns the plain bytes of each object that it sealed.
func sealedPlains(t *testing.T, s *Store) [][]byte {
	t.Helper()
	var plains [][]byte
	if _, err := s.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
		plains = append(plains, bytes.Clone(plain))
		return plainSeal(plain)
	}); err != nil {
		t.Fatal(err)
	}
	return plains
}

// encodedParts returns the plain bytes of each object that CutRows cuts from rs.
func encodedParts(rs RowSet) [][]byte {
	var out [][]byte
	for _, part := range CutRows(rs) {
		out = append(out, EncodeRows(part))
	}
	return out
}

func TestTakeOutgoingInPartsGivesTheSameBytes(t *testing.T) {
	for _, cut := range []int{maxObjectRows, 4 << 10, 1} {
		withCut(t, cut)
		s, rs := mixedStore(t)
		got := sealedPlains(t, s)
		want := encodedParts(rs)
		if len(got) != len(want) {
			t.Fatalf("the cut %d: TakeOutgoing sealed %d objects, want %d", cut, len(got), len(want))
		}
		for i := range want {
			if !bytes.Equal(got[i], want[i]) {
				t.Errorf("the cut %d: the object %d differs from the encoding of its rows", cut, i)
			}
		}
		if m := marks(t, s); len(m) != 0 {
			t.Errorf("the cut %d: the marks after TakeOutgoing are %v, want none", cut, m)
		}
	}
}

func TestTakeOutgoingGoesOnAfterAFailedSeal(t *testing.T) {
	withCut(t, 4<<10)
	s, rs := mixedStore(t)
	want := encodedParts(rs)
	if len(want) < 3 {
		t.Fatalf("the rows make %d objects, want at least 3", len(want))
	}
	var got [][]byte
	calls := 0
	failure := errors.New("the seal failed")
	_, err := s.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
		if calls++; calls == 3 {
			return nil, "", failure
		}
		got = append(got, bytes.Clone(plain))
		return plainSeal(plain)
	})
	if !errors.Is(err, failure) {
		t.Fatalf("TakeOutgoing returned %v, want the failure of the third seal", err)
	}
	got = append(got, sealedPlains(t, s)...)
	if len(got) != len(want) {
		t.Fatalf("the two calls sealed %d objects, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Errorf("the object %d differs from the object of one call", i)
		}
	}
	objects := allOutgoing(t, s)
	if len(objects) != len(want) {
		t.Errorf("the outgoing table holds %d objects, want %d", len(objects), len(want))
	}
	for i, o := range objects {
		if !bytes.Equal(o.Bytes, want[i]) {
			t.Errorf("the outgoing object %d is not in the order of the build", i)
		}
	}
}

func TestTakeOutgoingHoldsOneObjectInMemory(t *testing.T) {
	const objects, size = 64, 1 << 20
	withCut(t, size)
	s := newStore(t)
	for i := range objects {
		write(t, s, first("script", fmt.Sprintf("big-%02d", i), strings.Repeat(string(rune('a'+i%26)), size-256)+fmt.Sprint(i)))
	}
	var stats runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&stats)
	start, peak := stats.HeapAlloc, stats.HeapAlloc
	n, err := s.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
		runtime.GC()
		runtime.ReadMemStats(&stats)
		peak = max(peak, stats.HeapAlloc)
		name := BodyHash(plain)
		return []byte(name), name, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < objects {
		t.Fatalf("TakeOutgoing built %d objects, want at least %d", n, objects)
	}
	if grown := int64(peak) - int64(start); grown >= 16<<20 {
		t.Errorf("the heap grew by %d MiB during TakeOutgoing, want under 16 MiB", grown>>20)
	}
}

func TestNextOutgoingReturnsTheOldestObject(t *testing.T) {
	s := newStore(t)
	if _, ok, err := s.NextOutgoing(); err != nil || ok {
		t.Fatalf("NextOutgoing of an empty table returned %v, %v; want no object", ok, err)
	}
	write(t, s, first("memory", "one", "1\n"))
	take(t, s)
	write(t, s, first("memory", "two", "2\n"))
	take(t, s)
	all := allOutgoing(t, s)
	if len(all) != 2 {
		t.Fatalf("the outgoing table holds %d objects, want 2", len(all))
	}
	for _, want := range all {
		o, ok, err := s.NextOutgoing()
		if err != nil || !ok || o.Name != want.Name || !bytes.Equal(o.Bytes, want.Bytes) {
			t.Fatalf("NextOutgoing returned %s, %v, %v; want %s", o.Name, ok, err, want.Name)
		}
		if err := s.DropOutgoing(o.Name); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := s.NextOutgoing(); err != nil || ok {
		t.Errorf("NextOutgoing after the drops returned %v, %v; want no object", ok, err)
	}
}

func TestMarkAllMarksEveryRow(t *testing.T) {
	s := newStore(t)
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{"claude:1"}
	v1 := write(t, s, c)
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: byeHash, Time: 1}}, Bodies: [][]byte{[]byte("other\n")}}))
	clearMarks(t, s)
	if err := s.MarkAll(); err != nil {
		t.Fatal(err)
	}
	want := sortedTexts(
		"content "+v1.Body, "content "+BodyHash([]byte("other\n")),
		"purged "+byeHash,
		"provenance "+v1.Doc+" claude:1",
		"version "+v1.ID,
	)
	if got := marks(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("the marks after MarkAll are %v, want %v", got, want)
	}
	// A second call changes nothing.
	if err := s.MarkAll(); err != nil {
		t.Fatal(err)
	}
	if got := marks(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("the marks after a second MarkAll are %v, want %v", got, want)
	}
}

func TestMarkAllLeavesOutAPurgedBody(t *testing.T) {
	s := newStore(t)
	leak := write(t, s, first("script", "leak", "secret\n"))
	kept := write(t, s, first("script", "kept", "kept\n"))
	purge(t, s, leak.Body)
	clearMarks(t, s)
	if err := s.MarkAll(); err != nil {
		t.Fatal(err)
	}
	want := sortedTexts("content "+kept.Body, "purged "+leak.Body, "version "+leak.ID, "version "+kept.ID)
	if got := marks(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("the marks after MarkAll are %v, want %v without the purged body", got, want)
	}
}

func TestUndeliveredCountsVersions(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("memory", "one", "1\n"))
	take(t, s) // v1 is in an outgoing object
	v2 := write(t, s, first("memory", "two", "2\n"))
	v3 := write(t, s, next(v2, "3\n"))
	if _, err := s.db.Exec(`INSERT INTO undelivered (tbl, key) VALUES ('version', ?)`, refOther); err != nil {
		t.Fatal(err) // a mark whose row is gone counts nothing
	}
	n, oldest, err := s.Undelivered()
	if err != nil {
		t.Fatal(err)
	}
	if want := min(v1.Time, v2.Time, v3.Time); n != 3 || oldest != want {
		t.Errorf("Undelivered returned %d, %d; want 3, %d", n, oldest, want)
	}
	o, _, err := s.NextOutgoing()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DropOutgoing(o.Name); err != nil {
		t.Fatal(err)
	}
	if n, oldest, err := s.Undelivered(); err != nil || n != 2 || oldest != min(v2.Time, v3.Time) {
		t.Errorf("Undelivered after the put returned %d, %d, %v; want 2, %d", n, oldest, err, min(v2.Time, v3.Time))
	}
}

func TestUndeliveredOfACleanStore(t *testing.T) {
	s := newStore(t)
	if n, oldest, err := s.Undelivered(); err != nil || n != 0 || oldest != 0 {
		t.Errorf("Undelivered of an empty store returned %d, %d, %v; want 0, 0", n, oldest, err)
	}
	write(t, s, first("memory", "one", "1\n"))
	take(t, s)
	o, _, err := s.NextOutgoing()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DropOutgoing(o.Name); err != nil {
		t.Fatal(err)
	}
	if n, oldest, err := s.Undelivered(); err != nil || n != 0 || oldest != 0 {
		t.Errorf("Undelivered of a delivered store returned %d, %d, %v; want 0, 0", n, oldest, err)
	}
}

// sizedRecord returns a record of the table content whose data has n bytes, with the key k.
func sizedRecord(k string, n int) record {
	return record{table: tableContent, key: k, data: make([]byte, n)}
}

// sizes returns the count of bytes of the plain bytes of each object.
func sizes(objects [][]record) []int {
	var out []int
	for _, o := range objects {
		out = append(out, plainLen(o))
	}
	return out
}

func TestTakeOutgoingCutsAtTheLimit(t *testing.T) {
	const limit, head = maxObjectRows, len(rowsHeader)
	tests := []struct {
		name  string
		sizes []int
		want  []int // the plain bytes of each object
	}{
		{"one small record", []int{10}, []int{head + 10}},
		{"two records that fill the limit", []int{limit/2 - head, limit / 2}, []int{limit}},
		{"two records one byte over the limit", []int{limit/2 - head, limit/2 + 1}, []int{limit / 2, head + limit/2 + 1}},
		{"a record that fills the limit, and one more", []int{limit - head, 1}, []int{limit, head + 1}},
		{"three records of 12 MiB", []int{12 << 20, 12 << 20, 12 << 20}, []int{head + 24<<20, head + 12<<20}},
	}
	for _, tt := range tests {
		var recs []record
		for i, n := range tt.sizes {
			recs = append(recs, sizedRecord(fmt.Sprint(i), n))
		}
		objects := cutObjects(recs)
		if got := sizes(objects); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: the objects hold %v bytes, want %v", tt.name, got, tt.want)
		}
		var keys []string
		for _, o := range objects {
			for _, r := range o {
				keys = append(keys, r.key)
			}
		}
		if len(keys) != len(recs) || !slices.IsSorted(keys) {
			t.Errorf("%s: the objects hold the records %v, want every record in its order", tt.name, keys)
		}
	}

	// A store with three bodies of 12 MiB.
	s := newStore(t)
	var vs []Version
	for _, name := range []string{"a", "b", "c"} {
		vs = append(vs, write(t, s, first("script", name, strings.Repeat(name, 12<<20))))
	}
	if n := take(t, s); n != 2 {
		t.Fatalf("TakeOutgoing built %d objects, want 2", n)
	}
	objects := allOutgoing(t, s)
	for _, o := range objects {
		if len(o.Bytes) > maxObjectRows {
			t.Errorf("an object holds %d plain bytes, more than %d", len(o.Bytes), maxObjectRows)
		}
	}
	if got := allRows(outgoingRows(t, s)); len(got.Bodies) != 3 || len(got.Versions) != 3 {
		t.Errorf("the objects hold %d bodies and %d versions, want 3 and 3", len(got.Bodies), len(got.Versions))
	}
}

func TestTakeOutgoingKeepsOneLargeRecordInItsOwnObject(t *testing.T) {
	s := newStore(t)
	big := write(t, s, first("script", "big", strings.Repeat("b", maxBody)))
	small := write(t, s, first("script", "small", "small\n"))
	// The small body, the large body and the versions: the large record cuts before and after itself.
	if n := take(t, s); n < 2 {
		t.Fatalf("TakeOutgoing built %d objects, want at least 2", n)
	}
	objects := allOutgoing(t, s)
	var large int
	for _, o := range objects {
		if len(o.Bytes) > MaxObjectPlain {
			t.Errorf("an object holds %d plain bytes, more than %d", len(o.Bytes), MaxObjectPlain)
		}
		rs := decode(t, o.Bytes)
		if len(o.Bytes) > maxObjectRows {
			large++
			if len(rs.Bodies) != 1 || BodyHash(rs.Bodies[0]) != big.Body || len(rs.Versions)+len(rs.Sessions)+len(rs.Purges) != 0 {
				t.Errorf("the large object holds more than the large body")
			}
		}
	}
	if large != 1 {
		t.Errorf("%d objects pass %d bytes, want the one of the large body", large, maxObjectRows)
	}
	if got := allRows(outgoingRows(t, s)); !sameRows(got, RowSet{Bodies: [][]byte{[]byte(strings.Repeat("b", maxBody)), []byte("small\n")}, Versions: []Version{big, small}}) {
		t.Errorf("the objects do not hold the rows of the two writes")
	}
}

func TestTakeOutgoingLeavesOutAPurgedBody(t *testing.T) {
	s := newStore(t)
	leak := write(t, s, first("script", "leak", "secret\n"))
	kept := write(t, s, first("script", "kept", "kept\n"))
	purge(t, s, leak.Body)
	if n := take(t, s); n != 1 {
		t.Fatalf("TakeOutgoing built %d objects, want 1", n)
	}
	want := RowSet{Bodies: [][]byte{[]byte("kept\n")}, Versions: []Version{leak, kept}}
	if got := allRows(outgoingRows(t, s)); !sameRows(got, want) {
		t.Errorf("the outgoing rows are %+v, want %+v without the purged body", got, want)
	}
	if got := marks(t, s); len(got) != 0 {
		t.Errorf("the marks are %v, want none", got)
	}
}

func TestAPurgeEmptiesTheOutgoingTable(t *testing.T) {
	s := newStore(t)
	leak := write(t, s, first("script", "leak", "secret\n"))
	kept := write(t, s, first("script", "kept", "kept\n"))
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: byeHash, Time: 1}}}))
	take(t, s)

	// A purge that the store holds already changes nothing.
	before := dumpAll(t, s)
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: byeHash, Time: 2}}}))
	if after := dumpAll(t, s); !reflect.DeepEqual(after["outgoing"], before["outgoing"]) || len(after["outgoing"]) != 1 {
		t.Fatalf("a known purge changed the outgoing table")
	}

	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: leak.Body, Time: 1}}}))
	if n := count(t, s.db, "outgoing"); n != 0 {
		t.Errorf("outgoing holds %d objects after a new purge, want none", n)
	}
	if n := count(t, s.db, "outgoing_row"); n != 0 {
		t.Errorf("outgoing_row holds %d rows after a new purge, want none", n)
	}
	wantMarks := sortedTexts("version "+leak.ID, "version "+kept.ID, "content "+kept.Body)
	if got := marks(t, s); !reflect.DeepEqual(got, wantMarks) {
		t.Errorf("the marks after the purge are %v, want %v", got, wantMarks)
	}
	take(t, s)
	want := RowSet{Bodies: [][]byte{[]byte("kept\n")}, Versions: []Version{leak, kept}}
	if got := allRows(outgoingRows(t, s)); !sameRows(got, want) {
		t.Errorf("the outgoing rows after the purge are %+v, want %+v", got, want)
	}
}

func TestSeenKeyNumberSurvivesAReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.SeenKeyNumber(); err != nil || n != 0 {
		t.Errorf("a new store saw the key number %d, %v; want 0", n, err)
	}
	if err := s.SawKeyNumber(3); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, err := s.SeenKeyNumber(); err != nil || n != 3 {
		t.Errorf("the reopened store saw the key number %d, %v; want 3", n, err)
	}
}

func TestSawKeyNumberNeverLowersTheNumber(t *testing.T) {
	s := newStore(t)
	for _, tt := range []struct{ saw, want uint32 }{{5, 5}, {2, 5}, {5, 5}, {10, 10}, {9, 10}, {math.MaxUint32, math.MaxUint32}, {1, math.MaxUint32}} {
		if err := s.SawKeyNumber(tt.saw); err != nil {
			t.Fatal(err)
		}
		if n, err := s.SeenKeyNumber(); err != nil || n != tt.want {
			t.Errorf("after the number %d, the store saw %d, %v; want %d", tt.saw, n, err, tt.want)
		}
	}
}

// exportRows runs Exportable, and fails the test on an error.
func exportRows(t *testing.T, s *Store, rs RowSet) RowSet {
	t.Helper()
	out, err := s.Exportable(rs)
	if err != nil {
		t.Fatalf("Exportable: %v", err)
	}
	return out
}

func TestExportableDropsAPurgedBody(t *testing.T) {
	s := newStore(t)
	purge(t, s, secretHash)
	rs := RowSet{Bodies: [][]byte{[]byte("secret\n"), []byte("hello\n"), []byte("secret\n")}}
	got := exportRows(t, s, rs)
	if len(got.Bodies) != 1 || BodyHash(got.Bodies[0]) != helloHash {
		t.Errorf("Exportable kept the bodies %q, want only hello", got.Bodies)
	}
	if len(rs.Bodies) != 3 || string(rs.Bodies[0]) != "secret\n" {
		t.Errorf("Exportable changed its input to %q", rs.Bodies)
	}
}

func TestExportableKeepsTheOtherRows(t *testing.T) {
	s := newStore(t)
	purge(t, s, secretHash)
	rs := sampleRows()
	rs.Versions = append(rs.Versions, secretRows().Versions...)
	if got := exportRows(t, s, rs); !sameRows(got, rs) {
		t.Errorf("Exportable of rows without a purged body returned %+v, want %+v", got, rs)
	}

	// The purge row of a purged body, and the version of that body, stay.
	withSecret := rs
	withSecret.Bodies = append(slices.Clone(rs.Bodies), []byte("secret\n"))
	if got := exportRows(t, s, withSecret); !sameRows(got, rs) {
		t.Errorf("Exportable returned %+v, want every row but the purged body: %+v", got, rs)
	}
}

func TestTakeOutgoingUsesTheExporterRule(t *testing.T) {
	s := newStore(t)
	c := first("script", "leak", "secret\n")
	c.Sessions = []string{"claude:1"}
	leak := write(t, s, c)
	kept := write(t, s, first("script", "kept", "kept\n"))
	// The purge comes after the marks of the body.
	purge(t, s, leak.Body)
	if _, err := s.db.Exec(`INSERT INTO undelivered (tbl, key) VALUES ('purged', ?)`, leak.Body); err != nil {
		t.Fatal(err)
	}
	marked := RowSet{
		Bodies:   [][]byte{[]byte("secret\n"), []byte("kept\n")},
		Purges:   []Purge{{Hash: leak.Body, Time: 1}},
		Sessions: []Provenance{{Doc: leak.Doc, Session: "claude:1"}},
		Versions: []Version{leak, kept},
	}
	take(t, s)
	got := allRows(outgoingRows(t, s))
	if want := exportRows(t, s, marked); !sameRows(got, want) || len(want.Bodies) != 1 {
		t.Errorf("the outgoing objects hold %+v, want the exportable rows %+v", got, want)
	}
}

func TestIngestPassNamesTheObjectsWithAPurgedBody(t *testing.T) {
	s := newStore(t)
	ingest(t, s, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}}))
	held, clean := object(secretRows()), object(RowSet{Bodies: [][]byte{[]byte("hello\n")}})
	dirty, again, err := s.IngestPass([]IngestObject{clean, held})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dirty, []string{held.Name}) || len(again) != 0 {
		t.Errorf("IngestPass named %v and %v, want %s and nothing", dirty, again, held.Name)
	}
	if isIngested(t, s, held.Name) || !isIngested(t, s, clean.Name) {
		t.Errorf("IngestPass recorded the object with the purged body, or not the clean one")
	}

	// A body and its purge in one pass.
	s = newStore(t)
	held = object(secretRows())
	dirty, _, err = s.IngestPass([]IngestObject{held, object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}})})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dirty, []string{held.Name}) {
		t.Errorf("a pass with a body and its purge named %v, want %s", dirty, held.Name)
	}
}

func TestIngestPassNamesTheObjectsOfANewPurge(t *testing.T) {
	s := newStore(t)
	held, other := object(secretRows()), object(RowSet{Bodies: [][]byte{[]byte("hello\n")}})
	ingest(t, s, held, other)
	dirty, again, err := s.IngestPass([]IngestObject{object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}})})
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) != 0 || !reflect.DeepEqual(again, []string{held.Name}) {
		t.Errorf("IngestPass named %v and %v, want nothing and %s", dirty, again, held.Name)
	}
	// A purge that the store holds already names nothing.
	dirty, again, err = s.IngestPass([]IngestObject{object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 0}}})})
	if err != nil || len(dirty) != 0 || len(again) != 0 {
		t.Errorf("a known purge named %v and %v, %v; want nothing", dirty, again, err)
	}
}

func TestIngestRecordsThePlainSize(t *testing.T) {
	s := newStore(t)
	o := object(RowSet{Bodies: [][]byte{[]byte("hello\n")}})
	o.Plain = 1234
	ingest(t, s, o)
	missing := object(RowSet{}).Name
	got, err := s.Ingested([]string{o.Name, missing})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int64{o.Name: 1234}; !reflect.DeepEqual(got, want) {
		t.Errorf("Ingested returned %v, want %v", got, want)
	}
}

func TestRecordIngestedRecordsTheBodiesAndTheSize(t *testing.T) {
	s := newStore(t)
	write(t, s, first("script", "kept", "kept\n"))
	before := dumpAll(t, s)
	bundles := []Bundle{
		{Key: "archive/" + strings.Repeat("a", 64), Plain: 40 << 20, Bodies: []string{helloHash, secretHash}},
		{Key: "archive/" + strings.Repeat("b", 64), Plain: 100},
	}
	if err := s.RecordIngested(bundles); err != nil {
		t.Fatal(err)
	}
	got, err := s.Ingested([]string{bundles[0].Key, bundles[1].Key})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int64{bundles[0].Key: 40 << 20, bundles[1].Key: 100}; !reflect.DeepEqual(got, want) {
		t.Errorf("Ingested returned %v, want %v", got, want)
	}
	wantBodies := sortedTexts(bundles[0].Key+" "+helloHash, bundles[0].Key+" "+secretHash)
	if got := texts(t, s.db, `SELECT name || ' ' || hash FROM ingested_body ORDER BY 1`); !reflect.DeepEqual(got, wantBodies) {
		t.Errorf("ingested_body holds %v, want %v", got, wantBodies)
	}
	// It inserts no row, and marks nothing.
	after := dumpAll(t, s)
	for _, table := range []string{"version", "content", "purged", "provenance", "undelivered"} {
		if !reflect.DeepEqual(after[table], before[table]) {
			t.Errorf("RecordIngested changed the table %s", table)
		}
	}

	// A new purge of one of its bodies forgets the bundle.
	_, again, err := s.IngestPass([]IngestObject{object(RowSet{Purges: []Purge{{Hash: secretHash, Time: 1}}})})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, []string{bundles[0].Key}) || isIngested(t, s, bundles[0].Key) {
		t.Errorf("the purge named %v, want the bundle %s forgotten", again, bundles[0].Key)
	}
}

func TestRecordIngestedRefusesAPurgedBody(t *testing.T) {
	s := newStore(t)
	purge(t, s, secretHash)
	bundles := []Bundle{
		{Key: "archive/" + strings.Repeat("a", 64), Plain: 10, Bodies: []string{helloHash}},
		{Key: "archive/" + strings.Repeat("b", 64), Plain: 10, Bodies: []string{byeHash, secretHash}},
	}
	before := dumpAll(t, s)
	if err := s.RecordIngested(bundles); !errors.Is(err, ErrRefused) {
		t.Errorf("RecordIngested of a purged body returned %v, want ErrRefused", err)
	}
	if after := dumpAll(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("the refused RecordIngested changed the store")
	}
}

func TestCutRowsCutsAsADelivery(t *testing.T) {
	// Small rows make one part.
	if parts := CutRows(sampleRows()); len(parts) != 1 || !sameRows(parts[0], sampleRows()) {
		t.Errorf("CutRows of small rows returned %d parts, want one with every row", len(parts))
	}
	if parts := CutRows(RowSet{}); len(parts) != 0 {
		t.Errorf("CutRows of no row returned %d parts, want none", len(parts))
	}

	// A store with three bodies of 12 MiB and a small one: a delivery cuts it into two objects.
	s := newStore(t)
	var rs RowSet
	for _, name := range []string{"a", "b", "c", "d"} {
		body := "small\n"
		if name != "d" {
			body = strings.Repeat(name, 12<<20)
		}
		c := first("script", name, body)
		c.Sessions = []string{"claude:" + name}
		v := write(t, s, c)
		rs.Bodies = append(rs.Bodies, []byte(body))
		rs.Sessions = append(rs.Sessions, Provenance{Doc: v.Doc, Session: "claude:" + name})
		rs.Versions = append(rs.Versions, v)
	}
	var plains [][]byte
	if _, err := s.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
		plains = append(plains, plain)
		return plainSeal(plain)
	}); err != nil {
		t.Fatal(err)
	}
	parts := CutRows(rs)
	if len(parts) != len(plains) || len(parts) != 2 {
		t.Fatalf("CutRows returned %d parts, and the delivery sealed %d objects; want 2 and 2", len(parts), len(plains))
	}
	for i, part := range parts {
		if !bytes.Equal(EncodeRows(part), plains[i]) {
			t.Errorf("the part %d does not encode to the plain bytes of the object %d", i, i)
		}
	}
}

func TestSetRefusedReplacesTheRows(t *testing.T) {
	s := newStore(t)
	if got, err := s.Refused(); err != nil || len(got) != 0 {
		t.Fatalf("Refused of a new store returned %v, %v", got, err)
	}
	first := []RefusedObject{{Key: "live/b", Class: "rows", Time: 2}, {Key: "live/a", Class: "seal", Time: 2}, {Key: "live/a", Class: "seal", Time: 2}}
	if err := s.SetRefused(first); err != nil {
		t.Fatal(err)
	}
	want := []RefusedObject{{Key: "live/a", Class: "seal", Time: 2}, {Key: "live/b", Class: "rows", Time: 2}}
	if got, err := s.Refused(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Refused returned %v, %v; want %v", got, err, want)
	}
	if err := s.SetRefused([]RefusedObject{{Key: "live/c", Class: "name", Time: 3}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Refused(); err != nil || !reflect.DeepEqual(got, []RefusedObject{{Key: "live/c", Class: "name", Time: 3}}) {
		t.Errorf("Refused after a second set returned %v, %v; want live/c alone", got, err)
	}
	if err := s.SetRefused(nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Refused(); err != nil || len(got) != 0 {
		t.Errorf("Refused after an empty set returned %v, %v; want none", got, err)
	}
}
