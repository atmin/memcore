package sqlstore

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// rowsHeader is the first line of the plain bytes of a row object.
const rowsHeader = "memcore object 1\n"

// rowTables are the tables of a row object, in the order of their records.
var rowTables = []string{"content", "purged", "provenance", "version", "accept"}

// The indexes of rowTables.
const (
	tableContent = iota
	tablePurged
	tableProvenance
	tableVersion
	tableAccept
)

// ErrRowFormat means that bytes are not the plain bytes of a row object that EncodeRows writes.
var ErrRowFormat = errors.New("not the form of a row object")

// Purge is a row of the table purged: the hash of a purged body, and the time of the purge.
type Purge struct {
	Hash string
	Time int64
}

// Provenance is a row of the table provenance: a session that wrote a document.
type Provenance struct {
	Doc, Session string
}

// RowSet holds the rows of the synced tables that one row object carries.
type RowSet struct {
	Bodies   [][]byte // the rows of content: the receiver computes each hash
	Purges   []Purge
	Sessions []Provenance
	Versions []Version // the receiver computes each id
	Accepts  []Acceptance
}

// record is the encoded record of one row, with its table, the key of its row, and the row: a []byte of a body,
// a Purge, a Provenance, a Version or an Acceptance.
type record struct {
	table int
	key   string
	data  []byte
	row   any
}

// EncodeRows returns the plain bytes of a row object that holds rs. The records are sorted by table, and inside
// a table by key. A row that rs holds twice is written once: of two versions with one id, the row that the merge
// rule keeps, of two purges of one hash, the smaller time, and of two accepts of one version, the smaller tuple of
// time and machine.
func EncodeRows(rs RowSet) []byte {
	recs := records(rs)
	n := len(rowsHeader)
	for _, r := range recs {
		n += len(r.data)
	}
	out := make([]byte, 0, n)
	out = append(out, rowsHeader...)
	for _, r := range recs {
		out = append(out, r.data...)
	}
	return out
}

// records returns the records of rs in the order of EncodeRows, with no repeated key.
func records(rs RowSet) []record {
	var out []record

	bodies := make([]record, 0, len(rs.Bodies))
	for _, b := range rs.Bodies {
		bodies = append(bodies, record{tableContent, BodyHash(b), contentRecord(b), b})
	}
	slices.SortStableFunc(bodies, func(a, b record) int { return strings.Compare(a.key, b.key) })
	out = append(out, slices.CompactFunc(bodies, func(a, b record) bool { return a.key == b.key })...)

	purges := slices.Clone(rs.Purges)
	slices.SortFunc(purges, func(a, b Purge) int { return cmp.Or(strings.Compare(a.Hash, b.Hash), cmp.Compare(a.Time, b.Time)) })
	purges = slices.CompactFunc(purges, func(a, b Purge) bool { return a.Hash == b.Hash })
	for _, p := range purges {
		out = append(out, record{tablePurged, p.Hash, appendRecord(nil, "purged", purgeFields(p)), p})
	}

	sessions := slices.Clone(rs.Sessions)
	slices.SortFunc(sessions, func(a, b Provenance) int {
		return cmp.Or(strings.Compare(a.Doc, b.Doc), strings.Compare(a.Session, b.Session))
	})
	for _, p := range slices.Compact(sessions) {
		out = append(out, record{tableProvenance, sessionKey(p.Doc, p.Session), appendRecord(nil, "provenance", sessionFields(p.Doc, p.Session)), p})
	}

	versions := slices.Clone(rs.Versions)
	for i := range versions {
		versions[i].ID = VersionID(versions[i].Fields)
	}
	slices.SortFunc(versions, func(a, b Version) int { return cmp.Or(strings.Compare(a.ID, b.ID), compareMerge(a, b)) })
	versions = slices.CompactFunc(versions, func(a, b Version) bool { return a.ID == b.ID })
	for _, v := range versions {
		out = append(out, record{tableVersion, v.ID, appendRecord(nil, "version", versionFields(v)), v})
	}

	accepts := slices.Clone(rs.Accepts)
	slices.SortFunc(accepts, func(a, b Acceptance) int { return cmp.Or(strings.Compare(a.Version, b.Version), compareAccepts(a, b)) })
	accepts = slices.CompactFunc(accepts, func(a, b Acceptance) bool { return a.Version == b.Version })
	for _, a := range accepts {
		out = append(out, record{tableAccept, a.Version, appendRecord(nil, "accept", acceptFields(a)), a})
	}
	return out
}

// compareMerge orders two rows of one version by the merge rule: the smaller tuple of time, machine id, session
// and reason comes first, and wins.
func compareMerge(a, b Version) int {
	return cmp.Or(cmp.Compare(a.Time, b.Time), strings.Compare(a.Machine, b.Machine),
		strings.Compare(a.Session, b.Session), strings.Compare(a.Reason, b.Reason))
}

// purgeFields returns the fields of the record of p, in their order.
func purgeFields(p Purge) []field {
	return []field{{"hash", p.Hash}, {"time", strconv.FormatInt(p.Time, 10)}}
}

// appendRecord appends the record of table with fields to dst.
func appendRecord(dst []byte, table string, fields []field) []byte {
	dst = append(dst, table...)
	dst = append(dst, ' ')
	dst = strconv.AppendInt(dst, int64(len(fields)), 10)
	dst = append(dst, '\n')
	for _, f := range fields {
		dst = appendField(dst, f.name, []byte(f.value))
	}
	return dst
}

// appendField appends one field to dst: the name, a space, the length, a line feed, the value and a line feed.
func appendField(dst []byte, name string, value []byte) []byte {
	dst = append(dst, name...)
	dst = append(dst, ' ')
	dst = strconv.AppendInt(dst, int64(len(value)), 10)
	dst = append(dst, '\n')
	dst = append(dst, value...)
	return append(dst, '\n')
}

// contentRecord returns the record of a body.
func contentRecord(body []byte) []byte {
	dst := make([]byte, 0, len(body)+32)
	dst = append(dst, "content 1\n"...)
	return appendField(dst, "bytes", body)
}

// The names of the fields of each table, in their order.
var fieldNames = [][]string{
	tableContent:    {"bytes"},
	tablePurged:     names(purgeFields(Purge{})),
	tableProvenance: names(sessionFields("", "")),
	tableVersion:    names(versionFields(Version{})),
	tableAccept:     names(acceptFields(Acceptance{})),
}

// names returns the names of fields.
func names(fields []field) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = f.name
	}
	return out
}

// DecodeRows returns the rows of the plain bytes of a row object. It refuses bytes that EncodeRows would not write,
// and each row that a write of the store would not produce, with ErrRowFormat.
func DecodeRows(b []byte) (RowSet, error) {
	rs, err := decodeRows(b)
	if err != nil {
		return RowSet{}, fmt.Errorf("decode rows: %w", err)
	}
	return rs, nil
}

// rowError returns an error of the form of a row object.
func rowError(format string, args ...any) error {
	return fmt.Errorf(format+": %w", append(args, ErrRowFormat)...)
}

func decodeRows(b []byte) (RowSet, error) {
	rest, ok := bytes.CutPrefix(b, []byte(rowsHeader))
	if !ok {
		return RowSet{}, rowError("the first line is not %q", strings.TrimSuffix(rowsHeader, "\n"))
	}
	r := &rowReader{rest: rest}
	var rs RowSet
	prevTable, prevKey := -1, ""
	for len(r.rest) > 0 {
		start := len(r.rest)
		table, err := r.table()
		if err != nil {
			return RowSet{}, err
		}
		values := make([]string, len(fieldNames[table]))
		var body []byte
		for i, name := range fieldNames[table] {
			v, err := r.value(name)
			if err != nil {
				return RowSet{}, fmt.Errorf("a record of %s: %w", rowTables[table], err)
			}
			if table == tableContent {
				body = bytes.Clone(v)
			} else {
				values[i] = string(v)
			}
		}
		size := start - len(r.rest)
		var key string
		switch table {
		case tableContent:
			if len(body) > maxBody {
				return RowSet{}, rowError("a body holds %d bytes, more than %d", len(body), maxBody)
			}
			key = BodyHash(body)
			rs.Bodies = append(rs.Bodies, body)
		case tablePurged:
			p, err := purgeRow(values)
			if err != nil {
				return RowSet{}, err
			}
			key = p.Hash
			rs.Purges = append(rs.Purges, p)
		case tableProvenance:
			p, err := provenanceRow(values, size)
			if err != nil {
				return RowSet{}, err
			}
			key = sessionKey(p.Doc, p.Session)
			rs.Sessions = append(rs.Sessions, p)
		case tableVersion:
			v, err := versionRow(values, size)
			if err != nil {
				return RowSet{}, err
			}
			key = v.ID
			rs.Versions = append(rs.Versions, v)
		case tableAccept:
			a, err := acceptRow(values)
			if err != nil {
				return RowSet{}, err
			}
			key = a.Version
			rs.Accepts = append(rs.Accepts, a)
		}
		if table < prevTable {
			return RowSet{}, rowError("a record of %s comes after a record of %s", rowTables[table], rowTables[prevTable])
		}
		if table == prevTable && key <= prevKey {
			return RowSet{}, rowError("the record %s of %s does not come after %s", key, rowTables[table], prevKey)
		}
		prevTable, prevKey = table, key
	}
	return rs, nil
}

// maxLine is the most bytes of the line of a table or of a field, without its line feed.
const maxLine = 32

// rowReader reads the records of a row object.
type rowReader struct {
	rest []byte
}

// line returns the next line, without its line feed.
func (r *rowReader) line() (string, error) {
	i := bytes.IndexByte(r.rest[:min(len(r.rest), maxLine+1)], '\n')
	if i < 0 {
		return "", rowError("a line of a table or of a field has no line feed within %d bytes", maxLine+1)
	}
	l := string(r.rest[:i])
	r.rest = r.rest[i+1:]
	return l, nil
}

// table reads the line of a table, and returns the index of the table.
func (r *rowReader) table() (int, error) {
	l, err := r.line()
	if err != nil {
		return 0, err
	}
	name, countText, ok := strings.Cut(l, " ")
	table := slices.Index(rowTables, name)
	if !ok || table < 0 {
		return 0, rowError("the line %q names no table", l)
	}
	n, err := parseLength(countText)
	if err != nil {
		return 0, fmt.Errorf("the count of a record of %s: %w", name, err)
	}
	if n != len(fieldNames[table]) {
		return 0, rowError("a record of %s holds %d fields, want %d", name, n, len(fieldNames[table]))
	}
	return table, nil
}

// value reads the field name, and returns its value. It refuses a length that passes the bytes that are left.
func (r *rowReader) value(name string) ([]byte, error) {
	l, err := r.line()
	if err != nil {
		return nil, err
	}
	got, lengthText, ok := strings.Cut(l, " ")
	if !ok || got != name {
		return nil, rowError("the line %q stands where the field %s belongs", l, name)
	}
	n, err := parseLength(lengthText)
	if err != nil {
		return nil, fmt.Errorf("the length of the field %s: %w", name, err)
	}
	if n >= len(r.rest) {
		return nil, rowError("the length %d of the field %s passes the %d bytes that are left", n, name, len(r.rest))
	}
	if r.rest[n] != '\n' {
		return nil, rowError("the value of the field %s does not end with a line feed after %d bytes", name, n)
	}
	v := r.rest[:n]
	r.rest = r.rest[n+1:]
	return v, nil
}

// parseLength returns a count or a length: a decimal number of up to 10 digits, without a sign or a leading zero.
func parseLength(s string) (int, error) {
	if !isDecimal(s) || len(s) > 10 {
		return 0, rowError("%q is not a decimal number of up to 10 digits", s)
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, rowError("%q is no number", s)
	}
	return n, nil
}

// isDecimal reports whether s is a decimal number without a sign or a leading zero.
func isDecimal(s string) bool {
	if s == "" || len(s) > 1 && s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseTime returns a time: a decimal number of nanoseconds, from 0 to the largest int64.
func parseTime(s string) (int64, error) {
	if !isDecimal(s) {
		return 0, rowError("the time %q is not a decimal number", s)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, rowError("the time %q is too large", s)
	}
	return n, nil
}

// isHex reports whether s holds n lower-case hex characters.
func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !('0' <= s[i] && s[i] <= '9' || 'a' <= s[i] && s[i] <= 'f') {
			return false
		}
	}
	return true
}

// purgeRow returns the purge of the values of a record of purged.
func purgeRow(values []string) (Purge, error) {
	if !isHex(values[0], bodyHashLen) {
		return Purge{}, rowError("the purged hash %q is not %d hex characters", values[0], bodyHashLen)
	}
	t, err := parseTime(values[1])
	if err != nil {
		return Purge{}, fmt.Errorf("the purge of %s: %w", values[0], err)
	}
	return Purge{Hash: values[0], Time: t}, nil
}

// provenanceRow returns the session of the values of a record of provenance of size bytes.
func provenanceRow(values []string, size int) (Provenance, error) {
	switch {
	case !isHex(values[0], docIDLen):
		return Provenance{}, rowError("the document id %q of a session is not %d hex characters", values[0], docIDLen)
	case values[1] == "":
		return Provenance{}, rowError("a session of %s is empty", values[0])
	case size > maxRecord:
		return Provenance{}, rowError("the record of a session of %s holds %d bytes, more than %d", values[0], size, maxRecord)
	}
	return Provenance{Doc: values[0], Session: values[1]}, nil
}

// versionRow returns the version of the values of a record of version of size bytes, with the id of its fields.
func versionRow(values []string, size int) (Version, error) {
	doc, parents, level, kind, name, exec, forgotten, body, reason, machine, session, timeText :=
		values[0], values[1], values[2], values[3], values[4], values[5], values[6], values[7], values[8], values[9], values[10], values[11]
	if size > maxRecord {
		return Version{}, rowError("the record of a version of %s holds %d bytes, more than %d", doc, size, maxRecord)
	}
	if !isHex(doc, docIDLen) {
		return Version{}, rowError("the document id %q is not %d hex characters", doc, docIDLen)
	}
	var ps []string
	if parents != "" {
		ps = strings.Split(parents, " ")
	}
	for i, p := range ps {
		if !isHex(p, versionIDLen) {
			return Version{}, rowError("the parent %q of a version of %s is not %d hex characters", p, doc, versionIDLen)
		}
		if i > 0 && p <= ps[i-1] {
			return Version{}, rowError("the parents of a version of %s are not sorted, or repeat", doc)
		}
	}
	if exec != "0" && exec != "1" || forgotten != "0" && forgotten != "1" {
		return Version{}, rowError("the flags %q and %q of a version of %s are not 0 or 1", exec, forgotten, doc)
	}
	switch {
	case forgotten == "1" && body != "":
		return Version{}, rowError("a forget of %s has a body", doc)
	case forgotten == "0" && !isHex(body, bodyHashLen):
		return Version{}, rowError("the body %q of a version of %s is not %d hex characters", body, doc, bodyHashLen)
	case !isHex(machine, docIDLen):
		return Version{}, rowError("the machine id %q of a version of %s is not %d hex characters", machine, doc, docIDLen)
	}
	t, err := parseTime(timeText)
	if err != nil {
		return Version{}, fmt.Errorf("a version of %s: %w", doc, err)
	}
	if err := check(Change{Doc: doc, Parents: ps, Level: level, Kind: kind, Name: name, Forgotten: forgotten == "1"}); err != nil {
		return Version{}, rowError("a version of %s: %v", doc, err)
	}
	v := Version{
		Fields:  Fields{Doc: doc, Parents: ps, Level: level, Kind: kind, Name: name, Exec: exec == "1", Forgotten: forgotten == "1", Body: body},
		Reason:  reason,
		Machine: machine,
		Session: session,
		Time:    t,
	}
	v.ID = VersionID(v.Fields)
	return v, nil
}
