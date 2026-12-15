package sqlstore

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// waitingKinds are the kinds of a document that wait for the accept of the person. A version of every other kind
// is accepted at its write.
var waitingKinds = []string{"skill", "script", "conventions"}

// Waits reports whether a document of kind waits for the accept of the person: a skill, a script, a helper and a
// conventions file do.
func Waits(kind string) bool {
	return slices.Contains(waitingKinds, kind)
}

// waitingList is the list of waitingKinds for a query, as 'skill', 'script', 'conventions'.
var waitingList = "'" + strings.Join(waitingKinds, "', '") + "'"

// Acceptance is a row of the table accept: the accept of a version by a machine, at a time.
type Acceptance struct {
	Version string
	Machine string
	Time    int64 // in nanoseconds since the Unix epoch
}

// acceptFields returns the fields of the record of a, in their order.
func acceptFields(a Acceptance) []field {
	return []field{{"version", a.Version}, {"machine", a.Machine}, {"time", strconv.FormatInt(a.Time, 10)}}
}

// compareAccepts orders two accept rows of one version by the merge rule: the smaller tuple of time and machine
// comes first, and wins.
func compareAccepts(a, b Acceptance) int {
	return cmp.Or(cmp.Compare(a.Time, b.Time), strings.Compare(a.Machine, b.Machine))
}

// acceptRow returns the accept of the values of a record of accept.
func acceptRow(values []string) (Acceptance, error) {
	switch {
	case !isHex(values[0], versionIDLen):
		return Acceptance{}, rowError("the accepted version %q is not %d hex characters", values[0], versionIDLen)
	case !isHex(values[1], docIDLen):
		return Acceptance{}, rowError("the machine id %q of an accept of %s is not %d hex characters", values[1], values[0], docIDLen)
	}
	t, err := parseTime(values[2])
	if err != nil {
		return Acceptance{}, fmt.Errorf("the accept of %s: %w", values[0], err)
	}
	return Acceptance{Version: values[0], Machine: values[1], Time: t}, nil
}

// Accept accepts the versions ids, in one transaction. Each must be a version of a kind that waits: it refuses an
// unknown version with ErrNotFound, and a version of another kind with ErrRefused, and then accepts none. An accept
// of a version that has an accept row changes nothing. It marks each new row as undelivered.
func (s *Store) Accept(ids []string) error {
	if err := s.accept(ids); err != nil {
		return fmt.Errorf("accept %d versions: %w", len(ids), err)
	}
	return nil
}

func (s *Store) accept(ids []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UnixNano()
	docs := map[string]bool{}
	for _, id := range ids {
		v, ok, err := versionByID(tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("find the version %s: %w", id, ErrNotFound)
		}
		if !Waits(v.Kind) {
			return fmt.Errorf("the version %s is a %s, which needs no accept: %w", id, v.Kind, ErrRefused)
		}
		res, err := tx.Exec(`INSERT OR IGNORE INTO accept (version, machine, time) VALUES (?, ?, ?)`, id, s.machine, now)
		if err != nil {
			return fmt.Errorf("insert the accept of %s: %w", id, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("insert the accept of %s: %w", id, err)
		} else if n == 0 {
			continue // the version is accepted already
		}
		if err := markRow(tx, "accept", id); err != nil {
			return err
		}
		docs[v.Doc] = true
	}
	if err := refreshAccepted(tx, docs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// mergeAccept inserts the accept a of another machine. When the store holds an accept of its version, the row with
// the smaller tuple of time and machine keeps both fields. It reports whether the accept is new.
func mergeAccept(tx *sql.Tx, a Acceptance) (bool, error) {
	var stored Acceptance
	err := tx.QueryRow(`SELECT machine, time FROM accept WHERE version = ?`, a.Version).Scan(&stored.Machine, &stored.Time)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.Exec(`INSERT INTO accept (version, machine, time) VALUES (?, ?, ?)`, a.Version, a.Machine, a.Time); err != nil {
			return false, fmt.Errorf("insert the accept of %s: %w", a.Version, err)
		}
		return true, nil
	case err != nil:
		return false, fmt.Errorf("read the accept of %s: %w", a.Version, err)
	}
	if compareAccepts(a, stored) < 0 {
		if _, err := tx.Exec(`UPDATE accept SET machine = ?, time = ? WHERE version = ?`, a.Machine, a.Time, a.Version); err != nil {
			return false, fmt.Errorf("merge the accept of %s: %w", a.Version, err)
		}
	}
	return false, nil
}

// fillAccepted inserts into the table accepted the accepted versions of the documents that where selects from the
// table version: each version with an accept row that no other version with an accept row has as an ancestor. An
// ancestor is a version that the table parent reaches in one or more steps. Every parent belongs to the document of
// its child, so the ancestors of all documents can be found at once.
func fillAccepted(db execer, where string, args ...any) error {
	if _, err := db.Exec(`WITH RECURSIVE
		acc(id) AS (SELECT accept.version FROM version JOIN accept ON accept.version = version.id WHERE `+where+`),
		anc(id) AS (SELECT parent.parent FROM acc CROSS JOIN parent ON parent.child = acc.id
			UNION SELECT parent.parent FROM anc CROSS JOIN parent ON parent.child = anc.id)
		INSERT INTO accepted (version, doc, level, kind, name, forgotten)
		SELECT id, doc, level, kind, name, forgotten FROM version WHERE id IN (SELECT id FROM acc) AND id NOT IN (SELECT id FROM anc)`,
		args...); err != nil {
		return fmt.Errorf("find the accepted versions: %w", err)
	}
	return nil
}

// refreshAccepted makes the rows of the table accepted again for each of docs. Call it inside a transaction.
func refreshAccepted(db execer, docs map[string]bool) error {
	for _, doc := range slices.Sorted(maps.Keys(docs)) {
		if _, err := db.Exec(`DELETE FROM accepted WHERE doc = ?`, doc); err != nil {
			return fmt.Errorf("remove the accepted versions of %s: %w", doc, err)
		}
		if err := fillAccepted(db, `version.doc = ?`, doc); err != nil {
			return fmt.Errorf("the document %s: %w", doc, err)
		}
	}
	return nil
}

// acceptedQuery selects the versions of the table accepted that where selects.
const acceptedQuery = `SELECT ` + versionColumns + ` FROM accepted CROSS JOIN version ON version.id = accepted.version WHERE `

// acceptedAt returns the accepted versions of each document that has an accepted version at the path of level,
// kind and name. Each document lists them the newest first.
func acceptedAt(q querier, level, kind, name string) (docHeads, error) {
	vs, err := queryVersions(q, acceptedQuery+`accepted.doc IN (SELECT doc FROM accepted WHERE level = ? AND kind = ? AND name = ?)`, level, kind, name)
	if err != nil {
		return nil, fmt.Errorf("read the accepted versions at %s: %w", where(level, kind, name), err)
	}
	out := docHeads{}
	for _, v := range vs {
		out[v.Doc] = append(out[v.Doc], v)
	}
	for doc := range out {
		slices.SortFunc(out[doc], func(a, b Version) int { return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(a.ID, b.ID)) })
	}
	return out, nil
}

// Shown returns the shown version at the path of level, kind and name: for a kind that waits, the accepted version,
// and for every other kind, the head that Head returns. For a kind that waits, it returns ErrNotFound when no
// accepted version holds the path, or when the accepted version of its document is a forget. It returns a
// *ConflictError when the accepted versions of two documents hold the path, or when the document of the path has
// two or more accepted versions.
func (s *Store) Shown(level, kind, name string) (Version, error) {
	if !Waits(kind) {
		return s.Head(level, kind, name)
	}
	docs, err := acceptedAt(s.db, level, kind, name)
	if err != nil {
		return Version{}, fmt.Errorf("read the accepted version of %s: %w", where(level, kind, name), err)
	}
	v, err := current(docs, level, kind, name, ConflictOfAcceptedPaths, ConflictOfAcceptedVersions)
	if errors.Is(err, ErrNotFound) {
		return Version{}, fmt.Errorf("read the accepted version of %s: %w", where(level, kind, name), err)
	}
	return v, err // a *ConflictError stays bare, as Head returns it
}

// ShownAt returns the shown versions of the given levels, a forget too, in the order of Heads: the heads of the
// kinds that do not wait, and the accepted versions of the kinds that wait.
func (s *Store) ShownAt(levels []string) ([]Version, error) {
	if len(levels) == 0 {
		return nil, nil
	}
	hs, err := s.HeadsAt(levels)
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(hs, func(h Version) bool { return Waits(h.Kind) })
	args := make([]any, len(levels))
	for i, l := range levels {
		args[i] = l
	}
	as, err := queryVersions(s.db, acceptedQuery+`accepted.kind IN (`+waitingList+`) AND accepted.level IN (?`+strings.Repeat(", ?", len(levels)-1)+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("read the accepted versions of %d levels: %w", len(levels), err)
	}
	out = append(out, as...)
	slices.SortFunc(out, comparePaths)
	return out, nil
}

// Accepted returns the accepted version of each document, of every level, in the order of Heads. A document in a
// conflict of accepted versions gives each of its accepted versions, and a forget counts too.
func (s *Store) Accepted() ([]Version, error) {
	vs, err := queryVersions(s.db, acceptedQuery+`1`)
	if err != nil {
		return nil, fmt.Errorf("read the accepted versions: %w", err)
	}
	slices.SortFunc(vs, comparePaths)
	return vs, nil
}

// AcceptedOf returns the accepted versions of the document doc, at any path, the newest first. It returns none for
// a document with no accept, and two or more for a conflict of accepted versions.
func (s *Store) AcceptedOf(doc string) ([]Version, error) {
	vs, err := queryVersions(s.db, acceptedQuery+`accepted.doc = ?`, doc)
	if err != nil {
		return nil, fmt.Errorf("read the accepted versions of the document %s: %w", doc, err)
	}
	slices.SortFunc(vs, func(a, b Version) int { return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(a.ID, b.ID)) })
	return vs, nil
}

// unacceptedHeads selects the heads of a kind that waits and has no accept row.
var unacceptedHeads = `head.kind IN (` + waitingList + `) AND head.version NOT IN (SELECT version FROM accept)`

// Unaccepted returns each head of a kind that waits that has no accept row, a forget too, in the order of Heads.
func (s *Store) Unaccepted() ([]Version, error) {
	hs, err := queryVersions(s.db, headsQuery+unacceptedHeads+headsOrder)
	if err != nil {
		return nil, fmt.Errorf("read the unaccepted heads: %w", err)
	}
	slices.SortFunc(hs, comparePaths)
	return hs, nil
}

// AcceptedConflicts returns every conflict of accepted versions of the kinds that wait: the documents with two or
// more accepted versions, ordered by document, then the paths that the accepted versions of two or more documents
// hold, ordered by path. A forget holds no path.
func (s *Store) AcceptedConflicts() ([]Conflict, error) {
	as, err := queryVersions(s.db, acceptedQuery+`accepted.kind IN (`+waitingList+`)`)
	if err != nil {
		return nil, fmt.Errorf("read the conflicts of accepted versions: %w", err)
	}
	slices.SortFunc(as, comparePaths)
	cs := conflicts(as)
	for i := range cs {
		switch cs[i].Type {
		case ConflictOfHeads:
			cs[i].Type = ConflictOfAcceptedVersions
		case ConflictOfPaths:
			cs[i].Type = ConflictOfAcceptedPaths
		}
	}
	return cs, nil
}
