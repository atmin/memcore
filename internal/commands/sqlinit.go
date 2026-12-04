package commands

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/mailbox"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// The variables that hold the keys of an S3 bucket for init and join.
const (
	accessKeyVar = "AWS_ACCESS_KEY_ID"
	secretKeyVar = "AWS_SECRET_ACCESS_KEY"
)

// bucketArgs is the usage of the arguments of init and join.
const bucketArgs = "<folder> | <https://endpoint/bucket[/prefix]> [--region <region>] [--path-style]"

// parseBucketArgs reads the arguments of the command name, init or join: an absolute path names a folder, and a
// text that starts with https:// or http:// names an S3 bucket as <endpoint>/<bucket>[/<prefix>], with the flags
// --region and --path-style. The keys of an S3 bucket come from getenv. Its errors repeat no argument, since a URL
// can hold a password.
func parseBucketArgs(name string, args []string, getenv func(string) string) (bucketConfig, error) {
	usage := usageErr(fmt.Sprintf("usage: memcore %s %s, with %s=sqlite", name, bucketArgs, storeSwitch))
	var target, region string
	var regionSet, pathStyle bool
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--region":
			if i+1 == len(args) {
				return bucketConfig{}, usage
			}
			i++
			region, regionSet = args[i], true
		case a == "--path-style":
			pathStyle = true
		case strings.HasPrefix(a, "-") || target != "":
			return bucketConfig{}, usage
		default:
			target = a
		}
	}
	if target == "" {
		return bucketConfig{}, usage
	}
	if !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "http://") {
		if !filepath.IsAbs(target) {
			return bucketConfig{}, inputErrf("the bucket is no absolute path of a folder and no URL of an S3 bucket")
		}
		if regionSet || pathStyle {
			return bucketConfig{}, inputErrf("a folder takes no --region and no --path-style")
		}
		return bucketConfig{Folder: filepath.Clean(target)}, nil
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return bucketConfig{}, inputErrf("the URL of the bucket is not of the form <endpoint>/<bucket>[/<prefix>], with an endpoint such as https://<host>")
	}
	bucketName, prefix, _ := strings.Cut(strings.Trim(u.Path, "/"), "/")
	if bucketName == "" {
		return bucketConfig{}, inputErrf("the URL names no bucket: write it as <endpoint>/<bucket>[/<prefix>]")
	}
	if prefix != "" {
		prefix += "/"
	}
	if region == "" {
		return bucketConfig{}, inputErrf("an S3 bucket needs --region <region>")
	}
	c := bucketConfig{
		Endpoint:  u.Scheme + "://" + u.Host,
		Region:    region,
		Bucket:    bucketName,
		Prefix:    prefix,
		AccessKey: getenv(accessKeyVar),
		SecretKey: getenv(secretKeyVar),
		PathStyle: pathStyle,
	}
	for _, v := range []struct{ name, value string }{{accessKeyVar, c.AccessKey}, {secretKeyVar, c.SecretKey}} {
		if v.value == "" {
			return bucketConfig{}, inputErrf("an S3 bucket needs its keys in %s and %s: %s is empty", accessKeyVar, secretKeyVar, v.name)
		}
	}
	// The bucket checks the form of the endpoint, the name and the prefix, and sends no request.
	if _, err := openBucket(c); err != nil {
		return bucketConfig{}, &inputError{err}
	}
	return c, nil
}

// resolvePath returns path with every symbolic link resolved, also when its end does not exist yet: it resolves
// the longest part that exists, and keeps the rest. It refuses a path through a symbolic link to a missing path: the
// rest of such a path would land where the link points, not where the kept text says.
func resolvePath(path string) (string, error) {
	path = filepath.Clean(path)
	var rest []string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("resolve %s: %w", path, err)
		}
		if _, lerr := os.Lstat(path); lerr == nil {
			return "", fmt.Errorf("resolve %s: a symbolic link in it points to a missing path", path)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", fmt.Errorf("resolve %s: %w", path, err)
		}
		rest = append([]string{filepath.Base(path)}, rest...)
		path = parent
	}
}

// checkApart refuses a bucket folder that is the folder of the store dir, lies inside it or holds it, also through
// a symbolic link. A list of the bucket skips files such as root.key, so the check of an empty bucket does not
// catch this.
func checkApart(dir, folder string) error {
	d, err := resolvePath(dir)
	if err != nil {
		return err
	}
	f, err := resolvePath(folder)
	if err != nil {
		return err
	}
	inside, err := within(d, f)
	if err != nil {
		return err
	}
	around, err := within(f, d)
	if err != nil {
		return err
	}
	if inside || around {
		return inputErrf("the folder %s overlaps the folder of the store %s: a bucket folder must lie apart from the store", folder, dir)
	}
	return nil
}

// errLocked is the error of init and join while another sync, init or join holds the lock of the store.
var errLocked = errors.New("another sync, init or join runs on this store: run the command again when it ends")

// connectBucket connects the store dir to an empty bucket. It takes the lock of the store, and refuses a bucket that
// keeps versions or holds any object. On a store with no root key, it creates a root key with the floor 1 and a
// data key with the number 1. On a store with a root key, it refills: it keeps the root key, and creates a data key
// with the number after the highest that the store saw. It puts the key object, and lists keys/ again to find a key
// object of another init. Before the key, it seeds the voice skill in a store with no version. Then it writes
// root.key and the file of the bucket, prints a new root key once, marks every row, and delivers. The caller checks that a folder lies apart from the store.
func connectBucket(env Env, dir string, cfg bucketConfig) error {
	unlock, ok, err := lockStoreFile(dir, syncLock)
	if err != nil {
		return err
	}
	if !ok {
		return errLocked
	}
	defer unlock()
	if cfg.Folder != "" {
		if err := os.MkdirAll(cfg.Folder, 0o700); err != nil {
			return fmt.Errorf("create the bucket folder: %w", err)
		}
	}
	opened, err := openBucket(cfg)
	if err != nil {
		return err
	}
	b := &requests{Bucket: opened} // each request ends after requestTimeout, so a stalled answer frees the lock
	ctx := context.Background()
	if err := checkVersions(ctx, b); err != nil {
		return err
	}
	objects, err := b.List(ctx, "")
	if err != nil {
		return fmt.Errorf("list the bucket: %w", err)
	}
	if len(objects) > 0 {
		return fmt.Errorf("the bucket holds %d objects: empty it, and run memcore init again; on another machine of this memory, run memcore join", len(objects))
	}

	st, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	// The voice skill of a new store comes before the marks of the rows, so it reaches the bucket.
	if err := seedVoice(st, dir); err != nil {
		return err
	}
	root, err := sealed.ReadRootKey(dir)
	fresh := errors.Is(err, fs.ErrNotExist)
	switch {
	case fresh:
		if root, err = sealed.NewRootKey(1); err != nil {
			return err
		}
	case err != nil:
		return err
	}
	number := uint32(1)
	if !fresh {
		seen, err := st.SeenKeyNumber()
		if err != nil {
			return err
		}
		if seen == math.MaxUint32 {
			return fmt.Errorf("the store saw the last key number %d, so init has no number for a new data key", seen)
		}
		number = max(seen+1, root.Floor)
	}
	k, err := sealed.NewDataKey(number)
	if err != nil {
		return err
	}
	object, err := sealed.SealKey(root, k)
	if err != nil {
		return err
	}
	key := "keys/" + sealed.Name(object)
	if err := b.Put(ctx, key, object); err != nil {
		return fmt.Errorf("put the key object: %w", err)
	}
	if err := checkKeyObjects(ctx, b, root, key); err != nil {
		return err
	}
	if fresh {
		if err := sealed.WriteRootKey(dir, root); err != nil {
			return err
		}
	}
	if err := writeBucketFile(dir, cfg); err != nil {
		return err
	}
	if err := st.SawKeyNumber(number); err != nil {
		return err
	}
	if fresh {
		fmt.Fprintf(env.Out, "memcore created the root key of this memory, and shows it only now. Keep it where you keep your passwords: memcore join asks for it on another machine.\n\n%s\n\n", root.Text())
	} else {
		fmt.Fprintf(env.Out, "The store keeps its root key, and fills the empty bucket with the data key of the number %d.\n", number)
	}
	if err := st.MarkAll(); err != nil {
		return err
	}
	r, err := mailbox.Deliver(ctx, st, b, root)
	if err != nil {
		return fmt.Errorf("the store is connected, and the delivery stopped after %d objects; the next sync delivers the rest: %w", r.Put, err)
	}
	fmt.Fprintf(env.Out, "init connected the store to the bucket, and delivered %d objects.\n", r.Put)
	return nil
}

// checkVersions refuses a bucket that keeps the old bytes of a replaced or deleted object, because a purge must
// remove them.
func checkVersions(ctx context.Context, b bucket.Bucket) error {
	keeps, err := b.KeepsVersions(ctx)
	if err != nil {
		return fmt.Errorf("read the versioning state of the bucket: %w", err)
	}
	if keeps {
		return errors.New("the bucket keeps old versions of its objects, so a purge cannot remove a body: turn its versioning off, or use another bucket")
	}
	return nil
}

// checkKeyObjects lists keys/ in b after the put of the key object ours, and refuses a key object that root does
// not open: another init put it at the same moment. The error names both objects.
func checkKeyObjects(ctx context.Context, b bucket.Bucket, root sealed.RootKey, ours string) error {
	objects, err := b.List(ctx, "keys/")
	if err != nil {
		return fmt.Errorf("list the key objects: %w", err)
	}
	var foreign []string
	for _, o := range objects {
		data, err := b.Get(ctx, o.Key)
		if errors.Is(err, bucket.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get the key object %s: %w", o.Key, err)
		}
		if _, err := sealed.OpenKey(root, data); err != nil {
			foreign = append(foreign, o.Key)
		}
	}
	if len(foreign) > 0 {
		return fmt.Errorf("the bucket holds the key object %s of another root key next to the key object %s: another init ran at the same moment. Empty the bucket, and run memcore init once", strings.Join(foreign, ", "), ours)
	}
	return nil
}
