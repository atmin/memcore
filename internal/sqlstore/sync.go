package sqlstore

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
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
//
// The index version_body finds the kinds of a body, for its summaries.
const syncSchema = `
CREATE TABLE IF NOT EXISTS undelivered (tbl TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY (tbl, key));
CREATE TABLE IF NOT EXISTS outgoing (name TEXT PRIMARY KEY NOT NULL, bytes BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS outgoing_row (name TEXT NOT NULL, tbl TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY (name, tbl, key));
CREATE TABLE IF NOT EXISTS ingested (name TEXT PRIMARY KEY NOT NULL);
CREATE TABLE IF NOT EXISTS ingested_body (name TEXT NOT NULL, hash TEXT NOT NULL, PRIMARY KEY (name, hash));
CREATE INDEX IF NOT EXISTS ingested_body_hash ON ingested_body (hash);
CREATE INDEX IF NOT EXISTS version_body ON version (body, kind);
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

// IngestObject is one object of a fetch: its key in the bucket, and its decoded rows.
type IngestObject struct {
	Name string
	Rows RowSet
}

// IngestPass inserts the rows of objects, the rows of other machines, in one transaction. First it inserts every
// purge, keeps the smaller time of a purge, and removes each body that a new purge names. A new purge also marks
// the rows of every outgoing object as undelivered again, and empties the outgoing tables. Then it inserts the
// other rows, and refuses each body whose hash is purged. A version that the store holds keeps the row of the
// merge rule. It records each object as ingested, with the hashes of its bodies, unless the object held a purged
// body. It marks no row as undelivered.
func (s *Store) IngestPass(objects []IngestObject) error {
	if err := s.ingestPass(objects); err != nil {
		return fmt.Errorf("ingest %d objects: %w", len(objects), err)
	}
	return nil
}

func (s *Store) ingestPass(objects []IngestObject) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	var purged []string // the hashes of the new purges
	for _, o := range objects {
		for _, p := range o.Rows.Purges {
			added, err := insertPurge(tx, p)
			if err != nil {
				return err
			}
			if added {
				purged = append(purged, p.Hash)
			}
		}
	}
	if len(purged) > 0 {
		if err := requeueOutgoing(tx); err != nil {
			return err
		}
	}
	for _, hash := range purged {
		if err := removePurgedBody(tx, hash); err != nil {
			return err
		}
	}
	touched := map[string]bool{} // the bodies whose summaries a new body or a new version may complete
	for _, o := range objects {
		clean, err := ingestRows(tx, o.Rows, touched)
		if err != nil {
			return fmt.Errorf("the object %s: %w", o.Name, err)
		}
		if clean {
			if err := recordIngested(tx, o); err != nil {
				return err
			}
		}
	}
	for _, hash := range slices.Sorted(maps.Keys(touched)) {
		if err := addSummaries(tx, hash); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// insertPurge inserts the purge p, or lowers the time of a stored purge of its hash. It reports whether the purge
// is new.
func insertPurge(tx *sql.Tx, p Purge) (bool, error) {
	var stored int64
	found, err := queryOne(tx, &stored, `SELECT time FROM purged WHERE hash = ?`, p.Hash)
	if err != nil {
		return false, fmt.Errorf("find the purge of %s: %w", p.Hash, err)
	}
	switch {
	case !found:
		_, err = tx.Exec(`INSERT INTO purged (hash, time) VALUES (?, ?)`, p.Hash, p.Time)
	case p.Time < stored:
		_, err = tx.Exec(`UPDATE purged SET time = ? WHERE hash = ?`, p.Time, p.Hash)
	}
	if err != nil {
		return false, fmt.Errorf("insert the purge of %s: %w", p.Hash, err)
	}
	return !found, nil
}

// removePurgedBody removes the body hash, its summaries and its mark. It removes from the ingested objects each
// object that held the body, so a later pass gets it again.
func removePurgedBody(tx *sql.Tx, hash string) error {
	for _, q := range []string{
		`DELETE FROM content WHERE hash = ?`,
		`DELETE FROM summary WHERE hash = ?`,
		`DELETE FROM undelivered WHERE tbl = 'content' AND key = ?`,
	} {
		if _, err := tx.Exec(q, hash); err != nil {
			return fmt.Errorf("remove the purged body %s: %w", hash, err)
		}
	}
	names, err := queryTexts(tx, `SELECT DISTINCT name FROM ingested_body WHERE hash = ?`, hash)
	if err != nil {
		return fmt.Errorf("find the objects of the purged body %s: %w", hash, err)
	}
	for _, name := range names {
		for _, q := range []string{`DELETE FROM ingested WHERE name = ?`, `DELETE FROM ingested_body WHERE name = ?`} {
			if _, err := tx.Exec(q, name); err != nil {
				return fmt.Errorf("forget the object %s of the purged body %s: %w", name, hash, err)
			}
		}
	}
	return nil
}

// ingestRows inserts the bodies, the sessions and the versions of rows. It adds to touched the hash of each new
// body and of the body of each new version. It reports whether the rows held no purged body.
func ingestRows(tx *sql.Tx, rows RowSet, touched map[string]bool) (bool, error) {
	clean := true
	for _, b := range rows.Bodies {
		hash := BodyHash(b)
		purged, err := isPurged(tx, hash)
		if err != nil {
			return false, err
		}
		if purged {
			clean = false
			continue
		}
		if b == nil {
			b = []byte{} // the column is NOT NULL
		}
		res, err := tx.Exec(`INSERT OR IGNORE INTO content (hash, bytes) VALUES (?, ?)`, hash, b)
		if err != nil {
			return false, fmt.Errorf("insert the body %s: %w", hash, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return false, fmt.Errorf("insert the body %s: %w", hash, err)
		} else if n > 0 {
			touched[hash] = true
		}
	}
	for _, p := range rows.Sessions {
		if err := addSessions(tx, p.Doc, []string{p.Session}, false); err != nil {
			return false, err
		}
	}
	for _, v := range rows.Versions {
		added, err := mergeVersion(tx, v)
		if err != nil {
			return false, err
		}
		if added && !v.Forgotten {
			touched[v.Body] = true
		}
	}
	return clean, nil
}

// mergeVersion inserts the version v of another machine. It refuses a version whose id is not the hash of its
// fields; an empty id is computed. When the store holds the version, the row with the smaller tuple of time,
// machine id, session and reason keeps all four fields. It reports whether the version is new.
func mergeVersion(tx *sql.Tx, v Version) (bool, error) {
	id := VersionID(v.Fields)
	if v.ID != "" && v.ID != id {
		return false, fmt.Errorf("the version %s has the fields of the id %s: %w", v.ID, id, ErrRefused)
	}
	v.ID = id
	_, found, err := versionByID(tx, id)
	if err != nil {
		return false, err
	}
	if !found {
		return true, insertVersion(tx, v)
	}
	if _, err := tx.Exec(`UPDATE version SET reason = ?, machine = ?, session = ?, time = ?
		WHERE id = ? AND (time, machine, coalesce(session, ''), coalesce(reason, '')) > (?, ?, ?, ?)`,
		nullable(v.Reason), v.Machine, nullable(v.Session), v.Time, id, v.Time, v.Machine, v.Session, v.Reason); err != nil {
		return false, fmt.Errorf("merge the version %s: %w", id, err)
	}
	return false, nil
}

// recordIngested records the object o as ingested, with the hash of each of its bodies.
func recordIngested(tx *sql.Tx, o IngestObject) error {
	if _, err := tx.Exec(`INSERT OR IGNORE INTO ingested (name) VALUES (?)`, o.Name); err != nil {
		return fmt.Errorf("record the object %s: %w", o.Name, err)
	}
	for _, b := range o.Rows.Bodies {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO ingested_body (name, hash) VALUES (?, ?)`, o.Name, BodyHash(b)); err != nil {
			return fmt.Errorf("record the bodies of the object %s: %w", o.Name, err)
		}
	}
	return nil
}

// addSummaries adds the summary of the body hash for each kind of a version of it that has none, as Rebuild
// makes it. A purged or a missing body gets none.
func addSummaries(tx *sql.Tx, hash string) error {
	b, err := body(tx, hash)
	if errors.Is(err, ErrPurged) || errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the body %s: %w", hash, err)
	}
	kinds, err := queryTexts(tx, `SELECT DISTINCT kind FROM version WHERE body = ? AND kind NOT IN (SELECT kind FROM summary WHERE hash = ?) ORDER BY kind`, hash, hash)
	if err != nil {
		return fmt.Errorf("read the kinds of the body %s: %w", hash, err)
	}
	for _, kind := range kinds {
		if _, err := tx.Exec(`INSERT INTO summary (hash, kind, description) VALUES (?, ?, ?)`, hash, kind, describe(kind, b)); err != nil {
			return fmt.Errorf("insert the summary of %s: %w", hash, err)
		}
	}
	return nil
}

// queryTexts returns the one text column that query selects.
func queryTexts(q querier, query string, args ...any) ([]string, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Ingested reports which of names the store records as ingested.
func (s *Store) Ingested(names []string) (map[string]bool, error) {
	out := make(map[string]bool, len(names))
	for chunk := range slices.Chunk(names, 500) {
		args := make([]any, len(chunk))
		for i, n := range chunk {
			args[i] = n
		}
		found, err := queryTexts(s.db, `SELECT name FROM ingested WHERE name IN (?`+strings.Repeat(", ?", len(chunk)-1)+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("read the ingested objects: %w", err)
		}
		for _, n := range found {
			out[n] = true
		}
	}
	return out, nil
}

// The limits of the plain bytes of a row object.
const (
	// maxObjectRows is the size at which a delivery cuts: an object ends before the record that would pass it.
	maxObjectRows = 32 << 20
	// MaxObjectPlain is the most plain bytes of a row object: one record of a body of maxBody bytes, and its frame.
	// A reader refuses more.
	MaxObjectPlain = 33 << 20
)

// Object is an outgoing object: its name in the bucket, and its sealed bytes.
type Object struct {
	Name  string
	Bytes []byte
}

// TakeOutgoing builds the objects of the undelivered rows, in one transaction. It encodes the rows in their fixed
// order, cuts them into objects at a record border, and gives the plain bytes of each object to seal, which
// returns the bytes and the name of the object. It stores each object in the table outgoing, with its rows, and
// clears the marks. It returns the count of new objects. A failure of seal changes nothing.
func (s *Store) TakeOutgoing(seal func(plain []byte) ([]byte, string, error)) (int, error) {
	n, err := s.takeOutgoing(seal)
	if err != nil {
		return 0, fmt.Errorf("take the outgoing objects: %w", err)
	}
	return n, nil
}

func (s *Store) takeOutgoing(seal func(plain []byte) ([]byte, string, error)) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	rows, err := deliverable(tx)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM undelivered`); err != nil {
		return 0, fmt.Errorf("clear the marks: %w", err)
	}
	objects := cutObjects(records(rows))
	for _, recs := range objects {
		plain := make([]byte, 0, plainLen(recs))
		plain = append(plain, rowsHeader...)
		for _, r := range recs {
			plain = append(plain, r.data...)
		}
		sealed, name, err := seal(plain)
		if err != nil {
			return 0, fmt.Errorf("seal an object of %d records: %w", len(recs), err)
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO outgoing (name, bytes) VALUES (?, ?)`, name, sealed); err != nil {
			return 0, fmt.Errorf("store the object %s: %w", name, err)
		}
		for _, r := range recs {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO outgoing_row (name, tbl, key) VALUES (?, ?, ?)`, name, rowTables[r.table], r.key); err != nil {
				return 0, fmt.Errorf("store the rows of the object %s: %w", name, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return len(objects), nil
}

// deliverable returns the undelivered rows. It is the one function that chooses the rows of a delivery: it leaves
// out the body of every purged hash, and a mark whose row is gone.
func deliverable(tx *sql.Tx) (RowSet, error) {
	var rs RowSet
	rows, err := tx.Query(`SELECT content.bytes FROM undelivered JOIN content ON content.hash = undelivered.key
		WHERE undelivered.tbl = 'content' AND content.hash NOT IN (SELECT hash FROM purged)`)
	if err != nil {
		return RowSet{}, fmt.Errorf("read the undelivered bodies: %w", err)
	}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return RowSet{}, fmt.Errorf("read the undelivered bodies: %w", err)
		}
		if b == nil {
			b = []byte{}
		}
		rs.Bodies = append(rs.Bodies, b)
	}
	if err := closeRows(rows); err != nil {
		return RowSet{}, fmt.Errorf("read the undelivered bodies: %w", err)
	}

	rows, err = tx.Query(`SELECT purged.hash, purged.time FROM undelivered JOIN purged ON purged.hash = undelivered.key
		WHERE undelivered.tbl = 'purged'`)
	if err != nil {
		return RowSet{}, fmt.Errorf("read the undelivered purges: %w", err)
	}
	for rows.Next() {
		var p Purge
		if err := rows.Scan(&p.Hash, &p.Time); err != nil {
			rows.Close()
			return RowSet{}, fmt.Errorf("read the undelivered purges: %w", err)
		}
		rs.Purges = append(rs.Purges, p)
	}
	if err := closeRows(rows); err != nil {
		return RowSet{}, fmt.Errorf("read the undelivered purges: %w", err)
	}

	rows, err = tx.Query(`SELECT provenance.doc, provenance.session FROM undelivered JOIN provenance
		ON undelivered.key = provenance.doc || ' ' || provenance.session WHERE undelivered.tbl = 'provenance'`)
	if err != nil {
		return RowSet{}, fmt.Errorf("read the undelivered sessions: %w", err)
	}
	for rows.Next() {
		var p Provenance
		if err := rows.Scan(&p.Doc, &p.Session); err != nil {
			rows.Close()
			return RowSet{}, fmt.Errorf("read the undelivered sessions: %w", err)
		}
		rs.Sessions = append(rs.Sessions, p)
	}
	if err := closeRows(rows); err != nil {
		return RowSet{}, fmt.Errorf("read the undelivered sessions: %w", err)
	}

	rs.Versions, err = queryVersions(tx, `SELECT `+versionColumns+` FROM undelivered JOIN version ON version.id = undelivered.key
		WHERE undelivered.tbl = 'version'`)
	if err != nil {
		return RowSet{}, fmt.Errorf("read the undelivered versions: %w", err)
	}
	return rs, nil
}

// closeRows closes rows, and returns the error of the iteration or of the close.
func closeRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	return rows.Close()
}

// cutObjects cuts records into objects at a record border: an object ends before the record that would pass
// maxObjectRows plain bytes, and it holds at least one record.
func cutObjects(recs []record) [][]record {
	var out [][]record
	var cur []record
	size := len(rowsHeader)
	for _, r := range recs {
		if len(cur) > 0 && size+len(r.data) > maxObjectRows {
			out = append(out, cur)
			cur, size = nil, len(rowsHeader)
		}
		cur = append(cur, r)
		size += len(r.data)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// plainLen returns the count of plain bytes of an object of recs.
func plainLen(recs []record) int {
	n := len(rowsHeader)
	for _, r := range recs {
		n += len(r.data)
	}
	return n
}

// Outgoing returns the outgoing objects, in the order of their build.
func (s *Store) Outgoing() ([]Object, error) {
	rows, err := s.db.Query(`SELECT name, bytes FROM outgoing ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("read the outgoing objects: %w", err)
	}
	var out []Object
	for rows.Next() {
		var o Object
		if err := rows.Scan(&o.Name, &o.Bytes); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read the outgoing objects: %w", err)
		}
		out = append(out, o)
	}
	if err := closeRows(rows); err != nil {
		return nil, fmt.Errorf("read the outgoing objects: %w", err)
	}
	return out, nil
}

// DropOutgoing removes the outgoing object name and its rows, after its put.
func (s *Store) DropOutgoing(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("drop the outgoing object %s: begin: %w", name, err)
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM outgoing_row WHERE name = ?`, `DELETE FROM outgoing WHERE name = ?`} {
		if _, err := tx.Exec(q, name); err != nil {
			return fmt.Errorf("drop the outgoing object %s: %w", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("drop the outgoing object %s: commit: %w", name, err)
	}
	return nil
}

// requeueOutgoing marks the rows of every outgoing object as undelivered again, and empties the outgoing tables.
// So no stored object with a purged body is put later.
func requeueOutgoing(tx *sql.Tx) error {
	for _, q := range []string{
		`INSERT OR IGNORE INTO undelivered (tbl, key) SELECT tbl, key FROM outgoing_row`,
		`DELETE FROM outgoing_row`,
		`DELETE FROM outgoing`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return fmt.Errorf("empty the outgoing objects: %w", err)
		}
	}
	return nil
}

// seenKey is the key of the table meta that holds the highest number of a data key that the machine saw.
const seenKey = "seen key number"

// SeenKeyNumber returns the highest number of a data key that the machine saw, or 0.
func (s *Store) SeenKeyNumber() (uint32, error) {
	var text string
	found, err := queryOne(s.db, &text, `SELECT value FROM meta WHERE key = ?`, seenKey)
	if err != nil {
		return 0, fmt.Errorf("read the seen key number: %w", err)
	}
	if !found {
		return 0, nil
	}
	n, err := strconv.ParseUint(text, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("read the seen key number: %w", err)
	}
	return uint32(n), nil
}

// SawKeyNumber records that the machine saw a data key of the number n. It never lowers the stored number.
func (s *Store) SawKeyNumber(n uint32) error {
	if _, err := s.db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value WHERE CAST(excluded.value AS INTEGER) > CAST(meta.value AS INTEGER)`,
		seenKey, strconv.FormatUint(uint64(n), 10)); err != nil {
		return fmt.Errorf("record the seen key number %d: %w", n, err)
	}
	return nil
}
