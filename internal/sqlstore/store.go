package sqlstore

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/store"
	_ "modernc.org/sqlite"
)

// storeFile is the one SQLite file of the store, in the folder of the store. It holds every row of every machine.
const storeFile = "memory.db"

// schema creates the tables of the store. It is idempotent. The tables parent and head derive from the table
// version: parent holds one row for each parent of each version, and head holds each version that no stored
// version names as a parent. The table accept holds one row for each accepted version, and the table accepted
// derives from it: it holds the accepted version of each document, as head holds the heads.
const schema = `
CREATE TABLE IF NOT EXISTS version (
  id TEXT PRIMARY KEY NOT NULL,
  doc TEXT NOT NULL,
  parents TEXT NOT NULL,
  level TEXT NOT NULL,
  kind TEXT NOT NULL,
  name TEXT NOT NULL,
  exec INTEGER NOT NULL,
  forgotten INTEGER NOT NULL,
  body TEXT NOT NULL,
  reason TEXT, machine TEXT NOT NULL, session TEXT, time INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS content (hash TEXT PRIMARY KEY NOT NULL, bytes BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS summary (hash TEXT NOT NULL, kind TEXT NOT NULL, description TEXT NOT NULL, PRIMARY KEY (hash, kind));
CREATE TABLE IF NOT EXISTS purged (hash TEXT PRIMARY KEY NOT NULL, time INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS provenance (doc TEXT NOT NULL, session TEXT NOT NULL, PRIMARY KEY (doc, session));
CREATE TABLE IF NOT EXISTS parent (child TEXT NOT NULL, parent TEXT NOT NULL, PRIMARY KEY (child, parent));
CREATE TABLE IF NOT EXISTS head (version TEXT PRIMARY KEY NOT NULL, doc TEXT NOT NULL, level TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL, forgotten INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS accept (version TEXT PRIMARY KEY NOT NULL, machine TEXT NOT NULL, time INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS accepted (version TEXT PRIMARY KEY NOT NULL, doc TEXT NOT NULL, level TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL, forgotten INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS version_doc ON version (doc);
CREATE INDEX IF NOT EXISTS parent_parent ON parent (parent);
CREATE INDEX IF NOT EXISTS head_doc ON head (doc);
CREATE INDEX IF NOT EXISTS head_path ON head (level, kind, name);
CREATE INDEX IF NOT EXISTS accepted_doc ON accepted (doc);
CREATE INDEX IF NOT EXISTS accepted_path ON accepted (level, kind, name);
`

// metaSchema creates the table that holds the machine id.
const metaSchema = `CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);`

// Kinds are the kinds of a document.
var Kinds = []string{"memory", "plan", "note", "skill", "script", "conventions", "glossary", "topic"}

var (
	// ErrNotFound means that a version, a document, a path or a body is not in the store.
	ErrNotFound = errors.New("not found")
	// ErrRefused means that a write breaks a rule of the store, so it stores nothing.
	ErrRefused = errors.New("refused")
	// ErrPurged means that a body is purged: the store hides it and its description, and refuses to write it.
	ErrPurged = errors.New("purged")
)

var docIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Store holds the one file of the store of one machine.
type Store struct {
	dir     string
	db      *sql.DB
	machine string
}

// Version is one immutable state of a document: its hashed fields, and the fields that describe its write.
type Version struct {
	ID string
	Fields
	Reason  string // why the version was written; may be empty
	Machine string // the id of the machine that wrote it
	Session string // the session that wrote it; may be empty
	Time    int64  // the time of the write, in nanoseconds since the Unix epoch
}

// Change is the input of a write: one new version of a document.
type Change struct {
	Doc       string   // without parents: empty, a new id from NewDocID, or a forgotten document; with parents: empty, or their document
	Parents   []string // the versions that this version follows; none for a first version
	Level     string
	Kind      string
	Name      string
	Exec      bool
	Forgotten bool   // the version forgets the document, and has no body
	Body      []byte // the bytes of the document, with its frontmatter
	Reason    string
	Session   string
	Sessions  []string // the sessions that wrote the document: WriteAll adds them to provenance in its transaction
}

// NewDocID returns a new document id: 16 random bytes in hex. It writes nothing.
func NewDocID() string {
	return randomID()
}

// randomID returns 16 random bytes in hex.
func randomID() string {
	b := make([]byte, 16)
	rand.Read(b) // it never returns an error
	return hex.EncodeToString(b)
}

// Open opens the store in dir. It creates dir, the file and its schema, and the machine id, when they are
// missing.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the store folder: %w", err)
	}
	db, err := openFile(filepath.Join(dir, storeFile))
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, db: db}
	if _, err := db.Exec(schema + metaSchema + syncSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create the schema of the store: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO meta (key, value) VALUES ('machine', ?)`, randomID()); err != nil {
		db.Close()
		return nil, fmt.Errorf("create the machine id: %w", err)
	}
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'machine'`).Scan(&s.machine); err != nil {
		db.Close()
		return nil, fmt.Errorf("read the machine id: %w", err)
	}
	if err := s.scrub(); err != nil {
		db.Close()
		return nil, fmt.Errorf("finish the pending cleanup: %w", err)
	}
	return s, nil
}

// Close closes the file of the store.
func (s *Store) Close() error {
	return s.db.Close()
}

// Machine returns the id of the machine of the store.
func (s *Store) Machine() string {
	return s.machine
}

// openFile opens the SQLite file at path, with no network. It takes a write lock at the start of each
// transaction, so a busy file waits instead of failing. The file is mapped into memory, which saves a system
// call for each page that a read reads.
func openFile(path string) (*sql.DB, error) {
	// A file URI with an escaped path: SQLite reads ?, # and % of a bare path as URI syntax.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=mmap_size(1073741824)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return db, nil
}

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// execer is a *sql.DB or a *sql.Tx.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// versionColumns are the columns of a Version, in the order of queryVersions. The three hashes form one column,
// and the two flags another: each column of a row costs a read of the driver, and Heads reads every head.
const versionColumns = `version.id || version.doc || version.body, version.parents, version.level, version.kind, version.name,
	version.exec + 2 * version.forgotten, coalesce(version.reason, ''), version.machine, coalesce(version.session, ''), version.time`

// insertColumns are the columns of the table version, in the order of insertVersion.
const insertColumns = `id, doc, parents, level, kind, name, exec, forgotten, body, reason, machine, session, time`

// The lengths of the ids and the hashes in hex.
const (
	versionIDLen = 64
	docIDLen     = 32
	bodyHashLen  = 64
)

// queryVersions runs query, which selects versionColumns from the table version, and returns its rows. A row
// whose ids do not have their lengths is an error.
func queryVersions(q querier, query string, args ...any) ([]Version, error) {
	return queryVersionsCap(q, 0, query, args...)
}

// queryVersionsCap is queryVersions with room for n rows.
func queryVersionsCap(q querier, n int, query string, args ...any) ([]Version, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Version, 0, n)
	for rows.Next() {
		var v Version
		var hashes, parents string
		var flags int64
		if err := rows.Scan(&hashes, &parents, &v.Level, &v.Kind, &v.Name, &flags, &v.Reason, &v.Machine, &v.Session, &v.Time); err != nil {
			return nil, err
		}
		v.Exec, v.Forgotten = flags&1 != 0, flags&2 != 0
		body := bodyHashLen
		if v.Forgotten {
			body = 0
		}
		if len(hashes) != versionIDLen+docIDLen+body {
			return nil, fmt.Errorf("a version row holds the ids %q, which do not have the lengths of a version id, a document id and a body hash", hashes)
		}
		v.ID, v.Doc, v.Body = hashes[:versionIDLen], hashes[versionIDLen:versionIDLen+docIDLen], hashes[versionIDLen+docIDLen:]
		if parents != "" {
			v.Parents = strings.Split(parents, " ")
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// versionByID returns the version with id, and false when the store holds none.
func versionByID(q querier, id string) (Version, bool, error) {
	vs, err := queryVersions(q, `SELECT `+versionColumns+` FROM version WHERE id = ?`, id)
	if err != nil {
		return Version{}, false, fmt.Errorf("find the version %s: %w", id, err)
	}
	if len(vs) == 0 {
		return Version{}, false, nil
	}
	return vs[0], true, nil
}

// docExists reports whether the store holds a version of doc.
func docExists(q querier, doc string) (bool, error) {
	var one int
	found, err := queryOne(q, &one, `SELECT 1 FROM version WHERE doc = ? LIMIT 1`, doc)
	if err != nil {
		return false, fmt.Errorf("find the document %s: %w", doc, err)
	}
	return found, nil
}

// insertVersion inserts v, and ignores it when its id is there already. With a new row, it keeps the derived
// tables right: it adds a row of parent for each parent, removes the parents from head, and adds v to head
// when no stored version names it as a parent. So the tables are right when a child arrives before its
// parent. Call it inside a transaction.
func insertVersion(db execer, v Version) error {
	parents := slices.Clone(v.Parents)
	slices.Sort(parents)
	parents = slices.Compact(parents)
	res, err := db.Exec(`INSERT OR IGNORE INTO version (`+insertColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.Doc, strings.Join(parents, " "), v.Level, v.Kind, v.Name, v.Exec, v.Forgotten, v.Body,
		nullable(v.Reason), v.Machine, nullable(v.Session), v.Time)
	if err != nil {
		return fmt.Errorf("insert the version %s: %w", v.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("insert the version %s: %w", v.ID, err)
	} else if n == 0 {
		return nil // the store holds the version, and its rows of parent and head
	}
	for _, p := range parents {
		if _, err := db.Exec(`INSERT OR IGNORE INTO parent (child, parent) VALUES (?, ?)`, v.ID, p); err != nil {
			return fmt.Errorf("insert the parent %s of %s: %w", p, v.ID, err)
		}
		if _, err := db.Exec(`DELETE FROM head WHERE version = ?`, p); err != nil {
			return fmt.Errorf("remove the head %s: %w", p, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO head (version, doc, level, kind, name, forgotten)
		SELECT ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM parent WHERE parent = ?)`,
		v.ID, v.Doc, v.Level, v.Kind, v.Name, v.Forgotten, v.ID); err != nil {
		return fmt.Errorf("add the head %s: %w", v.ID, err)
	}
	return nil
}

// insertBody inserts a stored body under its hash, and its description under its hash and kind. It reports
// whether the body is new.
func insertBody(db execer, body []byte, kind, description string) (bool, error) {
	hash := BodyHash(body)
	if body == nil {
		body = []byte{} // the column is NOT NULL
	}
	res, err := db.Exec(`INSERT OR IGNORE INTO content (hash, bytes) VALUES (?, ?)`, hash, body)
	if err != nil {
		return false, fmt.Errorf("insert the body %s: %w", hash, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert the body %s: %w", hash, err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO summary (hash, kind, description) VALUES (?, ?, ?)`, hash, kind, description); err != nil {
		return false, fmt.Errorf("insert the summary of %s: %w", hash, err)
	}
	return n > 0, nil
}

// nullable returns nil for an empty text, which the table stores as NULL.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Write stores c as a new version, in one transaction with its body and its summary.
// A change without parents starts or returns a document by the rules of resolveFirst. A later version names
// its parents, which must exist and belong to one document, and Write derives the document from them. A version
// that the store holds already is not written again, and Write returns the stored row.
func (s *Store) Write(c Change) (Version, error) {
	vs, err := s.WriteAll([]Change{c})
	if err != nil {
		return Version{}, err
	}
	return vs[0], nil
}

// WriteAll stores each change of changes as Write does, in the order of the list, inside one transaction. A
// later change may name a version of an earlier change as its parent. It adds the Sessions of each change to
// provenance for the document of the change, in the same transaction. When one change is refused, it stores
// nothing.
func (s *Store) WriteAll(changes []Change) ([]Version, error) {
	what := fmt.Sprintf("%d changes", len(changes))
	if len(changes) == 1 {
		what = fmt.Sprintf("the %s %s", changes[0].Kind, changes[0].Name)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("write %s: begin: %w", what, err)
	}
	defer tx.Rollback()
	out := make([]Version, 0, len(changes))
	for _, c := range changes {
		v, err := s.write(tx, c)
		if err != nil {
			return nil, fmt.Errorf("write the %s %s: %w", c.Kind, c.Name, err)
		}
		out = append(out, v)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("write %s: commit: %w", what, err)
	}
	return out, nil
}

// write stores c inside the transaction tx, and adds its sessions. It marks each row that it adds as undelivered.
// It is Write without the context of its error.
func (s *Store) write(tx *sql.Tx, c Change) (Version, error) {
	if err := check(c); err != nil {
		return Version{}, err
	}
	if f := store.Folder(c.Level); !c.Forgotten && (f == "-" || strings.HasPrefix(f, "-/")) {
		return Version{}, fmt.Errorf("the path of the %s %s starts with -/, the prefix that the wiki keeps for itself: %w", c.Kind, c.Name, ErrRefused)
	}
	v := Version{
		Fields:  Fields{Doc: c.Doc, Level: c.Level, Kind: c.Kind, Name: c.Name, Exec: c.Exec, Forgotten: c.Forgotten},
		Reason:  c.Reason,
		Machine: s.machine,
		Session: c.Session,
		Time:    time.Now().UnixNano(),
	}
	var body []byte
	if !c.Forgotten {
		body = storedBody(c.Kind, c.Body)
		if err := checkBody(body); err != nil {
			return Version{}, err
		}
		v.Body = BodyHash(body)
	}

	if !c.Forgotten {
		purged, err := isPurged(tx, v.Body)
		if err != nil {
			return Version{}, err
		}
		if purged {
			return Version{}, fmt.Errorf("the body %s: %w", v.Body, ErrPurged)
		}
	}
	var err error
	if len(c.Parents) > 0 {
		if v.Doc, v.Parents, err = resolveParents(tx, c); err != nil {
			return Version{}, err
		}
	} else if v.Doc, v.Parents, err = resolveFirst(tx, c); err != nil {
		return Version{}, err
	}
	v.ID = VersionID(v.Fields)
	stored, ok, err := versionByID(tx, v.ID)
	if err != nil {
		return Version{}, err
	}
	if ok {
		return stored, addSessions(tx, stored.Doc, c.Sessions, true)
	}
	if err := checkVersionRecord(v); err != nil {
		return Version{}, err
	}
	if len(v.Parents) == 0 {
		exists, err := docExists(tx, v.Doc)
		if err != nil {
			return Version{}, err
		}
		if exists {
			return Version{}, fmt.Errorf("the document %s exists, so a new version names its parents: %w", v.Doc, ErrRefused)
		}
	}
	added := false
	if !c.Forgotten {
		if added, err = insertBody(tx, body, c.Kind, describe(c.Kind, body)); err != nil {
			return Version{}, err
		}
		if added {
			if err := markRow(tx, "content", v.Body); err != nil {
				return Version{}, err
			}
		}
	}
	if err := insertVersion(tx, v); err != nil {
		return Version{}, err
	}
	// A fetch may have brought the accept of the version, or of a child, before the version.
	if err := refreshAccepted(tx, map[string]bool{v.Doc: true}); err != nil {
		return Version{}, err
	}
	if added {
		// A fetch may have stored versions of the body under other kinds before the body.
		if err := addSummaries(tx, v.Body); err != nil {
			return Version{}, err
		}
	}
	if err := markRow(tx, "version", v.ID); err != nil {
		return Version{}, err
	}
	return v, addSessions(tx, v.Doc, c.Sessions, true)
}

// Rebuild makes the derived tables parent and head again from the table version, and the table accepted from the
// tables accept and parent, in one transaction. It makes the table summary again for each pair of a body and a
// kind that a version holds, because the description of a body depends on its kind. It makes no summary for a
// purged body.
func (s *Store) Rebuild() error {
	if err := s.rebuild(); err != nil {
		return fmt.Errorf("rebuild the derived tables: %w", err)
	}
	return nil
}

// rebuild is Rebuild without the context of its error.
func (s *Store) rebuild() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	for _, table := range []string{"parent", "head", "accepted", "summary"} {
		if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
			return fmt.Errorf("empty the table %s: %w", table, err)
		}
	}
	all, err := queryVersions(tx, `SELECT `+versionColumns+` FROM version`)
	if err != nil {
		return fmt.Errorf("read the versions: %w", err)
	}
	for _, v := range all {
		for _, p := range v.Parents {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO parent (child, parent) VALUES (?, ?)`, v.ID, p); err != nil {
				return fmt.Errorf("insert the parent %s of %s: %w", p, v.ID, err)
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO head (version, doc, level, kind, name, forgotten)
		SELECT id, doc, level, kind, name, forgotten FROM version WHERE id NOT IN (SELECT parent FROM parent)`); err != nil {
		return fmt.Errorf("insert the heads: %w", err)
	}
	if err := fillAccepted(tx, `1`); err != nil {
		return err
	}
	type pair struct{ hash, kind string }
	var pairs []pair
	for _, v := range all {
		if p := (pair{v.Body, v.Kind}); v.Body != "" && !slices.Contains(pairs, p) {
			pairs = append(pairs, p)
		}
	}
	for _, p := range pairs {
		b, err := body(tx, p.hash)
		if errors.Is(err, ErrPurged) || errors.Is(err, ErrNotFound) {
			continue // a purged body has no summary, and a missing body has nothing to describe
		}
		if err != nil {
			return fmt.Errorf("read the body %s: %w", p.hash, err)
		}
		if _, err := tx.Exec(`INSERT INTO summary (hash, kind, description) VALUES (?, ?, ?)`, p.hash, p.kind, describe(p.kind, b)); err != nil {
			return fmt.Errorf("insert the summary of %s: %w", p.hash, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// check refuses a change that breaks a rule of the store, before any read.
func check(c Change) error {
	switch {
	case !slices.Contains(Kinds, c.Kind):
		return fmt.Errorf("the kind %q is not one of %s: %w", c.Kind, strings.Join(Kinds, ", "), ErrRefused)
	case c.Name == "" && c.Kind != "conventions" && c.Kind != "glossary":
		return fmt.Errorf("a %s needs a name: %w", c.Kind, ErrRefused)
	case c.Forgotten && len(c.Body) > 0:
		return fmt.Errorf("a forget has no body: %w", ErrRefused)
	case c.Forgotten && len(c.Parents) == 0:
		return fmt.Errorf("a forget names the versions that it forgets as its parents: %w", ErrRefused)
	case c.Doc != "" && !docIDRE.MatchString(c.Doc):
		return fmt.Errorf("the document id %q is not 16 bytes in lower-case hex: %w", c.Doc, ErrRefused)
	case slices.Contains(c.Sessions, ""):
		return fmt.Errorf("a session is empty: %w", ErrRefused)
	}
	return nil
}

// resolveParents finds the parents of c, and returns their document and the sorted
// parents without duplicates. It refuses a parent that does not exist, and parents of two documents. It refuses
// the return of a forgotten document to a path that another document holds.
func resolveParents(q querier, c Change) (string, []string, error) {
	parents := slices.Clone(c.Parents)
	slices.Sort(parents)
	parents = slices.Compact(parents)
	var docs []string
	forgets := true // every parent is a forget, so a version that is not a forget returns the document
	for _, id := range parents {
		p, ok, err := versionByID(q, id)
		if err != nil {
			return "", nil, err
		}
		if !ok {
			return "", nil, fmt.Errorf("find the parent %s: %w", id, ErrNotFound)
		}
		if !slices.Contains(docs, p.Doc) {
			docs = append(docs, p.Doc)
		}
		forgets = forgets && p.Forgotten
	}
	if len(docs) > 1 {
		slices.Sort(docs)
		return "", nil, fmt.Errorf("the parents belong to %d documents, %s: %w", len(docs), strings.Join(docs, " and "), ErrRefused)
	}
	doc := docs[0]
	if c.Doc != "" && c.Doc != doc {
		return "", nil, fmt.Errorf("the document %s is not the document %s of the parents: %w", c.Doc, doc, ErrRefused)
	}
	if forgets && !c.Forgotten {
		held, err := docsAt(q, c.Level, c.Kind, c.Name)
		if err != nil {
			return "", nil, err
		}
		if live := slices.DeleteFunc(held.live(c.Level, c.Kind, c.Name), func(d string) bool { return d == doc }); len(live) > 0 {
			return "", nil, fmt.Errorf("the document %s holds %s, so the forgotten document %s cannot return there: %w",
				live[0], where(c.Level, c.Kind, c.Name), doc, ErrRefused)
		}
	}
	return doc, parents, nil
}

// resolveFirst returns the document and the parents of a change without parents.
//   - A change without a document lets the store choose. When exactly one forgotten document was last at the path,
//     and no live document holds it, the change continues that document after its forget. With two or more
//     forgotten documents, it is refused. Otherwise it starts a new document.
//   - A change that names a document with no version starts that document, also at the path of a forgotten one.
//   - A change that names a forgotten document returns it after its forget, unless a live document holds the path.
//   - A repeated first write returns its stored version.
func resolveFirst(q querier, c Change) (string, []string, error) {
	path := where(c.Level, c.Kind, c.Name)
	if c.Doc == "" {
		docs, err := docsAt(q, c.Level, c.Kind, c.Name)
		if err != nil {
			return "", nil, err
		}
		live := docs.live(c.Level, c.Kind, c.Name)
		forgotten := docs.forgotten(c.Level, c.Kind, c.Name)
		switch {
		case len(forgotten) > 1:
			return "", nil, fmt.Errorf("%d forgotten documents were last at %s, %s: name one of them, or a new document id from NewDocID: %w",
				len(forgotten), path, strings.Join(forgotten, " and "), ErrRefused)
		case len(forgotten) == 1 && len(live) == 0:
			return forgotten[0], versionIDs(docs[forgotten[0]]), nil
		}
		return NewDocID(), nil, nil
	}

	first := Fields{Doc: c.Doc, Level: c.Level, Kind: c.Kind, Name: c.Name, Exec: c.Exec, Body: BodyHash(storedBody(c.Kind, c.Body))}
	if _, ok, err := versionByID(q, VersionID(first)); err != nil {
		return "", nil, err
	} else if ok {
		return c.Doc, nil, nil // a repeated first write
	}
	hs, err := headsOfDoc(q, c.Doc)
	if err != nil {
		return "", nil, err
	}
	if len(hs) == 0 || slices.ContainsFunc(hs, func(h Version) bool { return !h.Forgotten }) {
		return c.Doc, nil, nil // a new document, or a refusal after the check of its id
	}
	docs, err := docsAt(q, c.Level, c.Kind, c.Name)
	if err != nil {
		return "", nil, err
	}
	if live := docs.live(c.Level, c.Kind, c.Name); len(live) > 0 {
		return "", nil, fmt.Errorf("the document %s holds %s, so the forgotten document %s cannot return there: %w", live[0], path, c.Doc, ErrRefused)
	}
	return c.Doc, versionIDs(hs), nil
}

// versionIDs returns the ids of versions, sorted.
func versionIDs(versions []Version) []string {
	out := make([]string, 0, len(versions))
	for _, v := range versions {
		out = append(out, v.ID)
	}
	slices.Sort(out)
	return out
}

// isPurged reports whether the store marks hash as purged.
func isPurged(q querier, hash string) (bool, error) {
	var one int
	found, err := queryOne(q, &one, `SELECT 1 FROM purged WHERE hash = ?`, hash)
	if err != nil {
		return false, fmt.Errorf("find the purge of %s: %w", hash, err)
	}
	return found, nil
}

// queryOne runs query, and scans its first row into dest. It reports whether a row exists.
func queryOne(q querier, dest any, query string, args ...any) (bool, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return false, rows.Err()
	}
	if err := rows.Scan(dest); err != nil {
		return false, err
	}
	return true, rows.Close()
}

// StoredHash returns the hash of body as a write of a document of kind stores it, without the keys that
// storedBody removes. So a caller can compare a file with the body of a head.
func StoredHash(kind string, body []byte) string {
	return BodyHash(storedBody(kind, body))
}

// storedBody returns the body that a write stores. For a memory, a plan and a note with a frontmatter, it
// removes the keys name and sessions, so a move and a session change no body. Every other body stays byte for byte.
func storedBody(kind string, body []byte) []byte {
	if !slices.Contains([]string{"memory", "plan", "note"}, kind) {
		return body
	}
	lines, end := frontmatterLines(body)
	if end < 0 {
		return body
	}
	var out bytes.Buffer
	out.WriteString(lines[0])
	list := false // the lines are the items of a removed block list
	for _, line := range lines[1:end] {
		bare := strings.TrimRight(line, " \r\n")
		if list && (bare == "" || strings.HasPrefix(strings.TrimLeft(bare, " "), "- ") || strings.TrimLeft(bare, " ") == "-") {
			continue
		}
		list = false
		if key, value, _ := strings.Cut(bare, ":"); key == "name" || key == "sessions" {
			// Only a key without a value starts a block list. A blank line after any other value stays, so
			// a body that Render returned stores the same body again.
			list = strings.TrimSpace(value) == ""
			continue
		}
		out.WriteString(line)
	}
	for _, line := range lines[end:] {
		out.WriteString(line)
	}
	return out.Bytes()
}

// frontmatterLines splits a body into lines that keep their line feeds, and returns the index of the line
// that closes its frontmatter. The index is -1 when the body has no frontmatter, or no closing line.
func frontmatterLines(body []byte) ([]string, int) {
	text := string(body)
	if !store.HasFrontmatter(text) {
		return nil, -1
	}
	lines := strings.SplitAfter(text, "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \r\n") == "---" {
			return lines, i
		}
	}
	return nil, -1
}

// describe returns the description of a stored body, by the rule of its kind in docs/layout.md § Index.
func describe(kind string, body []byte) string {
	switch kind {
	case "script":
		return commentLine(body)
	case "conventions":
		return store.ConventionsText
	case "glossary":
		return store.GlossaryText
	}
	fm, _, err := store.ParseFrontmatter(bytes.NewReader(body))
	if err != nil {
		return "" // a body without a valid frontmatter has no description
	}
	return fm.Values["description"]
}

// commentLine returns the first comment line of a script, after its shebang and blank lines, or "".
func commentLine(body []byte) string {
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#!") || line == "" {
			continue
		}
		if text, ok := strings.CutPrefix(line, "#"); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
		return ""
	}
	return ""
}
