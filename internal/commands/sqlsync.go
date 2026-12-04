package commands

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/mailbox"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// The files of the sync in the folder of the store.
const (
	syncLock  = "sync.lock"  // the lock of a sync, of init and of join
	syncEnded = "sync.ended" // the time of the end of the last sync
	syncLog   = "sync.log"   // one line for each sync
)

// lockStoreFile takes an exclusive flock on the file name in the folder of the store dir, as store.TryLockFile does
// in a memory repo. It tries once, and returns false at once when another process holds the lock.
func lockStoreFile(dir, name string) (func(), bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create the store folder: %w", err)
	}
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("open the lock %s: %w", path, err)
	}
	fd := int(f.Fd())
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("take the lock %s: %w", path, err)
	}
	return func() {
		syscall.Flock(fd, syscall.LOCK_UN)
		f.Close()
	}, true, nil
}

// archiveLock is the lock of the archive pass, in the folder of the store.
const archiveLock = "archive.lock"

// runSQLSync runs one sync of the store with its bucket, under the lock sync.lock: a fetch, a delivery, and a
// compaction when the fetch ended. It ends at once, with no request, when another sync, init or join holds the lock.
// A failed request ends the run, and the next sync is the retry. Then it brings the folder files and the links up to
// date, also after a run that stopped. It appends one line to sync.log. A store with no file of the bucket skips the
// bucket work, and logs no line for it.
//
// After it releases sync.lock, archiveSync runs one archive pass under the lock archive.lock, and then the transcript
// work under both locks. Neither changes the result of the sync. Last, it writes the time of its end into
// sync.ended. No command lists it: each command of the store starts it in the background.
func runSQLSync(env Env, args []string) error {
	if len(args) != 0 {
		return usageErr("usage: memcore sync, with " + storeSwitch + "=sqlite")
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	unlock, ok, err := lockStoreFile(dir, syncLock)
	if err != nil {
		return err
	}
	if !ok {
		return nil // another sync runs
	}
	rows, err := syncBucket(env, dir)
	unlock()
	archiveSync(env, dir, rows)
	syncDrop(env, dir)
	// The end of the sync is the end of the transcript work, so a long upload holds back the next sync.
	if merr := markSyncEnded(dir); merr != nil {
		fmt.Fprintf(env.Err, "warning: %v\n", merr)
	}
	return err
}

// syncDrop drops the records of reflect of each removed session, also on a store with no bucket. It takes
// reflect.lock with one try, and skips the drop while a pass holds it. A drop that fails prints a warning, and the
// next sync tries again.
func syncDrop(env Env, dir string) {
	unlock, ok, err := lockStoreFile(dir, reflectLock)
	if err == nil && ok {
		err = dropRemovedRecords(dir)
		unlock()
	}
	if err != nil {
		fmt.Fprintf(env.Err, "warning: drop the records of the removed sessions: %v. The next sync tries again\n", err)
	}
}

// transcriptRest is how long each source file of a transcript must stay unchanged before a sync puts the transcript.
// Tests lower it.
var transcriptRest = 10 * time.Minute

// syncHook runs at a point of archiveSync when a test sets it: "pass" while the pass holds archive.lock, and
// "transcripts" before the transcript work takes its locks.
var syncHook func(point string)

// classHeld is the class of a stop at a lock that another process holds.
const classHeld = "held"

// classCleanup is the class of a stop of the step pass whose cleanup of the files of a removal failed.
const classCleanup = "cleanup"

// archiveSync runs what a sync runs after its row sync, for the store in dir. rows is the stop of the row sync of
// the run, or nil.
//
// First it runs one archive pass under the lock archive.lock, alone, and appends its line to sync.log: the counts of
// the pass, or the class of the error that stopped it. A pass that another process holds ends at once, and logs
// nothing. Then, with a file of the bucket, it runs the transcript work, and appends its line to sync.log. The
// transcript work runs only after a row sync that did not stop, and after a pass of this run that read every source
// file, apart from a broken compressed file of Codex. It takes sync.lock and then archive.lock, each with one try,
// so every request under keys/, session/ and removed/ holds both. It fetches the transcripts, and then delivers each that
// rests. A failed request stops it, and the next sync goes on. It returns the report of the transcript work, and its
// stop, or nil when the work ended or the store has no file of the bucket. purge session:<id> calls it too.
func archiveSync(env Env, dir string, rows *syncStop) (mailbox.TranscriptReport, *syncStop) {
	// The pass stores the state of each source file as it reads it, so a transcript rests when its files rested
	// already at the start of the pass, however long the pass and the fetch take.
	before := time.Now().Add(-transcriptRest).UnixNano()
	pass := archivePassOnce(env, dir)
	if _, err := os.Stat(filepath.Join(dir, bucketFile)); errors.Is(err, fs.ErrNotExist) {
		return mailbox.TranscriptReport{}, nil
	}
	r, stop := transcriptWork(dir, rows, pass, before)
	if err := appendSyncLog(dir, transcriptLogLine(time.Now(), r, stop)); err != nil {
		fmt.Fprintf(env.Err, "warning: %v\n", err)
	}
	return r, stop
}

// archivePassOnce runs one archive pass for the store in dir under the lock archive.lock. After a pass that read
// every source file, it runs the cleanup of the files of each removal that waits for it. It appends its line to
// sync.log, and releases the lock. A failed cleanup ends the line with "; cleanup failed", and the next sync tries it
// again. It returns nil after a pass that read every source file and a cleanup that ended. Else it returns the stop of
// the step pass: the class of the error of the pass, cleanup, or held when another process holds the lock. So no
// request runs while the files may hold a line of a removed family.
func archivePassOnce(env Env, dir string) *syncStop {
	unlock, ok, err := lockStoreFile(dir, archiveLock)
	if err == nil && !ok {
		return &syncStop{"pass", classHeld} // another pass runs
	}
	var r archiveReport
	var cleanErr error
	if err == nil {
		if syncHook != nil {
			syncHook("pass")
		}
		r, err = archiveStore(dir)
		if readEvery(err) {
			cleanErr = scrubStore(dir)
		}
		unlock()
	}
	line := fmt.Sprintf("%s archive transcripts=%d lines=%d", time.Now().UTC().Format(time.RFC3339), r.transcripts, r.lines)
	class := ""
	if err != nil {
		class = "open"
		var ae *archiveError
		if errors.As(err, &ae) {
			class = ae.class
		}
		line = fmt.Sprintf("%s archive stopped %s", time.Now().UTC().Format(time.RFC3339), class)
	}
	if cleanErr != nil {
		line += "; cleanup failed"
	}
	if err := appendSyncLog(dir, line); err != nil {
		fmt.Fprintf(env.Err, "warning: %v\n", err)
	}
	if !readEvery(err) {
		return &syncStop{"pass", class}
	}
	if cleanErr != nil {
		return &syncStop{"pass", classCleanup}
	}
	return nil
}

// transcriptWork runs the transcript work of a sync of the store in dir: a fetch, and then a delivery of each
// transcript whose source files all have a time of at most before. rows and pass are the stops of the row sync and of
// the pass of the run, and either one stops the work before any request. It returns the report of the steps that it ran, and the stop of the step that
// failed: lock, keys, fetch or deliver.
func transcriptWork(dir string, rows, pass *syncStop, before int64) (mailbox.TranscriptReport, *syncStop) {
	var r mailbox.TranscriptReport
	if rows != nil {
		return r, &syncStop{"rows", rows.class}
	}
	if pass != nil {
		return r, pass
	}
	if syncHook != nil {
		syncHook("transcripts")
	}
	// One lock order: sync.lock first, and then archive.lock.
	for _, name := range []string{syncLock, archiveLock} {
		unlock, ok, err := lockStoreFile(dir, name)
		if err != nil {
			return r, &syncStop{"lock", classOf(err)}
		}
		if !ok {
			return r, &syncStop{"lock", classHeld}
		}
		defer unlock()
	}
	// The file of the bucket and the root key are read under the locks: a join between the pass and now may change
	// them.
	cfg, err := readBucketFile(dir)
	if err != nil {
		return r, stopOf("keys", err, nil)
	}
	root, err := sealed.ReadRootKey(dir)
	if err != nil {
		return r, stopOf("keys", err, nil)
	}
	b, err := openBucket(cfg)
	if err != nil {
		return r, stopOf("keys", err, nil)
	}
	req := &requests{Bucket: b}
	st, err := sqlstore.Open(dir)
	if err != nil {
		return r, stopOf("fetch", err, req)
	}
	defer st.Close()
	a, err := archive.Open(dir)
	if err != nil {
		return r, stopOf("fetch", err, req)
	}
	defer a.Close()
	ctx := context.Background()
	fetched, err := mailbox.FetchTranscripts(ctx, a, st, req, root)
	addTranscriptReport(&r, fetched)
	if err != nil {
		return r, stopOf("fetch", err, req)
	}
	delivered, err := mailbox.DeliverTranscripts(ctx, a, st, req, root, before)
	addTranscriptReport(&r, delivered)
	if err != nil {
		return r, stopOf("deliver", err, req)
	}
	return r, nil
}

// addTranscriptReport adds the counts and the refused objects of r to total.
func addTranscriptReport(total *mailbox.TranscriptReport, r mailbox.TranscriptReport) {
	total.Got += r.Got
	total.Put += r.Put
	total.Deleted += r.Deleted
	total.Removals += r.Removals
	total.Large += r.Large
	total.Refused = append(total.Refused, r.Refused...)
}

// transcriptLogLine returns the line of sync.log for the transcript work of one sync at now: the counts of r, each
// refused object with its class, and the stop. It holds no key of a transcript, and no text of an error.
func transcriptLogLine(now time.Time, r mailbox.TranscriptReport, stop *syncStop) string {
	var w strings.Builder
	fmt.Fprintf(&w, "%s transcripts got=%d put=%d deleted=%d removals=%d large=%d refused=%d",
		now.UTC().Format(time.RFC3339), r.Got, r.Put, r.Deleted, r.Removals, r.Large, len(r.Refused))
	for _, o := range r.Refused {
		fmt.Fprintf(&w, "; refused %s %s", o.Key, o.Class)
	}
	if stop != nil {
		fmt.Fprintf(&w, "; stopped %s %s", stop.step, stop.class)
	}
	return w.String()
}

// scrubStore opens the archive of the store in dir, and ends the cleanup of the files of each removal that waits for
// it.
func scrubStore(dir string) error {
	a, err := archive.Open(dir)
	if err != nil {
		return err
	}
	defer a.Close()
	return a.Scrub()
}

// archiveStore opens the archive of the store in dir, and runs one archive pass over the source files of this
// machine: the projects of Claude Code, and the sessions of Codex.
func archiveStore(dir string) (archiveReport, error) {
	claude, codex, err := transcriptSources()
	if err != nil {
		return archiveReport{}, &archiveError{"read", err}
	}
	a, err := archive.Open(dir)
	if err != nil {
		return archiveReport{}, &archiveError{"open", err}
	}
	defer a.Close()
	return archivePass(a, claude, codex)
}

// transcriptSources returns the folder of the projects of Claude Code and the folder of Codex, each empty when the
// machine holds no transcript of that agent. A folder that is missing holds none, and a folder that fails to read is
// an error.
func transcriptSources() (claude, codex string, err error) {
	dir, err := claudeDir()
	if err != nil {
		return "", "", err
	}
	if ok, err := sourceFolder(filepath.Join(dir, "projects")); err != nil {
		return "", "", err
	} else if ok {
		claude = filepath.Join(dir, "projects")
	}
	if codex, err = codexDir(); err != nil {
		return "", "", err
	}
	held := false
	for _, name := range []string{"sessions", "archived_sessions"} {
		ok, err := sourceFolder(filepath.Join(codex, name))
		if err != nil {
			return "", "", err
		}
		held = held || ok
	}
	if !held {
		codex = ""
	}
	return claude, codex, nil
}

// sourceFolder reports whether a folder exists at p. A missing path is no folder, and any other error of the read is an
// error.
func sourceFolder(p string) (bool, error) {
	info, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the folder of transcripts: %w", err)
	}
	return info.IsDir(), nil
}

// syncBucket runs the bucket work of one sync of the store in dir. Without a file of the bucket, it only brings the
// folder files up to date. It returns the stop of the row sync, or nil, with its error.
func syncBucket(env Env, dir string) (*syncStop, error) {
	cfg, err := readBucketFile(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := syncStoreFiles(dir); err != nil {
			if lerr := appendSyncLog(dir, time.Now().UTC().Format(time.RFC3339)+" failed files"); lerr != nil {
				return nil, lerr
			}
			return nil, fmt.Errorf("the folder files failed: sync.log in %s holds the class files", dir)
		}
		return nil, nil
	}
	r, stop := syncOnce(context.Background(), dir, cfg, err)
	filesErr := syncStoreFiles(dir) // also after a stop, so each run of sync brings the files up to date
	if lerr := appendSyncLog(dir, syncLine(time.Now(), r, stop, filesErr)); lerr != nil {
		return stop, lerr
	}
	if stop != nil {
		return stop, fmt.Errorf("the sync stopped at %s with the class %s: sync.log in %s holds its counts", stop.step, stop.class, dir)
	}
	if filesErr != nil {
		return nil, fmt.Errorf("the sync ended, and the folder files failed: sync.log in %s holds the class files", dir)
	}
	return nil, nil
}

// syncStoreFiles brings the folder files and the links of the store in dir up to date, at the end of each run of
// sync, also after a run that stopped.
func syncStoreFiles(dir string) error {
	st, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	return syncFiles(st, dir)
}

// syncStop is the step and the class of the error that stopped a sync. The full text of the error goes nowhere,
// because the errors of a fetch can quote the value of a field.
type syncStop struct {
	step  string // keys, fetch, deliver or compact; for the transcript work also rows, pass and lock
	class string // not found, no root key, hidden key, request or store; for a pass its class or cleanup; held for a lock
}

// syncOnce runs one sync of the store in dir with the bucket of cfg, or stops at cfgErr, the error of the read of
// cfg. It returns the report of the steps that it ran, and the stop of the step that failed. After a fetch that
// ended, the refused objects of the run replace those of the store.
func syncOnce(ctx context.Context, dir string, cfg bucketConfig, cfgErr error) (total mailbox.Report, stop *syncStop) {
	if cfgErr != nil {
		return total, stopOf("keys", cfgErr, nil)
	}
	root, err := sealed.ReadRootKey(dir)
	if err != nil {
		return total, stopOf("keys", err, nil)
	}
	b, err := openBucket(cfg)
	if err != nil {
		return total, stopOf("keys", err, nil)
	}
	req := &requests{Bucket: b}
	st, err := sqlstore.Open(dir)
	if err != nil {
		return total, stopOf("fetch", err, req)
	}
	defer st.Close()

	fetched, err := mailbox.Fetch(ctx, st, req, root)
	addReport(&total, fetched)
	total.Ended = fetched.Ended
	if err != nil {
		return total, stopOf("fetch", err, req)
	}
	if fetched.Ended {
		// A fetch that ended read every object, so the refused objects of the whole run replace the list that review
		// prints, also those of a compaction, and also after a later step failed.
		defer func() {
			if err := st.SetRefused(refusedObjects(total.Refused, time.Now())); err != nil && stop == nil {
				stop = &syncStop{"fetch", classOf(err)}
			}
		}()
	}
	delivered, err := mailbox.Deliver(ctx, st, req, root)
	addReport(&total, delivered)
	if err != nil {
		return total, stopOf("deliver", err, req)
	}
	if fetched.Ended {
		compacted, err := mailbox.Compact(ctx, st, req, root)
		addReport(&total, compacted)
		if err != nil {
			return total, stopOf("compact", err, req)
		}
	}
	return total, nil
}

// refusedObjects returns the rows of the table refused for the refused objects rs of a sync at now. A row holds no
// text of the reason, as the line of sync.log does.
func refusedObjects(rs []mailbox.Refused, now time.Time) []sqlstore.RefusedObject {
	var out []sqlstore.RefusedObject
	for _, r := range rs {
		out = append(out, sqlstore.RefusedObject{Key: r.Key, Class: r.Class, Time: now.UnixNano()})
	}
	return out
}

// addReport adds the counts and the refused objects of r to total.
func addReport(total *mailbox.Report, r mailbox.Report) {
	total.Put += r.Put
	total.Got += r.Got
	total.Passes += r.Passes
	total.Refused = append(total.Refused, r.Refused...)
	total.Bundles += r.Bundles
	total.Deleted += r.Deleted
}

// stopOf returns the stop of err in step. The step is keys for an error of the key objects: a root key that opens
// none, and a failed request of keys/ in req, which may be nil.
func stopOf(step string, err error, req *requests) *syncStop {
	if errors.Is(err, mailbox.ErrNoRootKey) || req != nil && strings.HasPrefix(req.failed, "keys/") {
		step = "keys"
	}
	return &syncStop{step, classOf(err)}
}

// classOf returns the class of an error that stops a sync.
func classOf(err error) string {
	var re *requestError
	switch {
	case errors.Is(err, mailbox.ErrNoRootKey):
		return "no root key"
	case errors.Is(err, sealed.ErrHiddenKey):
		return "hidden key"
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, bucket.ErrNotFound):
		return "not found"
	case errors.As(err, &re):
		return "request"
	}
	return "store"
}

// requestError is an error of a request of the bucket.
type requestError struct{ err error }

func (e *requestError) Error() string { return e.err.Error() }
func (e *requestError) Unwrap() error { return e.err }

// requestTimeout is the most time that one request of a sync may take. A request that takes longer fails, so a
// stalled answer cannot hold the lock of the store. Tests lower it.
var requestTimeout = 10 * time.Minute

// requests is a bucket that gives each request requestTimeout, marks each error of a request as a requestError, and
// remembers the key or the prefix of the first failed request. A get of a missing key is an answer, and no failure.
type requests struct {
	bucket.Bucket
	failed string
}

// fail remembers key as the first failed request, and marks err.
func (r *requests) fail(key string, err error) error {
	if r.failed == "" {
		r.failed = key
	}
	return &requestError{err}
}

func (r *requests) Put(ctx context.Context, key string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	if err := r.Bucket.Put(ctx, key, body); err != nil {
		return r.fail(key, err)
	}
	return nil
}

func (r *requests) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	b, err := r.Bucket.Get(ctx, key)
	if err != nil && !errors.Is(err, bucket.ErrNotFound) {
		return nil, r.fail(key, err)
	}
	return b, err
}

func (r *requests) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	objects, err := r.Bucket.List(ctx, prefix)
	if err != nil {
		return nil, r.fail(prefix, err)
	}
	return objects, nil
}

func (r *requests) Delete(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	if err := r.Bucket.Delete(ctx, key); err != nil {
		return r.fail(key, err)
	}
	return nil
}

func (r *requests) KeepsVersions(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	keeps, err := r.Bucket.KeepsVersions(ctx)
	if err != nil {
		return false, r.fail("", err)
	}
	return keeps, nil
}

// syncLine returns the line of sync.log for one sync at now: the counts of r, each refused object with its class,
// the stop, and the class files when filesErr is a failure of the folder files. It holds no text of an error, and no
// value of a field.
func syncLine(now time.Time, r mailbox.Report, stop *syncStop, filesErr error) string {
	var w strings.Builder
	fmt.Fprintf(&w, "%s got=%d passes=%d ended=%t put=%d bundles=%d deleted=%d refused=%d",
		now.UTC().Format(time.RFC3339), r.Got, r.Passes, r.Ended, r.Put, r.Bundles, r.Deleted, len(r.Refused))
	for _, o := range r.Refused {
		fmt.Fprintf(&w, "; refused %s %s", o.Key, o.Class)
	}
	if stop != nil {
		fmt.Fprintf(&w, "; stopped %s %s", stop.step, stop.class)
	}
	if filesErr != nil {
		w.WriteString("; failed files")
	}
	return w.String()
}

// appendSyncLog appends line to sync.log in dir, with the mode 0600.
func appendSyncLog(dir, line string) error {
	f, err := os.OpenFile(filepath.Join(dir, syncLog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open the log of the sync: %w", err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		f.Close()
		return fmt.Errorf("write the log of the sync: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write the log of the sync: %w", err)
	}
	return nil
}

// markSyncEnded writes the time of now into sync.ended in dir, and sets the time of the file to now.
func markSyncEnded(dir string) error {
	now := time.Now()
	mark := filepath.Join(dir, syncEnded)
	if err := os.WriteFile(mark, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return fmt.Errorf("mark the end of the sync: %w", err)
	}
	if err := os.Chtimes(mark, now, now); err != nil {
		return fmt.Errorf("mark the end of the sync: %w", err)
	}
	return nil
}
