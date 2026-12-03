package mailbox

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/klauspost/compress/zstd"
)

// key32 returns 32 bytes of the value b. Tests build every key from fixed bytes.
func key32(b byte) [32]byte {
	var k [32]byte
	for i := range k {
		k[i] = b
	}
	return k
}

// The keys of the tests.
var (
	testRoot = sealed.RootKeyOf(1, key32(0x11))
	key1     = dataKey(1, 0x21)
	key2     = dataKey(2, 0x22)
)

// dataKey returns a data key of the number n, whose id and bytes come from b.
func dataKey(n uint32, b byte) sealed.DataKey {
	var id [16]byte
	for i := range id {
		id[i] = b
	}
	return sealed.DataKeyOf(id, n, key32(b))
}

// newStore opens a store in a new temporary folder, and closes it at the end of the test.
func newStore(t *testing.T) *sqlstore.Store {
	t.Helper()
	s, err := sqlstore.Open(filepath.Join(t.TempDir(), "memcore"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// newBucket returns a bucket in a new temporary folder, with the key objects of keys under root.
func newBucket(t *testing.T, root sealed.RootKey, keys ...sealed.DataKey) *bucket.Folder {
	t.Helper()
	b, err := bucket.NewFolder(filepath.Join(t.TempDir(), "bucket"))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		putKey(t, b, root, k)
	}
	return b
}

// putKey puts the key object of k under root into b, and returns its key in the bucket.
func putKey(t *testing.T, b bucket.Bucket, root sealed.RootKey, k sealed.DataKey) string {
	t.Helper()
	object, err := sealed.SealKey(root, k)
	if err != nil {
		t.Fatal(err)
	}
	key := "keys/" + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// write writes c into s, and fails the test on an error.
func write(t *testing.T, s *sqlstore.Store, c sqlstore.Change) sqlstore.Version {
	t.Helper()
	v, err := s.Write(c)
	if err != nil {
		t.Fatalf("write %s %s: %v", c.Kind, c.Name, err)
	}
	return v
}

// first returns the change of a first version of a new document.
func first(kind, name, body string) sqlstore.Change {
	return sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: kind, Name: name, Body: []byte(body)}
}

// deliver runs Deliver, and fails the test on an error.
func deliver(t *testing.T, s *sqlstore.Store, b bucket.Bucket) Report {
	t.Helper()
	r, err := Deliver(context.Background(), s, b, testRoot)
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	return r
}

// fetch runs Fetch, and fails the test on an error.
func fetch(t *testing.T, s *sqlstore.Store, b bucket.Bucket) Report {
	t.Helper()
	r, err := Fetch(context.Background(), s, b, testRoot)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return r
}

// list returns the keys under prefix in b.
func list(t *testing.T, b bucket.Bucket, prefix string) []string {
	t.Helper()
	objects, err := b.List(context.Background(), prefix)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range objects {
		out = append(out, o.Key)
	}
	return out
}

// get returns the object under key in b.
func get(t *testing.T, b bucket.Bucket, key string) []byte {
	t.Helper()
	data, err := b.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// rowsOf opens the row object data with keys, and returns its rows.
func rowsOf(t *testing.T, data []byte, keys ...sealed.DataKey) sqlstore.RowSet {
	t.Helper()
	compressed, err := sealed.OpenRows(keys, data)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := decompress(compressed)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := sqlstore.DecodeRows(plain)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// putPlain compresses plain, seals it with k, puts it under live/ and its name, and returns its key.
func putPlain(t *testing.T, b bucket.Bucket, k sealed.DataKey, plain []byte) string {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	return putSealed(t, b, k, enc.EncodeAll(plain, nil))
}

// putSealed seals compressed with k, puts it under live/ and its name, and returns its key.
func putSealed(t *testing.T, b bucket.Bucket, k sealed.DataKey, compressed []byte) string {
	t.Helper()
	object, err := sealed.SealRows(k, compressed)
	if err != nil {
		t.Fatal(err)
	}
	key := "live/" + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// isIngested reports whether s records key as ingested.
func isIngested(t *testing.T, s *sqlstore.Store, key string) bool {
	t.Helper()
	got, err := s.Ingested([]string{key})
	if err != nil {
		t.Fatal(err)
	}
	_, ok := got[key]
	return ok
}

// headsOf returns the heads of s.
func headsOf(t *testing.T, s *sqlstore.Store) []sqlstore.Version {
	t.Helper()
	hs, err := s.Heads()
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

// hooked is a bucket that runs a hook before a put, a get or a list.
type hooked struct {
	bucket.Bucket
	put  func(key string, body []byte) error
	get  func(key string)
	list func(prefix string)
}

func (h *hooked) Put(ctx context.Context, key string, body []byte) error {
	if h.put != nil {
		if err := h.put(key, body); err != nil {
			return err
		}
	}
	return h.Bucket.Put(ctx, key, body)
}

func (h *hooked) Get(ctx context.Context, key string) ([]byte, error) {
	if h.get != nil {
		h.get(key)
	}
	return h.Bucket.Get(ctx, key)
}

func (h *hooked) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	if h.list != nil {
		h.list(prefix)
	}
	return h.Bucket.List(ctx, prefix)
}

func TestDeliverPutsUnderLive(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	c := first("memory", "fact", "hello\n")
	c.Sessions = []string{"claude:1"}
	v := write(t, s, c)
	if r := deliver(t, s, b); r.Put != 1 {
		t.Errorf("Deliver put %d objects, want 1", r.Put)
	}
	live := list(t, b, "live/")
	if len(live) != 1 {
		t.Fatalf("live/ holds %v, want one object", live)
	}
	data := get(t, b, live[0])
	if live[0] != "live/"+sealed.Name(data) {
		t.Errorf("the object %s is not named by the hash of its bytes", live[0])
	}
	rs := rowsOf(t, data, key1)
	if len(rs.Versions) != 1 || rs.Versions[0].ID != v.ID || len(rs.Bodies) != 1 || string(rs.Bodies[0]) != "hello\n" ||
		!reflect.DeepEqual(rs.Sessions, []sqlstore.Provenance{{Doc: v.Doc, Session: "claude:1"}}) {
		t.Errorf("the object holds %+v, want the version %s, its body and its session", rs, v.ID)
	}
	if _, ok, err := s.NextOutgoing(); err != nil || ok {
		t.Errorf("the outgoing table holds an object, %v; want none after the put", err)
	}
	if r := deliver(t, s, b); r.Put != 0 || len(list(t, b, "live/")) != 1 {
		t.Errorf("a second Deliver put %d objects, want none", r.Put)
	}
}

func TestDeliverRepeatsTheSameBytesAfterAFailedPut(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	var puts []string
	var sent [][]byte
	failure := errors.New("the network is down")
	b := &hooked{Bucket: folder, put: func(key string, body []byte) error {
		puts = append(puts, key)
		sent = append(sent, bytes.Clone(body))
		if len(puts) == 1 {
			return failure
		}
		return nil
	}}
	write(t, s, first("memory", "fact", "hello\n"))
	if _, err := Deliver(context.Background(), s, b, testRoot); !errors.Is(err, failure) {
		t.Fatalf("Deliver returned %v, want the failure of the put", err)
	}
	if got := list(t, folder, "live/"); len(got) != 0 {
		t.Fatalf("live/ holds %v after the failed put", got)
	}
	write(t, s, first("memory", "later", "later\n"))
	r := deliver(t, s, b)
	if r.Put != 2 || len(puts) != 3 {
		t.Fatalf("the second Deliver put %d objects in %d puts, want the stored object and a new one", r.Put, len(puts))
	}
	if puts[1] != puts[0] || !bytes.Equal(sent[1], sent[0]) {
		t.Errorf("the repeated put sent %s, want the same bytes under %s", puts[1], puts[0])
	}
	if puts[2] == puts[0] {
		t.Errorf("the later write went into the stored object")
	}
}

func TestDeliverSealsWithTheChosenKey(t *testing.T) {
	low := dataKey(2, 0x30) // the number 2 with the smaller id
	s, b := newStore(t), newBucket(t, testRoot, key1, dataKey(2, 0x40), low)
	write(t, s, first("memory", "fact", "hello\n"))
	deliver(t, s, b)
	live := list(t, b, "live/")
	if len(live) != 1 {
		t.Fatalf("live/ holds %v, want one object", live)
	}
	id, err := sealed.KeyIDOf(get(t, b, live[0]))
	if err != nil || id != low.ID {
		t.Errorf("the object names the data key %x, %v; want %x", id, err, low.ID)
	}
	if n, err := s.SeenKeyNumber(); err != nil || n != 2 {
		t.Errorf("the store saw the key number %d, %v; want 2", n, err)
	}
}

func TestDeliverStopsBelowTheFloor(t *testing.T) {
	root := sealed.RootKeyOf(3, key32(0x11))
	s, b := newStore(t), newBucket(t, root, key2)
	write(t, s, first("memory", "fact", "hello\n"))
	if _, err := Deliver(context.Background(), s, b, root); !errors.Is(err, sealed.ErrHiddenKey) {
		t.Errorf("Deliver below the floor returned %v, want ErrHiddenKey", err)
	}
	if got := list(t, b, "live/"); len(got) != 0 {
		t.Errorf("live/ holds %v, want nothing", got)
	}
	putKey(t, b, root, dataKey(3, 0x23))
	if r, err := Deliver(context.Background(), s, b, root); err != nil || r.Put != 1 {
		t.Errorf("Deliver with a key at the floor put %d objects, %v; want the rows that waited", r.Put, err)
	}
}

func TestDeliverRefusesWhenTheNewestKeyIsGone(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	newest := putKey(t, b, testRoot, key2)
	fetch(t, s, b)
	if err := b.Delete(context.Background(), newest); err != nil {
		t.Fatal(err)
	}
	write(t, s, first("memory", "fact", "hello\n"))
	if _, err := Deliver(context.Background(), s, b, testRoot); !errors.Is(err, sealed.ErrHiddenKey) {
		t.Errorf("Deliver without the newest key returned %v, want ErrHiddenKey", err)
	}
	if got := list(t, b, "live/"); len(got) != 0 {
		t.Errorf("live/ holds %v, want nothing", got)
	}
}

func TestFetchInsertsTheRowsOfAnotherStore(t *testing.T) {
	a, s, b := newStore(t), newStore(t), newBucket(t, testRoot, key1)
	c := first("memory", "fact", "hello\n")
	c.Sessions = []string{"claude:1"}
	v1 := write(t, a, c)
	v2 := write(t, a, sqlstore.Change{Parents: []string{v1.ID}, Level: "dev", Kind: "memory", Name: "fact", Body: []byte("bye\n")})
	deliver(t, a, b)

	r := fetch(t, s, b)
	if r.Got != 1 || r.Passes != 1 || !r.Ended || len(r.Refused) != 0 {
		t.Errorf("Fetch reports %+v, want one object in one pass", r)
	}
	if got, want := headsOf(t, s), headsOf(t, a); !reflect.DeepEqual(got, want) || len(got) != 1 || got[0].ID != v2.ID {
		t.Errorf("the heads are %+v, want %+v", got, want)
	}
	for _, v := range []sqlstore.Version{v1, v2} {
		if body, err := s.Body(v.Body); err != nil || !bytes.Equal(body, mustBody(t, a, v.Body)) {
			t.Errorf("the body %s is %q, %v", v.Body, body, err)
		}
	}
	if got, err := s.Sessions(v1.Doc); err != nil || !reflect.DeepEqual(got, []string{"claude:1"}) {
		t.Errorf("the sessions are %v, %v; want claude:1", got, err)
	}
	if live := list(t, b, "live/"); !isIngested(t, s, live[0]) {
		t.Errorf("the object %s is not recorded as ingested", live[0])
	}
	if r := fetch(t, s, b); r.Got != 0 || r.Passes != 0 || !r.Ended {
		t.Errorf("a second Fetch reports %+v, want nothing new", r)
	}
}

// mustBody returns the body hash of s.
func mustBody(t *testing.T, s *sqlstore.Store, hash string) []byte {
	t.Helper()
	b, err := s.Body(hash)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// wantRefused checks that a fetch of b into a new store refuses the object key with a reason that holds reason
// and with class, and changes no row.
func wantRefused(t *testing.T, b bucket.Bucket, key, reason, class string) {
	t.Helper()
	s := newStore(t)
	r := fetch(t, s, b)
	if len(r.Refused) != 1 || r.Refused[0].Key != key || !strings.Contains(r.Refused[0].Reason, reason) || r.Refused[0].Class != class {
		t.Errorf("Fetch refused %+v, want %s for %q of the class %s", r.Refused, key, reason, class)
	}
	if hs := headsOf(t, s); len(hs) != 0 {
		t.Errorf("the refused object inserted the heads %+v", hs)
	}
	if isIngested(t, s, key) {
		t.Errorf("the refused object %s is recorded as ingested", key)
	}
}

// goodPlain returns the plain bytes of a row object with one version and its body.
func goodPlain() []byte {
	f := sqlstore.Fields{Doc: "00112233445566778899aabbccddeeff", Kind: "memory", Name: "fact", Body: sqlstore.BodyHash([]byte("hello\n"))}
	v := sqlstore.Version{ID: sqlstore.VersionID(f), Fields: f, Machine: "0123456789abcdef0123456789abcdef", Time: 1}
	return sqlstore.EncodeRows(sqlstore.RowSet{Bodies: [][]byte{[]byte("hello\n")}, Versions: []sqlstore.Version{v}})
}

func TestFetchRefusesAWrongName(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putPlain(t, b, key1, goodPlain())
	data := get(t, b, key)
	if err := b.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	wrong := "live/" + strings.Repeat("0", 64)
	if err := b.Put(context.Background(), wrong, data); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, b, wrong, "hash", "name")
}

func TestFetchRefusesAnObjectThatDoesNotOpen(t *testing.T) {
	// A data key that no key object holds.
	b := newBucket(t, testRoot, key1)
	key := putPlain(t, b, key2, goodPlain())
	wantRefused(t, b, key, sealed.ErrNoKey.Error(), "seal")

	// A changed byte, under the hash of the changed bytes.
	b = newBucket(t, testRoot, key1)
	key = putPlain(t, b, key1, goodPlain())
	data := get(t, b, key)
	if err := b.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	changed := "live/" + sealed.Name(data)
	if err := b.Put(context.Background(), changed, data); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, b, changed, sealed.ErrOpen.Error(), "seal")

	// Bytes that are no zstd.
	b = newBucket(t, testRoot, key1)
	key = putSealed(t, b, key1, goodPlain())
	wantRefused(t, b, key, "decompress", "rows")
}

func TestFetchRefusesARowThatIsWrongInItself(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	plain := bytes.Replace(goodPlain(), []byte("0123456789abcdef0123456789abcdef"), []byte("0123456789ABCDEF0123456789ABCDEF"), 1)
	key := putPlain(t, b, key1, plain)
	wantRefused(t, b, key, sqlstore.ErrRowFormat.Error(), "rows")

	// The good object next to it is ingested.
	good := putPlain(t, b, key1, goodPlain())
	s := newStore(t)
	r := fetch(t, s, b)
	if len(r.Refused) != 1 || !isIngested(t, s, good) || isIngested(t, s, key) {
		t.Errorf("Fetch reports %+v, want the good object ingested and the other refused", r)
	}
}

func TestFetchRefusesAnObjectThatExpandsOverTheLimit(t *testing.T) {
	over := make([]byte, sqlstore.MaxObjectPlain+1)
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	var stream bytes.Buffer
	w, err := zstd.NewWriter(&stream)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(over); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for name, compressed := range map[string][]byte{"one frame with its size": enc.EncodeAll(over, nil), "a stream": stream.Bytes()} {
		b := newBucket(t, testRoot, key1)
		key := putSealed(t, b, key1, compressed)
		t.Run(name, func(t *testing.T) { wantRefused(t, b, key, "more than", "size") })
	}

	// The limit itself passes the decompression.
	plain, err := decompress(enc.EncodeAll(over[:sqlstore.MaxObjectPlain], nil))
	if err != nil || len(plain) != sqlstore.MaxObjectPlain {
		t.Errorf("the decompression of %d bytes returned %d bytes, %v", sqlstore.MaxObjectPlain, len(plain), err)
	}
}

func TestFetchRunsAnotherPassAfterANewObject(t *testing.T) {
	a, s, folder := newStore(t), newStore(t), newBucket(t, testRoot, key1)
	write(t, a, first("memory", "one", "1\n"))
	deliver(t, a, folder)
	gets := 0
	b := &hooked{Bucket: folder, get: func(key string) {
		if strings.HasPrefix(key, "live/") {
			if gets++; gets == 1 {
				// Another machine delivers while the first pass runs.
				write(t, a, first("memory", "two", "2\n"))
				deliver(t, a, folder)
			}
		}
	}}
	r := fetch(t, s, b)
	if r.Passes != 2 || r.Got != 2 || !r.Ended {
		t.Errorf("Fetch reports %+v, want two objects in two passes", r)
	}
	if got := len(headsOf(t, s)); got != 2 {
		t.Errorf("the store holds %d heads, want 2", got)
	}
}

func TestFetchEndsAfterItsCountOfPasses(t *testing.T) {
	a, s, folder := newStore(t), newStore(t), newBucket(t, testRoot, key1)
	n := 0
	b := &hooked{Bucket: folder, list: func(prefix string) {
		if prefix == "live/" {
			// Another machine delivers before each list.
			n++
			write(t, a, first("memory", "fact"+strings.Repeat("x", n), "fact\n"))
			deliver(t, a, folder)
		}
	}}
	r := fetch(t, s, b)
	if r.Passes != maxPasses || r.Got != maxPasses || r.Ended {
		t.Errorf("Fetch reports %+v, want %d passes that each found an object, and no end", r, maxPasses)
	}
}

func TestFetchWithAnotherRootKeyStops(t *testing.T) {
	other := sealed.RootKeyOf(1, key32(0x99))
	s, b := newStore(t), newBucket(t, other, key1)
	for name, run := range map[string]func(context.Context, *sqlstore.Store, bucket.Bucket, sealed.RootKey) (Report, error){
		"Fetch": Fetch, "Deliver": Deliver,
	} {
		if _, err := run(context.Background(), s, b, testRoot); !errors.Is(err, ErrNoRootKey) || !strings.Contains(err.Error(), "memcore join") {
			t.Errorf("%s with another root key returned %v, want an error that names memcore join", name, err)
		}
	}
	// A bucket without key objects is no error for a fetch.
	if _, err := Fetch(context.Background(), s, newBucket(t, testRoot), testRoot); err != nil {
		t.Errorf("Fetch of a bucket without key objects returned %v", err)
	}
}

func TestFetchRemembersTheHighestKeyNumber(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	third := putKey(t, b, testRoot, dataKey(3, 0x23))
	putKey(t, b, sealed.RootKeyOf(1, key32(0x99)), dataKey(7, 0x27)) // a key object of another root key
	fetch(t, s, b)
	if n, err := s.SeenKeyNumber(); err != nil || n != 3 {
		t.Errorf("the store saw the key number %d, %v; want 3", n, err)
	}
	if err := b.Delete(context.Background(), third); err != nil {
		t.Fatal(err)
	}
	fetch(t, s, b)
	if n, err := s.SeenKeyNumber(); err != nil || n != 3 {
		t.Errorf("after the key 3 is gone, the store saw the key number %d, %v; want 3", n, err)
	}
}

func TestDeliverAfterAPurgeSendsNoPurgedBody(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	down := true
	b := &hooked{Bucket: folder, put: func(string, []byte) error {
		if down {
			return errors.New("the network is down")
		}
		return nil
	}}
	leak := write(t, s, first("script", "leak", "secret\n"))
	kept := write(t, s, first("script", "kept", "kept\n"))
	if _, err := Deliver(context.Background(), s, b, testRoot); err == nil {
		t.Fatal("Deliver returned no error")
	}

	// Another machine purged the body.
	putPlain(t, folder, key1, sqlstore.EncodeRows(sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: leak.Body, Time: 1}}}))
	fetch(t, s, folder)
	if _, ok, err := s.NextOutgoing(); err != nil || ok {
		t.Fatalf("the outgoing table holds an object, %v; want none after the purge", err)
	}

	down = false
	if r := deliver(t, s, b); r.Put != 1 {
		t.Fatalf("Deliver put %d objects, want 1", r.Put)
	}
	var versions int
	for _, key := range list(t, folder, "live/") {
		rs := rowsOf(t, get(t, folder, key), key1)
		for _, body := range rs.Bodies {
			if sqlstore.BodyHash(body) == leak.Body {
				t.Errorf("the object %s holds the purged body", key)
			}
		}
		for _, v := range rs.Versions {
			if v.ID == leak.ID || v.ID == kept.ID {
				versions++
			}
		}
	}
	if versions != 2 {
		t.Errorf("the bucket holds %d of the two versions, want both", versions)
	}
}

func TestAFailedGetOfAKeyKeepsTheHighestNumber(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot)
	lowKey := putKey(t, folder, testRoot, key1)
	highKey := putKey(t, folder, testRoot, key2)
	failure := errors.New("the network is down")
	b := &failingGet{Bucket: folder, key: lowKey, err: failure}
	if _, err := Fetch(context.Background(), s, b, testRoot); !errors.Is(err, failure) {
		t.Fatalf("Fetch returned %v, want the failure of the get", err)
	}
	if n, err := s.SeenKeyNumber(); err != nil || n != 2 {
		t.Errorf("after a failed get, the store saw the key number %d, %v; want 2", n, err)
	}

	// The bucket then hides the key of the number 2.
	if err := folder.Delete(context.Background(), highKey); err != nil {
		t.Fatal(err)
	}
	write(t, s, first("memory", "fact", "hello\n"))
	if _, err := Deliver(context.Background(), s, folder, testRoot); !errors.Is(err, sealed.ErrHiddenKey) {
		t.Errorf("Deliver without the key of the number 2 returned %v, want ErrHiddenKey", err)
	}
}

// failingGet is a bucket whose get of key fails with err.
type failingGet struct {
	bucket.Bucket
	key string
	err error
}

func (f *failingGet) Get(ctx context.Context, key string) ([]byte, error) {
	if key == f.key {
		return nil, f.err
	}
	return f.Bucket.Get(ctx, key)
}

// emptyBucket deletes every object of b.
func emptyBucket(t *testing.T, b bucket.Bucket) {
	t.Helper()
	for _, folder := range []string{"keys/", "live/", "archive/"} {
		for _, key := range list(t, b, folder) {
			if err := b.Delete(context.Background(), key); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// failedDelivery runs Deliver on a bucket whose puts fail, and returns the name of the oldest outgoing object.
func failedDelivery(t *testing.T, s *sqlstore.Store, b bucket.Bucket) string {
	t.Helper()
	failure := errors.New("the network is down")
	down := &hooked{Bucket: b, put: func(string, []byte) error { return failure }}
	if _, err := Deliver(context.Background(), s, down, testRoot); !errors.Is(err, failure) {
		t.Fatalf("Deliver returned %v, want the failure of the put", err)
	}
	o, ok, err := s.NextOutgoing()
	if err != nil || !ok {
		t.Fatalf("no outgoing object after the failed put: %v", err)
	}
	return o.Name
}

func TestDeliverPutsOneObjectAtATime(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	write(t, s, first("memory", "one", "1\n"))
	firstName := failedDelivery(t, s, folder)
	write(t, s, first("memory", "two", "2\n"))
	failedDelivery(t, s, folder)

	var puts []string
	b := &hooked{Bucket: folder, put: func(key string, body []byte) error {
		puts = append(puts, key)
		// The object of this put is the oldest outgoing object: each earlier one is dropped.
		o, ok, err := s.NextOutgoing()
		if err != nil || !ok || "live/"+o.Name != key || !bytes.Equal(o.Bytes, body) {
			t.Errorf("at the put of %s, the oldest outgoing object is %s, %v, %v; want the object of the put", key, o.Name, ok, err)
		}
		return nil
	}}
	if r := deliver(t, s, b); r.Put != 2 || len(puts) != 2 {
		t.Fatalf("Deliver put %d objects in %d puts, want 2 in 2", r.Put, len(puts))
	}
	if puts[0] != "live/"+firstName {
		t.Errorf("the first put is %s, want the oldest object %s", puts[0], firstName)
	}
	if _, ok, err := s.NextOutgoing(); err != nil || ok {
		t.Errorf("the outgoing table holds an object after the delivery, %v; want none", err)
	}
}

func TestADeliveryAfterARefillSealsItsQueueAgain(t *testing.T) {
	folder := newBucket(t, testRoot, key1)
	queued, refiller, joiner := newStore(t), newStore(t), newStore(t)
	a := write(t, queued, first("memory", "queued", "queued\n"))
	failedDelivery(t, queued, folder)

	// The bucket loses every object, and another store refills it with a new data key.
	emptyBucket(t, folder)
	b := write(t, refiller, first("memory", "refill", "refill\n"))
	putKey(t, folder, testRoot, key2)
	if err := refiller.MarkAll(); err != nil {
		t.Fatal(err)
	}
	deliver(t, refiller, folder)

	if r := deliver(t, queued, folder); r.Put != 1 {
		t.Fatalf("the delivery after the refill put %d objects, want 1", r.Put)
	}
	for _, key := range list(t, folder, "live/") {
		rowsOf(t, get(t, folder, key), key2) // each object opens with the key of the refill
	}
	fetch(t, joiner, folder)
	var got []string
	for _, v := range headsOf(t, joiner) {
		got = append(got, v.ID)
	}
	if want := []string{a.ID, b.ID}; len(got) != 2 || !slices.Contains(got, a.ID) || !slices.Contains(got, b.ID) {
		t.Errorf("the third store holds the heads %v, want %v", got, want)
	}
}

func TestADeliveryKeepsAQueuedObjectOfAKnownKey(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	write(t, s, first("memory", "queued", "queued\n"))
	name := failedDelivery(t, s, folder)
	queued, _, err := s.NextOutgoing()
	if err != nil {
		t.Fatal(err)
	}

	// The bucket gains a newer data key, and keeps the old one.
	putKey(t, folder, testRoot, key2)
	write(t, s, first("memory", "later", "later\n"))
	if r := deliver(t, s, folder); r.Put != 2 {
		t.Fatalf("Deliver put %d objects, want the queued object and a new one", r.Put)
	}
	if got := get(t, folder, "live/"+name); !bytes.Equal(got, queued.Bytes) {
		t.Errorf("the bucket holds other bytes under %s, want the queued object", name)
	}
	rowsOf(t, queued.Bytes, key1)
	for _, key := range list(t, folder, "live/") {
		if key != "live/"+name {
			rowsOf(t, get(t, folder, key), key2) // the new object opens with the newer key
		}
	}
}

// wantShown checks that a fresh store that fetches b shows v at its path, and returns the store.
func wantShown(t *testing.T, b bucket.Bucket, v sqlstore.Version) *sqlstore.Store {
	t.Helper()
	fresh := newStore(t)
	fetch(t, fresh, b)
	got, err := fresh.Shown(v.Level, v.Kind, v.Name)
	if err != nil || got.ID != v.ID {
		t.Errorf("a fresh store shows %s, %v at the %s %s; want the accepted %s", got.ID, err, v.Kind, v.Name, v.ID)
	}
	return fresh
}

func TestAnAcceptSurvivesACompaction(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	putLive(t, b, 0, maxLive)
	v := write(t, s, first("script", "check", "#!/bin/sh\n# Run when you check.\n"))
	if err := s.Accept([]string{v.ID}); err != nil {
		t.Fatal(err)
	}
	deliver(t, s, b)
	fetch(t, s, b)
	if r := compact(t, s, b); r.Deleted != maxLive+1 {
		t.Fatalf("Compact reports %+v, want %d deletes", r, maxLive+1)
	}
	if rs, _ := bucketRows(t, b, ""); len(rs.Accepts) != 1 || rs.Accepts[0].Version != v.ID {
		t.Errorf("after the compaction, the bucket holds the accepts %+v, want the accept of %s", rs.Accepts, v.ID)
	}
	wantShown(t, b, v)
}

func TestAnAcceptSurvivesTheRewriteOfAPurge(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	rows := leakRows()
	greet := rows.Versions[1]
	rows.Accepts = []sqlstore.Acceptance{{Version: greet.ID, Machine: testMachine, Time: 2}}
	leak := putRows(t, b, rows)
	putRows(t, b, purgeRows(secretHash))
	if r := fetch(t, s, b); r.Bundles != 1 || r.Deleted != 1 {
		t.Fatalf("Fetch reports %+v, want the rewrite of the object %s", r, leak)
	}
	if rs, _ := bucketRows(t, b, ""); !reflect.DeepEqual(rs.Accepts, rows.Accepts) {
		t.Errorf("after the rewrite, the bucket holds the accepts %+v, want %+v", rs.Accepts, rows.Accepts)
	}
	wantShown(t, b, greet)
}
