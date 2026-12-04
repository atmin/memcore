package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/mailbox"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// maxRootKeyInput is the most bytes of standard input that join reads. A root key text has fewer than 80.
const maxRootKeyInput = 4096

// runSQLJoin connects the store to the bucket of another machine. It reads the text of the root key from standard
// input, and refuses a text whose check does not fit before any request. It checks that a folder lies apart from
// the store, takes the lock of the store, and refuses a bucket that keeps versions, and a root key that opens no
// key object. Then it writes root.key and the file of the bucket, and fetches until a fetch ends. The rows that the
// store held before stay undelivered, and the next sync delivers them. Last, it brings the folder files and the
// links up to date, and sets up Claude Code. It seeds no voice skill. Only the person runs it.
func runSQLJoin(env Env, args []string) error {
	if err := guards.Agent(); err != nil {
		return err
	}
	cfg, err := parseBucketArgs("join", args, os.Getenv)
	if err != nil {
		return err
	}
	root, err := readRootKeyInput(env.In)
	if err != nil {
		return err
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if cfg.Folder != "" {
		if err := checkApart(dir, cfg.Folder); err != nil {
			return err
		}
	}
	if err := joinBucket(env, dir, cfg, root); err != nil {
		return err
	}
	return setupMachine(env, dir, false, false)
}

// joinBucket connects the store dir to the bucket of another machine with root, under the lock of the store, and
// fetches until a fetch ends.
func joinBucket(env Env, dir string, cfg bucketConfig, root sealed.RootKey) error {
	unlock, ok, err := lockStoreFile(dir, syncLock)
	if err != nil {
		return err
	}
	if !ok {
		return errLocked
	}
	defer unlock()
	opened, err := openBucket(cfg)
	if err != nil {
		return err
	}
	b := &requests{Bucket: opened} // each request ends after requestTimeout, so a stalled answer frees the lock
	ctx := context.Background()
	if err := checkVersions(ctx, b); err != nil {
		return err
	}
	if err := checkRootKey(ctx, b, root); err != nil {
		return err
	}

	st, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := sealed.WriteRootKey(dir, root); err != nil {
		return err
	}
	if err := writeBucketFile(dir, cfg); err != nil {
		return err
	}
	// A fetch ends after a pass that finds nothing new, or after a few passes, so a bucket that other machines fill
	// at this moment may need more than one fetch. Join fetches until one ends.
	// join starts no sync, so it brings the files up to date after its last fetch, also after a fetch that stopped.
	var got, refused int
	for {
		r, err := mailbox.Fetch(ctx, st, b, root)
		got, refused = got+r.Got, refused+len(r.Refused)
		if err != nil {
			return errors.Join(fmt.Errorf("the store is connected, and the fetch stopped after %d objects; the next sync goes on: %w", got, err), syncFiles(st, dir))
		}
		if r.Ended {
			break
		}
	}
	if err := syncFiles(st, dir); err != nil {
		return fmt.Errorf("the store is connected, and fetched %d objects, but: %w", got, err)
	}
	if refused > 0 {
		fmt.Fprintf(env.Out, "join refused %d objects, which no row comes from.\n", refused)
	}
	fmt.Fprintf(env.Out, "join connected the store to the bucket, and fetched %d objects.\n", got)
	return nil
}

// readRootKeyInput reads the text of a root key from in. Its errors never repeat the text.
func readRootKeyInput(in io.Reader) (sealed.RootKey, error) {
	b, err := io.ReadAll(io.LimitReader(in, maxRootKeyInput+1))
	if err != nil {
		return sealed.RootKey{}, fmt.Errorf("read the root key from standard input: %w", err)
	}
	defer clear(b)
	if len(b) > maxRootKeyInput {
		return sealed.RootKey{}, inputErrf("standard input holds more than %d bytes, and a root key fewer than 80", maxRootKeyInput)
	}
	root, err := sealed.ParseRootKey(string(b))
	if err != nil {
		return sealed.RootKey{}, &inputError{fmt.Errorf("standard input holds no root key of memcore: %w", err)}
	}
	return root, nil
}

// checkRootKey lists keys/ in b, and refuses a root key that opens no key object of it.
func checkRootKey(ctx context.Context, b bucket.Bucket, root sealed.RootKey) error {
	objects, err := b.List(ctx, "keys/")
	if err != nil {
		return fmt.Errorf("list the key objects: %w", err)
	}
	for _, o := range objects {
		data, err := b.Get(ctx, o.Key)
		if errors.Is(err, bucket.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get the key object %s: %w", o.Key, err)
		}
		if _, err := sealed.OpenKey(root, data); err == nil {
			return nil
		}
	}
	if len(objects) == 0 {
		return errors.New("the bucket holds no key object: connect the first machine with memcore init")
	}
	return fmt.Errorf("the root key opens no key object of the bucket, of %d: check that it is the root key of this memory", len(objects))
}
