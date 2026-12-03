package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/mailbox"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// runSQLPurge removes the body of an explicit version after the person confirms. It lists every version
// that names the body before it asks, and keeps those version rows after the purge. With session:<id>, runPurgeSession
// removes a session from the archive of transcripts instead.
func runSQLPurge(env Env, args []string) error {
	if err := guards.Agent(); err != nil {
		return err
	}
	const usage = "usage: memcore purge <path>@<version> | doc:<id>@<version> | session:<id>, with " + storeSwitch + "=sqlite"
	if len(args) != 1 {
		return usageErr(usage)
	}
	a, err := parseDocArg(args[0])
	if err != nil {
		return err
	}
	if a.session != "" {
		return runPurgeSession(env, a.session)
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	if a, err = resolveArg(s, a); err != nil {
		return err
	}
	if a.version == "" {
		return usageErr(usage)
	}
	doc, err := findDoc(s, a)
	if err != nil {
		return err
	}
	v, err := findVersion(s, doc, a.version)
	if err != nil {
		return err
	}
	env.event().Paths = versionPaths(v)
	if v.Forgotten {
		return inputErrf("the version %s is forgotten and has no body to purge", v.ID)
	}
	if _, err := s.Body(v.Body); err != nil && !errors.Is(err, sqlstore.ErrNotFound) {
		return fmt.Errorf("read the body of the version %s before its purge: %w", v.ID, err)
	}
	versions, err := s.VersionsOfBody(v.Body)
	if err != nil {
		return err
	}
	var preview strings.Builder
	fmt.Fprintln(&preview, "These versions name the body:")
	for _, version := range versions {
		fmt.Fprintf(&preview, "  %s@%s (doc:%s@%s), for the reason %q\n",
			versionPath(version), version.ID, version.Doc, version.ID, version.Reason)
	}
	fmt.Fprintln(&preview, "Purge leaves copies in transcripts, backups of the store folder, and the old git repo.")
	if _, err := io.WriteString(env.Out, preview.String()); err != nil {
		return fmt.Errorf("print the versions before the purge: %w", err)
	}
	confirm := env.Confirm
	if confirm == nil {
		confirm = guards.Confirm
	}
	ok, err := confirm("Purge this body for good? [y/N] ")
	if err != nil {
		return fmt.Errorf("confirm the purge: %w", err)
	}
	if !ok {
		_, err := fmt.Fprintln(env.Out, "Nothing purged.")
		return err
	}
	// The files follow the purge, and each purge that its fetches brought, also after a request that failed.
	err = purgeBody(env, s, v.Body)
	if dir, derr := storeDir(); derr != nil {
		err = errors.Join(err, derr)
	} else if ferr := syncFiles(s, dir); ferr != nil {
		err = errors.Join(err, ferr)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(env.Out, "Purged the body %s. The version rows stay.\n", v.Body)
	return err
}

// purgeBody runs only after confirmation. With a bucket, it holds the sync lock through a fetch, the local
// purge, a second fetch that rewrites the affected objects, and a delivery. A failed fetch prevents neither
// the purge nor its delivery. Only the class of a bucket error is printed, since its text can hold a secret.
func purgeBody(env Env, s *sqlstore.Store, hash string) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	cfg, err := readBucketFile(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return s.Purge(hash, time.Now().UnixNano())
	}
	if err != nil {
		return err
	}
	unlock, ok, err := lockStoreFile(dir, syncLock)
	if err != nil {
		return err
	}
	if !ok {
		return errLocked
	}
	defer unlock()
	// An init or join may have changed the bucket before the lock was taken.
	cfg, err = readBucketFile(dir)
	if err != nil {
		return err
	}
	root, err := sealed.ReadRootKey(dir)
	if err != nil {
		return err
	}
	b, err := openBucket(cfg)
	if err != nil {
		return err
	}
	req := &requests{Bucket: b}
	ctx := context.Background()
	before, beforeErr := mailbox.Fetch(ctx, s, req, root)
	purgeErr := s.Purge(hash, time.Now().UnixNano())
	if purgeErr != nil {
		if _, err := s.Body(hash); !errors.Is(err, sqlstore.ErrPurged) {
			return purgeErr
		}
		// A fetch may have brought the same purge. A committed purge whose cleanup failed must still travel.
		if errors.Is(purgeErr, sqlstore.ErrPurged) {
			purgeErr = nil
		}
	}
	after, afterErr := mailbox.Fetch(ctx, s, req, root)
	_, deliverErr := mailbox.Deliver(ctx, s, req, root)
	const pending = "The bucket may still hold the body. The next sync goes on."
	for _, failed := range []struct {
		step string
		err  error
	}{{"first fetch", beforeErr}, {"second fetch", afterErr}, {"delivery", deliverErr}} {
		if failed.err != nil {
			return errors.Join(purgeErr, fmt.Errorf("the body is purged locally; the %s failed with the class %s. %s",
				failed.step, classOf(failed.err), pending))
		}
	}
	if !before.Ended || !after.Ended || len(before.Refused)+len(after.Refused) > 0 {
		if _, err := fmt.Fprintln(env.Err, "A fetch did not end or refused an object. "+pending); err != nil {
			return errors.Join(purgeErr, fmt.Errorf("print the pending work of the purge: %w", err))
		}
	}
	return purgeErr
}
