package commands

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/guards"
)

// errPassRuns is the error of a removal while another process holds archive.lock.
var errPassRuns = errors.New("an archive pass runs on this store, and nothing is removed: run the command again when it ends")

// errReflectRuns is the error of a removal while another process holds reflect.lock.
var errReflectRuns = errors.New("a reflect pass runs on this store, and nothing is removed: run the command again when it ends")

// runPurgeSession removes the session of id from the archive for good, after the person confirms: the family of
// the transcripts that id selects, as show session:<id> selects them. Their keys must have one root, or it prints
// the keys and fails. It lists each transcript of the family, and names what it does not reach. After a yes it
// takes archive.lock with one try, removes the family, and releases the lock, with no request. With a file of the
// bucket, it then runs what a sync runs after its row sync, once: the archive pass, and then the transcript work,
// which deletes the objects of the family and puts the removal object. A held lock, a failed request, a cleanup of
// the files that fails twice, or an object that the fetch refused leaves the family removed here, and the command
// says that the bucket may still hold it.
//
// Before the removal it takes reflect.lock with one try, and holds it to the end. Right after the removal, and again
// on each return after it, it drops the records of reflect of each removed session. A drop that fails stops nothing,
// and the error of the last drop joins the result.
//
// The event of the command holds no path. The id, the root and each key are input, so no error in the use log quotes
// them.
func runPurgeSession(env Env, id string) (err error) {
	e := env.event()
	e.input(id)
	dir, err := storeDir()
	if err != nil {
		return err
	}
	// The command reads only an archive that a sync made, and creates none.
	if _, err := os.Stat(filepath.Join(dir, archive.File)); errors.Is(err, fs.ErrNotExist) {
		return inputErrf("%s%s names no transcript: the archive of transcripts is empty", sessionPrefix, id)
	} else if err != nil {
		return fmt.Errorf("find the archive of transcripts: %w", err)
	}
	a, err := archive.Open(dir)
	if err != nil {
		return err
	}
	defer func() {
		if a != nil {
			a.Close()
		}
	}()
	ts, err := a.Transcripts(id)
	if err != nil {
		return err
	}
	if len(ts) == 0 {
		return inputErrf("%s%s names no transcript: session:<id> takes the key of a transcript, or a prefix of its session", sessionPrefix, id)
	}
	roots := map[string]bool{}
	for _, t := range ts {
		e.input(t.Key)
		roots[archive.Root(t.Key)] = true
	}
	if len(roots) > 1 {
		var w strings.Builder
		for _, t := range ts {
			fmt.Fprintf(&w, "%s%s\n", sessionPrefix, t.Key)
		}
		if _, err := io.WriteString(env.Out, w.String()); err != nil {
			return fmt.Errorf("print the keys of the transcripts: %w", err)
		}
		return inputErrf("%s%s fits the transcripts of %d sessions: purge one session by the key of a transcript, as printed above", sessionPrefix, id, len(roots))
	}
	root := archive.Root(ts[0].Key)
	e.input(root)
	family, err := a.Family(root)
	if err != nil {
		return err
	}
	var preview strings.Builder
	fmt.Fprintln(&preview, "These transcripts of the session go, here and in the bucket:")
	for _, t := range family {
		e.input(t.Key)
		fmt.Fprintf(&preview, "  %s%s, %d lines, in %s\n", sessionPrefix, t.Key, t.Lines, t.Dir)
	}
	fmt.Fprintln(&preview, "The removal leaves the session file of the agent, backups of the store folder, and the old git repo.")
	if _, err := io.WriteString(env.Out, preview.String()); err != nil {
		return fmt.Errorf("print the transcripts before the removal: %w", err)
	}
	confirm := env.Confirm
	if confirm == nil {
		confirm = guards.Confirm
	}
	ok, err := confirm("Remove this session for good? [y/N] ")
	if err != nil {
		return fmt.Errorf("confirm the removal: %w", err)
	}
	if !ok {
		_, err := fmt.Fprintln(env.Out, "Nothing removed.")
		return err
	}
	// A running reflect pass may append a record of the session, so the purge refuses to run beside one.
	unlockReflect, held, err := lockStoreFile(dir, reflectLock)
	if err != nil {
		return err
	}
	if !held {
		return errReflectRuns
	}
	defer unlockReflect()
	unlock, held, err := lockStoreFile(dir, archiveLock)
	if err != nil {
		return err
	}
	if !held {
		return errPassRuns
	}
	n, removeErr := a.Remove(root, time.Now().UnixNano())
	unlock()
	if removeErr != nil && !errors.Is(removeErr, archive.ErrCleanup) {
		return removeErr
	}
	// The pass and the transcript work open the archive themselves.
	a.Close()
	a = nil
	// The first drop runs before any request. The last one also drops the records of a removal that the bucket
	// work fetched.
	_ = dropRemovedRecords(dir) // the last drop reports its error
	defer func() {
		if derr := dropRemovedRecords(dir); derr != nil {
			err = errors.Join(err, fmt.Errorf("the session is removed, but reflect.jsonl still holds its records: %w. The next sync drops them", derr))
		}
	}()
	if _, err := fmt.Fprintf(env.Out, "Removed the session here: %d transcripts.\n", n); err != nil {
		return fmt.Errorf("print the removal: %w", err)
	}
	if _, err := os.Stat(filepath.Join(dir, bucketFile)); errors.Is(err, fs.ErrNotExist) {
		return removeErr
	}
	// The pass runs the cleanup again, and a cleanup that fails again stops the work before any request.
	r, stop := archiveSync(env, dir, nil)
	if stop != nil {
		return errors.Join(removeErr, fmt.Errorf("the session is removed here, but the bucket work stopped at %s with the class %s: the bucket may still hold the session. The next sync goes on",
			stop.step, stop.class))
	}
	if len(r.Refused) > 0 {
		return fmt.Errorf("the session is removed here, and the bucket holds the removal, but the fetch refused %d objects: the bucket may still hold the session. The next sync tries them again",
			len(r.Refused))
	}
	if _, err := fmt.Fprintln(env.Out, "The bucket holds the removal, and no transcript of the session that this machine knew."); err != nil {
		return fmt.Errorf("print the removal: %w", err)
	}
	return nil
}
