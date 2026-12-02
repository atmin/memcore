package sqlstore

import (
	"fmt"
	"slices"
	"strings"
)

// AddSessions records that the sessions wrote the document doc, in the table provenance. A session that the
// table holds for doc already is not added again. The sessions of a document keep the order of their adds.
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
	for _, session := range sessions {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO provenance (doc, session) VALUES (?, ?)`, doc, session); err != nil {
			return fmt.Errorf("add the session %s of %s: %w", session, doc, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("add the sessions of %s: commit: %w", doc, err)
	}
	return nil
}

// Sessions returns the sessions of the document doc from the outbox, in the order of their adds, then the
// sessions that only the copy holds. A file without the table provenance holds no session.
func (s *Store) Sessions(doc string) ([]string, error) {
	cp, err := s.openCopy()
	if err != nil {
		return nil, err
	}
	if cp != nil {
		defer cp.Close()
	}
	files := []querier{s.db}
	if cp != nil {
		files = append(files, cp)
	}
	var out []string
	for _, q := range files {
		got, err := sessionsIn(q, doc)
		if err != nil {
			return nil, fmt.Errorf("read the sessions of %s: %w", doc, err)
		}
		for _, session := range got {
			if !slices.Contains(out, session) {
				out = append(out, session)
			}
		}
	}
	return out, nil
}

// sessionsIn returns the sessions of doc in one file, in the order of their rows.
func sessionsIn(q querier, doc string) ([]string, error) {
	rows, err := q.Query(`SELECT session FROM provenance WHERE doc = ? ORDER BY rowid`, doc)
	if err != nil {
		if strings.Contains(err.Error(), "no such table: provenance") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var session string
		if err := rows.Scan(&session); err != nil {
			return nil, err
		}
		out = append(out, session)
	}
	return out, rows.Err()
}
