package sqlstore

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The ids of the rows of the tests of the row objects. They are invented.
const (
	rowsMachine = "0123456789abcdef0123456789abcdef"
	byeHash     = "abc6fd595fc079d3114d4b71a4d84b1d1d0f79df1e70f8813212f2a65d8916df" // BodyHash("bye\n")
	secretHash  = "b37e50cedcd3e3f1ff64f4afc0422084ae694253cf399326868e07a35f4a45fb" // BodyHash("secret\n")
)

// rowVersion returns a version of a fetched row, with its id.
func rowVersion(f Fields, reason, session string, time int64) Version {
	v := Version{Fields: f, Reason: reason, Machine: rowsMachine, Session: session, Time: time}
	v.ID = VersionID(f)
	return v
}

// sampleRows returns a set of rows of each table, in no order.
func sampleRows() RowSet {
	v1 := rowVersion(Fields{Doc: refDoc, Kind: "memory", Name: "fact", Body: helloHash}, "a test", "claude:1", 1700000000000000000)
	v2 := rowVersion(Fields{Doc: refDoc, Parents: []string{v1.ID}, Level: "dev/app", Kind: "script", Name: "greet", Exec: true, Body: byeHash}, "", "", 2)
	gone := rowVersion(Fields{Doc: refDoc, Parents: []string{v2.ID}, Level: "dev/app", Kind: "script", Name: "greet", Forgotten: true}, "forget", "", 3)
	return RowSet{
		Bodies:   [][]byte{[]byte("bye\n"), []byte("hello\n"), {}},
		Purges:   []Purge{{Hash: secretHash, Time: 5}},
		Sessions: []Provenance{{Doc: refDoc, Session: "codex:2"}, {Doc: refDoc, Session: "claude:1"}, {Doc: refOther[:32], Session: "claude:1"}},
		Versions: []Version{gone, v2, v1},
	}
}

// decode decodes b, and fails the test on an error.
func decode(t *testing.T, b []byte) RowSet {
	t.Helper()
	rs, err := DecodeRows(b)
	if err != nil {
		t.Fatalf("DecodeRows: %v", err)
	}
	return rs
}

// sameRows reports whether a and b hold the same rows, in any order.
func sameRows(a, b RowSet) bool {
	return bytes.Equal(EncodeRows(a), EncodeRows(b)) && len(a.Bodies) == len(b.Bodies) && len(a.Purges) == len(b.Purges) &&
		len(a.Sessions) == len(b.Sessions) && len(a.Versions) == len(b.Versions) && len(a.Accepts) == len(b.Accepts)
}

func TestRowsRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		rows RowSet
	}{
		{"no rows", RowSet{}},
		{"one body", RowSet{Bodies: [][]byte{[]byte("hello\n")}}},
		{"an empty body", RowSet{Bodies: [][]byte{{}}}},
		{"a body with line feeds and zero bytes", RowSet{Bodies: [][]byte{[]byte("\n\x00\nversion 12\n")}}},
		{"one purge", RowSet{Purges: []Purge{{Hash: secretHash, Time: 0}}}},
		{"one session", RowSet{Sessions: []Provenance{{Doc: refDoc, Session: "a session with spaces\nand a line feed"}}}},
		{"one accept", RowSet{Accepts: []Acceptance{{Version: refOther, Machine: rowsMachine, Time: 3}}}},
		{"rows of each table", sampleRows()},
	}
	for _, tt := range tests {
		b := EncodeRows(tt.rows)
		got := decode(t, b)
		if !sameRows(got, tt.rows) {
			t.Errorf("%s: the rows %+v read back as %+v", tt.name, tt.rows, got)
		}
		if again := EncodeRows(got); !bytes.Equal(again, b) {
			t.Errorf("%s: the decoded rows encode to %q, want %q", tt.name, again, b)
		}
		for _, v := range got.Versions {
			if v.ID != VersionID(v.Fields) {
				t.Errorf("%s: the decoded version %+v has an id that is not the hash of its fields", tt.name, v)
			}
		}
	}
}

func TestRowsOfAStoreRoundTrip(t *testing.T) {
	s := newStore(t)
	c := first("memory", "fact", "---\nname: fact\ndescription: Read when you test.\n---\n\nText.\n")
	c.Reason, c.Session, c.Sessions = "a test", "claude:1", []string{"claude:1", "codex:2"}
	v1 := write(t, s, c)
	v2 := write(t, s, Change{Parents: []string{v1.ID}, Level: "dev/app", Kind: "memory", Name: "topic/fact", Body: []byte("moved\n")})
	gone := write(t, s, forget(v2))

	var rows RowSet
	for _, v := range []Version{v1, v2, gone} {
		rows.Versions = append(rows.Versions, v)
		if v.Forgotten {
			continue
		}
		b, err := s.Body(v.Body)
		if err != nil {
			t.Fatal(err)
		}
		rows.Bodies = append(rows.Bodies, b)
	}
	for _, session := range sessionsOf(t, s, v1.Doc) {
		rows.Sessions = append(rows.Sessions, Provenance{Doc: v1.Doc, Session: session})
	}

	got := decode(t, EncodeRows(rows))
	want := map[string]Version{}
	for _, v := range rows.Versions {
		want[v.ID] = v
	}
	for _, v := range got.Versions {
		if w := want[v.ID]; !reflect.DeepEqual(v, w) {
			t.Errorf("the version %s reads back as %+v, want %+v", v.ID, v, w)
		}
		delete(want, v.ID)
	}
	if len(want) != 0 {
		t.Errorf("the versions %v do not read back", want)
	}
	if !sameRows(got, rows) {
		t.Errorf("the rows of the store read back as %+v, want %+v", got, rows)
	}
}

// tableLine matches the line of a table in the bytes of sampleRows, where no value looks like it.
var tableLine = regexp.MustCompile(`(?m)^(content|purged|provenance|version) [0-9]+$`)

func TestRowsAreSorted(t *testing.T) {
	a := sampleRows()
	b := sampleRows()
	for _, list := range []any{b.Bodies, b.Sessions, b.Versions} {
		switch l := list.(type) {
		case [][]byte:
			l[0], l[len(l)-1] = l[len(l)-1], l[0]
		case []Provenance:
			l[0], l[len(l)-1] = l[len(l)-1], l[0]
		case []Version:
			l[0], l[len(l)-1] = l[len(l)-1], l[0]
		}
	}
	ea, eb := EncodeRows(a), EncodeRows(b)
	if !bytes.Equal(ea, eb) {
		t.Fatalf("two orders of the rows give two encodings:\n%q\n%q", ea, eb)
	}

	// The records follow the order of the tables, and the order of the keys inside a table.
	got := decode(t, ea)
	var keys []string
	for _, body := range got.Bodies {
		keys = append(keys, "content "+BodyHash(body))
	}
	for _, p := range got.Purges {
		keys = append(keys, "purged "+p.Hash)
	}
	for _, p := range got.Sessions {
		keys = append(keys, "provenance "+p.Doc+" "+p.Session)
	}
	for _, v := range got.Versions {
		keys = append(keys, "version "+v.ID)
	}
	tableOrder := map[string]int{"content": 0, "purged": 1, "provenance": 2, "version": 3}
	for i := 1; i < len(keys); i++ {
		ta, ka, _ := strings.Cut(keys[i-1], " ")
		tb, kb, _ := strings.Cut(keys[i], " ")
		if tableOrder[ta] > tableOrder[tb] || ta == tb && ka >= kb {
			t.Errorf("the record %q comes after %q", keys[i], keys[i-1])
		}
	}
	var tables []string
	for _, m := range tableLine.FindAllStringSubmatch(string(ea), -1) {
		if len(tables) == 0 || tables[len(tables)-1] != m[1] {
			tables = append(tables, m[1])
		}
	}
	if want := []string{"content", "purged", "provenance", "version"}; !reflect.DeepEqual(tables, want) {
		t.Errorf("the tables come in the order %v, want %v", tables, want)
	}

	// A repeated row is written once, and a version or a purge keeps the row of the merge rule.
	twice := sampleRows()
	later := twice.Versions[2]
	later.Reason, later.Time = "later", later.Time+1
	twice.Versions = append(twice.Versions, later, twice.Versions[0])
	twice.Bodies = append(twice.Bodies, []byte("hello\n"))
	twice.Purges = append(twice.Purges, Purge{Hash: secretHash, Time: 9})
	twice.Sessions = append(twice.Sessions, twice.Sessions[0])
	if e := EncodeRows(twice); !bytes.Equal(e, ea) {
		t.Errorf("repeated rows give the encoding %q, want %q", e, ea)
	}
}

// textRecord spells out one record: the line of the table, and each field as a name and a value.
func textRecord(table string, fields ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d\n", table, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		fmt.Fprintf(&b, "%s %d\n%s\n", fields[i], len(fields[i+1]), fields[i+1])
	}
	return b.String()
}

// versionText spells out the fields of a version record, with the changes of change applied by name.
func versionText(change ...string) []string {
	fields := []string{
		"doc", refDoc, "parents", "", "level", "", "kind", "memory", "name", "fact", "exec", "0", "forgotten", "0",
		"body", helloHash, "reason", "", "machine", rowsMachine, "session", "", "time", "1",
	}
	for i := 0; i+1 < len(change); i += 2 {
		for j := 0; j < len(fields); j += 2 {
			if fields[j] == change[i] {
				fields[j+1] = change[i+1]
			}
		}
	}
	return fields
}

func TestDecodeRowsRefuses(t *testing.T) {
	const head = "memcore object 1\n"
	v1 := VersionID(Fields{Doc: refDoc, Kind: "memory", Name: "fact", Body: helloHash})
	good := textRecord("version", versionText()...)
	swapped := versionText()
	swapped[0], swapped[1], swapped[2], swapped[3] = swapped[2], swapped[3], swapped[0], swapped[1]
	if _, err := DecodeRows([]byte(head + good)); err != nil {
		t.Fatalf("the good record is refused: %v", err)
	}
	tests := []struct {
		name, text string
	}{
		// The frame of the bytes.
		{"no bytes", ""},
		{"another first line", "memcore object 2\n" + good},
		{"a first line without its line feed", "memcore object 1"},
		{"an unknown table", head + textRecord("versions", versionText()...)},
		{"a table line without a count", head + "version\n"},
		{"a count with a leading zero", head + strings.Replace(good, "version 12\n", "version 012\n", 1)},
		{"a count with a sign", head + strings.Replace(good, "version 12\n", "version +12\n", 1)},
		{"a field out of order", head + textRecord("version", swapped...)},
		{"an unknown field", head + strings.Replace(good, "reason 0", "reasons 0", 1)},
		{"a missing field", head + textRecord("version", versionText()[:22]...)},
		{"a missing field at the end of the bytes", head + strings.TrimSuffix(good, "time 1\n1\n")},
		{"an extra field", head + textRecord("version", append(versionText(), "extra", "x")...)},
		{"a wrong length", head + strings.Replace(good, "kind 6\n", "kind 5\n", 1)},
		{"a length with a leading zero", head + strings.Replace(good, "kind 6\n", "kind 06\n", 1)},
		{"a length that passes the bytes that are left", head + strings.Replace(good, "time 1\n", "time 9999999999\n", 1)},
		{"a length larger than any int", head + strings.Replace(good, "time 1\n", "time 99999999999999999999999\n", 1)},
		{"a value without its line feed", head + strings.TrimSuffix(good, "\n")},
		{"bytes after the last record", head + good + "x"},
		{"a line feed after the last record", head + good + "\n"},
		{"a table out of order", head + good + textRecord("content", "bytes", "hello\n")},
		{"a repeated record", head + good + good},
		{"records out of order", head + textRecord("content", "bytes", "bye\n") + textRecord("content", "bytes", "hello\n")},
		{"sessions out of order", head + textRecord("provenance", "doc", refDoc, "session", "b") + textRecord("provenance", "doc", refDoc, "session", "a")},

		// The forms of the rows.
		{"a document id of 31 characters", head + textRecord("version", versionText("doc", refDoc[:31])...)},
		{"a document id in upper case", head + textRecord("version", versionText("doc", strings.ToUpper(refDoc))...)},
		{"a machine id that is no hex", head + textRecord("version", versionText("machine", "elsewhere")...)},
		{"a parent that is no version id", head + textRecord("version", versionText("parents", refDoc)...)},
		{"parents that are not sorted", head + textRecord("version", versionText("parents", max(v1, refOther)+" "+min(v1, refOther))...)},
		{"a repeated parent", head + textRecord("version", versionText("parents", v1+" "+v1)...)},
		{"parents with two spaces", head + textRecord("version", versionText("parents", refOther+"  "+v1)...)},
		{"an exec of 2", head + textRecord("version", versionText("exec", "2")...)},
		{"a forgotten of yes", head + textRecord("version", versionText("forgotten", "yes")...)},
		{"a forget with a body", head + textRecord("version", versionText("parents", v1, "forgotten", "1")...)},
		{"a forget without parents", head + textRecord("version", versionText("forgotten", "1", "body", "")...)},
		{"a version without a body", head + textRecord("version", versionText("body", "")...)},
		{"a body hash that is no hex", head + textRecord("version", versionText("body", strings.Repeat("g", 64))...)},
		{"a time with a leading zero", head + textRecord("version", versionText("time", "01")...)},
		{"a negative time", head + textRecord("version", versionText("time", "-1")...)},
		{"a time that is no number", head + textRecord("version", versionText("time", "now")...)},
		{"an empty time", head + textRecord("version", versionText("time", "")...)},
		{"an unknown kind", head + textRecord("version", versionText("kind", "memories")...)},
		{"a memory without a name", head + textRecord("version", versionText("name", "")...)},
		{"an empty session", head + textRecord("provenance", "doc", refDoc, "session", "")},
		{"a session of a document id that is no hex", head + textRecord("provenance", "doc", "x", "session", "a")},
		{"a purge hash that is no hash", head + textRecord("purged", "hash", refDoc, "time", "1")},
		{"a purge time that is no number", head + textRecord("purged", "hash", secretHash, "time", "x")},
		{"a version record over the limit", head + textRecord("version", versionText("reason", strings.Repeat("r", maxRecord))...)},
		{"a session record over the limit", head + textRecord("provenance", "doc", refDoc, "session", strings.Repeat("s", maxRecord))},
		{"a body over the limit", head + textRecord("content", "bytes", strings.Repeat("b", maxBody+1))},
		{"an accept of a version id that is no hex", head + textRecord("accept", "version", refDoc, "machine", rowsMachine, "time", "1")},
		{"an accept of a machine id that is no hex", head + textRecord("accept", "version", refOther, "machine", "elsewhere", "time", "1")},
		{"an accept time that is no number", head + textRecord("accept", "version", refOther, "machine", rowsMachine, "time", "x")},
		{"an accept before a version", head + textRecord("accept", "version", refOther, "machine", rowsMachine, "time", "1") + good},
	}
	for _, tt := range tests {
		rs, err := DecodeRows([]byte(tt.text))
		if !errors.Is(err, ErrRowFormat) {
			t.Errorf("%s: DecodeRows returned %+v, %v; want ErrRowFormat", tt.name, rs, err)
		}
	}
}

func TestDecodeRowsOfHandWrittenBytes(t *testing.T) {
	const text = "memcore object 1\n" +
		"content 1\n" +
		"bytes 6\nhello\n\n" +
		"content 1\n" +
		"bytes 4\nbye\n\n" +
		"purged 2\n" +
		"hash 64\nb37e50cedcd3e3f1ff64f4afc0422084ae694253cf399326868e07a35f4a45fb\n" +
		"time 1\n7\n" +
		"provenance 2\n" +
		"doc 32\n00112233445566778899aabbccddeeff\n" +
		"session 8\nclaude:1\n" +
		"version 12\n" +
		"doc 32\n00112233445566778899aabbccddeeff\n" +
		"parents 0\n\n" +
		"level 7\ndev/app\n" +
		"kind 6\nscript\n" +
		"name 5\ngreet\n" +
		"exec 1\n1\n" +
		"forgotten 1\n0\n" +
		"body 64\nabc6fd595fc079d3114d4b71a4d84b1d1d0f79df1e70f8813212f2a65d8916df\n" +
		"reason 6\na test\n" +
		"machine 32\n0123456789abcdef0123456789abcdef\n" +
		"session 0\n\n" +
		"time 19\n1700000000000000000\n"
	got := decode(t, []byte(text))
	v := rowVersion(Fields{Doc: refDoc, Level: "dev/app", Kind: "script", Name: "greet", Exec: true, Body: byeHash}, "a test", "", 1700000000000000000)
	want := RowSet{
		Bodies:   [][]byte{[]byte("hello\n"), []byte("bye\n")},
		Purges:   []Purge{{Hash: secretHash, Time: 7}},
		Sessions: []Provenance{{Doc: refDoc, Session: "claude:1"}},
		Versions: []Version{v},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the hand-written bytes read as %+v, want %+v", got, want)
	}
	if b := EncodeRows(want); string(b) != text {
		t.Errorf("the rows encode to %q, want the hand-written bytes %q", b, text)
	}
}
