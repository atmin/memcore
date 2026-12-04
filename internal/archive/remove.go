package archive

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RemovedFolder is the folder of the removal objects in the bucket. A row of the table object names an object with
// its folder.
const RemovedFolder = "removed/"

// removalMagic is the first line of the plain bytes of a removal object.
const removalMagic = "memcore removal 1"

// ErrRemoved means that the root of the key of a transcript is removed, so the archive stores none of its lines.
var ErrRemoved = errors.New("the family of the transcript is removed")

// ErrCleanup means that a removal is committed, and that the cleanup of the files waits. The next Scrub tries
// again.
var ErrCleanup = errors.New("the family is removed, but the cleanup of its files waits for the next sync")

// failScrub fails the VACUUM of a cleanup, when a test sets it.
var failScrub func() error

// Removal is one removed root, with the smallest time of its removal in nanoseconds.
type Removal struct {
	Root string
	Time int64
}

// removalLine is the second line of the plain bytes of a removal object.
type removalLine struct {
	Root string `json:"root"`
	Time int64  `json:"time"`
}

// EncodeRemoval returns the plain bytes of a removal object: the line memcore removal 1, and one line of JSON with
// the fields root and time, the time in nanoseconds.
func EncodeRemoval(root string, when int64) []byte {
	var b bytes.Buffer
	b.WriteString(removalMagic + "\n")
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(removalLine{root, when}) // a struct of a string and a number always encodes
	return b.Bytes()
}

// DecodeRemoval reads the plain bytes of a removal object, and returns its root and its time. It refuses another
// first line, a line that is no JSON object with a root and a time, a root that is not the root of its own key, and
// any byte after the second line. An error quotes no root.
func DecodeRemoval(plain []byte) (string, int64, error) {
	first, rest, ok := bytes.Cut(plain, []byte("\n"))
	if !ok || string(first) != removalMagic {
		return "", 0, errors.New("decode the removal object: the first line is not " + removalMagic)
	}
	second, tail, ok := bytes.Cut(rest, []byte("\n"))
	if !ok || len(tail) != 0 {
		return "", 0, errors.New("decode the removal object: it holds other than one line after the first")
	}
	var r struct {
		Root *string `json:"root"`
		Time *int64  `json:"time"`
	}
	if err := json.Unmarshal(second, &r); err != nil {
		return "", 0, errors.New("decode the removal object: its second line is no JSON object")
	}
	if r.Root == nil || *r.Root == "" {
		return "", 0, errors.New("decode the removal object: it names no root")
	}
	if Root(*r.Root) != *r.Root {
		return "", 0, errors.New("decode the removal object: its root is not the root of a family")
	}
	if r.Time == nil {
		return "", 0, errors.New("decode the removal object: it names no time")
	}
	return *r.Root, *r.Time, nil
}

// Family returns every transcript whose key has the root root, in the order of their store. root must be the root
// of its own key.
func (a *Archive) Family(root string) ([]Transcript, error) {
	if Root(root) != root {
		return nil, errors.New("read a family of transcripts: the key is no root")
	}
	return familyOf(a.db, root)
}

// familyOf returns every transcript whose key has the root root, in the order of their store. Unlike candidates,
// it also returns a key whose text between the dots is empty, such as <name>..jsonl.
func familyOf(q querier, root string) ([]Transcript, error) {
	name := strings.TrimSuffix(root, ".jsonl")
	// Each key of the root is name, or starts with name and a dot: those sort between name. and name/, the dot
	// raised by one.
	rows, err := q.Query(`SELECT `+transcriptColumns+` FROM transcript WHERE key = ? OR (key > ? AND key < ?) ORDER BY id`,
		name, name+".", name+"/")
	if err != nil {
		return nil, fmt.Errorf("read a family of transcripts: %w", err)
	}
	all, err := scanTranscripts(rows)
	if err != nil {
		return nil, fmt.Errorf("read a family of transcripts: %w", err)
	}
	var out []Transcript
	for _, t := range all {
		if Root(t.Key) == root {
			out = append(out, t)
		}
	}
	return out, nil
}

// Remove removes the family of root, at when in nanoseconds, and returns how many transcripts it deleted. One
// transaction stores the row of removed with the smaller time, deletes each transcript of the family with its lines
// and their words in the index, and drops the rows of object of the transcript objects of the family. So the next
// fetch meets those objects as new. After the commit, Scrub removes the deleted bytes from the files. A failed
// cleanup keeps the removal, and returns the count with an error that wraps ErrCleanup.
func (a *Archive) Remove(root string, when int64) (int, error) {
	n, err := a.remove("", root, when)
	if err != nil {
		return 0, err
	}
	if err := a.Scrub(); err != nil {
		return n, fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	return n, nil
}

// ReceiveRemoval applies the fetched removal object name, of root at when, as Remove does, and records the object
// in the same transaction.
func (a *Archive) ReceiveRemoval(name, root string, when int64) (int, error) {
	n, err := a.remove(name, root, when)
	if err != nil {
		return 0, err
	}
	if err := a.Scrub(); err != nil {
		return n, fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	return n, nil
}

// remove runs the transaction of Remove, and records the removal object name when it is not empty. The row of
// removed waits for its cleanup when the transaction deleted a transcript.
func (a *Archive) remove(name, root string, when int64) (n int, err error) {
	if Root(root) != root {
		return 0, errors.New("remove a family of transcripts: the key is no root")
	}
	tx, err := a.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("remove a family of transcripts: %w", err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	family, err := familyOf(tx, root)
	if err != nil {
		return 0, err
	}
	for _, t := range family {
		if err := deleteTranscript(tx, t.ID); err != nil {
			return 0, err
		}
	}
	if err := dropFamilyObjects(tx, root); err != nil {
		return 0, err
	}
	scrubbed := 1
	if len(family) > 0 {
		scrubbed = 0
	}
	if _, err := tx.Exec(`INSERT INTO removed (key, time, scrubbed) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET time = min(time, excluded.time), scrubbed = min(scrubbed, excluded.scrubbed)`,
		root, when, scrubbed); err != nil {
		return 0, fmt.Errorf("store a removal: %w", err)
	}
	if name != "" {
		if _, err := tx.Exec(`INSERT INTO object (name, key, lines, own) VALUES (?, ?, 0, 0) ON CONFLICT (name) DO NOTHING`, name, root); err != nil {
			return 0, fmt.Errorf("record a removal object: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("remove a family of transcripts: %w", err)
	}
	return len(family), nil
}

// dropFamilyObjects drops each row of object under session/ whose key has the root root.
func dropFamilyObjects(tx *sql.Tx, root string) error {
	rows, err := tx.Query(`SELECT name, key FROM object WHERE substr(name, 1, length(?1)) = ?1`, SessionFolder)
	if err != nil {
		return fmt.Errorf("drop the objects of a removed family: %w", err)
	}
	var names []string
	for rows.Next() {
		var name, key string
		if err := rows.Scan(&name, &key); err != nil {
			rows.Close()
			return fmt.Errorf("drop the objects of a removed family: %w", err)
		}
		if Root(key) == root {
			names = append(names, name)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("drop the objects of a removed family: %w", err)
	}
	for _, name := range names {
		if _, err := tx.Exec(`DELETE FROM object WHERE name = ?`, name); err != nil {
			return fmt.Errorf("drop the objects of a removed family: %w", err)
		}
	}
	return nil
}

// isRemoved reports whether the root root is removed.
func isRemoved(tx *sql.Tx, root string) (bool, error) {
	var one int
	err := tx.QueryRow(`SELECT 1 FROM removed WHERE key = ?`, root).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the removals: %w", err)
	}
	return true, nil
}

// Scrub ends the cleanup of each removal that waits for it: it truncates the write-ahead log, rewrites the file
// with VACUUM, truncates the log again, and then marks the rows as cleaned. So no file holds a byte of a deleted
// line. With no removal that waits, it does nothing. A failed cleanup keeps the rows waiting, and the next Scrub
// tries again.
func (a *Archive) Scrub() error {
	rows, err := a.db.Query(`SELECT key, time FROM removed WHERE scrubbed = 0`)
	if err != nil {
		return fmt.Errorf("read the removals that wait for their cleanup: %w", err)
	}
	var waiting []Removal
	for rows.Next() {
		var r Removal
		if err := rows.Scan(&r.Root, &r.Time); err != nil {
			rows.Close()
			return fmt.Errorf("read the removals that wait for their cleanup: %w", err)
		}
		waiting = append(waiting, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("read the removals that wait for their cleanup: %w", err)
	}
	if len(waiting) == 0 {
		return nil
	}
	if err := a.truncateLog(); err != nil {
		return err
	}
	if failScrub != nil {
		if err := failScrub(); err != nil {
			return fmt.Errorf("rewrite the archive: %w", err)
		}
	}
	if _, err := a.db.Exec(`VACUUM`); err != nil {
		return fmt.Errorf("rewrite the archive: %w", err)
	}
	if err := a.truncateLog(); err != nil {
		return err
	}
	for _, r := range waiting {
		if _, err := a.db.Exec(`UPDATE removed SET scrubbed = 1 WHERE key = ? AND time = ? AND scrubbed = 0`, r.Root, r.Time); err != nil {
			return fmt.Errorf("mark a removal as cleaned: %w", err)
		}
	}
	return nil
}

// truncateLog copies the write-ahead log into the file of the archive, and truncates the log to no byte.
func (a *Archive) truncateLog() error {
	var busy, frames, done int
	if err := a.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &done); err != nil {
		return fmt.Errorf("truncate the log of the archive: %w", err)
	}
	if busy != 0 || frames != done {
		return errors.New("truncate the log of the archive: another process reads the archive; the cleanup waits")
	}
	return nil
}

// Removed returns each removed root of the archive, sorted: the roots of this machine and the fetched ones.
func (a *Archive) Removed() ([]string, error) {
	rows, err := a.db.Query(`SELECT key FROM removed ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("read the removed sessions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			return nil, fmt.Errorf("read the removed sessions: %w", err)
		}
		out = append(out, root)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the removed sessions: %w", err)
	}
	return out, nil
}

// UnsentRemovals returns each removed root that no row of object under removed/ names, sorted by the root.
func (a *Archive) UnsentRemovals() ([]Removal, error) {
	rows, err := a.db.Query(`SELECT r.key, r.time FROM removed r
		WHERE NOT EXISTS (SELECT 1 FROM object o WHERE o.key = r.key AND substr(o.name, 1, length(?1)) = ?1)
		ORDER BY r.key`, RemovedFolder)
	if err != nil {
		return nil, fmt.Errorf("read the unsent removals: %w", err)
	}
	defer rows.Close()
	var out []Removal
	for rows.Next() {
		var r Removal
		if err := rows.Scan(&r.Root, &r.Time); err != nil {
			return nil, fmt.Errorf("read the unsent removals: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the unsent removals: %w", err)
	}
	return out, nil
}

// RecordRemoval records the removal object name of root, which this machine puts.
func (a *Archive) RecordRemoval(root, name string) error {
	_, err := a.db.Exec(`INSERT INTO object (name, key, lines, own) VALUES (?, ?, 0, 1)
		ON CONFLICT (name) DO UPDATE SET key = excluded.key, lines = 0, own = 1`, name, root)
	if err != nil {
		return fmt.Errorf("record a removal object: %w", err)
	}
	return nil
}
