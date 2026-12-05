// Package archive holds the archive of transcripts of one machine: archive.db in the folder of the store. It keeps
// each trimmed transcript of docs/transcripts.md, its lines, and an FTS5 index of the text of the lines. The index
// is derived: a machine builds it at the insert of a line, and can build it again from the lines.
package archive

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// File is the file of the archive, in the folder of the store.
const File = "archive.db"

// schema creates the tables of the archive. It is idempotent. line_fts indexes the column text of the table line,
// and holds no copy of it. object holds the state of the sync of transcripts: each object under session/ or
// removed/ of the bucket that this machine put or ingested, with its folder in the name, and whether this machine
// put it. For a transcript object, key is the key of the local transcript that holds its lines, and lines is their
// count. For a removal object, key is the removed root, and lines is 0. removed holds each removed root, the
// smallest time of its removal in nanoseconds, and whether the cleanup of the files ended.
const schema = `
CREATE TABLE IF NOT EXISTS transcript (
  id INTEGER PRIMARY KEY,
  key TEXT NOT NULL UNIQUE,
  agent TEXT NOT NULL,
  session TEXT NOT NULL,
  parent TEXT NOT NULL,
  dir TEXT NOT NULL,
  source TEXT NOT NULL,
  lines INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS line (
  id INTEGER PRIMARY KEY,
  transcript INTEGER NOT NULL,
  n INTEGER NOT NULL,
  time TEXT NOT NULL,
  who TEXT NOT NULL,
  text TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS line_fts USING fts5 (text, content = 'line', content_rowid = 'id', tokenize = 'unicode61');
CREATE TABLE IF NOT EXISTS source_file (
  path_hash TEXT PRIMARY KEY NOT NULL,
  size INTEGER NOT NULL,
  mtime INTEGER NOT NULL,
  partial INTEGER NOT NULL,
  key TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS line_transcript ON line (transcript, n);
CREATE INDEX IF NOT EXISTS transcript_session ON transcript (session);
CREATE TABLE IF NOT EXISTS object (
  name TEXT PRIMARY KEY NOT NULL,
  key TEXT NOT NULL,
  lines INTEGER NOT NULL,
  own INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS object_key ON object (key);
CREATE INDEX IF NOT EXISTS source_file_key ON source_file (key);
CREATE TABLE IF NOT EXISTS removed (
  key TEXT PRIMARY KEY NOT NULL,
  time INTEGER NOT NULL,
  scrubbed INTEGER NOT NULL
);
`

// Header is the first line of a trimmed transcript.
type Header struct {
	Agent   string `json:"agent"`
	Session string `json:"session,omitempty"`
	Parent  string `json:"parent,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Source  string `json:"source,omitempty"`
}

// Line is one line of the conversation in a trimmed transcript.
type Line struct {
	Time string `json:"time"`
	Who  string `json:"who"`
	Text string `json:"text"`
}

// Transcript is one stored transcript: its key, its header, and its count of lines.
type Transcript struct {
	ID  int64
	Key string // the path of the transcript on the transcripts branch, such as claude/<project>/<session>.jsonl
	Header
	Lines int
}

// SourceFile is what the archive pass saw of one source file. The archive holds no path of a source file, only the
// SHA-256 of its absolute path.
type SourceFile struct {
	PathHash string
	Size     int64
	MTime    int64 // in nanoseconds
	Partial  bool  // its last line had no newline
	Key      string
}

// Hit is one line that a search found, with its transcript.
type Hit struct {
	Key string
	Header
	Line
}

// Archive holds the file of the archive.
type Archive struct {
	db *sql.DB
}

// failIndex fails the indexing of the lines of an append, when a test sets it.
var failIndex func() error

// Open opens the archive in dir. It creates dir, the file and its schema when they are missing.
func Open(dir string) (*Archive, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the store folder: %w", err)
	}
	path := filepath.Join(dir, File)
	// The connection text of the store: a file URI with an escaped path, a write lock at the start of each
	// transaction, a busy file that waits instead of failing, and a delete that overwrites the deleted bytes.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=mmap_size(1073741824)&_pragma=secure_delete(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create the schema of the archive: %w", err)
	}
	if err := secureDelete(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Archive{db: db}, nil
}

// secureDelete sets the FTS5 option secure-delete of line_fts when it is not set, so a delete from the index also
// removes the words from its pages.
func secureDelete(db *sql.DB) error {
	var v int
	err := db.QueryRow(`SELECT v FROM line_fts_config WHERE k = 'secure-delete'`).Scan(&v)
	if err == nil && v == 1 {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read the option secure-delete of the index: %w", err)
	}
	if _, err := db.Exec(`INSERT INTO line_fts (line_fts, rank) VALUES ('secure-delete', 1)`); err != nil {
		return fmt.Errorf("set the option secure-delete of the index: %w", err)
	}
	return nil
}

// Close closes the file of the archive.
func (a *Archive) Close() error {
	return a.db.Close()
}

// Parse reads a trimmed transcript: a header line, then one line for each record. A transcript with no header, no
// agent or no line is an error.
func Parse(trimmed []byte) (Header, []Line, error) {
	var h Header
	var lines []Line
	sc := bufio.NewScanner(bytes.NewReader(trimmed))
	sc.Buffer(nil, len(trimmed)+1)
	first := true
	for sc.Scan() {
		raw := sc.Bytes()
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		if first {
			first = false
			if err := json.Unmarshal(raw, &h); err != nil {
				return h, nil, fmt.Errorf("read the header of the transcript: %w", err)
			}
			if h.Agent == "" {
				return h, nil, errors.New("read the header of the transcript: it names no agent")
			}
			continue
		}
		var l Line
		if err := json.Unmarshal(raw, &l); err != nil {
			return h, nil, fmt.Errorf("read line %d of the transcript: %w", len(lines)+2, err)
		}
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return h, nil, fmt.Errorf("read the transcript: %w", err)
	}
	if first {
		return h, nil, errors.New("read the transcript: it has no header")
	}
	if len(lines) == 0 {
		return h, nil, errors.New("read the transcript: it has no line")
	}
	return h, lines, nil
}

// Append stores the lines of the transcript with key and header h, and returns how many lines it added. It finds
// the transcript that the lines extend among the candidates: the transcript of key, and each transcript whose key is
// <key without .jsonl>.<text>.jsonl. A candidate fits when its header equals h, and its lines are a prefix of lines,
// or lines are a prefix of its lines. Append adds the rest of lines to the first candidate that fits, which may be
// none. When no candidate fits, the lines become a new transcript: under key when no transcript holds it, and else
// under <key without .jsonl>.<SHA-256 of the trimmed content>.jsonl.
//
// It stores state, the state of the source file, with the key of the transcript, in the same transaction as the
// lines and their index. A nil state stores none. When the root of key is removed, it adds no line, and stores only
// state, with key, so the next pass skips the unchanged file.
func (a *Archive) Append(key string, h Header, lines []Line, state *SourceFile) (added int, err error) {
	if len(lines) == 0 {
		return 0, fmt.Errorf("append to %s: no line", key)
	}
	tx, err := a.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("append to %s: %w", key, err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	removed, err := isRemoved(tx, Root(key))
	if err != nil {
		return 0, err
	}
	if removed {
		if state != nil {
			s := *state
			s.Key = key
			if err := setSourceFile(tx, s); err != nil {
				return 0, err
			}
		}
		if err := tx.Commit(); err != nil {
			return 0, fmt.Errorf("store the state of a source file: %w", err)
		}
		return 0, nil
	}
	cands, err := candidates(tx, key)
	if err != nil {
		return 0, err
	}
	var target *Transcript
	from := 0 // the first line of lines that the target lacks
	for i := range cands {
		c := &cands[i]
		if c.Header != h {
			continue
		}
		stored, err := readLines(tx, c.ID)
		if err != nil {
			return 0, err
		}
		n := min(len(stored), len(lines))
		if !equalLines(stored[:n], lines[:n]) {
			continue
		}
		target, from = c, n
		break
	}
	final := key
	switch {
	case target != nil:
		final = target.Key
		if from < len(lines) {
			if err := addLines(tx, target.ID, target.Lines, lines[from:]); err != nil {
				return 0, err
			}
			added = len(lines) - from
		}
	default:
		held := false
		for _, c := range cands {
			held = held || c.Key == key
		}
		if held {
			final = strings.TrimSuffix(key, ".jsonl") + "." + contentHash(h, lines) + ".jsonl"
		}
		res, err := tx.Exec(`INSERT INTO transcript (key, agent, session, parent, dir, source, lines) VALUES (?, ?, ?, ?, ?, ?, 0)`,
			final, h.Agent, h.Session, h.Parent, h.Dir, h.Source)
		if err != nil {
			return 0, fmt.Errorf("store the transcript %s: %w", final, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return 0, fmt.Errorf("store the transcript %s: %w", final, err)
		}
		if err := addLines(tx, id, 0, lines); err != nil {
			return 0, err
		}
		added = len(lines)
	}
	if state != nil {
		s := *state
		s.Key = final
		if err := setSourceFile(tx, s); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("append to %s: %w", final, err)
	}
	return added, nil
}

// candidates returns the transcripts that lines with key may extend, the transcript of key first, then the others
// in the order of their store.
func candidates(q querier, key string) ([]Transcript, error) {
	base := strings.TrimSuffix(key, ".jsonl") + "."
	// The keys that start with base sort between base and base with its last character, the dot, raised by one.
	rows, err := q.Query(`SELECT `+transcriptColumns+` FROM transcript WHERE key = ? OR (key > ? AND key < ?) ORDER BY key != ?, id`,
		key, base, base[:len(base)-1]+"/", key)
	if err != nil {
		return nil, fmt.Errorf("read the transcripts of %s: %w", key, err)
	}
	all, err := scanTranscripts(rows)
	if err != nil {
		return nil, fmt.Errorf("read the transcripts of %s: %w", key, err)
	}
	var out []Transcript
	for _, t := range all {
		if t.Key == key {
			out = append(out, t)
			continue
		}
		mid, ok := strings.CutSuffix(strings.TrimPrefix(t.Key, base), ".jsonl")
		if ok && mid != "" && !strings.Contains(mid, "/") {
			out = append(out, t)
		}
	}
	return out, nil
}

// equalLines reports whether two lists of lines are equal.
func equalLines(a, b []Line) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// addLines adds lines to the transcript id, which holds have lines, indexes them, and counts them in the transcript.
func addLines(tx *sql.Tx, id int64, have int, lines []Line) error {
	insert, err := tx.Prepare(`INSERT INTO line (transcript, n, time, who, text) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("store the lines: %w", err)
	}
	defer insert.Close()
	index, err := tx.Prepare(`INSERT INTO line_fts (rowid, text) VALUES (?, ?)`)
	if err != nil {
		return fmt.Errorf("index the lines: %w", err)
	}
	defer index.Close()
	for i, l := range lines {
		res, err := insert.Exec(id, have+i+1, l.Time, l.Who, l.Text)
		if err != nil {
			return fmt.Errorf("store the lines: %w", err)
		}
		rowid, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("store the lines: %w", err)
		}
		if failIndex != nil {
			if err := failIndex(); err != nil {
				return fmt.Errorf("index the lines: %w", err)
			}
		}
		if _, err := index.Exec(rowid, l.Text); err != nil {
			return fmt.Errorf("index the lines: %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE transcript SET lines = ? WHERE id = ?`, have+len(lines), id); err != nil {
		return fmt.Errorf("count the lines: %w", err)
	}
	return nil
}

// contentHash returns the SHA-256, in hex, of the trimmed content of a transcript: its header and its lines, each
// encoded as Trim encodes it.
func contentHash(h Header, lines []Line) string {
	sum := sha256.New()
	enc := json.NewEncoder(sum)
	enc.SetEscapeHTML(false)
	enc.Encode(h) // a struct of strings always encodes
	for _, l := range lines {
		enc.Encode(l)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// SourceFile returns the state of the source file whose path has the hash pathHash, and false when the archive
// holds none.
func (a *Archive) SourceFile(pathHash string) (SourceFile, bool, error) {
	s := SourceFile{PathHash: pathHash}
	err := a.db.QueryRow(`SELECT size, mtime, partial, key FROM source_file WHERE path_hash = ?`, pathHash).Scan(&s.Size, &s.MTime, &s.Partial, &s.Key)
	if errors.Is(err, sql.ErrNoRows) {
		return SourceFile{}, false, nil
	}
	if err != nil {
		return SourceFile{}, false, fmt.Errorf("read the state of a source file: %w", err)
	}
	return s, true, nil
}

// SetSourceFile stores the state of a source file that gives no transcript, such as an empty session, so the next
// pass skips it.
func (a *Archive) SetSourceFile(state SourceFile) error {
	tx, err := a.db.Begin()
	if err != nil {
		return fmt.Errorf("store the state of a source file: %w", err)
	}
	if err := setSourceFile(tx, state); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store the state of a source file: %w", err)
	}
	return nil
}

// setSourceFile stores the state of a source file in tx.
func setSourceFile(tx *sql.Tx, s SourceFile) error {
	_, err := tx.Exec(`INSERT INTO source_file (path_hash, size, mtime, partial, key) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (path_hash) DO UPDATE SET size = excluded.size, mtime = excluded.mtime, partial = excluded.partial, key = excluded.key`,
		s.PathHash, s.Size, s.MTime, s.Partial, s.Key)
	if err != nil {
		return fmt.Errorf("store the state of a source file: %w", err)
	}
	return nil
}

// Search returns the best lines, at most limit, that hold every word, best first. Each word is a string of FTS5, so
// a word with a space is a phrase, and no word is an operator. A word with no letter and no digit matches nothing.
// It returns each line once: two transcripts of one session share lines when an agent resumes the session in a new
// file. Two lines are equal when their agent, session, time, speaker and text are equal. Of equal lines, it keeps
// the first in its order: the best rank, and of equal ranks the line stored first. It drops each line of the agent
// of skip whose session or parent is skip.Session: the lines of that session and of its subagents. An empty
// skip.Session drops nothing. The limit counts distinct lines that it keeps.
func (a *Archive) Search(words []string, limit int, skip Header) ([]Hit, error) {
	query := matchQuery(words)
	if query == "" {
		return nil, errors.New("search: no word")
	}
	rows, err := a.db.Query(`SELECT t.key, t.agent, t.session, t.parent, t.dir, t.source, l.time, l.who, l.text
		FROM line_fts JOIN line l ON l.id = line_fts.rowid JOIN transcript t ON t.id = l.transcript
		WHERE line_fts MATCH ? ORDER BY bm25(line_fts), l.id`, query)
	if err != nil {
		return nil, fmt.Errorf("search the archive: %w", err)
	}
	defer rows.Close()
	type same struct {
		agent, session string
		Line
	}
	seen := map[same]bool{}
	var hits []Hit
	for len(hits) < limit && rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Key, &h.Agent, &h.Session, &h.Parent, &h.Dir, &h.Source, &h.Time, &h.Who, &h.Text); err != nil {
			return nil, fmt.Errorf("search the archive: %w", err)
		}
		if skip.Session != "" && h.Agent == skip.Agent && (h.Session == skip.Session || h.Parent == skip.Session) {
			continue
		}
		k := same{h.Agent, h.Session, h.Line}
		if seen[k] {
			continue
		}
		seen[k] = true
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search the archive: %w", err)
	}
	return hits, nil
}

// matchQuery returns the FTS5 query of words: each word as a string, with each " doubled, joined with spaces, so
// FTS5 needs every one. A blank word counts for nothing.
func matchQuery(words []string) string {
	var parts []string
	for _, w := range words {
		if strings.TrimSpace(w) == "" {
			continue
		}
		parts = append(parts, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
	}
	return strings.Join(parts, " ")
}

// transcriptColumns are the columns of a Transcript, in the order of scanTranscripts.
const transcriptColumns = `id, key, agent, session, parent, dir, source, lines`

// scanTranscripts reads the rows of transcriptColumns, and closes them.
func scanTranscripts(rows *sql.Rows) ([]Transcript, error) {
	defer rows.Close()
	var out []Transcript
	for rows.Next() {
		var t Transcript
		if err := rows.Scan(&t.ID, &t.Key, &t.Agent, &t.Session, &t.Parent, &t.Dir, &t.Source, &t.Lines); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Transcripts returns the transcripts that id selects: the transcript whose key equals id, or else each transcript
// whose session starts with id, in the order of their store.
func (a *Archive) Transcripts(id string) ([]Transcript, error) {
	if id == "" {
		return nil, errors.New("read the transcripts: no id")
	}
	rows, err := a.db.Query(`SELECT `+transcriptColumns+` FROM transcript WHERE key = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("read the transcripts: %w", err)
	}
	out, err := scanTranscripts(rows)
	if err != nil {
		return nil, fmt.Errorf("read the transcripts: %w", err)
	}
	if len(out) > 0 {
		return out, nil
	}
	rows, err = a.db.Query(`SELECT `+transcriptColumns+` FROM transcript WHERE substr(session, 1, length(?)) = ? ORDER BY id`, id, id)
	if err != nil {
		return nil, fmt.Errorf("read the transcripts: %w", err)
	}
	out, err = scanTranscripts(rows)
	if err != nil {
		return nil, fmt.Errorf("read the transcripts: %w", err)
	}
	return out, nil
}

// Lines returns the lines of the transcript id, in their order.
func (a *Archive) Lines(id int64) ([]Line, error) {
	return readLines(a.db, id)
}

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// readLines returns the lines of the transcript id, in their order.
func readLines(q querier, id int64) ([]Line, error) {
	rows, err := q.Query(`SELECT time, who, text FROM line WHERE transcript = ? ORDER BY n`, id)
	if err != nil {
		return nil, fmt.Errorf("read the lines of a transcript: %w", err)
	}
	defer rows.Close()
	var out []Line
	for rows.Next() {
		var l Line
		if err := rows.Scan(&l.Time, &l.Who, &l.Text); err != nil {
			return nil, fmt.Errorf("read the lines of a transcript: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the lines of a transcript: %w", err)
	}
	return out, nil
}

// LastLine is one transcript, with the time of its last line that has a time.
type LastLine struct {
	Transcript
	Time string // "" when no line has a time
}

// LastLines returns each transcript, in the order of their store, with the time of its last line that has a time.
func (a *Archive) LastLines() ([]LastLine, error) {
	rows, err := a.db.Query(`SELECT t.id, t.key, t.agent, t.session, t.parent, t.dir, t.source, t.lines,
		coalesce((SELECT l.time FROM line l WHERE l.transcript = t.id AND l.time != '' ORDER BY l.n DESC LIMIT 1), '')
		FROM transcript t ORDER BY t.id`)
	if err != nil {
		return nil, fmt.Errorf("read the last lines of the transcripts: %w", err)
	}
	defer rows.Close()
	var out []LastLine
	for rows.Next() {
		var l LastLine
		if err := rows.Scan(&l.ID, &l.Key, &l.Agent, &l.Session, &l.Parent, &l.Dir, &l.Source, &l.Lines, &l.Time); err != nil {
			return nil, fmt.Errorf("read the last lines of the transcripts: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the last lines of the transcripts: %w", err)
	}
	return out, nil
}

// Whole returns the transcript with exactly the key key, and its lines, and false when the archive lacks the key.
// One read transaction reads both, so a removal or a merge never gives a header and lines of two states.
func (a *Archive) Whole(key string) (Transcript, []Line, bool, error) {
	tx, err := a.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Transcript{}, nil, false, fmt.Errorf("read the transcript %s: %w", key, err)
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT `+transcriptColumns+` FROM transcript WHERE key = ?`, key)
	if err != nil {
		return Transcript{}, nil, false, fmt.Errorf("read the transcript %s: %w", key, err)
	}
	ts, err := scanTranscripts(rows)
	if err != nil {
		return Transcript{}, nil, false, fmt.Errorf("read the transcript %s: %w", key, err)
	}
	if len(ts) == 0 {
		return Transcript{}, nil, false, nil
	}
	lines, err := readLines(tx, ts[0].ID)
	if err != nil {
		return Transcript{}, nil, false, fmt.Errorf("read the transcript %s: %w", key, err)
	}
	return ts[0], lines, true, nil
}
