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
//   - ingested holds the bucket key of each object that a fetch inserted or that the machine wrote itself, with the
//     count of its plain bytes, and ingested_body the hash of each body that the object held.
//   - refused holds each object that the last sync whose fetch ended refused: its key, the class of its reason and
//     the time of that sync.
//
// The index version_body finds the kinds of a body, for its summaries.
const syncSchema = `
CREATE TABLE IF NOT EXISTS undelivered (tbl TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY (tbl, key));
CREATE TABLE IF NOT EXISTS outgoing (name TEXT PRIMARY KEY NOT NULL, bytes BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS outgoing_row (name TEXT NOT NULL, tbl TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY (name, tbl, key));
CREATE TABLE IF NOT EXISTS ingested (name TEXT PRIMARY KEY NOT NULL, plain INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS ingested_body (name TEXT NOT NULL, hash TEXT NOT NULL, PRIMARY KEY (name, hash));
CREATE INDEX IF NOT EXISTS ingested_body_hash ON ingested_body (hash);
CREATE TABLE IF NOT EXISTS refused (key TEXT PRIMARY KEY NOT NULL, class TEXT NOT NULL, time INTEGER NOT NULL);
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

// IngestObject is one object of a fetch: its key in the bucket, its decoded rows, and the count of its plain bytes.
type IngestObject struct {
	Name  string
	Rows  RowSet
	Plain int64
}

// IngestPass inserts the rows of objects, the rows of other machines, in one transaction. First it inserts every
// purge, keeps the smaller time of a purge, and removes each body that a new purge names. A new purge also marks
// the rows of every outgoing object as undelivered again, and empties the outgoing tables. Then it inserts the
// other rows, and refuses each body whose hash is purged. A version and an accept that the store holds keep the row
// of the merge rule. It makes the accepted versions of each document of a new version or a new accept again. It records each object as ingested, with the count of its plain bytes and the hashes of its bodies,
// unless the object held a purged body. It marks no row as undelivered.
//
// It returns dirty, the names of the objects of the pass that held a purged body, and again, the names of the
// recorded objects that held the body of a new purge, which it no longer records as ingested.
func (s *Store) IngestPass(objects []IngestObject) (dirty, again []string, err error) {
	dirty, again, err = s.ingestPass(objects)
	if err != nil {
		return nil, nil, fmt.Errorf("ingest %d objects: %w", len(objects), err)
	}
	if err := s.scrub(); err != nil {
		return nil, nil, fmt.Errorf("ingested %d objects, but the file cleanup is pending: %w", len(objects), err)
	}
	return dirty, again, nil
}

func (s *Store) ingestPass(objects []IngestObject) (dirty, again []string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	var purged []string // the hashes of the new purges
	for _, o := range objects {
		for _, p := range o.Rows.Purges {
			added, err := insertPurge(tx, p)
			if err != nil {
				return nil, nil, err
			}
			if added {
				purged = append(purged, p.Hash)
			}
		}
	}
	if len(purged) > 0 {
		if err := requeueOutgoing(tx); err != nil {
			return nil, nil, err
		}
	}
	for _, hash := range purged {
		names, err := removePurgedBody(tx, hash)
		if err != nil {
			return nil, nil, err
		}
		again = append(again, names...)
	}
	touched := map[string]bool{} // the bodies whose summaries a new body or a new version may complete
	docs := map[string]bool{}    // the documents whose accepted versions a new version or a new accept may change
	for _, o := range objects {
		clean, err := ingestRows(tx, o.Rows, touched, docs)
		if err != nil {
			return nil, nil, fmt.Errorf("the object %s: %w", o.Name, err)
		}
		if !clean {
			dirty = append(dirty, o.Name)
			continue
		}
		if err := recordIngested(tx, o); err != nil {
			return nil, nil, err
		}
	}
	for _, hash := range slices.Sorted(maps.Keys(touched)) {
		if err := addSummaries(tx, hash); err != nil {
			return nil, nil, err
		}
	}
	if err := refreshAccepted(tx, docs); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit: %w", err)
	}
	slices.Sort(again)
	return dirty, slices.Compact(again), nil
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
// object that held the body, so a later pass gets it again, and returns their names.
func removePurgedBody(tx *sql.Tx, hash string) ([]string, error) {
	if _, err := tx.Exec("INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value", scrubKey, randomID()); err != nil {
		return nil, fmt.Errorf("record the cleanup of the purged body %s: %w", hash, err)
	}
	for _, q := range []string{
		`DELETE FROM content WHERE hash = ?`,
		`DELETE FROM summary WHERE hash = ?`,
		`DELETE FROM undelivered WHERE tbl = 'content' AND key = ?`,
	} {
		if _, err := tx.Exec(q, hash); err != nil {
			return nil, fmt.Errorf("remove the purged body %s: %w", hash, err)
		}
	}
	names, err := queryTexts(tx, `SELECT DISTINCT name FROM ingested_body WHERE hash = ?`, hash)
	if err != nil {
		return nil, fmt.Errorf("find the objects of the purged body %s: %w", hash, err)
	}
	for _, name := range names {
		for _, q := range []string{`DELETE FROM ingested WHERE name = ?`, `DELETE FROM ingested_body WHERE name = ?`} {
			if _, err := tx.Exec(q, name); err != nil {
				return nil, fmt.Errorf("forget the object %s of the purged body %s: %w", name, hash, err)
			}
		}
	}
	return names, nil
}

// ingestRows inserts the bodies, the sessions, the versions and the accepts of rows. It adds to touched the hash of
// each new body and of the body of each new version, and to docs the document of each new version and of each new
// accept whose version the store holds. An accept may arrive before its version, or before an ancestor of its
// version, so a new version changes the accepted versions of its document too. It reports whether the rows held no
// purged body.
func ingestRows(tx *sql.Tx, rows RowSet, touched, docs map[string]bool) (bool, error) {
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
		if added {
			docs[v.Doc] = true
		}
	}
	for _, a := range rows.Accepts {
		added, err := mergeAccept(tx, a)
		if err != nil {
			return false, err
		}
		if !added {
			continue
		}
		var doc string
		found, err := queryOne(tx, &doc, `SELECT doc FROM version WHERE id = ?`, a.Version)
		if err != nil {
			return false, fmt.Errorf("find the document of the accepted version %s: %w", a.Version, err)
		}
		if found {
			docs[doc] = true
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

// recordIngested records the object o as ingested, with the count of its plain bytes and the hash of each of its
// bodies.
func recordIngested(tx *sql.Tx, o IngestObject) error {
	hashes := make([]string, len(o.Rows.Bodies))
	for i, b := range o.Rows.Bodies {
		hashes[i] = BodyHash(b)
	}
	return recordObject(tx, o.Name, o.Plain, hashes)
}

// recordObject records the object name as ingested, with plain, the count of its plain bytes, and the hashes of
// its bodies.
func recordObject(tx *sql.Tx, name string, plain int64, hashes []string) error {
	if _, err := tx.Exec(`INSERT OR IGNORE INTO ingested (name, plain) VALUES (?, ?)`, name, plain); err != nil {
		return fmt.Errorf("record the object %s: %w", name, err)
	}
	for _, hash := range hashes {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO ingested_body (name, hash) VALUES (?, ?)`, name, hash); err != nil {
			return fmt.Errorf("record the bodies of the object %s: %w", name, err)
		}
	}
	return nil
}

// Bundle is an object that the machine wrote itself from rows that its store holds: its key in the bucket, the
// count of its plain bytes, and the hashes of its bodies. It holds no row.
type Bundle struct {
	Key    string
	Plain  int64
	Bodies []string
}

// RecordIngested records bundles as ingested, in one transaction, with the count of the plain bytes and the hashes
// of the bodies of each. It inserts no row, since the store holds the rows of a bundle already. It refuses a
// bundle that names a purged body, with ErrRefused, and then records none.
func (s *Store) RecordIngested(bundles []Bundle) error {
	if err := s.recordIngestedBundles(bundles); err != nil {
		return fmt.Errorf("record %d bundles: %w", len(bundles), err)
	}
	return nil
}

func (s *Store) recordIngestedBundles(bundles []Bundle) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	for _, b := range bundles {
		for _, hash := range b.Bodies {
			purged, err := isPurged(tx, hash)
			if err != nil {
				return err
			}
			if purged {
				return fmt.Errorf("the bundle %s holds the purged body %s: %w", b.Key, hash, ErrRefused)
			}
		}
		if err := recordObject(tx, b.Key, b.Plain, b.Bodies); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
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

// Ingested returns the count of plain bytes of each of names that the store records as ingested. A name that it
// does not record has no entry.
func (s *Store) Ingested(names []string) (map[string]int64, error) {
	out := make(map[string]int64, len(names))
	for chunk := range slices.Chunk(names, 500) {
		args := make([]any, len(chunk))
		for i, n := range chunk {
			args[i] = n
		}
		if err := s.readIngested(out, `SELECT name, plain FROM ingested WHERE name IN (?`+strings.Repeat(", ?", len(chunk)-1)+`)`, args); err != nil {
			return nil, fmt.Errorf("read the ingested objects: %w", err)
		}
	}
	return out, nil
}

// readIngested adds the name and the plain size of each row that query selects to out.
func (s *Store) readIngested(out map[string]int64, query string, args []any) error {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name string
		var plain int64
		if err := rows.Scan(&name, &plain); err != nil {
			rows.Close()
			return err
		}
		out[name] = plain
	}
	return closeRows(rows)
}

// objectCut is the size at which a delivery cuts, maxObjectRows. A test lowers it.
var objectCut = maxObjectRows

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

// TakeOutgoing builds the objects of the undelivered rows, one object in each transaction. It reads the marks in the
// fixed order of the records, by table and then by key. For each object it reads the rows of the marks that fit,
// cuts at a record border, and gives the plain bytes of the object to seal, which returns the bytes and the name of
// the object. In the same transaction it stores the object in the table outgoing, with its rows, and clears their
// marks. So it holds the rows and the sealed bytes of one object at a time, and the bytes of each object are those
// of one build of every mark. It leaves out a mark whose row is gone and a purged body, and clears their marks.
//
// It returns the count of new objects. A failure of seal keeps the objects that it built before, and the next call
// goes on with the other marks.
func (s *Store) TakeOutgoing(seal func(plain []byte) ([]byte, string, error)) (int, error) {
	n, err := s.takeOutgoing(seal)
	if err != nil {
		return n, fmt.Errorf("take the outgoing objects: %w", err)
	}
	return n, nil
}

// mark is a mark of an undelivered row: the name of its table and the key of its row.
type mark struct{ tbl, key string }

func (s *Store) takeOutgoing(seal func(plain []byte) ([]byte, string, error)) (int, error) {
	marks, err := undeliveredMarks(s.db)
	if err != nil {
		return 0, err
	}
	n := 0
	for len(marks) > 0 {
		used, built, err := s.takeObject(marks, seal)
		if err != nil {
			return n, err
		}
		if built {
			n++
		}
		marks = marks[used:]
	}
	return n, nil
}

// undeliveredMarks returns the marks of the undelivered rows in the order of the records of a row object: by table
// in the order of rowTables, and then by key. The key of a session starts with its document, a hex text of fixed
// length, so its order is the order of the document and the session.
func undeliveredMarks(q querier) ([]mark, error) {
	rows, err := q.Query(`SELECT tbl, key FROM undelivered ORDER BY CASE tbl
		WHEN 'content' THEN 0 WHEN 'purged' THEN 1 WHEN 'provenance' THEN 2 WHEN 'version' THEN 3 WHEN 'accept' THEN 4 ELSE 5 END, key`)
	if err != nil {
		return nil, fmt.Errorf("read the marks: %w", err)
	}
	var out []mark
	for rows.Next() {
		var m mark
		if err := rows.Scan(&m.tbl, &m.key); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read the marks: %w", err)
		}
		out = append(out, m)
	}
	if err := closeRows(rows); err != nil {
		return nil, fmt.Errorf("read the marks: %w", err)
	}
	return out, nil
}

// takeObject builds one object from the first of marks, in one transaction, as TakeOutgoing says. It returns the
// count of marks that it used, and whether it built an object. A run of marks whose rows are gone builds none.
func (s *Store) takeObject(marks []mark, seal func(plain []byte) ([]byte, string, error)) (int, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	var recs []record
	size, used := len(rowsHeader), 0
	for ; used < len(marks); used++ {
		data, found, err := markedRecord(tx, marks[used], len(recs) > 0, objectCut-size)
		if err != nil {
			return 0, false, err
		}
		if !found {
			continue
		}
		if data == nil {
			break // the record does not fit: it starts the next object
		}
		recs = append(recs, record{table: slices.Index(rowTables, marks[used].tbl), key: marks[used].key, data: data})
		size += len(data)
	}
	for _, m := range marks[:used] {
		if _, err := tx.Exec(`DELETE FROM undelivered WHERE tbl = ? AND key = ?`, m.tbl, m.key); err != nil {
			return 0, false, fmt.Errorf("clear the mark of the %s row %s: %w", m.tbl, m.key, err)
		}
	}
	if len(recs) > 0 {
		if err := storeObject(tx, recs, seal); err != nil {
			return 0, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, fmt.Errorf("commit: %w", err)
	}
	return used, len(recs) > 0, nil
}

// markedRecord returns the record of the row of m. It reports false for a row that is gone and for a purged body.
// When full is true and the record holds more than room bytes, it returns no record and true: the record starts
// the next object. It reads a body only when the body fits.
func markedRecord(tx *sql.Tx, m mark, full bool, room int) ([]byte, bool, error) {
	fits := func(data []byte) ([]byte, bool, error) {
		if full && len(data) > room {
			return nil, true, nil
		}
		return data, true, nil
	}
	switch m.tbl {
	case "content":
		var n int
		found, err := queryOne(tx, &n, `SELECT length(bytes) FROM content WHERE hash = ?`, m.key)
		if err != nil {
			return nil, false, fmt.Errorf("read the size of the body %s: %w", m.key, err)
		}
		if !found {
			return nil, false, nil
		}
		if ok, err := exportableBody(tx, m.key); err != nil || !ok {
			return nil, false, err
		}
		if full && contentRecordLen(n) > room {
			return nil, true, nil
		}
		var b []byte
		if _, err := queryOne(tx, &b, `SELECT bytes FROM content WHERE hash = ?`, m.key); err != nil {
			return nil, false, fmt.Errorf("read the body %s: %w", m.key, err)
		}
		return contentRecord(b), true, nil
	case "purged":
		p := Purge{Hash: m.key}
		found, err := queryOne(tx, &p.Time, `SELECT time FROM purged WHERE hash = ?`, m.key)
		if err != nil || !found {
			return nil, false, wrapIf(err, "read the purge of %s", m.key)
		}
		return fits(appendRecord(nil, "purged", purgeFields(p)))
	case "provenance":
		doc, session, _ := strings.Cut(m.key, " ")
		var one int
		found, err := queryOne(tx, &one, `SELECT 1 FROM provenance WHERE doc = ? AND session = ?`, doc, session)
		if err != nil || !found {
			return nil, false, wrapIf(err, "read the session %s", m.key)
		}
		return fits(appendRecord(nil, "provenance", sessionFields(doc, session)))
	case "version":
		v, found, err := versionByID(tx, m.key)
		if err != nil || !found {
			return nil, false, wrapIf(err, "read the version %s", m.key)
		}
		return fits(appendRecord(nil, "version", versionFields(v)))
	case "accept":
		a := Acceptance{Version: m.key}
		err := tx.QueryRow(`SELECT machine, time FROM accept WHERE version = ?`, m.key).Scan(&a.Machine, &a.Time)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("read the accept of %s: %w", m.key, err)
		}
		return fits(appendRecord(nil, "accept", acceptFields(a)))
	}
	return nil, false, nil
}

// wrapIf returns nil for a nil err, and err with its context otherwise.
func wrapIf(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}

// contentRecordLen returns the count of bytes of the record of a body of n bytes, as contentRecord writes it.
func contentRecordLen(n int) int {
	return len("content 1\n") + len("bytes ") + len(strconv.Itoa(n)) + 1 + n + 1
}

// storeObject seals the plain bytes of recs, and stores the object and its rows in the outgoing tables of tx.
func storeObject(tx *sql.Tx, recs []record, seal func(plain []byte) ([]byte, string, error)) error {
	plain := make([]byte, 0, plainLen(recs))
	plain = append(plain, rowsHeader...)
	for _, r := range recs {
		plain = append(plain, r.data...)
	}
	sealed, name, err := seal(plain)
	if err != nil {
		return fmt.Errorf("seal an object of %d records: %w", len(recs), err)
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO outgoing (name, bytes) VALUES (?, ?)`, name, sealed); err != nil {
		return fmt.Errorf("store the object %s: %w", name, err)
	}
	for _, r := range recs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO outgoing_row (name, tbl, key) VALUES (?, ?, ?)`, name, rowTables[r.table], r.key); err != nil {
			return fmt.Errorf("store the rows of the object %s: %w", name, err)
		}
	}
	return nil
}

// MarkAll marks every row of the synced tables as undelivered, in one transaction, apart from a purged body. So the
// next delivery puts every row that the store holds.
func (s *Store) MarkAll() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("mark every row: begin: %w", err)
	}
	defer tx.Rollback()
	for _, q := range []string{
		`INSERT OR IGNORE INTO undelivered (tbl, key) SELECT 'content', hash FROM content WHERE hash NOT IN (SELECT hash FROM purged)`,
		`INSERT OR IGNORE INTO undelivered (tbl, key) SELECT 'purged', hash FROM purged`,
		`INSERT OR IGNORE INTO undelivered (tbl, key) SELECT 'provenance', doc || ' ' || session FROM provenance`,
		`INSERT OR IGNORE INTO undelivered (tbl, key) SELECT 'version', id FROM version`,
		`INSERT OR IGNORE INTO undelivered (tbl, key) SELECT 'accept', version FROM accept`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return fmt.Errorf("mark every row: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mark every row: commit: %w", err)
	}
	return nil
}

// Undelivered returns the count of the versions that are marked as undelivered or that wait in an outgoing object,
// and the smallest time of them, in nanoseconds since the Unix epoch. It returns 0 and 0 when every version is
// delivered.
func (s *Store) Undelivered() (count int, oldest int64, err error) {
	if err := s.db.QueryRow(`SELECT count(*), coalesce(min(version.time), 0) FROM
		(SELECT key FROM undelivered WHERE tbl = 'version' UNION SELECT key FROM outgoing_row WHERE tbl = 'version') AS waiting
		JOIN version ON version.id = waiting.key`).Scan(&count, &oldest); err != nil {
		return 0, 0, fmt.Errorf("count the undelivered versions: %w", err)
	}
	return count, oldest, nil
}

// Exportable returns the rows of rs that a row object may carry, as exportable chooses them.
func (s *Store) Exportable(rs RowSet) (RowSet, error) {
	out, err := exportable(s.db, rs)
	if err != nil {
		return RowSet{}, fmt.Errorf("choose the exportable rows: %w", err)
	}
	return out, nil
}

// exportable is the one rule of every writer of a row object: a delivery and each writer of a bundle choose their
// rows with it. It returns rs without the body of every purged hash. It keeps every other row, and every purge.
// It does not change rs.
func exportable(q querier, rs RowSet) (RowSet, error) {
	bodies := make([][]byte, 0, len(rs.Bodies))
	for _, b := range rs.Bodies {
		ok, err := exportableBody(q, BodyHash(b))
		if err != nil {
			return RowSet{}, err
		}
		if ok {
			bodies = append(bodies, b)
		}
	}
	rs.Bodies = bodies
	return rs, nil
}

// exportableBody reports whether a row object may carry the body hash: whether the body is not purged. exportable
// and a delivery, which reads one body at a time, both use it.
func exportableBody(q querier, hash string) (bool, error) {
	purged, err := isPurged(q, hash)
	return !purged, err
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
// objectCut plain bytes, and it holds at least one record.
func cutObjects(recs []record) [][]record {
	var out [][]record
	var cur []record
	size := len(rowsHeader)
	for _, r := range recs {
		if len(cur) > 0 && size+len(r.data) > objectCut {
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

// CutRows returns the rows of rs cut into the sets of rows of objects, as a delivery cuts them: in the order of
// EncodeRows, an object ends before the record that would pass maxObjectRows plain bytes. A row that rs holds
// twice is in one set, as EncodeRows writes it once. It returns no set for no row.
func CutRows(rs RowSet) []RowSet {
	var out []RowSet
	for _, recs := range cutObjects(records(rs)) {
		var part RowSet
		for _, r := range recs {
			switch row := r.row.(type) {
			case []byte:
				part.Bodies = append(part.Bodies, row)
			case Purge:
				part.Purges = append(part.Purges, row)
			case Provenance:
				part.Sessions = append(part.Sessions, row)
			case Version:
				part.Versions = append(part.Versions, row)
			case Acceptance:
				part.Accepts = append(part.Accepts, row)
			}
		}
		out = append(out, part)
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

// NextOutgoing returns the oldest outgoing object, and reports whether one exists.
func (s *Store) NextOutgoing() (Object, bool, error) {
	var o Object
	err := s.db.QueryRow(`SELECT name, bytes FROM outgoing ORDER BY rowid LIMIT 1`).Scan(&o.Name, &o.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return Object{}, false, nil
	}
	if err != nil {
		return Object{}, false, fmt.Errorf("read the next outgoing object: %w", err)
	}
	return o, true, nil
}

// RequeueOutgoing reads the outgoing objects one at a time, and asks opens about the bytes of each. When opens
// reports false for one, it marks the rows of every outgoing object as undelivered again, and empties the outgoing
// tables, in one transaction. It reports whether it did. A delivery uses it for an object that it sealed with a
// data key that the bucket no longer holds.
func (s *Store) RequeueOutgoing(opens func(object []byte) bool) (bool, error) {
	done, err := s.requeueOutgoingUnless(opens)
	if err != nil {
		return false, fmt.Errorf("requeue the outgoing objects: %w", err)
	}
	return done, nil
}

func (s *Store) requeueOutgoingUnless(opens func(object []byte) bool) (bool, error) {
	names, err := queryTexts(s.db, `SELECT name FROM outgoing ORDER BY rowid`)
	if err != nil {
		return false, fmt.Errorf("read the outgoing objects: %w", err)
	}
	stale := false
	for _, name := range names {
		var b []byte
		found, err := queryOne(s.db, &b, `SELECT bytes FROM outgoing WHERE name = ?`, name)
		if err != nil {
			return false, fmt.Errorf("read the outgoing object %s: %w", name, err)
		}
		if found && !opens(b) {
			stale = true
			break
		}
	}
	if !stale {
		return false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	if err := requeueOutgoing(tx); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return true, nil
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

// RefusedObject is an object of the bucket that a sync refused: its key, the class of the reason, and the time of
// the sync.
type RefusedObject struct {
	Key   string
	Class string
	Time  int64 // in nanoseconds since the Unix epoch
}

// SetRefused replaces the rows of the local table refused with objects, in one transaction. An object listed twice
// gives one row.
func (s *Store) SetRefused(objects []RefusedObject) error {
	if err := s.setRefused(objects); err != nil {
		return fmt.Errorf("record %d refused objects: %w", len(objects), err)
	}
	return nil
}

func (s *Store) setRefused(objects []RefusedObject) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM refused`); err != nil {
		return fmt.Errorf("remove the old rows: %w", err)
	}
	for _, o := range objects {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO refused (key, class, time) VALUES (?, ?, ?)`, o.Key, o.Class, o.Time); err != nil {
			return fmt.Errorf("insert %s: %w", o.Key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// Refused returns the rows of the local table refused, ordered by key.
func (s *Store) Refused() ([]RefusedObject, error) {
	rows, err := s.db.Query(`SELECT key, class, time FROM refused ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("read the refused objects: %w", err)
	}
	var out []RefusedObject
	for rows.Next() {
		var o RefusedObject
		if err := rows.Scan(&o.Key, &o.Class, &o.Time); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read the refused objects: %w", err)
		}
		out = append(out, o)
	}
	if err := closeRows(rows); err != nil {
		return nil, fmt.Errorf("read the refused objects: %w", err)
	}
	return out, nil
}
