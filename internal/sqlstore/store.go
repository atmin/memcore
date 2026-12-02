package sqlstore

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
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

const (
	outboxFile = "outbox.db" // the local file that takes each write, and that is never replicated
	copyFile   = "shared.db" // the local copy of the shared database, which a read opens read-only
)

// schema creates the tables of the outbox and of the copy. It is idempotent.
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
`

// metaSchema creates the table of the outbox that holds the machine id.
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

// Store holds the outbox of one machine, and reads the copy of the shared database beside it.
type Store struct {
	dir     string
	db      *sql.DB // the outbox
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

// Open opens the store in dir. It creates dir, the outbox and its schema, and the machine id, when they are
// missing. It never creates the copy.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the store folder: %w", err)
	}
	db, err := openFile(filepath.Join(dir, outboxFile), false)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, db: db}
	if _, err := db.Exec(schema + metaSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create the schema of the outbox: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO meta (key, value) VALUES ('machine', ?)`, randomID()); err != nil {
		db.Close()
		return nil, fmt.Errorf("create the machine id: %w", err)
	}
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'machine'`).Scan(&s.machine); err != nil {
		db.Close()
		return nil, fmt.Errorf("read the machine id: %w", err)
	}
	return s, nil
}

// Close closes the outbox.
func (s *Store) Close() error {
	return s.db.Close()
}

// Machine returns the id of the machine of the store.
func (s *Store) Machine() string {
	return s.machine
}

// openFile opens the SQLite file at path, with no network. The outbox takes a write lock at the start of
// each transaction, so a busy file waits instead of failing. A read-only file is mapped into memory: each read
// opens the copy with an empty cache, and the map saves a system call for each page.
func openFile(path string, readOnly bool) (*sql.DB, error) {
	// A file URI with an escaped path: SQLite reads ?, # and % of a bare path as URI syntax.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?_pragma=busy_timeout(5000)"
	if readOnly {
		dsn += "&mode=ro&_pragma=mmap_size(1073741824)"
	} else {
		dsn += "&_pragma=journal_mode(WAL)&_txlock=immediate"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return db, nil
}

// openCopy opens the copy read-only, or returns nil when it does not exist. The caller closes it after its
// read, so a later part can replace the file between two reads.
func (s *Store) openCopy() (*sql.DB, error) {
	path := filepath.Join(s.dir, copyFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("find the copy: %w", err)
	}
	return openFile(path, true)
}

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// execer is a *sql.DB or a *sql.Tx.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// versionColumns are the columns of a Version, in the order of queryVersions.
const versionColumns = `id, doc, parents, level, kind, name, exec, forgotten, body, coalesce(reason, ''), machine, coalesce(session, ''), time`

// insertColumns are the columns of the table version, in the order of insertVersion.
const insertColumns = `id, doc, parents, level, kind, name, exec, forgotten, body, reason, machine, session, time`

// queryVersions runs query, which selects versionColumns from the table version, and returns its rows.
// A file without the table version holds no version: a copy that s3lite restored from an empty bucket.
func queryVersions(q querier, query string, args ...any) ([]Version, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table: version") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		var parents string
		if err := rows.Scan(&v.ID, &v.Doc, &parents, &v.Level, &v.Kind, &v.Name, &v.Exec, &v.Forgotten, &v.Body,
			&v.Reason, &v.Machine, &v.Session, &v.Time); err != nil {
			return nil, err
		}
		if parents != "" {
			v.Parents = strings.Split(parents, " ")
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// versionByID returns the version with id, from the copy when it holds the id, else from the outbox.
// The copy may be nil.
func versionByID(outbox querier, cp *sql.DB, id string) (Version, bool, error) {
	files := []querier{outbox}
	if cp != nil {
		files = []querier{cp, outbox}
	}
	for _, q := range files {
		vs, err := queryVersions(q, `SELECT `+versionColumns+` FROM version WHERE id = ?`, id)
		if err != nil {
			return Version{}, false, fmt.Errorf("find the version %s: %w", id, err)
		}
		if len(vs) > 0 {
			return vs[0], true, nil
		}
	}
	return Version{}, false, nil
}

// docExists reports whether the outbox or the copy, which may be nil, holds a version of doc.
func docExists(outbox querier, cp *sql.DB, doc string) (bool, error) {
	files := []querier{outbox}
	if cp != nil {
		files = append(files, cp)
	}
	for _, q := range files {
		vs, err := queryVersions(q, `SELECT `+versionColumns+` FROM version WHERE doc = ? LIMIT 1`, doc)
		if err != nil {
			return false, fmt.Errorf("find the document %s: %w", doc, err)
		}
		if len(vs) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// insertVersion inserts v, and ignores it when its id is there already.
func insertVersion(db execer, v Version) error {
	parents := slices.Clone(v.Parents)
	slices.Sort(parents)
	_, err := db.Exec(`INSERT OR IGNORE INTO version (`+insertColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.Doc, strings.Join(parents, " "), v.Level, v.Kind, v.Name, v.Exec, v.Forgotten, v.Body,
		nullable(v.Reason), v.Machine, nullable(v.Session), v.Time)
	if err != nil {
		return fmt.Errorf("insert the version %s: %w", v.ID, err)
	}
	return nil
}

// insertBody inserts a stored body under its hash, and its description under its hash and kind.
func insertBody(db execer, body []byte, kind, description string) error {
	hash := BodyHash(body)
	if body == nil {
		body = []byte{} // the column is NOT NULL
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO content (hash, bytes) VALUES (?, ?)`, hash, body); err != nil {
		return fmt.Errorf("insert the body %s: %w", hash, err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO summary (hash, kind, description) VALUES (?, ?, ?)`, hash, kind, description); err != nil {
		return fmt.Errorf("insert the summary of %s: %w", hash, err)
	}
	return nil
}

// nullable returns nil for an empty text, which the table stores as NULL.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Write stores c as a new version in the outbox, in one transaction with its body and its summary.
// A change without parents starts or returns a document by the rules of resolveFirst. A later version names
// its parents, which must exist and belong to one document, and Write derives the document from them. A version
// that the store holds already is not written again, and Write returns the stored row.
func (s *Store) Write(c Change) (Version, error) {
	v, err := s.write(c)
	if err != nil {
		return Version{}, fmt.Errorf("write the %s %s: %w", c.Kind, c.Name, err)
	}
	return v, nil
}

// write is Write without the context of its error.
func (s *Store) write(c Change) (Version, error) {
	if err := check(c); err != nil {
		return Version{}, err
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
		v.Body = BodyHash(body)
	}

	cp, err := s.openCopy()
	if err != nil {
		return Version{}, err
	}
	if cp != nil {
		defer cp.Close()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Version{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	if !c.Forgotten {
		purged, err := isPurged(tx, cp, v.Body)
		if err != nil {
			return Version{}, err
		}
		if purged {
			return Version{}, fmt.Errorf("the body %s: %w", v.Body, ErrPurged)
		}
	}
	if len(c.Parents) > 0 {
		if v.Doc, v.Parents, err = resolveParents(tx, cp, c); err != nil {
			return Version{}, err
		}
	} else if v.Doc, v.Parents, err = resolveFirst(tx, cp, c); err != nil {
		return Version{}, err
	}
	v.ID = VersionID(v.Fields)
	stored, ok, err := versionByID(tx, cp, v.ID)
	if err != nil {
		return Version{}, err
	}
	if ok {
		return stored, nil
	}
	if len(v.Parents) == 0 {
		exists, err := docExists(tx, cp, v.Doc)
		if err != nil {
			return Version{}, err
		}
		if exists {
			return Version{}, fmt.Errorf("the document %s exists, so a new version names its parents: %w", v.Doc, ErrRefused)
		}
	}
	if !c.Forgotten {
		if err := insertBody(tx, body, c.Kind, describe(c.Kind, body)); err != nil {
			return Version{}, err
		}
	}
	if err := insertVersion(tx, v); err != nil {
		return Version{}, err
	}
	if err := tx.Commit(); err != nil {
		return Version{}, fmt.Errorf("commit: %w", err)
	}
	return v, nil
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
	}
	return nil
}

// resolveParents finds the parents of c in the outbox and the copy, and returns their document and the sorted
// parents without duplicates. It refuses a parent that does not exist, and parents of two documents. It refuses
// the return of a forgotten document to a path that another document holds.
func resolveParents(outbox querier, cp *sql.DB, c Change) (string, []string, error) {
	parents := slices.Clone(c.Parents)
	slices.Sort(parents)
	parents = slices.Compact(parents)
	var docs []string
	forgets := true // every parent is a forget, so a version that is not a forget returns the document
	for _, id := range parents {
		p, ok, err := versionByID(outbox, cp, id)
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
		held, err := docsAt(outbox, cp, c.Level, c.Kind, c.Name)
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
func resolveFirst(outbox querier, cp *sql.DB, c Change) (string, []string, error) {
	path := where(c.Level, c.Kind, c.Name)
	if c.Doc == "" {
		docs, err := docsAt(outbox, cp, c.Level, c.Kind, c.Name)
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
	if _, ok, err := versionByID(outbox, cp, VersionID(first)); err != nil {
		return "", nil, err
	} else if ok {
		return c.Doc, nil, nil // a repeated first write
	}
	versions, err := joinVersions(outbox, cp, `doc = ?`, c.Doc)
	if err != nil {
		return "", nil, err
	}
	hs := heads(versions)
	if len(hs) == 0 || slices.ContainsFunc(hs, func(h Version) bool { return !h.Forgotten }) {
		return c.Doc, nil, nil // a new document, or a refusal after the check of its id
	}
	docs, err := docsAt(outbox, cp, c.Level, c.Kind, c.Name)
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

// isPurged reports whether the outbox or the copy, which may be nil, marks hash as purged.
// A file without the table purged marks nothing.
func isPurged(outbox querier, cp *sql.DB, hash string) (bool, error) {
	files := []querier{outbox}
	if cp != nil {
		files = append(files, cp)
	}
	for _, q := range files {
		var one int
		found, err := queryOne(q, "purged", &one, `SELECT 1 FROM purged WHERE hash = ?`, hash)
		if err != nil {
			return false, fmt.Errorf("find the purge of %s: %w", hash, err)
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// queryOne runs query, and scans its first row into dest. It reports whether a row exists. A file without
// the table that query reads has no row.
func queryOne(q querier, table string, dest any, query string, args ...any) (bool, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table: "+table) {
			return false, nil
		}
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
		return "Read before you change anything in this repo."
	case "glossary":
		return "Read before you name anything at this level."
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
