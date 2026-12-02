package mailbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// docRows returns the rows of an object with one version of the document i, its body and a session.
func docRows(i int, body []byte) sqlstore.RowSet {
	doc := fmt.Sprintf("%032x", i+1)
	f := sqlstore.Fields{Doc: doc, Kind: "memory", Name: fmt.Sprintf("fact%d", i), Body: sqlstore.BodyHash(body)}
	v := sqlstore.Version{ID: sqlstore.VersionID(f), Fields: f, Machine: testMachine, Time: int64(i + 1)}
	return sqlstore.RowSet{
		Bodies:   [][]byte{body},
		Sessions: []sqlstore.Provenance{{Doc: doc, Session: "claude:1"}},
		Versions: []sqlstore.Version{v},
	}
}

// putLive puts the objects of the documents from to from+n-1 under live/, and returns their keys.
func putLive(t *testing.T, b bucket.Bucket, from, n int) []string {
	t.Helper()
	var keys []string
	for i := from; i < from+n; i++ {
		keys = append(keys, putRows(t, b, docRows(i, fmt.Appendf(nil, "live %d\n", i))))
	}
	return keys
}

// sealPlain compresses and seals the plain bytes of rs with key1. It seals again with a new salt until the name
// starts with first, when first is not 0. It returns the object and its name.
func sealPlain(t *testing.T, rs sqlstore.RowSet, first byte) ([]byte, string) {
	t.Helper()
	enc, err := newEncoder()
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	compressed := enc.EncodeAll(sqlstore.EncodeRows(rs), nil)
	for {
		object, err := sealed.SealRows(key1, compressed)
		if err != nil {
			t.Fatal(err)
		}
		if name := sealed.Name(object); first == 0 || name[0] == first {
			return object, name
		}
	}
}

// putArchive puts an object of rs under archive/, as a bundle of another machine, and returns its key. When first
// is not 0, the name of the object starts with first, so a list shows it in that order.
func putArchive(t *testing.T, b bucket.Bucket, rs sqlstore.RowSet, first byte) string {
	t.Helper()
	object, name := sealPlain(t, rs, first)
	key := "archive/" + name
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// putSmall puts the bundles of the documents from to from+n-1 under archive/, and returns their keys.
func putSmall(t *testing.T, b bucket.Bucket, from, n int) []string {
	t.Helper()
	var keys []string
	for i := from; i < from+n; i++ {
		keys = append(keys, putArchive(t, b, docRows(i, fmt.Appendf(nil, "small %d\n", i)), 0))
	}
	return keys
}

// compactBucket returns a store and a bucket with live live objects and small small bundles, which the store
// ingested.
func compactBucket(t *testing.T, live, small int) (*sqlstore.Store, *bucket.Folder) {
	t.Helper()
	s, b := newStore(t), newBucket(t, testRoot, key1)
	putLive(t, b, 0, live)
	putSmall(t, b, live, small)
	if r := fetch(t, s, b); r.Got != live+small || len(r.Refused) != 0 {
		t.Fatalf("the fetch of the bucket reports %+v", r)
	}
	return s, b
}

// compact runs Compact, and fails the test on an error.
func compact(t *testing.T, s *sqlstore.Store, b bucket.Bucket) Report {
	t.Helper()
	r, err := Compact(context.Background(), s, b, testRoot)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	return r
}

// objects returns the keys of live/ and archive/ in b.
func objects(t *testing.T, b bucket.Bucket) []string {
	t.Helper()
	return append(list(t, b, "live/"), list(t, b, "archive/")...)
}

// rowsText returns the plain bytes of one object that holds every row of live/ and archive/ in b: two buckets
// that hold the same rows give the same bytes.
func rowsText(t *testing.T, b bucket.Bucket) []byte {
	t.Helper()
	rs, _ := bucketRows(t, b, "")
	return sqlstore.EncodeRows(rs)
}

// countingPuts wraps b, and counts its puts in n.
func countingPuts(b bucket.Bucket, n *int) *hooked {
	return &hooked{Bucket: b, put: func(string, []byte) error { *n++; return nil }}
}

func TestCompactBelowTheThresholdsDoesNothing(t *testing.T) {
	s, folder := compactBucket(t, maxLive, maxSmall)
	before := objects(t, folder)
	puts := 0
	r := compact(t, s, countingPuts(folder, &puts))
	if r.Bundles != 0 || r.Deleted != 0 || r.Got != 0 || puts != 0 {
		t.Errorf("Compact reports %+v after %d puts, want nothing", r, puts)
	}
	if after := objects(t, folder); !reflect.DeepEqual(after, before) {
		t.Errorf("Compact changed the bucket to %v", after)
	}
}

func TestCompactOfLiveObjects(t *testing.T) {
	s, b := compactBucket(t, maxLive+1, 0)
	before := rowsText(t, b)
	r := compact(t, s, b)
	if r.Bundles != 1 || r.Deleted != maxLive+1 || r.Got != maxLive+1 {
		t.Errorf("Compact reports %+v, want one bundle and %d deletes", r, maxLive+1)
	}
	if got := list(t, b, "live/"); len(got) != 0 {
		t.Errorf("live/ holds %d objects, want none", len(got))
	}
	archive := list(t, b, "archive/")
	if len(archive) != 1 || !isIngested(t, s, archive[0]) {
		t.Errorf("archive/ holds %v, want one bundle that the store records as ingested", archive)
	}
	if after := rowsText(t, b); !bytes.Equal(after, before) {
		t.Errorf("the bucket holds other rows after the compaction")
	}
}

func TestCompactOfSmallBundles(t *testing.T) {
	s, b := compactBucket(t, 3, maxSmall+1)
	live := list(t, b, "live/")
	before := rowsText(t, b)
	r := compact(t, s, b)
	if r.Bundles != 1 || r.Deleted != maxSmall+1 {
		t.Errorf("Compact reports %+v, want one bundle and %d deletes", r, maxSmall+1)
	}
	if got := list(t, b, "archive/"); len(got) != 1 {
		t.Errorf("archive/ holds %d bundles, want one", len(got))
	}
	if got := list(t, b, "live/"); !reflect.DeepEqual(got, live) {
		t.Errorf("Compact of small bundles changed live/ to %v", got)
	}
	if after := rowsText(t, b); !bytes.Equal(after, before) {
		t.Errorf("the bucket holds other rows after the compaction")
	}
}

func TestCompactLeavesAnObjectThatIsNotIngested(t *testing.T) {
	s, b := compactBucket(t, maxLive+1, 0)
	late := putLive(t, b, 100, 1)
	r := compact(t, s, b)
	if r.Deleted != maxLive+1 {
		t.Errorf("Compact deleted %d objects, want %d", r.Deleted, maxLive+1)
	}
	if got := list(t, b, "live/"); !reflect.DeepEqual(got, late) {
		t.Errorf("live/ holds %v, want only the object %v that the store did not ingest", got, late)
	}
}

func TestCompactSkipsAnObjectThatIsGone(t *testing.T) {
	s, folder := compactBucket(t, maxLive+1, 0)
	gone := list(t, folder, "live/")[2]
	b := &hooked{Bucket: folder, get: func(key string) {
		if key == gone {
			// Another machine compacted it after the list.
			if err := folder.Delete(context.Background(), key); err != nil {
				t.Fatal(err)
			}
		}
	}}
	r := compact(t, s, b)
	if r.Deleted != maxLive || r.Bundles != 1 {
		t.Errorf("Compact reports %+v, want one bundle and %d deletes", r, maxLive)
	}
}

// tampered is a bucket that changes the last byte of the object under key at a get.
type tampered struct {
	bucket.Bucket
	key string
}

func (tb *tampered) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := tb.Bucket.Get(ctx, key)
	if err == nil && key == tb.key {
		data = bytes.Clone(data)
		data[len(data)-1] ^= 1
	}
	return data, err
}

func TestCompactSkipsAnObjectThatFailsACheck(t *testing.T) {
	s, folder := compactBucket(t, maxLive+1, 0)
	bad := list(t, folder, "live/")[5]
	r := compact(t, s, &tampered{Bucket: folder, key: bad})
	if r.Deleted != maxLive || len(r.Refused) != 1 || r.Refused[0].Key != bad {
		t.Errorf("Compact reports %+v, want %d deletes and the object %s refused", r, maxLive, bad)
	}
	if got := list(t, folder, "live/"); !reflect.DeepEqual(got, []string{bad}) {
		t.Errorf("live/ holds %v, want only the object %s that failed a check", got, bad)
	}
}

// bigBodies returns three different bodies of 12 MiB, sorted by their hashes.
func bigBodies() [][]byte {
	var out [][]byte
	for _, c := range []byte("xyz") {
		out = append(out, bytes.Repeat([]byte{c}, 12<<20))
	}
	slices.SortFunc(out, func(a, b []byte) int { return strings.Compare(sqlstore.BodyHash(a), sqlstore.BodyHash(b)) })
	return out
}

// countBody returns how often the bundles under archive/ of b hold the body of hash.
func countBody(t *testing.T, b bucket.Bucket, hash string) int {
	t.Helper()
	rs, _ := bucketRows(t, b, "archive/")
	n := 0
	for _, body := range rs.Bodies {
		if sqlstore.BodyHash(body) == hash {
			n++
		}
	}
	return n
}

func TestCompactWritesABodyOnceAcrossBundles(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	big := bigBodies()
	// In the order of the list: the first three objects fill more than one bundle, so the compaction writes the
	// two bodies of the smallest hashes, and then a fourth object holds the first body again.
	putArchive(t, b, docRows(0, big[0]), '1')
	putArchive(t, b, docRows(1, big[1]), '2')
	putArchive(t, b, docRows(2, big[2]), '3')
	again := docRows(3, []byte("small\n"))
	again.Bodies = append(again.Bodies, big[0])
	putArchive(t, b, again, '4')
	for i := range maxSmall + 1 - 4 {
		putArchive(t, b, docRows(10+i, fmt.Appendf(nil, "small %d\n", i)), 'e')
	}
	fetch(t, s, b)
	before := rowsText(t, b)

	r := compact(t, s, b)
	if r.Bundles != 2 || r.Deleted != maxSmall+1 {
		t.Errorf("Compact reports %+v, want two bundles and %d deletes", r, maxSmall+1)
	}
	for _, body := range big {
		if n := countBody(t, b, sqlstore.BodyHash(body)); n != 1 {
			t.Errorf("the bundles hold the body %s %d times, want once", sqlstore.BodyHash(body), n)
		}
	}
	if after := rowsText(t, b); !bytes.Equal(after, before) {
		t.Errorf("the bucket holds other rows after the compaction")
	}
}

func TestCompactKeepsTheRowOfTheMergeRule(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	rows := docRows(0, []byte("1\n"))
	smaller := rows.Versions[0]
	other := smaller
	other.Time, other.Reason, other.Machine = 1, "later", "1123456789abcdef0123456789abcdef"
	smaller.Time, smaller.Reason = 1, "first"
	putArchive(t, b, sqlstore.RowSet{Versions: []sqlstore.Version{other}}, 0)
	putArchive(t, b, sqlstore.RowSet{Bodies: rows.Bodies, Versions: []sqlstore.Version{smaller}}, 0)
	putSmall(t, b, 1, maxSmall-1)
	fetch(t, s, b)
	compact(t, s, b)
	rs, n := bucketRows(t, b, "archive/")
	if n != 1 {
		t.Fatalf("archive/ holds %d bundles, want one", n)
	}
	var found []sqlstore.Version
	for _, v := range rs.Versions {
		if v.ID == smaller.ID {
			found = append(found, v)
		}
	}
	if len(found) != 1 || !reflect.DeepEqual(found[0], smaller) {
		t.Errorf("the bundle holds %+v, want only the row of the merge rule %+v", found, smaller)
	}
}

func TestCompactKeepsEveryPurgeRow(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	hashes := []string{secretHash, sqlstore.BodyHash([]byte("other secret\n"))}
	putArchive(t, b, sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: hashes[0], Time: 5}, {Hash: hashes[1], Time: 2}}}, 0)
	putArchive(t, b, sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: hashes[0], Time: 3}}}, 0)
	putSmall(t, b, 0, maxSmall-1)
	fetch(t, s, b)
	compact(t, s, b)
	rs, n := bucketRows(t, b, "archive/")
	want := []sqlstore.Purge{{Hash: hashes[0], Time: 3}, {Hash: hashes[1], Time: 2}}
	slices.SortFunc(want, func(a, b sqlstore.Purge) int { return strings.Compare(a.Hash, b.Hash) })
	if n != 1 || !reflect.DeepEqual(rs.Purges, want) {
		t.Errorf("archive/ holds %d bundles with the purges %+v, want one with %+v", n, rs.Purges, want)
	}
}

func TestCompactStopsBeforeTheDeletesWhenAPutFails(t *testing.T) {
	s, folder := compactBucket(t, maxLive+1, 0)
	before := objects(t, folder)
	failure := errors.New("the network is down")
	b := &hooked{Bucket: folder, put: func(string, []byte) error { return failure }}
	r, err := Compact(context.Background(), s, b, testRoot)
	if !errors.Is(err, failure) || r.Deleted != 0 {
		t.Errorf("Compact returned %+v, %v; want the failure of the put, and no delete", r, err)
	}
	if after := objects(t, folder); !reflect.DeepEqual(after, before) {
		t.Errorf("the failed Compact changed the bucket")
	}
}

// bigBucket returns a store and a bucket with maxSmall+1 small bundles, which the store ingested: three of them
// hold a version of a body of 12 MiB, so their rows fill two bundles.
func bigBucket(t *testing.T) (*sqlstore.Store, *bucket.Folder) {
	t.Helper()
	s, b := newStore(t), newBucket(t, testRoot, key1)
	for i, body := range bigBodies() {
		putArchive(t, b, docRows(i, body), 0)
	}
	putSmall(t, b, 3, maxSmall+1-3)
	fetch(t, s, b)
	return s, b
}

func TestCompactAfterAFailedPutConverges(t *testing.T) {
	s, folder := bigBucket(t)
	puts := 0
	failure := errors.New("the network is down")
	b := &hooked{Bucket: folder, put: func(string, []byte) error {
		if puts++; puts == 2 {
			return failure
		}
		return nil
	}}
	r, err := Compact(context.Background(), s, b, testRoot)
	if !errors.Is(err, failure) || r.Bundles != 1 || r.Deleted != 0 {
		t.Fatalf("Compact returned %+v, %v; want the failure of the second put after one bundle, and no delete", r, err)
	}
	r = compact(t, s, folder)
	if r.Bundles != 2 || r.Deleted != maxSmall+1 {
		t.Errorf("the second Compact reports %+v, want two bundles and %d deletes", r, maxSmall+1)
	}
	fresh := newStore(t)
	fetch(t, fresh, folder)
	if got, want := stateOf(t, fresh), stateOf(t, s); !reflect.DeepEqual(got, want) || len(want.Heads) != maxSmall+1 {
		t.Errorf("a new store that fetches holds %d heads, want the %d heads of the first", len(got.Heads), len(want.Heads))
	}
}

func TestCompactOfFullBundlesThatCompressWellDoesNothing(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	big := bytes.Repeat([]byte("a"), 17<<20)
	for i := range maxSmall + 1 {
		big[len(big)-1] = byte('a' + i)
		bundles, err := writeBundles(context.Background(), s, folder, key1, sqlstore.RowSet{Bodies: [][]byte{big}})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordIngested(bundles); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := folder.List(context.Background(), "archive/")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range archive {
		if o.Size >= smallBundle {
			t.Fatalf("the bundle %s has %d bytes in the list, want a small compressed size", o.Key, o.Size)
		}
	}
	before := objects(t, folder)
	puts := 0
	if r := compact(t, s, countingPuts(folder, &puts)); r.Bundles != 0 || r.Deleted != 0 || puts != 0 {
		t.Errorf("Compact of full bundles reports %+v after %d puts, want nothing", r, puts)
	}
	if after := objects(t, folder); !reflect.DeepEqual(after, before) {
		t.Errorf("Compact changed the bucket")
	}
}

// unlisted is a bucket whose list never shows an object that a put through it stored.
type unlisted struct {
	bucket.Bucket
	put map[string]bool
}

func (u *unlisted) Put(ctx context.Context, key string, body []byte) error {
	u.put[key] = true
	return u.Bucket.Put(ctx, key, body)
}

func (u *unlisted) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	objects, err := u.Bucket.List(ctx, prefix)
	return slices.DeleteFunc(objects, func(o bucket.Object) bool { return u.put[o.Key] }), err
}

func TestCompactStopsWhenABundleIsNotListed(t *testing.T) {
	s, folder := compactBucket(t, maxLive+1, 0)
	live := list(t, folder, "live/")
	r, err := Compact(context.Background(), s, &unlisted{Bucket: folder, put: map[string]bool{}}, testRoot)
	if err == nil || r.Deleted != 0 {
		t.Errorf("Compact returned %+v, %v; want an error and no delete", r, err)
	}
	if got := list(t, folder, "live/"); !reflect.DeepEqual(got, live) {
		t.Errorf("live/ holds %d objects, want the %d objects kept", len(got), len(live))
	}
	for _, key := range list(t, folder, "archive/") {
		if isIngested(t, s, key) {
			t.Errorf("the store records the bundle %s that no list showed", key)
		}
	}
}

func TestCompactCutsAtTheLimit(t *testing.T) {
	s, b := bigBucket(t)
	before := rowsText(t, b)
	r := compact(t, s, b)
	archive := list(t, b, "archive/")
	if r.Bundles < 2 || len(archive) != r.Bundles {
		t.Fatalf("Compact reports %+v, and archive/ holds %d bundles; want several bundles", r, len(archive))
	}
	recorded, err := s.Ingested(archive)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range archive {
		plain := rowsPlain(t, get(t, b, key))
		if plain > sqlstore.MaxObjectPlain || recorded[key] != int64(plain) {
			t.Errorf("the bundle %s holds %d plain bytes, and the store records %d; want at most %d", key, plain, recorded[key], sqlstore.MaxObjectPlain)
		}
	}
	if after := rowsText(t, b); !bytes.Equal(after, before) {
		t.Errorf("the bucket holds other rows after the compaction")
	}
}

func TestCompactLeavesOutAPurgedBody(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	leak := putRows(t, folder, leakRows())
	putLive(t, folder, 0, maxLive)
	fetch(t, s, folder)
	learned := false
	b := &hooked{Bucket: folder, get: func(key string) {
		if strings.HasPrefix(key, "live/") && !learned {
			// The store learns the purge while the compaction runs.
			learned = true
			if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "live/" + secretHash, Rows: purgeRows(secretHash)}}); err != nil {
				t.Fatal(err)
			}
		}
	}}
	r := compact(t, s, b)
	if r.Deleted != maxLive+1 {
		t.Errorf("Compact deleted %d objects, want %d", r.Deleted, maxLive+1)
	}
	all, _ := bucketRows(t, folder, "")
	if hasBody(all, secretHash) {
		t.Errorf("the bucket holds the purged body after the compaction")
	}
	if !hasBody(all, sqlstore.BodyHash([]byte("hello\n"))) {
		t.Errorf("the compaction dropped the other body of the object %s", leak)
	}
}

func TestCompactRefusesBelowTheFloor(t *testing.T) {
	s, b := compactBucket(t, maxLive+1, 0)
	before := objects(t, b)
	root := sealed.RootKeyOf(3, key32(0x11)) // the root key of the bucket, with the floor 3
	if _, err := Compact(context.Background(), s, b, root); !errors.Is(err, sealed.ErrHiddenKey) {
		t.Errorf("Compact below the floor returned %v, want ErrHiddenKey", err)
	}
	if after := objects(t, b); !reflect.DeepEqual(after, before) {
		t.Errorf("Compact below the floor changed the bucket")
	}
}

func TestCompactKeepsNoRowsOfItsBundles(t *testing.T) {
	if got, want := reflect.TypeOf(writeBundles).Out(0), reflect.TypeOf([]sqlstore.Bundle{}); got != want {
		t.Fatalf("writeBundles returns %v, want %v", got, want)
	}
	bt := reflect.TypeOf(sqlstore.Bundle{})
	var fields []string
	for i := range bt.NumField() {
		fields = append(fields, bt.Field(i).Name+" "+bt.Field(i).Type.String())
	}
	if want := []string{"Key string", "Plain int64", "Bodies []string"}; !reflect.DeepEqual(fields, want) {
		t.Errorf("a Bundle holds the fields %v, want only %v", fields, want)
	}
}

func TestCompactHoldsARepeatedBodyOnce(t *testing.T) {
	s := newStore(t)
	c := compaction{ctx: context.Background(), st: s, written: map[string]bool{}}
	for range 3 {
		if err := c.add(docRows(0, []byte("repeated\n"))); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.pending.Bodies) != 1 || len(c.pending.Versions) != 1 || len(c.pending.Sessions) != 1 || len(c.bundles) != 0 {
		t.Errorf("the pending rows hold %d bodies, %d versions and %d sessions after three adds of one object, want one of each",
			len(c.pending.Bodies), len(c.pending.Versions), len(c.pending.Sessions))
	}
}

// failingAfterPut is a bucket whose get of an object under archive/ fails after its first put.
type failingAfterPut struct {
	bucket.Bucket
	put bool
	err error
}

func (f *failingAfterPut) Put(ctx context.Context, key string, body []byte) error {
	f.put = true
	return f.Bucket.Put(ctx, key, body)
}

func (f *failingAfterPut) Get(ctx context.Context, key string) ([]byte, error) {
	if f.put && strings.HasPrefix(key, "archive/") {
		return nil, f.err
	}
	return f.Bucket.Get(ctx, key)
}

func TestCompactCountsItsBundlesWhenAGetFails(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	// The three bodies of 12 MiB come first in the list, so a bundle is put before the fourth get.
	for i, body := range bigBodies() {
		putArchive(t, folder, docRows(i, body), byte('1'+i))
	}
	for i := range maxSmall + 1 - 3 {
		putArchive(t, folder, docRows(10+i, fmt.Appendf(nil, "small %d\n", i)), 'e')
	}
	fetch(t, s, folder)
	failure := errors.New("the network is down")
	r, err := Compact(context.Background(), s, &failingAfterPut{Bucket: folder, err: failure}, testRoot)
	if !errors.Is(err, failure) || r.Bundles != 1 || r.Deleted != 0 {
		t.Errorf("Compact returned %+v, %v; want the failure of the get after one bundle, and no delete", r, err)
	}
}

func TestCompactLeavesAtMostOneSmallBundle(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	// Two bodies near the limit of a body, and by hash a body of 1 MiB before each: cut in the order of the
	// hashes, each large body would end a small part before itself.
	var big [][]byte
	for _, c := range []byte("pqrs") {
		big = append(big, bytes.Repeat([]byte{c}, 31<<20+1<<19))
	}
	slices.SortFunc(big, func(a, b []byte) int { return strings.Compare(sqlstore.BodyHash(a), sqlstore.BodyHash(b)) })
	low, high := sqlstore.BodyHash(big[1]), sqlstore.BodyHash(big[3])
	// mediumBody returns a body of 1 MiB whose hash lies between from and to.
	mediumBody := func(c byte, from, to string) []byte {
		body := bytes.Repeat([]byte{c}, 1<<20)
		for i := 0; ; i++ {
			body[len(body)-2], body[len(body)-1] = byte(i>>8), byte(i)
			if h := sqlstore.BodyHash(body); h > from && h < to {
				return body
			}
		}
	}
	bodies := [][]byte{mediumBody('m', "", low), big[1], mediumBody('n', low, high), big[3]}
	keys := putLive(t, b, 0, maxLive+1-len(bodies))
	for i, body := range bodies {
		keys = append(keys, putRows(t, b, docRows(maxLive+1-len(bodies)+i, body)))
	}
	// The store records the objects without their rows, which a compaction reads from the bucket.
	var ingested []sqlstore.Bundle
	for _, key := range keys {
		ingested = append(ingested, sqlstore.Bundle{Key: key})
	}
	if err := s.RecordIngested(ingested); err != nil {
		t.Fatal(err)
	}
	before := rowsText(t, b)
	r := compact(t, s, b)
	archive := list(t, b, "archive/")
	recorded, err := s.Ingested(archive)
	if err != nil {
		t.Fatal(err)
	}
	var sizes []int64
	small := 0
	for _, key := range archive {
		sizes = append(sizes, recorded[key])
		if recorded[key] < smallBundle {
			small++
		}
	}
	if small > 1 || r.Deleted != maxLive+1 {
		t.Errorf("Compact reports %+v, and wrote bundles of %v plain bytes; want at most one small bundle", r, sizes)
	}
	if after := rowsText(t, b); !bytes.Equal(after, before) {
		t.Errorf("the bucket holds other rows after the compaction")
	}
}

func TestCompactOfLiveObjectsNextToEightSmallBundles(t *testing.T) {
	s, b := compactBucket(t, maxLive+1, maxSmall)
	if r := compact(t, s, b); r.Deleted != maxLive+1+maxSmall || r.Bundles != 1 {
		t.Errorf("Compact reports %+v, want one bundle and %d deletes: its own small bundle would make %d", r, maxLive+1+maxSmall, maxSmall+1)
	}
	before := objects(t, b)
	if r := compact(t, s, b); r.Bundles != 0 || r.Deleted != 0 {
		t.Errorf("a second Compact reports %+v, want nothing", r)
	}
	if after := objects(t, b); !reflect.DeepEqual(after, before) {
		t.Errorf("the second Compact changed the bucket")
	}
}
