package sqlstore

import (
	"fmt"
	"slices"
)

// AddSessions records that the sessions wrote the document doc, in the table provenance. A session that the
// table holds for doc already is not added again. The sessions of a document keep the order of their adds. It
// marks each new session as undelivered, and refuses a session whose record passes the limit.
func (s *Store) AddSessions(doc string, sessions []string) error {
	if !docIDRE.MatchString(doc) {
		return fmt.Errorf("add the sessions of %q: the document id is not 16 bytes in lower-case hex: %w", doc, ErrRefused)
	}
	if slices.Contains(sessions, "") {
		return fmt.Errorf("add the sessions of %s: a session is empty: %w", doc, ErrRefused)
	}
	if len(sessions) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("add the sessions of %s: begin: %w", doc, err)
	}
	defer tx.Rollback()
	if err := addSessions(tx, doc, sessions, true); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("add the sessions of %s: commit: %w", doc, err)
	}
	return nil
}

// Sessions returns the sessions of the document doc, in the order of their adds.
func (s *Store) Sessions(doc string) ([]string, error) {
	rows, err := s.db.Query(`SELECT session FROM provenance WHERE doc = ? ORDER BY rowid`, doc)
	if err != nil {
		return nil, fmt.Errorf("read the sessions of %s: %w", doc, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var session string
		if err := rows.Scan(&session); err != nil {
			return nil, fmt.Errorf("read the sessions of %s: %w", doc, err)
		}
		out = append(out, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the sessions of %s: %w", doc, err)
	}
	return out, nil
}

// addSessions adds the rows of provenance for the sessions of doc. A row that exists is ignored. With mark, it
// marks each new row as undelivered. It refuses a session whose record passes the limit. Call it inside a
// transaction.
func addSessions(db execer, doc string, sessions []string, mark bool) error {
	for _, session := range sessions {
		if err := checkSessionRecord(doc, session); err != nil {
			return fmt.Errorf("add a session of %s: %w", doc, err)
		}
		res, err := db.Exec(`INSERT OR IGNORE INTO provenance (doc, session) VALUES (?, ?)`, doc, session)
		if err != nil {
			return fmt.Errorf("add the session %s of %s: %w", session, doc, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("add the session %s of %s: %w", session, doc, err)
		}
		if n > 0 && mark {
			if err := markRow(db, "provenance", sessionKey(doc, session)); err != nil {
				return err
			}
		}
	}
	return nil
}
