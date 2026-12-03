package archive

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
)

// SessionFolder is the folder of the transcript objects in the bucket. A row of the table object names an object
// with its folder.
const SessionFolder = "session/"

// transcriptMagic is the first line of the plain bytes of a transcript object.
const transcriptMagic = "memcore transcript 1"

// Root returns the root of key: key with its file name cut at the first dot, and then .jsonl. Every transcript whose
// key has the same root is of one family.
func Root(key string) string {
	dir, file := path.Split(key)
	name, _, _ := strings.Cut(file, ".")
	return dir + name + ".jsonl"
}

// objectKey is the second line of the plain bytes of a transcript object.
type objectKey struct {
	Key string `json:"key"`
}

// EncodeTranscript returns the plain bytes of a transcript object: the line memcore transcript 1, one line of JSON
// with the field key, and then the trimmed transcript of docs/transcripts.md, encoded as Trim encodes it.
func EncodeTranscript(key string, h Header, lines []Line) []byte {
	var b bytes.Buffer
	b.WriteString(transcriptMagic + "\n")
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(objectKey{key}) // a struct of strings always encodes
	enc.Encode(h)
	for _, l := range lines {
		enc.Encode(l)
	}
	return b.Bytes()
}

// DecodeTranscript reads the plain bytes of a transcript object, and returns its key, its header and its lines. It
// refuses another first line, an empty key, a key without .jsonl, and a transcript that Parse refuses. An error
// quotes no key and no line.
func DecodeTranscript(plain []byte) (string, Header, []Line, error) {
	first, rest, ok := bytes.Cut(plain, []byte("\n"))
	if !ok || string(first) != transcriptMagic {
		return "", Header{}, nil, errors.New("decode the transcript object: the first line is not " + transcriptMagic)
	}
	second, body, ok := bytes.Cut(rest, []byte("\n"))
	if !ok {
		return "", Header{}, nil, errors.New("decode the transcript object: it has no line of the key")
	}
	var k objectKey
	if err := json.Unmarshal(second, &k); err != nil {
		return "", Header{}, nil, errors.New("decode the transcript object: the line of the key is no JSON object")
	}
	if k.Key == "" {
		return "", Header{}, nil, errors.New("decode the transcript object: it names no key")
	}
	if !strings.HasSuffix(k.Key, ".jsonl") {
		return "", Header{}, nil, errors.New("decode the transcript object: its key does not end in .jsonl")
	}
	h, lines, err := Parse(body)
	if err != nil {
		return "", Header{}, nil, fmt.Errorf("decode the transcript object: %w", err)
	}
	if err := checkRecords(body); err != nil {
		return "", Header{}, nil, fmt.Errorf("decode the transcript object: %w", err)
	}
	return k.Key, h, lines, nil
}

// record is a line of the conversation with each field required: EncodeTranscript always writes the three.
type record struct {
	Time *string `json:"time"`
	Who  *string `json:"who"`
	Text *string `json:"text"`
}

// checkRecords checks that each line after the header of body, which Parse read, is an object with the fields time,
// who and text. An error quotes no line.
func checkRecords(body []byte) error {
	first := true
	for raw := range bytes.SplitSeq(body, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		if first {
			first = false
			continue
		}
		var r record
		if err := json.Unmarshal(raw, &r); err != nil || r.Time == nil || r.Who == nil || r.Text == nil {
			return errors.New("a line of the transcript lacks the field time, who or text")
		}
	}
	return nil
}

// unsentQuery selects each unsent transcript: its count of lines passes the largest count of the rows of object
// under session/ with its key, or no such row has its key. A transcript has at least one line.
const unsentQuery = `SELECT ` + transcriptColumns + ` FROM transcript t
	WHERE t.lines > COALESCE((SELECT MAX(o.lines) FROM object o WHERE o.key = t.key AND substr(o.name, 1, length(?1)) = ?1), 0)`

// Unsent returns each unsent transcript whose source files all have an mtime of at most before, in the order of
// their store. A transcript with no source file rests. It first merges the family of each unsent transcript, so it
// never returns a covered transcript.
func (a *Archive) Unsent(before int64) (out []Transcript, err error) {
	tx, err := a.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("read the unsent transcripts: %w", err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	rows, err := tx.Query(unsentQuery, SessionFolder)
	if err != nil {
		return nil, fmt.Errorf("read the unsent transcripts: %w", err)
	}
	pending, err := scanTranscripts(rows)
	if err != nil {
		return nil, fmt.Errorf("read the unsent transcripts: %w", err)
	}
	merged := map[string]bool{}
	for _, t := range pending {
		root := Root(t.Key)
		if merged[root] {
			continue
		}
		merged[root] = true
		if err := mergeFamily(tx, root); err != nil {
			return nil, err
		}
	}
	rows, err = tx.Query(unsentQuery+` AND NOT EXISTS (SELECT 1 FROM source_file s WHERE s.key = t.key AND s.mtime > ?2) ORDER BY t.id`, SessionFolder, before)
	if err != nil {
		return nil, fmt.Errorf("read the unsent transcripts: %w", err)
	}
	out, err = scanTranscripts(rows)
	if err != nil {
		return nil, fmt.Errorf("read the unsent transcripts: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("read the unsent transcripts: %w", err)
	}
	return out, nil
}

// RecordOwn records the object name, which this machine puts, with the key of the transcript and the count of its
// lines.
func (a *Archive) RecordOwn(name, key string, lines int) error {
	_, err := a.db.Exec(`INSERT INTO object (name, key, lines, own) VALUES (?, ?, ?, 1)
		ON CONFLICT (name) DO UPDATE SET key = excluded.key, lines = excluded.lines, own = 1`, name, key, lines)
	if err != nil {
		return fmt.Errorf("record an own object: %w", err)
	}
	return nil
}

// Drop drops the rows of the objects names.
func (a *Archive) Drop(names []string) error {
	return a.dropNames(names)
}

// dropNames drops the rows of object of names in one transaction.
func (a *Archive) dropNames(names []string) (err error) {
	if len(names) == 0 {
		return nil
	}
	tx, err := a.db.Begin()
	if err != nil {
		return fmt.Errorf("drop the rows of objects: %w", err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	del, err := tx.Prepare(`DELETE FROM object WHERE name = ?`)
	if err != nil {
		return fmt.Errorf("drop the rows of objects: %w", err)
	}
	defer del.Close()
	for _, name := range names {
		if _, err := del.Exec(name); err != nil {
			return fmt.Errorf("drop the rows of objects: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("drop the rows of objects: %w", err)
	}
	return nil
}

// Known returns each of names that the table object holds.
func (a *Archive) Known(names []string) (map[string]bool, error) {
	known := map[string]bool{}
	const chunk = 500
	for len(names) > 0 {
		part := names[:min(chunk, len(names))]
		names = names[len(part):]
		args := make([]any, len(part))
		for i, n := range part {
			args[i] = n
		}
		rows, err := a.db.Query(`SELECT name FROM object WHERE name IN (?`+strings.Repeat(", ?", len(part)-1)+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("read the known objects: %w", err)
		}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				rows.Close()
				return nil, fmt.Errorf("read the known objects: %w", err)
			}
			known[n] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("read the known objects: %w", err)
		}
	}
	return known, nil
}

// Prune drops each row of object under folder, such as session/, whose name listed lacks. listed is a list of
// folder in the bucket.
func (a *Archive) Prune(folder string, listed []string) error {
	in := make(map[string]bool, len(listed))
	for _, n := range listed {
		in[n] = true
	}
	rows, err := a.db.Query(`SELECT name FROM object WHERE substr(name, 1, length(?1)) = ?1`, folder)
	if err != nil {
		return fmt.Errorf("prune the rows of objects: %w", err)
	}
	var gone []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return fmt.Errorf("prune the rows of objects: %w", err)
		}
		if !in[n] {
			gone = append(gone, n)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("prune the rows of objects: %w", err)
	}
	if err := a.dropNames(gone); err != nil {
		return fmt.Errorf("prune the rows of objects: %w", err)
	}
	return nil
}

// Superseded returns each own object under session/ for which object holds an own row of the same key with more
// lines, sorted by name.
func (a *Archive) Superseded() ([]string, error) {
	rows, err := a.db.Query(`SELECT o.name FROM object o WHERE o.own = 1 AND substr(o.name, 1, length(?1)) = ?1
		AND EXISTS (SELECT 1 FROM object n WHERE n.own = 1 AND n.key = o.key AND n.lines > o.lines AND substr(n.name, 1, length(?1)) = ?1)
		ORDER BY o.name`, SessionFolder)
	if err != nil {
		return nil, fmt.Errorf("read the superseded objects: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("read the superseded objects: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the superseded objects: %w", err)
	}
	return out, nil
}

// Receive stores the transcript of the fetched object name, with key, header h and lines, and records the object in
// one transaction. It returns how many lines it added. The family of the transcript is every transcript whose key
// has the root of key, and two transcripts compare only when their headers are equal. When a transcript of the
// family holds lines as its first lines, it adds nothing. Else, when transcripts of the family are the first lines
// of lines, the longest gets the rest, and the one stored first of two of the same length. Else the lines become a
// new transcript: under key when no transcript holds it, and else under <key without .jsonl>.<SHA-256 of the
// content>.jsonl. Then it merges the family. When the root of key is removed, it stores nothing, records nothing,
// and returns ErrRemoved.
func (a *Archive) Receive(name, key string, h Header, lines []Line) (added int, err error) {
	if len(lines) == 0 {
		return 0, errors.New("receive a transcript: no line")
	}
	tx, err := a.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("receive a transcript: %w", err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	root := Root(key)
	removed, err := isRemoved(tx, root)
	if err != nil {
		return 0, err
	}
	if removed {
		return 0, ErrRemoved
	}
	family, err := candidates(tx, root)
	if err != nil {
		return 0, err
	}
	var holder, prefix *Transcript
	for i := range family {
		c := &family[i]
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
		if len(stored) >= len(lines) {
			if holder == nil || better(c, holder) {
				holder = c
			}
			continue
		}
		if prefix == nil || better(c, prefix) {
			prefix = c
		}
	}
	final := key
	switch {
	case holder != nil:
		final = holder.Key
	case prefix != nil:
		final = prefix.Key
		if err := addLines(tx, prefix.ID, prefix.Lines, lines[prefix.Lines:]); err != nil {
			return 0, err
		}
		added = len(lines) - prefix.Lines
	default:
		var held int
		if err := tx.QueryRow(`SELECT count(*) FROM transcript WHERE key = ?`, key).Scan(&held); err != nil {
			return 0, fmt.Errorf("receive a transcript: %w", err)
		}
		if held > 0 {
			final = strings.TrimSuffix(key, ".jsonl") + "." + contentHash(h, lines) + ".jsonl"
		}
		res, err := tx.Exec(`INSERT INTO transcript (key, agent, session, parent, dir, source, lines) VALUES (?, ?, ?, ?, ?, ?, 0)`,
			final, h.Agent, h.Session, h.Parent, h.Dir, h.Source)
		if err != nil {
			return 0, fmt.Errorf("receive a transcript: store it: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return 0, fmt.Errorf("receive a transcript: store it: %w", err)
		}
		if err := addLines(tx, id, 0, lines); err != nil {
			return 0, err
		}
		added = len(lines)
	}
	if _, err := tx.Exec(`INSERT INTO object (name, key, lines, own) VALUES (?, ?, ?, 0)
		ON CONFLICT (name) DO UPDATE SET key = excluded.key, lines = excluded.lines`, name, final, len(lines)); err != nil {
		return 0, fmt.Errorf("receive a transcript: record the object: %w", err)
	}
	if err := mergeFamily(tx, root); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("receive a transcript: %w", err)
	}
	return added, nil
}

// better reports whether the transcript c goes before d: it holds more lines, or as many and was stored first.
func better(c, d *Transcript) bool {
	return c.Lines > d.Lines || c.Lines == d.Lines && c.ID < d.ID
}

// Merge merges the family of root in one transaction: it deletes each covered transcript of the family.
func (a *Archive) Merge(root string) (err error) {
	tx, err := a.db.Begin()
	if err != nil {
		return fmt.Errorf("merge a family of transcripts: %w", err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	if err := mergeFamily(tx, root); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("merge a family of transcripts: %w", err)
	}
	return nil
}

// mergeFamily deletes each covered transcript of the family of root in tx. A transcript is covered when another of
// the family has an equal header, and holds its lines as its first lines: more lines, or as many and stored first.
// It moves the rows of object and of source_file of a deleted transcript to the key of the transcript that covers
// it: the longest of them, and the one stored first of two of the same length, which no other covers.
func mergeFamily(tx *sql.Tx, root string) error {
	family, err := candidates(tx, root)
	if err != nil {
		return err
	}
	if len(family) < 2 {
		return nil
	}
	lines := map[int64][]Line{}
	for i, t := range family {
		for j, u := range family {
			if i == j || t.Header != u.Header {
				continue
			}
			l, err := readLines(tx, t.ID)
			if err != nil {
				return err
			}
			lines[t.ID] = l
			break
		}
	}
	type cover struct {
		gone Transcript
		by   *Transcript
	}
	var covered []cover
	for i, t := range family {
		var by *Transcript
		for j := range family {
			u := &family[j]
			if i == j || t.Header != u.Header || !better(u, &t) || !hasPrefix(lines[u.ID], lines[t.ID]) {
				continue
			}
			if by == nil || better(u, by) {
				by = u
			}
		}
		if by != nil {
			covered = append(covered, cover{t, by})
		}
	}
	for _, c := range covered {
		if err := moveRows(tx, c.gone.Key, c.by.Key); err != nil {
			return err
		}
		if err := deleteTranscript(tx, c.gone.ID); err != nil {
			return err
		}
	}
	return nil
}

// hasPrefix reports whether lines begins with prefix.
func hasPrefix(lines, prefix []Line) bool {
	return len(prefix) <= len(lines) && equalLines(lines[:len(prefix)], prefix)
}

// moveRows moves the rows of object under session/ and the rows of source_file of the key from to the key to.
func moveRows(tx *sql.Tx, from, to string) error {
	if _, err := tx.Exec(`UPDATE object SET key = ?1 WHERE key = ?2 AND substr(name, 1, length(?3)) = ?3`, to, from, SessionFolder); err != nil {
		return fmt.Errorf("move the rows of the objects of a transcript: %w", err)
	}
	if _, err := tx.Exec(`UPDATE source_file SET key = ? WHERE key = ?`, to, from); err != nil {
		return fmt.Errorf("move the source files of a transcript: %w", err)
	}
	return nil
}

// deleteTranscript deletes the transcript id, its lines, and their words from the index.
func deleteTranscript(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec(`INSERT INTO line_fts (line_fts, rowid, text) SELECT 'delete', id, text FROM line WHERE transcript = ?`, id); err != nil {
		return fmt.Errorf("delete the words of a transcript from the index: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM line WHERE transcript = ?`, id); err != nil {
		return fmt.Errorf("delete the lines of a transcript: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM transcript WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete a transcript: %w", err)
	}
	return nil
}
