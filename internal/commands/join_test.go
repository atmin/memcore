package commands

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/klauspost/compress/zstd"
)

// runJoinT runs join with args on the store in dir, with the text stdin on standard input, and returns what it
// printed and its error. A memcore is on PATH, and the person answers yes, for a home with a folder of Claude Code.
func runJoinT(t *testing.T, dir, stdin string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("MEMCORE_HOME", dir)
	fakeMemcore(t)
	env := yes(t.TempDir())
	env.In = strings.NewReader(stdin)
	return runWith(t, env, append([]string{"join"}, args...)...)
}

// joinT runs join, fails the test on an error, and returns what it printed.
func joinT(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	out, err := runJoinT(t, dir, stdin, args...)
	if err != nil {
		t.Fatalf("join %v: %v\n%s", args, err, out)
	}
	return out
}

// initedStore returns a store connected by init to a new bucket folder, with one document, and the folder.
func initedStore(t *testing.T) (dir, folder string, v sqlstore.Version) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "first")
	v = writeDoc(t, dir, "first", "first\n")
	folder = newFolderPath(t)
	initT(t, dir, folder)
	return dir, folder, v
}

// noRequests is a bucket that fails the test at any request.
type noRequests struct {
	bucket.Bucket
	t *testing.T
}

func (n noRequests) fail(what string) error {
	n.t.Errorf("a request reached the bucket: %s", what)
	return errors.New("no request")
}

func (n noRequests) Put(context.Context, string, []byte) error { return n.fail("put") }
func (n noRequests) Get(context.Context, string) ([]byte, error) {
	return nil, n.fail("get")
}
func (n noRequests) List(context.Context, string) ([]bucket.Object, error) {
	return nil, n.fail("list")
}
func (n noRequests) Delete(context.Context, string) error { return n.fail("delete") }
func (n noRequests) KeepsVersions(context.Context) (bool, error) {
	return false, n.fail("the versioning state")
}

// putRows puts a row object of rs that k seals into b, and returns its key.
func putRows(t *testing.T, b bucket.Bucket, k sealed.DataKey, rs sqlstore.RowSet) string {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	object, err := sealed.SealRows(k, enc.EncodeAll(sqlstore.EncodeRows(rs), nil))
	if err != nil {
		t.Fatal(err)
	}
	key := "live/" + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// bucketBodies returns the hash of every body of every row object of the bucket folder, which keys open.
func bucketBodies(t *testing.T, folder string, keys []sealed.DataKey) map[string]bool {
	t.Helper()
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	out := map[string]bool{}
	for _, prefix := range []string{"live/", "archive/"} {
		for _, key := range listKeys(t, b, prefix) {
			data, err := b.Get(context.Background(), key)
			if err != nil {
				t.Fatal(err)
			}
			compressed, err := sealed.OpenRows(keys, data)
			if err != nil {
				t.Fatal(err)
			}
			plain, err := dec.DecodeAll(compressed, nil)
			if err != nil {
				t.Fatal(err)
			}
			rs, err := sqlstore.DecodeRows(plain)
			if err != nil {
				t.Fatal(err)
			}
			for _, body := range rs.Bodies {
				out[sqlstore.BodyHash(body)] = true
			}
		}
	}
	return out
}

func TestJoinFetchesEverything(t *testing.T) {
	storeEnv(t)
	first, folder, v := initedStore(t)
	text := rootKeyOf(t, first).Text()
	dir := filepath.Join(t.TempDir(), "second")
	out := joinT(t, dir, text+"\n", folder)
	if got := headIDs(t, dir); !reflect.DeepEqual(got, []string{v.ID}) {
		t.Errorf("the joined store holds %v, want %v", got, []string{v.ID})
	}
	if got := rootKeyOf(t, dir); got.Text() != text {
		t.Errorf("join wrote another root key")
	}
	if c, err := readBucketFile(dir); err != nil || c != (bucketConfig{Folder: folder}) {
		t.Errorf("the file of the bucket holds %+v, %v; want the folder %s", c, err, folder)
	}
	if !strings.Contains(out, "join") {
		t.Errorf("join printed %q, want a report", out)
	}
}

func TestJoinRefusesAWrongCheck(t *testing.T) {
	storeEnv(t)
	_, folder, _ := initedStore(t)
	text := syncRoot.Text()
	last := text[len(text)-1]
	wrong := text[:len(text)-1] + map[bool]string{true: "A", false: "B"}[last != 'A']
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	withBucket(t, noRequests{b, t})
	dir := filepath.Join(t.TempDir(), "second")
	out, err := runJoinT(t, dir, wrong+"\n", folder)
	if err == nil || !strings.Contains(err.Error(), "check") {
		t.Errorf("join with a wrong check returned %v, want a refusal that names the check\n%s", err, out)
	}
	if strings.Contains(out+errText(err), wrong) {
		t.Errorf("the refusal repeats the text of the root key")
	}
	wantNothingWritten(t, dir, nil, "", nil)
}

func TestJoinRefusesARootKeyThatOpensNothing(t *testing.T) {
	storeEnv(t)
	_, folder, _ := initedStore(t)
	before := bucketKeys(t, folder)
	dir := filepath.Join(t.TempDir(), "second")
	out, err := runJoinT(t, dir, sealed.RootKeyOf(1, bytes32(0x77)).Text(), folder)
	if err == nil || !strings.Contains(err.Error(), "opens no key object") {
		t.Errorf("join with another root key returned %v, want a refusal\n%s", err, out)
	}
	wantNothingWritten(t, dir, nil, folder, before)
}

func TestJoinRefusesABucketThatKeepsVersions(t *testing.T) {
	storeEnv(t)
	first, folder, _ := initedStore(t)
	before := bucketKeys(t, folder)
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	withBucket(t, keepingBucket{b})
	dir := filepath.Join(t.TempDir(), "second")
	out, err := runJoinT(t, dir, rootKeyOf(t, first).Text(), folder)
	if err == nil || !strings.Contains(err.Error(), "versions") {
		t.Errorf("join of a bucket that keeps versions returned %v, want a refusal\n%s", err, out)
	}
	wantNothingWritten(t, dir, nil, folder, before)
}

func TestJoinKeepsTheRowsOfTheStore(t *testing.T) {
	storeEnv(t)
	first, folder, v := initedStore(t)
	dir := filepath.Join(t.TempDir(), "second")
	own := writeDoc(t, dir, "own", "own\n")
	before := bucketKeys(t, folder)
	joinT(t, dir, rootKeyOf(t, first).Text(), folder)
	if got := bucketKeys(t, folder); !reflect.DeepEqual(got, before) {
		t.Errorf("join put objects: the bucket holds %v, want %v", got, before)
	}
	syncT(t, dir)
	syncT(t, first)
	want := []string{v.ID, own.ID}
	if want[0] > want[1] {
		want[0], want[1] = want[1], want[0]
	}
	if got := headIDs(t, first); !reflect.DeepEqual(got, want) {
		t.Errorf("after the next sync, the first store holds %v, want %v", got, want)
	}
}

func TestJoinPrintsNoKey(t *testing.T) {
	storeEnv(t)
	first, folder, _ := initedStore(t)
	// The bytes 0xf8 encode as a text that starts with a hyphen, the mark between the parts of the root key text.
	hyphen := sealed.RootKeyOf(1, bytes32(0xf8))
	other, _ := syncFolder(t)
	b, err := bucket.NewFolder(other)
	if err != nil {
		t.Fatal(err)
	}
	putKeyObject(t, b, hyphen, syncKey(1, 0x21))
	for name, tt := range map[string]struct {
		root   sealed.RootKey
		folder string
	}{
		"a key of init":       {rootKeyOf(t, first), folder},
		"a key with a hyphen": {hyphen, other},
	} {
		t.Run(name, func(t *testing.T) {
			key := tt.root.Bytes()
			encoded := base64.RawURLEncoding.EncodeToString(key[:])
			out := joinT(t, filepath.Join(t.TempDir(), "second"), tt.root.Text(), tt.folder)
			if strings.Contains(out, encoded) {
				t.Errorf("join printed the root key:\n%s", out)
			}
		})
	}
}

func TestJoinRefusesAFolderThatOverlapsTheStore(t *testing.T) {
	dir := storeEnv(t)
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
			out, err := runJoinT(t, dir, syncRoot.Text(), folder)
			if err == nil || !strings.Contains(err.Error(), "store") {
				t.Errorf("join of the folder %s returned %v, want a refusal\n%s", folder, err, out)
			}
			wantNothingWritten(t, dir, before, "", nil)
		})
	}
}

func TestJoinDuringASyncRefuses(t *testing.T) {
	storeEnv(t)
	first, folder, _ := initedStore(t)
	dir := filepath.Join(t.TempDir(), "second")
	unlock, ok, err := lockStoreFile(dir, "sync.lock")
	if err != nil || !ok {
		t.Fatalf("lock the store: %v, %v", ok, err)
	}
	defer unlock()
	before := bucketKeys(t, folder)
	out, err := runJoinT(t, dir, rootKeyOf(t, first).Text(), folder)
	if !errors.Is(err, errLocked) {
		t.Errorf("join during a sync returned %v, want the refusal of the lock\n%s", err, out)
	}
	wantNothingWritten(t, dir, nil, folder, before)
}

func TestAPurgeThatJoinFetchesReachesNoLaterDelivery(t *testing.T) {
	storeEnv(t)
	first, folder, _ := initedStore(t)
	root := rootKeyOf(t, first)
	keys := dataKeysOf(t, folder, root)
	dir := filepath.Join(t.TempDir(), "second")
	leak := writeDoc(t, dir, "leak", "a secret that another machine purged\n")

	// Another machine purged the body, and delivered the purge.
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	putRows(t, b, keys[0], sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: leak.Body, Time: 1}}})
	joinT(t, dir, root.Text(), folder)
	syncT(t, dir)
	if bucketBodies(t, folder, keys)[leak.Body] {
		t.Errorf("a delivery after join put the purged body %s", leak.Body)
	}
}

func TestJoinEndsAStalledRequest(t *testing.T) {
	storeEnv(t)
	first, folder, _ := initedStore(t)
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	old := requestTimeout
	requestTimeout = 50 * time.Millisecond
	t.Cleanup(func() { requestTimeout = old })
	withBucket(t, stalledLists{b})
	dir := filepath.Join(t.TempDir(), "second")
	if out, err := runJoinT(t, dir, rootKeyOf(t, first).Text(), folder); err == nil {
		t.Fatalf("join with a stalled request returned no error\n%s", out)
	}
	wantNothingWritten(t, dir, nil, "", nil)
	unlock, ok, err := lockStoreFile(dir, "sync.lock")
	if err != nil || !ok {
		t.Fatalf("the lock after the stalled join: %v, %v; want it free", ok, err)
	}
	unlock()
}

func TestJoinFetchesUntilAFetchEnds(t *testing.T) {
	storeEnv(t)
	first, folder, _ := initedStore(t)
	root := rootKeyOf(t, first)
	keys := dataKeysOf(t, folder, root)
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	// Another machine puts a new object before each list of live/, so each pass of a fetch finds a new object.
	// A fetch ends after 8 passes without an end, so 17 fetches meet the puts before one ends.
	const puts = 8*16 + 1
	var n int
	withBucket(t, &hookedBucket{Bucket: b, list: func(prefix string) error {
		if prefix == "live/" && n < puts {
			n++
			putRows(t, b, keys[0], sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: fmt.Sprintf("%064x", n), Time: int64(n)}}})
		}
		return nil
	}})
	dir := filepath.Join(t.TempDir(), "second")
	out := joinT(t, dir, root.Text(), folder)
	if n != puts {
		t.Errorf("join listed live/ for %d puts, want %d", n, puts)
	}
	if want := fmt.Sprintf("fetched %d objects.\n", puts+1); !strings.Contains(out, want) {
		t.Errorf("join printed %q, want %q", out, want)
	}
}
