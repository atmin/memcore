package sqlstore

import (
	"database/sql"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// newStore opens a store in a new temporary directory, and closes it at the end of the test.
func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "memcore"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// write writes c, and fails the test on an error.
func write(t *testing.T, s *Store, c Change) Version {
	t.Helper()
	v, err := s.Write(c)
	if err != nil {
		t.Fatalf("write %s %s: %v", c.Kind, c.Name, err)
	}
	return v
}

// first returns the change of a first version of a new document.
func first(kind, name, body string) Change {
	return Change{Doc: NewDocID(), Kind: kind, Name: name, Body: []byte(body)}
}

// dbOf opens the file of s for a test to read with SQL.
func dbOf(t *testing.T, s *Store) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(s.dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// count returns the count of rows that query selects.
func count(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM "+query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// fetched inserts versions and bodies into s with one pass of a fetch, as the rows of another machine.
func fetched(t *testing.T, s *Store, versions []Version, bodies ...string) {
	t.Helper()
	rows := RowSet{Versions: versions}
	for _, b := range bodies {
		rows.Bodies = append(rows.Bodies, []byte(b))
	}
	ingest(t, s, object(rows))
}

var hexID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestOpenCreatesTheSchema(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "memcore")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(filepath.Join(dir, "memory.db")); err != nil {
		t.Fatalf("Open made no file memory.db: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := strings.TrimSuffix(strings.TrimSuffix(e.Name(), "-wal"), "-shm"); name != "memory.db" {
			t.Errorf("the store folder holds %s, want only memory.db", e.Name())
		}
	}
	db := dbOf(t, s)
	want := map[string][]string{
		"version":    {"id", "doc", "parents", "level", "kind", "name", "exec", "forgotten", "body", "reason", "machine", "session", "time"},
		"content":    {"hash", "bytes"},
		"summary":    {"hash", "kind", "description"},
		"purged":     {"hash", "time"},
		"provenance": {"doc", "session"},
		"meta":       {"key", "value"},
		"parent":     {"child", "parent"},
		"head":       {"version", "doc", "level", "kind", "name", "forgotten"},
		"accept":     {"version", "machine", "time"},
		"accepted":   {"version", "doc", "level", "kind", "name", "forgotten"},
		// The local tables of the sync.
		"undelivered":   {"tbl", "key"},
		"outgoing":      {"name", "bytes"},
		"outgoing_row":  {"name", "tbl", "key"},
		"ingested":      {"name", "plain"},
		"ingested_body": {"name", "hash"},
		"refused":       {"key", "class", "time"},
	}
	for table, columns := range want {
		rows, err := db.Query("SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			got = append(got, c)
		}
		rows.Close()
		if !reflect.DeepEqual(got, columns) {
			t.Errorf("the columns of %s are %v, want %v", table, got, columns)
		}
	}
	if n := count(t, db, "sqlite_master WHERE type = 'table'"); n != len(want) {
		t.Errorf("the store has %d tables, want %d", n, len(want))
	}
}

func TestOpenTwiceKeepsTheMachineID(t *testing.T) {
	dir := t.TempDir()
	snapshot := func() (string, string) {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		db := dbOf(t, s)
		var schemaText, meta string
		if err := db.QueryRow("SELECT group_concat(sql, ';') FROM (SELECT sql FROM sqlite_master ORDER BY name)").Scan(&schemaText); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT group_concat(key || '=' || value, ';') FROM meta").Scan(&meta); err != nil {
			t.Fatal(err)
		}
		if !hexID.MatchString(s.Machine()) {
			t.Errorf("the machine id %q is not 16 bytes in hex", s.Machine())
		}
		if meta != "machine="+s.Machine() {
			t.Errorf("meta holds %q, want the machine id %s", meta, s.Machine())
		}
		return schemaText, s.Machine()
	}
	schema1, machine1 := snapshot()
	schema2, machine2 := snapshot()
	if machine1 != machine2 {
		t.Errorf("the machine id changed from %s to %s", machine1, machine2)
	}
	if schema1 != schema2 {
		t.Errorf("the second Open changed the schema:\n%s\n%s", schema1, schema2)
	}
	other := newStore(t)
	if other.Machine() == machine1 {
		t.Errorf("two stores have the same machine id %s", machine1)
	}
}

func TestWriteStoresVersionBodyAndSummary(t *testing.T) {
	s := newStore(t)
	c := Change{Doc: refDoc, Level: "dev/app", Kind: "script", Name: "greet", Exec: true, Body: []byte("#!/bin/sh\n# Run when you greet.\necho hello\n"), Reason: "a test", Session: "claude:1"}
	v := write(t, s, c)
	want := Fields{Doc: refDoc, Level: "dev/app", Kind: "script", Name: "greet", Exec: true, Body: BodyHash(c.Body)}
	if !reflect.DeepEqual(v.Fields, want) || v.ID != VersionID(want) {
		t.Errorf("Write returned %+v, want the fields %+v and the id %s", v, want, VersionID(want))
	}

	db := dbOf(t, s)
	var got Version
	var parents string
	var exec, forgotten int
	var reason, session sql.NullString
	err := db.QueryRow("SELECT id, doc, parents, level, kind, name, exec, forgotten, body, reason, machine, session, time FROM version").
		Scan(&got.ID, &got.Doc, &parents, &got.Level, &got.Kind, &got.Name, &exec, &forgotten, &got.Body, &reason, &got.Machine, &session, &got.Time)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != v.ID || got.Doc != refDoc || parents != "" || got.Level != "dev/app" || got.Kind != "script" || got.Name != "greet" ||
		exec != 1 || forgotten != 0 || got.Body != want.Body || reason.String != "a test" || session.String != "claude:1" ||
		got.Machine != s.Machine() || got.Time != v.Time || got.Time == 0 {
		t.Errorf("the row is %+v, parents %q, exec %d, forgotten %d, reason %v, session %v; want the version %+v", got, parents, exec, forgotten, reason, session, v)
	}
	var stored []byte
	if err := db.QueryRow("SELECT bytes FROM content WHERE hash = ?", want.Body).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(c.Body) {
		t.Errorf("content holds %q, want %q", stored, c.Body)
	}
	var description string
	if err := db.QueryRow("SELECT description FROM summary WHERE hash = ? AND kind = 'script'", want.Body).Scan(&description); err != nil {
		t.Fatal(err)
	}
	if description != "Run when you greet." {
		t.Errorf("summary holds %q, want the comment line", description)
	}

	child := write(t, s, Change{Parents: []string{v.ID}, Level: "dev/app", Kind: "script", Name: "greet", Exec: true, Body: []byte("#!/bin/sh\necho hi\n")})
	if child.Doc != refDoc || !reflect.DeepEqual(child.Parents, []string{v.ID}) {
		t.Errorf("the second version has the document %s and the parents %v, want %s and %s", child.Doc, child.Parents, refDoc, v.ID)
	}
	if n := count(t, db, "version WHERE parents = ?", v.ID); n != 1 {
		t.Errorf("%d rows name the first version as their parent, want 1", n)
	}
}

func TestWriteImportsNoNetwork(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p == "net/url" {
				continue // it escapes the path of a file, and opens no connection
			}
			if p == "net" || strings.HasPrefix(p, "net/") || p == "crypto/tls" || strings.HasPrefix(p, "github.com/atmin/memcore/") && p != "github.com/atmin/memcore/internal/store" {
				t.Errorf("%s imports %s", f, p)
			}
		}
	}
}

func TestSameVersionTwiceIsStoredOnce(t *testing.T) {
	s := newStore(t)
	c := Change{Doc: refDoc, Kind: "memory", Name: "atanas", Body: []byte("hello\n"), Reason: "first", Session: "claude:1"}
	v1 := write(t, s, c)
	c.Reason, c.Session = "second", "codex:2"
	v2 := write(t, s, c)
	if v1.ID != refV1 || !reflect.DeepEqual(v2, v1) {
		t.Errorf("the second write returned %+v, want the first row %+v with the id %s", v2, v1, refV1)
	}
	db := dbOf(t, s)
	for _, table := range []string{"version", "content", "summary"} {
		if n := count(t, db, table); n != 1 {
			t.Errorf("the table %s has %d rows, want 1", table, n)
		}
	}

	// A version that a fetch inserted already is not written again.
	other := newStore(t)
	fetchedRow := Version{ID: refV1, Fields: Fields{Doc: refDoc, Kind: "memory", Name: "atanas", Body: helloHash}, Machine: "elsewhere", Time: 1}
	fetched(t, other, []Version{fetchedRow}, "hello\n")
	got := write(t, other, c)
	if !reflect.DeepEqual(got, fetchedRow) {
		t.Errorf("a write of a fetched version returned %+v, want the fetched row %+v", got, fetchedRow)
	}
	if n := count(t, dbOf(t, other), "version"); n != 1 {
		t.Errorf("the store holds %d versions, want 1", n)
	}
}

func TestWriteRefusesUnknownParent(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "atanas", "hello\n"))
	_, err := s.Write(Change{Parents: []string{v.ID, refOther}, Kind: "memory", Name: "atanas", Body: []byte("bye\n")})
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), refOther) {
		t.Errorf("a write with an unknown parent returned %v, want ErrNotFound that names %s", err, refOther)
	}
	if n := count(t, dbOf(t, s), "version"); n != 1 {
		t.Errorf("the store holds %d versions, want 1", n)
	}
}

func TestWriteRefusesParentsOfTwoDocuments(t *testing.T) {
	s := newStore(t)
	a := write(t, s, first("memory", "a", "a\n"))
	b := write(t, s, first("memory", "b", "b\n"))
	for _, parents := range [][]string{{a.ID, b.ID}, {b.ID, a.ID}} {
		_, err := s.Write(Change{Parents: parents, Kind: "memory", Name: "a", Body: []byte("ab\n")})
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), a.Doc) || !strings.Contains(err.Error(), b.Doc) {
			t.Errorf("a write with the parents %v returned %v, want ErrRefused that names both documents", parents, err)
		}
	}
	_, err := s.Write(Change{Doc: b.Doc, Parents: []string{a.ID}, Kind: "memory", Name: "a", Body: []byte("ab\n")})
	if !errors.Is(err, ErrRefused) {
		t.Errorf("a write that names another document than its parent returned %v, want ErrRefused", err)
	}
	if n := count(t, dbOf(t, s), "version"); n != 2 {
		t.Errorf("the store holds %d versions, want 2", n)
	}
}

func TestWriteRefusesInvalidChanges(t *testing.T) {
	s := newStore(t)
	v := write(t, s, first("memory", "atanas", "hello\n"))
	tests := []struct {
		name string
		c    Change
	}{
		{"a document id that is not 16 bytes in hex", Change{Doc: "atanas", Kind: "memory", Name: "a", Body: []byte("a\n")}},
		{"an unknown kind", Change{Doc: NewDocID(), Kind: "memories", Name: "a", Body: []byte("a\n")}},
		{"no name", Change{Doc: NewDocID(), Kind: "memory", Body: []byte("a\n")}},
		{"a forget with a body", Change{Parents: []string{v.ID}, Kind: "memory", Name: "atanas", Forgotten: true, Body: []byte("a\n")}},
		{"a forget without parents", Change{Doc: NewDocID(), Kind: "memory", Name: "atanas", Forgotten: true}},
	}
	for _, tt := range tests {
		if _, err := s.Write(tt.c); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: Write returned %v, want ErrRefused", tt.name, err)
		}
	}
	if n := count(t, dbOf(t, s), "version"); n != 1 {
		t.Errorf("the store holds %d versions, want 1", n)
	}
}

func TestNameAndSessionsLeaveTheBody(t *testing.T) {
	const want = "---\ndescription: Read when you greet.\ntype: user\n---\n\nhello\n"
	tests := []struct {
		kind string
		body string
	}{
		{"memory", "---\nname: greet\ndescription: Read when you greet.\ntype: user\nsessions:\n  - claude:1\n  - codex:2\n---\n\nhello\n"},
		{"memory", "---\nname: \"hello-there\"\ndescription: Read when you greet.\ntype: user\nsessions: [claude:3]\n---\n\nhello\n"},
		{"memory", "---\ndescription: Read when you greet.\nname: other\ntype: user\nsessions: []\n---\n\nhello\n"},
		{"memory", "---\ndescription: Read when you greet.\ntype: user\nsessions:\n- claude:4\n---\n\nhello\n"},
		{"memory", want},
		{"plan", "---\nname: greet\ndescription: Read when you greet.\ntype: user\n---\n\nhello\n"},
		{"note", "---\nname: greet\ndescription: Read when you greet.\ntype: user\nsessions: [a, b]\n---\n\nhello\n"},
	}
	s := newStore(t)
	for _, tt := range tests {
		v := write(t, s, first(tt.kind, "greet", tt.body))
		if v.Body != BodyHash([]byte(want)) {
			t.Errorf("%s %q: the body hash is %s, want the hash of %q", tt.kind, tt.body, v.Body, want)
		}
	}
	db := dbOf(t, s)
	if n := count(t, db, "content"); n != 1 {
		t.Errorf("content holds %d bodies, want 1", n)
	}
	var stored string
	if err := db.QueryRow("SELECT bytes FROM content").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != want {
		t.Errorf("content holds %q, want %q", stored, want)
	}
}

func TestScriptBodyIsStoredByteForByte(t *testing.T) {
	tests := []struct {
		kind, name, body string
	}{
		{"script", "greet", "#!/bin/sh\n# Run when you greet.\necho hello\n"},
		{"script", "front", "---\nname: front\nsessions: [a]\n---\n"},
		{"skill", "voice/SKILL.md", "---\nname: voice\ndescription: Use when you write.\n---\n\n# Voice\n"},
		{"skill", "voice/check.sh", "#!/bin/sh\r\necho check\r\n"},
		{"topic", "payments", "---\nname: payments\ndescription: Read when you pay.\n---\n"},
		{"conventions", "conventions", "# Conventions\n"},
		{"glossary", "glossary", "---\nname: x\n---\n"},
		{"memory", "plain", "no frontmatter\nname: x\n"},
		{"memory", "open", "---\nname: open\nno closing line\n"},
		{"note", "empty", ""},
	}
	s := newStore(t)
	db := dbOf(t, s)
	for _, tt := range tests {
		v := write(t, s, first(tt.kind, tt.name, tt.body))
		var stored []byte
		if err := db.QueryRow("SELECT bytes FROM content WHERE hash = ?", v.Body).Scan(&stored); err != nil {
			t.Fatalf("%s %s: %v", tt.kind, tt.name, err)
		}
		if string(stored) != tt.body || v.Body != BodyHash([]byte(tt.body)) {
			t.Errorf("%s %s: content holds %q under %s, want %q under its hash", tt.kind, tt.name, stored, v.Body, tt.body)
		}
	}
}

func TestDescriptionOfEachKind(t *testing.T) {
	const fm = "---\nname: x\ndescription: Read when you test.\n---\n\n# Title\n"
	tests := []struct {
		kind, body, want string
	}{
		{"memory", fm, "Read when you test."},
		{"plan", fm, "Read when you test."},
		{"note", fm, "Read when you test."},
		{"skill", fm, "Read when you test."},
		{"topic", fm, "Read when you test."},
		{"memory", "---\ndescription: \"Read when: you test.\"\n---\n", "Read when: you test."},
		{"memory", "no frontmatter\n", ""},
		{"memory", "---\ntype: user\n---\n", ""},
		{"memory", "---\ndescription: [a, b]\n---\n", ""},
		{"skill", "#!/bin/sh\n# Run when you test.\n", ""},
		{"script", "#!/bin/sh\n# Run when you test.\necho\n", "Run when you test."},
		{"script", "#!/bin/sh\n\n  #   Run when you test.  \n", "Run when you test."},
		{"script", "# Run when you test.\n", "Run when you test."},
		{"script", "#!/bin/sh\n#\n# Run when you test.\n", ""},
		{"script", "#!/bin/sh\necho\n# Run when you test.\n", ""},
		{"script", fm, ""},
		{"conventions", fm, "Read before you change anything in this repo."},
		{"glossary", "# Glossary\n", "Read before you name anything at this level."},
	}
	s := newStore(t)
	db := dbOf(t, s)
	for _, tt := range tests {
		v := write(t, s, first(tt.kind, "x", tt.body))
		var got string
		if err := db.QueryRow("SELECT description FROM summary WHERE hash = ? AND kind = ?", v.Body, tt.kind).Scan(&got); err != nil {
			t.Fatalf("%s %q: %v", tt.kind, tt.body, err)
		}
		if got != tt.want {
			t.Errorf("%s %q: the description is %q, want %q", tt.kind, tt.body, got, tt.want)
		}
	}
}

func TestSameBytesTwoKindsTwoSummaries(t *testing.T) {
	const body = "#!/bin/sh\n# Run when you test.\necho\n"
	for _, kinds := range [][2]string{{"script", "skill"}, {"skill", "script"}} {
		s := newStore(t)
		a := write(t, s, first(kinds[0], "x/check.sh", body))
		b := write(t, s, first(kinds[1], "x/check.sh", body))
		if a.Body != b.Body {
			t.Fatalf("%v: the body hashes differ: %s and %s", kinds, a.Body, b.Body)
		}
		db := dbOf(t, s)
		if n := count(t, db, "content"); n != 1 {
			t.Errorf("%v: content holds %d bodies, want 1", kinds, n)
		}
		want := map[string]string{"script": "Run when you test.", "skill": ""}
		rows, err := db.Query("SELECT kind, description FROM summary WHERE hash = ?", a.Body)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for rows.Next() {
			var k, d string
			if err := rows.Scan(&k, &d); err != nil {
				t.Fatal(err)
			}
			got[k] = d
		}
		rows.Close()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v: the summaries are %v, want %v", kinds, got, want)
		}
	}
}

func TestRepeatedFirstWriteIsOneVersion(t *testing.T) {
	s := newStore(t)
	doc := NewDocID()
	if !hexID.MatchString(doc) || doc == NewDocID() {
		t.Fatalf("NewDocID returned %q, want 16 random bytes in hex", doc)
	}
	c := Change{Doc: doc, Kind: "note", Name: "linked", Body: []byte("---\ndescription: Read when you link " + doc + ".\n---\n"), Session: "claude:1"}
	v1 := write(t, s, c)
	c.Session = "claude:2"
	v2 := write(t, s, c)
	if v1.ID != v2.ID || v1.Doc != doc {
		t.Errorf("the writes gave the versions %s and %s of the document %s, want one version of %s", v1.ID, v2.ID, v1.Doc, doc)
	}
	if n := count(t, dbOf(t, s), "version"); n != 1 {
		t.Errorf("the store holds %d versions, want 1", n)
	}
}

func TestWriteRefusesASecondFirstVersion(t *testing.T) {
	s := newStore(t)
	v := write(t, s, Change{Doc: refDoc, Kind: "memory", Name: "atanas", Body: []byte("hello\n")})
	for _, c := range []Change{
		{Doc: refDoc, Kind: "memory", Name: "atanas", Body: []byte("bye\n")},
		{Doc: refDoc, Kind: "note", Name: "elsewhere", Body: []byte("hello\n")},
	} {
		if _, err := s.Write(c); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), refDoc) {
			t.Errorf("a second first version of %s %s returned %v, want ErrRefused that names the document", c.Kind, c.Name, err)
		}
	}
	if n := count(t, dbOf(t, s), "version"); n != 1 {
		t.Errorf("the store holds %d versions, want 1", n)
	}

	// A fetch inserted the document.
	other := newStore(t)
	fetched(t, other, []Version{v}, "hello\n")
	if _, err := other.Write(Change{Doc: refDoc, Kind: "memory", Name: "atanas", Body: []byte("bye\n")}); !errors.Is(err, ErrRefused) {
		t.Errorf("a second first version of a fetched document returned %v, want ErrRefused", err)
	}
	if n := count(t, dbOf(t, other), "version"); n != 1 {
		t.Errorf("the store holds %d versions, want 1", n)
	}
}

// sessionsOf returns the sessions of doc, and fails the test on an error.
func sessionsOf(t *testing.T, s *Store, doc string) []string {
	t.Helper()
	got, err := s.Sessions(doc)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSessionsOfADocument(t *testing.T) {
	s := newStore(t)
	doc, other := NewDocID(), NewDocID()
	if got := sessionsOf(t, s, doc); len(got) != 0 {
		t.Errorf("a new document has the sessions %v, want none", got)
	}
	if err := s.AddSessions(doc, []string{"claude:2", "codex:1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSessions(doc, []string{"claude:1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSessions(other, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := sessionsOf(t, s, doc), []string{"claude:2", "codex:1", "claude:1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the sessions are %v, want %v in the order of their adds", got, want)
	}
	if got := sessionsOf(t, s, other); len(got) != 0 {
		t.Errorf("the other document has the sessions %v, want none", got)
	}
	for _, bad := range []struct {
		doc      string
		sessions []string
	}{
		{"not-an-id", []string{"claude:1"}},
		{doc, []string{""}},
	} {
		if err := s.AddSessions(bad.doc, bad.sessions); !errors.Is(err, ErrRefused) {
			t.Errorf("AddSessions(%q, %q) = %v, want ErrRefused", bad.doc, bad.sessions, err)
		}
	}
}

func TestAddSessionsTwiceKeepsOneRow(t *testing.T) {
	s := newStore(t)
	doc := NewDocID()
	for range 2 {
		if err := s.AddSessions(doc, []string{"claude:1", "codex:1", "claude:1"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(t, dbOf(t, s), "provenance WHERE doc = ?", doc); n != 2 {
		t.Errorf("provenance holds %d rows of the document, want 2", n)
	}
	if got, want := sessionsOf(t, s, doc), []string{"claude:1", "codex:1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the sessions are %v, want %v", got, want)
	}
}

func TestStoredHashEqualsTheBodyOfAWrite(t *testing.T) {
	s := newStore(t)
	for _, c := range []struct{ kind, name, body string }{
		{"memory", "greet", "---\nname: greet\ndescription: Read when you greet.\nsessions:\n  - claude:1\n---\n\nhello\n"},
		{"note", "spike", "---\nname: spike\ndescription: Read when you measure.\nsessions: []\n---\n\n# Spike\n"},
		{"plan", "release", "no frontmatter\n"},
		{"topic", "memories/payments", "---\nname: payments\ndescription: Read when you pay.\nsessions: [a]\n---\n"},
		{"script", "stack", "#!/bin/sh\n# Run when you start the stack.\n"},
		{"skill", "voice/SKILL.md", "---\nname: voice\nsessions: [a]\n---\n"},
		{"glossary", "", "# Glossary\n"},
	} {
		v := write(t, s, first(c.kind, c.name, c.body))
		if got := StoredHash(c.kind, []byte(c.body)); got != v.Body {
			t.Errorf("StoredHash(%s, %q) = %s, want the body %s of the write", c.kind, c.body, got, v.Body)
		}
	}
}

// writeAll writes changes with WriteAll, and fails the test on an error.
func writeAll(t *testing.T, s *Store, changes ...Change) []Version {
	t.Helper()
	vs, err := s.WriteAll(changes)
	if err != nil {
		t.Fatalf("WriteAll: %v", err)
	}
	return vs
}

// firstID returns the id of the first version that c writes, when c names a new document.
func firstID(c Change) string {
	return VersionID(Fields{Doc: c.Doc, Level: c.Level, Kind: c.Kind, Name: c.Name, Exec: c.Exec, Body: StoredHash(c.Kind, c.Body)})
}

func TestWriteAllIsOneTransaction(t *testing.T) {
	s := newStore(t)
	old := write(t, s, first("memory", "old", "old\n"))
	tests := []struct {
		name   string
		second Change
	}{
		{"an unknown parent", Change{Parents: []string{refOther}, Kind: "memory", Name: "b", Body: []byte("b\n")}},
		{"an unknown kind", Change{Doc: NewDocID(), Kind: "memories", Name: "b", Body: []byte("b\n")}},
		{"a second first version", Change{Doc: old.Doc, Kind: "memory", Name: "old", Body: []byte("other\n")}},
	}
	for _, tt := range tests {
		_, err := s.WriteAll([]Change{first("memory", "a", "a\n"), next(old, "new\n"), tt.second})
		if err == nil {
			t.Errorf("%s: WriteAll returned no error", tt.name)
		}
		db := dbOf(t, s)
		if n := count(t, db, "version"); n != 1 {
			t.Errorf("%s: the store holds %d versions, want only the old one", tt.name, n)
		}
		if n := count(t, db, "content"); n != 1 {
			t.Errorf("%s: the store holds %d bodies, want only the old one", tt.name, n)
		}
		wantDerivedTables(t, s, tt.name)
	}
	if _, err := s.WriteAll([]Change{{Doc: NewDocID(), Kind: "memories", Name: "b", Body: []byte("b\n")}}); !errors.Is(err, ErrRefused) {
		t.Errorf("a refused change returned %v, want ErrRefused", err)
	}
}

func TestWriteAllChainsItsChanges(t *testing.T) {
	s := newStore(t)
	a := first("memory", "a", "a\n")
	b := Change{Parents: []string{firstID(a)}, Kind: "memory", Name: "b", Body: []byte("b\n")}
	c := Change{Parents: []string{VersionID(Fields{Doc: a.Doc, Parents: b.Parents, Kind: "memory", Name: "b", Body: StoredHash("memory", b.Body)})},
		Kind: "memory", Name: "b", Forgotten: true}
	vs := writeAll(t, s, a, b, c)
	if len(vs) != 3 {
		t.Fatalf("WriteAll returned %d versions, want 3", len(vs))
	}
	for i, v := range vs {
		if v.Doc != a.Doc {
			t.Errorf("the version %d has the document %s, want %s", i, v.Doc, a.Doc)
		}
	}
	if !reflect.DeepEqual(vs[1].Parents, []string{vs[0].ID}) || !reflect.DeepEqual(vs[2].Parents, []string{vs[1].ID}) || !vs[2].Forgotten {
		t.Errorf("the versions are %+v, want a chain that ends with a forget", vs)
	}
	hist, err := s.History(a.Doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 3 || hist[0].ID != vs[2].ID {
		t.Errorf("the history is %+v, want the three versions from the forget back", hist)
	}
}

func TestWriteAllKeepsTheHeadTable(t *testing.T) {
	s := newStore(t)
	x := write(t, s, first("memory", "x", "x\n"))
	y := write(t, s, first("note", "y", "y\n"))
	a := first("memory", "a", "a\n")
	writeAll(t, s,
		a,
		Change{Parents: []string{firstID(a)}, Level: "dev/app", Kind: "memory", Name: "a", Body: []byte("a\n")},
		next(x, "x2\n"),
		forget(y),
	)
	wantDerivedTables(t, s, "WriteAll")
	if n := len(headTable(t, s)); n != 3 {
		t.Errorf("the table head holds %d rows, want 3", n)
	}
}

func TestWriteAllAddsTheSessions(t *testing.T) {
	s := newStore(t)
	x := write(t, s, first("memory", "x", "x\n"))
	a := first("memory", "a", "a\n")
	a.Sessions = []string{"claude:1", "codex:2"}
	nx := next(x, "x2\n")
	nx.Sessions = []string{"claude:1"}
	vs := writeAll(t, s, a, nx)
	if got, want := sessionsOf(t, s, vs[0].Doc), []string{"claude:1", "codex:2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the new document has the sessions %v, want %v", got, want)
	}
	if got, want := sessionsOf(t, s, x.Doc), []string{"claude:1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the revised document has the sessions %v, want %v", got, want)
	}

	// A version that the store holds already still adds its sessions.
	again := next(x, "x2\n")
	again.Sessions = []string{"claude:3"}
	vs2 := writeAll(t, s, again)
	if vs2[0].ID != vs[1].ID {
		t.Errorf("the same change gave the version %s, want the stored %s", vs2[0].ID, vs[1].ID)
	}
	if got, want := sessionsOf(t, s, x.Doc), []string{"claude:1", "claude:3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the sessions are %v, want %v", got, want)
	}

	bad := first("memory", "b", "b\n")
	bad.Sessions = []string{""}
	if _, err := s.WriteAll([]Change{bad}); !errors.Is(err, ErrRefused) {
		t.Errorf("an empty session returned %v, want ErrRefused", err)
	}
}

func TestWriteAllRollsBackTheSessions(t *testing.T) {
	s := newStore(t)
	x := write(t, s, first("memory", "x", "x\n"))
	a := first("memory", "a", "a\n")
	a.Sessions = []string{"claude:1"}
	nx := next(x, "x2\n")
	nx.Sessions = []string{"claude:1"}
	bad := Change{Parents: []string{refOther}, Kind: "memory", Name: "b", Body: []byte("b\n")}
	if _, err := s.WriteAll([]Change{a, nx, bad}); err == nil {
		t.Fatal("WriteAll returned no error")
	}
	if n := count(t, dbOf(t, s), "provenance"); n != 0 {
		t.Errorf("provenance holds %d rows, want none", n)
	}
}

// TestRefusesReservedPath checks that a write refuses a path under the reserved prefix -/ of the wiki, and that a
// forget there and a write beside it pass.
func TestRefusesReservedPath(t *testing.T) {
	s := newStore(t)
	tests := []struct {
		name  string
		level string
	}{
		{"the level -", "-"},
		{"a level below -", "-/work"},
	}
	for _, tt := range tests {
		c := first("memory", "fact", "a fact\n")
		c.Level = tt.level
		if _, err := s.Write(c); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "-/") {
			t.Errorf("%s: Write returned %v, want ErrRefused that names -/", tt.name, err)
		}
		if _, err := s.WriteAll([]Change{first("memory", "other", "other\n"), c}); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: WriteAll returned %v, want ErrRefused", tt.name, err)
		}
	}
	if n := count(t, dbOf(t, s), "version"); n != 0 {
		t.Errorf("the store holds %d versions, want 0", n)
	}
	for _, level := range []string{"-a", "a/-", "work"} {
		c := first("memory", "fact", "a fact\n")
		c.Level = level
		write(t, s, c)
	}
}
