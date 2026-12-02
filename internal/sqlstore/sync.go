package sqlstore

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// syncSchema creates the local tables of the sync. They never sync.
//   - undelivered holds a mark for each row that a write of this machine added and no delivery took yet. The key
//     of a version is its id, of a body and of a purge its hash, and of a session the document, a space and the
//     session.
//   - outgoing holds the sealed objects that a delivery built and did not put yet, and outgoing_row the rows of
//     each of them.
//   - ingested holds the bucket key of each object that a fetch inserted, and ingested_body the hash of each body
//     that the object held.
const syncSchema = `
CREATE TABLE IF NOT EXISTS undelivered (tbl TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY (tbl, key));
CREATE TABLE IF NOT EXISTS outgoing (name TEXT PRIMARY KEY NOT NULL, bytes BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS outgoing_row (name TEXT NOT NULL, tbl TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY (name, tbl, key));
CREATE TABLE IF NOT EXISTS ingested (name TEXT PRIMARY KEY NOT NULL);
CREATE TABLE IF NOT EXISTS ingested_body (name TEXT NOT NULL, hash TEXT NOT NULL, PRIMARY KEY (name, hash));
CREATE INDEX IF NOT EXISTS ingested_body_hash ON ingested_body (hash);
`

// The limits of the rows of the sync.
const (
	maxBody   = 32 << 20 // the most bytes of a body
	maxRecord = 1 << 20  // the most bytes of the record of a version or of a session
)

// field is one field of a record of a row object: its name and its value.
type field struct{ name, value string }

// versionFields returns the fields of the record of v, in their order.
func versionFields(v Version) []field {
	return []field{
		{"doc", v.Doc},
		{"parents", joinParents(v.Parents)},
		{"level", v.Level},
		{"kind", v.Kind},
		{"name", v.Name},
		{"exec", flag(v.Exec)},
		{"forgotten", flag(v.Forgotten)},
		{"body", v.Body},
		{"reason", v.Reason},
		{"machine", v.Machine},
		{"session", v.Session},
		{"time", strconv.FormatInt(v.Time, 10)},
	}
}

// joinParents returns the parents sorted, without a repeat, and joined by one space.
func joinParents(parents []string) string {
	sorted := slices.Clone(parents)
	slices.Sort(sorted)
	return strings.Join(slices.Compact(sorted), " ")
}

// sessionFields returns the fields of the record of a session of doc, in their order.
func sessionFields(doc, session string) []field {
	return []field{{"doc", doc}, {"session", session}}
}

// recordLen returns the count of bytes of the record of table with fields: the line of the table and its count,
// and then each field as its name, its length, its value and two line feeds.
func recordLen(table string, fields []field) int {
	n := len(table) + 1 + len(strconv.Itoa(len(fields))) + 1
	for _, f := range fields {
		n += len(f.name) + 1 + len(strconv.Itoa(len(f.value))) + 1 + len(f.value) + 1
	}
	return n
}

// checkVersionRecord refuses a version whose record passes maxRecord.
func checkVersionRecord(v Version) error {
	if n := recordLen("version", versionFields(v)); n > maxRecord {
		return fmt.Errorf("the record of the version holds %d bytes, more than %d: %w", n, maxRecord, ErrRefused)
	}
	return nil
}

// checkSessionRecord refuses a session whose record passes maxRecord.
func checkSessionRecord(doc, session string) error {
	if n := recordLen("provenance", sessionFields(doc, session)); n > maxRecord {
		return fmt.Errorf("the record of a session holds %d bytes, more than %d: %w", n, maxRecord, ErrRefused)
	}
	return nil
}

// checkBody refuses a stored body of more than maxBody bytes.
func checkBody(body []byte) error {
	if len(body) > maxBody {
		return fmt.Errorf("the body holds %d bytes, more than %d: %w", len(body), maxBody, ErrRefused)
	}
	return nil
}

// sessionKey returns the key of the mark of a session of doc.
func sessionKey(doc, session string) string {
	return doc + " " + session
}

// markRow records that the row of tbl with key is undelivered. Call it inside the transaction of the write.
func markRow(db execer, tbl, key string) error {
	if _, err := db.Exec(`INSERT OR IGNORE INTO undelivered (tbl, key) VALUES (?, ?)`, tbl, key); err != nil {
		return fmt.Errorf("mark the %s row %s as undelivered: %w", tbl, key, err)
	}
	return nil
}
