package sqlstore

import (
	"fmt"
)

// scrubKey records a cleanup that must finish before the removed bytes are gone from the files of the store.
const scrubKey = "scrub pending"

// Purge removes the body hash and records its purge at when, in nanoseconds since the Unix epoch. It keeps
// every version, marks the purge as undelivered, and requeues the outgoing rows in the same transaction.
// After the commit, it removes the old bytes from the files. A cleanup error leaves the purge committed
// and its cleanup pending; the next Open retries it.
func (s *Store) Purge(hash string, when int64) error {
	if err := s.purge(hash, when); err != nil {
		return fmt.Errorf("purge the body %s: %w", hash, err)
	}
	if err := s.scrub(); err != nil {
		return fmt.Errorf("the body %s is purged, but its file cleanup is pending: %w", hash, err)
	}
	return nil
}

// purge commits the rows of Purge, before its file cleanup.
func (s *Store) purge(hash string, when int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	if purged, err := isPurged(tx, hash); err != nil {
		return err
	} else if purged {
		return ErrPurged
	}
	var one int
	// An incomplete fetch can bring the version before its body.
	if found, err := queryOne(tx, &one, `SELECT 1 FROM content WHERE hash = ?
		UNION ALL SELECT 1 FROM version WHERE body = ? LIMIT 1`, hash, hash); err != nil {
		return fmt.Errorf("find the body: %w", err)
	} else if !found {
		return ErrNotFound
	}
	if _, err := insertPurge(tx, Purge{Hash: hash, Time: when}); err != nil {
		return err
	}
	if err := requeueOutgoing(tx); err != nil {
		return err
	}
	if _, err := removePurgedBody(tx, hash); err != nil {
		return err
	}
	if err := markRow(tx, "purged", hash); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// VersionsOfBody lists every version that names hash, ordered by its id, including after a purge.
func (s *Store) VersionsOfBody(hash string) ([]Version, error) {
	vs, err := queryVersions(s.db, "SELECT "+versionColumns+" FROM version WHERE body = ? ORDER BY id", hash)
	if err != nil {
		return nil, fmt.Errorf("find the versions of the body %s: %w", hash, err)
	}
	return vs, nil
}

// scrub rewrites the database without its free pages, then truncates its WAL. It reads the token before
// VACUUM, so finishScrub cannot clear a request that another purge commits after VACUUM begins.
func (s *Store) scrub() error {
	var token string
	found, err := queryOne(s.db, &token, "SELECT value FROM meta WHERE key = ?", scrubKey)
	if err != nil {
		return fmt.Errorf("read the pending cleanup: %w", err)
	}
	if !found {
		return nil
	}
	if _, err := s.db.Exec("VACUUM"); err != nil {
		return fmt.Errorf("rewrite the database: %w", err)
	}
	return s.finishScrub(token)
}

// finishScrub checkpoints a rewritten database and clears only the cleanup whose token preceded VACUUM.
func (s *Store) finishScrub(token string) error {
	var busy, frames, done int
	if err := s.db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &done); err != nil {
		return fmt.Errorf("truncate the WAL: %w", err)
	}
	if busy != 0 || frames != done {
		return fmt.Errorf("truncate the WAL: the database is busy; the cleanup stays pending")
	}
	if _, err := s.db.Exec("DELETE FROM meta WHERE key = ? AND value = ?", scrubKey, token); err != nil {
		return fmt.Errorf("clear the pending cleanup: %w", err)
	}
	return nil
}
