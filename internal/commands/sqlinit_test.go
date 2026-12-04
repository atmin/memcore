package commands

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
)

// newFolderPath returns the path of a folder that does not exist yet, for a bucket.
func newFolderPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "bucket")
}

// runStoreInit runs init with args on the store in dir, and returns what it printed and its error. A memcore is on
// PATH, and the person answers yes, for a home with a folder of Claude Code.
func runStoreInit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("MEMCORE_HOME", dir)
	fakeMemcore(t)
	return runWith(t, yes(t.TempDir()), append([]string{"init"}, args...)...)
}

// initT runs init with args on the store in dir, fails the test on an error, and returns what it printed.
func initT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runStoreInit(t, dir, args...)
	if err != nil {
		t.Fatalf("init %v: %v\n%s", args, err, out)
	}
	return out
}

// storeEntries returns the names in the folder of the store dir, sorted, or none when the folder is missing. It
// leaves out the use log of the store, which each command appends to.
func storeEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.Name() != storeLogFile {
			out = append(out, e.Name())
		}
	}
	return out
}

// bucketKeys returns every key of the bucket folder dir.
func bucketKeys(t *testing.T, dir string) []string {
	t.Helper()
	b, err := bucket.NewFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	return listKeys(t, b, "")
}

// wantNothingWritten checks that the store dir holds at most sync.lock, besides the names of before, and that
// the bucket folder holds the keys of keys.
func wantNothingWritten(t *testing.T, dir string, before []string, folder string, keys []string) {
	t.Helper()
	got := slices.DeleteFunc(storeEntries(t, dir), func(name string) bool { return name == "sync.lock" || slices.Contains(before, name) })
	if len(got) != 0 {
		t.Errorf("the refusal wrote %v into the store", got)
	}
	if folder == "" {
		return
	}
	if got := bucketKeys(t, folder); !reflect.DeepEqual(got, keys) {
		t.Errorf("the bucket holds %v after the refusal, want %v", got, keys)
	}
}

// rootKeyOf reads the root key of the store dir.
func rootKeyOf(t *testing.T, dir string) sealed.RootKey {
	t.Helper()
	k, err := sealed.ReadRootKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// dataKeysOf opens each key object of the bucket folder with root, and fails the test when one does not open.
func dataKeysOf(t *testing.T, folder string, root sealed.RootKey) []sealed.DataKey {
	t.Helper()
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	var out []sealed.DataKey
	for _, key := range listKeys(t, b, "keys/") {
		data, err := b.Get(context.Background(), key)
		if err != nil {
			t.Fatal(err)
		}
		k, err := sealed.OpenKey(root, data)
		if err != nil {
			t.Fatalf("the key object %s does not open with the root key: %v", key, err)
		}
		out = append(out, k)
	}
	return out
}

func TestInitCreatesTheKeysAndTheFiles(t *testing.T) {
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	folder := newFolderPath(t)
	initT(t, dir, folder)
	root := rootKeyOf(t, dir)
	if root.Floor != 1 {
		t.Errorf("the root key has the floor %d, want 1", root.Floor)
	}
	keys := dataKeysOf(t, folder, root)
	if len(keys) != 1 || keys[0].Number != 1 {
		t.Errorf("the bucket holds the data keys %v, want one of the number 1", keys)
	}
	for _, name := range []string{"root.key", "bucket.json"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s has the mode %v, %v; want 0600", name, info.Mode().Perm(), err)
		}
	}
	if c, err := readBucketFile(dir); err != nil || c != (bucketConfig{Folder: folder}) {
		t.Errorf("the file of the bucket holds %+v, %v; want the folder %s", c, err, folder)
	}
	if got := bucketKeys(t, folder); len(got) != 2 || !strings.HasPrefix(got[1], "live/") {
		t.Errorf("the bucket holds %v, want the key object and one row object", got)
	}
}

func TestInitPrintsTheRootKeyOnce(t *testing.T) {
	dir := sqlEnv(t)
	out := initT(t, dir, newFolderPath(t))
	text := rootKeyOf(t, dir).Text()
	if n := strings.Count(out, text); n != 1 {
		t.Errorf("init printed the root key %d times, want once:\n%s", n, out)
	}
	if !strings.Contains(out, "memcore join") {
		t.Errorf("init does not say that join takes the root key:\n%s", out)
	}
}

func TestInitRefusesABucketWithAnObject(t *testing.T) {
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	before := storeEntries(t, dir)
	folder, b := syncFolder(t)
	if err := b.Put(context.Background(), "live/other", []byte("other")); err != nil {
		t.Fatal(err)
	}
	out, err := runStoreInit(t, dir, folder)
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("init of a bucket with an object returned %v, want a refusal that says to empty it\n%s", err, out)
	}
	wantNothingWritten(t, dir, before, folder, []string{"live/other"})
}

// keepingBucket is a bucket that keeps versions.
type keepingBucket struct{ bucket.Bucket }

func (keepingBucket) KeepsVersions(context.Context) (bool, error) { return true, nil }

func TestInitRefusesABucketThatKeepsVersions(t *testing.T) {
	dir := sqlEnv(t)
	folder, b := syncFolder(t)
	withBucket(t, keepingBucket{b})
	out, err := runStoreInit(t, dir, folder)
	if err == nil || !strings.Contains(err.Error(), "versions") {
		t.Errorf("init of a bucket that keeps versions returned %v, want a refusal\n%s", err, out)
	}
	wantNothingWritten(t, dir, nil, folder, nil)
}

func TestInitRefusesAFolderThatOverlapsTheStore(t *testing.T) {
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	before := storeEntries(t, dir)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	for name, folder := range map[string]string{
		"equal":           dir,
		"inside":          filepath.Join(dir, "bucket"),
		"around":          filepath.Dir(dir),
		"through a link":  link,
		"inside the link": filepath.Join(link, "bucket"),
	} {
		t.Run(name, func(t *testing.T) {
			out, err := runStoreInit(t, dir, folder)
			if err == nil || !strings.Contains(err.Error(), "store") {
				t.Errorf("init of the folder %s returned %v, want a refusal\n%s", folder, err, out)
			}
			wantNothingWritten(t, dir, before, "", nil)
		})
	}
}

func TestInitRefillsAnEmptyBucket(t *testing.T) {
	sqlEnv(t)
	old, _ := syncFolder(t, syncKey(1, 0x21))
	a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	connectT(t, a, old)
	connectT(t, b, old)
	va := writeDoc(t, a, "from-a", "a\n")
	syncT(t, a)
	vb := writeDoc(t, b, "from-b", "b\n")
	syncT(t, b)
	syncT(t, a)

	// The bucket is lost, and a fills a new one.
	folder := newFolderPath(t)
	initT(t, a, folder)
	if got := rootKeyOf(t, a); got.Bytes() != syncRoot.Bytes() || got.Floor != syncRoot.Floor {
		t.Errorf("the refill changed the root key")
	}
	keys := dataKeysOf(t, folder, syncRoot)
	if len(keys) != 1 || keys[0].Number != 2 {
		t.Errorf("the refill made the data keys %v, want one of the number 2", keys)
	}

	// A store that holds the old root key fetches every row.
	c := filepath.Join(t.TempDir(), "c")
	connectT(t, c, folder)
	syncT(t, c)
	want := []string{va.ID, vb.ID}
	slices.Sort(want)
	if got := headIDs(t, c); !reflect.DeepEqual(got, want) {
		t.Errorf("a store with the old root key holds %v after the refill, want %v", got, want)
	}
}

func TestInitRefillPrintsNoKey(t *testing.T) {
	dir := sqlEnv(t)
	old, _ := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, old)
	writeDoc(t, dir, "fact", "fact\n")
	syncT(t, dir)
	out := initT(t, dir, newFolderPath(t))
	keyText := strings.Split(syncRoot.Text(), "-")[4]
	if strings.Contains(out, keyText) {
		t.Errorf("the refill printed the root key:\n%s", out)
	}
}

func TestInitWaitsForNoLock(t *testing.T) {
	dir := sqlEnv(t)
	unlock, ok, err := lockStoreFile(dir, "sync.lock")
	if err != nil || !ok {
		t.Fatalf("lock the store: %v, %v", ok, err)
	}
	defer unlock()
	folder, _ := syncFolder(t)
	out, err := runStoreInit(t, dir, folder)
	if err == nil {
		t.Errorf("init while another holds the lock returned no error\n%s", out)
	}
	wantNothingWritten(t, dir, nil, folder, nil)
}

func TestInitStopsAtASecondKeyObject(t *testing.T) {
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	folder, b := syncFolder(t)
	var ours, foreign string
	withBucket(t, &hookedBucket{Bucket: b, put: func(key string) error {
		if strings.HasPrefix(key, "keys/") && foreign == "" {
			// Another init puts a key object of another root key at the same moment.
			ours = key
			foreign = putKeyObject(t, b, sealed.RootKeyOf(1, bytes32(0x77)), syncKey(1, 0x31))
		}
		return nil
	}})
	out, err := runStoreInit(t, dir, folder)
	if err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(ours, "keys/")) || !strings.Contains(err.Error(), strings.TrimPrefix(foreign, "keys/")) {
		t.Errorf("init with a foreign key object returned %v, want an error that names %s and %s\n%s", err, ours, foreign, out)
	}
	if got := listKeys(t, b, "live/"); len(got) != 0 {
		t.Errorf("init put the row objects %v", got)
	}
	for _, name := range []string{"root.key", "bucket.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("init wrote %s: %v", name, err)
		}
	}
}

func TestInitFillsTheBucket(t *testing.T) {
	_, repo := gitStoreTree(t)
	dir := sqlEnv(t)
	importT(t, repo)
	folder := newFolderPath(t)
	initT(t, dir, folder)
	want := exportT(t)

	// A second store with the root key and the bucket exports the same tree.
	other := filepath.Join(t.TempDir(), "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := sealed.WriteRootKey(other, rootKeyOf(t, dir)); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketFile(other, bucketConfig{Folder: folder}); err != nil {
		t.Fatal(err)
	}
	syncT(t, other)
	t.Setenv("MEMCORE_HOME", other)
	got := exportT(t)
	wantFiles, gotFiles := exportedFiles(t, want), exportedFiles(t, got)
	if len(wantFiles) == 0 || !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatalf("the second store exports %v, want %v", gotFiles, wantFiles)
	}
	for rel := range wantFiles {
		if a, b := readT(t, filepath.Join(want, rel)), readT(t, filepath.Join(got, rel)); a != b {
			t.Errorf("the file %s differs between the two stores", rel)
		}
	}
}

func TestInitParsesTheBucketArgument(t *testing.T) {
	keys := map[string]string{"AWS_ACCESS_KEY_ID": "test-access", "AWS_SECRET_ACCESS_KEY": "invented-secret"}
	getenv := func(name string) string { return keys[name] }
	tests := []struct {
		args []string
		want bucketConfig
		err  string // a part of the error, or empty
	}{
		{[]string{"/shared/bucket"}, bucketConfig{Folder: "/shared/bucket"}, ""},
		{[]string{"/shared/bucket/"}, bucketConfig{Folder: "/shared/bucket"}, ""},
		{[]string{"https://store.example.com/invented-bucket", "--region", "test-1"},
			bucketConfig{Endpoint: "https://store.example.com", Region: "test-1", Bucket: "invented-bucket", AccessKey: "test-access", SecretKey: "invented-secret"}, ""},
		{[]string{"--region", "test-1", "--path-style", "http://127.0.0.1:9000/invented-bucket/memory/main"},
			bucketConfig{Endpoint: "http://127.0.0.1:9000", Region: "test-1", Bucket: "invented-bucket", Prefix: "memory/main/", AccessKey: "test-access", SecretKey: "invented-secret", PathStyle: true}, ""},
		{[]string{"https://store.example.com/invented-bucket/memory/", "--region", "test-1"},
			bucketConfig{Endpoint: "https://store.example.com", Region: "test-1", Bucket: "invented-bucket", Prefix: "memory/", AccessKey: "test-access", SecretKey: "invented-secret"}, ""},
		{[]string{"https://store.example.com/invented-bucket"}, bucketConfig{}, "--region"},
		{[]string{"https://store.example.com", "--region", "test-1"}, bucketConfig{}, "bucket"},
		{[]string{"https://user@store.example.com/invented-bucket", "--region", "test-1"}, bucketConfig{}, "endpoint"},
		{[]string{"https://store.example.com/invented-bucket?x=1", "--region", "test-1"}, bucketConfig{}, "endpoint"},
		{[]string{"relative/bucket"}, bucketConfig{}, "absolute"},
		{[]string{"/shared/bucket", "--region", "test-1"}, bucketConfig{}, "folder"},
		{[]string{"/shared/bucket", "--path-style"}, bucketConfig{}, "folder"},
		{[]string{}, bucketConfig{}, "usage"},
		{[]string{"/a", "/b"}, bucketConfig{}, "usage"},
		{[]string{"/shared/bucket", "--force"}, bucketConfig{}, "usage"},
		{[]string{"https://store.example.com/invented-bucket", "--region"}, bucketConfig{}, "usage"},
	}
	for _, tt := range tests {
		got, err := parseBucketArgs("init", tt.args, getenv)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("parseBucketArgs(%q) returned %+v, %v; want an error with %q", tt.args, got, err, tt.err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("parseBucketArgs(%q) returned %+v, %v; want %+v", tt.args, got, err, tt.want)
		}
	}

	// An S3 bucket needs both keys of the bucket.
	for _, missing := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		getenv := func(name string) string {
			if name == missing {
				return ""
			}
			return keys[name]
		}
		if _, err := parseBucketArgs("init", []string{"https://store.example.com/invented-bucket", "--region", "test-1"}, getenv); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("parseBucketArgs without %s returned %v, want an error that names it", missing, err)
		}
	}
}

func TestGitInitStaysWithTheSwitchOff(t *testing.T) {
	home := newHome(t)
	remote := bareRemote(t)
	if out, err := run(t, home, "", "init", remote); err != nil {
		t.Fatalf("init with the switch off: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, "memory", ".git")); err != nil {
		t.Errorf("init with the switch off made no memory repo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".memcore")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("init with the switch off touched the folder of the SQLite store: %v", err)
	}
}

func TestInitRefusesALinkToAMissingFolderInTheStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store") // the store folder does not exist yet
	t.Setenv("MEMCORE_STORE", "sqlite")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(dir, "bucket"), link); err != nil {
		t.Fatal(err)
	}
	out, err := runStoreInit(t, dir, link)
	if err == nil {
		t.Errorf("init of a link into the missing store returned no error\n%s", out)
	}
	if got := storeEntries(t, dir); len(got) != 0 {
		t.Errorf("the refusal wrote %v into the store", got)
	}
}

func TestInitRefusesTheLastKeyNumber(t *testing.T) {
	dir := sqlEnv(t)
	old, _ := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, old)
	s := openSQL(t, dir)
	if err := s.SawKeyNumber(1<<32 - 1); err != nil {
		t.Fatal(err)
	}
	s.Close()
	folder := newFolderPath(t)
	out, err := runStoreInit(t, dir, folder)
	if err == nil || !strings.Contains(err.Error(), "number") {
		t.Errorf("init after the last key number returned %v, want a refusal\n%s", err, out)
	}
	if got := bucketKeys(t, folder); len(got) != 0 {
		t.Errorf("the refusal put %v", got)
	}
	if c, err := readBucketFile(dir); err != nil || c != (bucketConfig{Folder: old}) {
		t.Errorf("the refusal changed the file of the bucket to %+v, %v", c, err)
	}
}

// stalledLists is a bucket whose every list waits until its context ends.
type stalledLists struct{ bucket.Bucket }

func (s stalledLists) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestInitEndsAStalledRequest(t *testing.T) {
	dir := sqlEnv(t)
	folder := newFolderPath(t)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	old := requestTimeout
	requestTimeout = 50 * time.Millisecond
	t.Cleanup(func() { requestTimeout = old })
	withBucket(t, stalledLists{b})
	if out, err := runStoreInit(t, dir, folder); err == nil {
		t.Fatalf("init with a stalled request returned no error\n%s", out)
	}
	unlock, ok, err := lockStoreFile(dir, "sync.lock")
	if err != nil || !ok {
		t.Fatalf("the lock after the stalled init: %v, %v; want it free", ok, err)
	}
	unlock()
}
