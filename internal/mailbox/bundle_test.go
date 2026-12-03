package mailbox

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// The rows of the tests of a rewrite. They are invented.
const (
	testDoc     = "00112233445566778899aabbccddeeff"
	testMachine = "0123456789abcdef0123456789abcdef"
)

// secretHash is the hash of the body that the tests purge.
var secretHash = sqlstore.BodyHash([]byte("secret\n"))

// rowVersion returns a version of the body of the kind script under name, as a row of another machine.
func rowVersion(name, body string) sqlstore.Version {
	f := sqlstore.Fields{Doc: testDoc, Kind: "script", Name: name, Body: sqlstore.BodyHash([]byte(body))}
	return sqlstore.Version{ID: sqlstore.VersionID(f), Fields: f, Machine: testMachine, Time: 1}
}

// leakRows returns the rows of an object that holds the body secret\n next to other rows: the body hello\n, a
// version of each body, and a session.
func leakRows() sqlstore.RowSet {
	return sqlstore.RowSet{
		Bodies:   [][]byte{[]byte("secret\n"), []byte("hello\n")},
		Sessions: []sqlstore.Provenance{{Doc: testDoc, Session: "claude:1"}},
		Versions: []sqlstore.Version{rowVersion("leak", "secret\n"), rowVersion("greet", "hello\n")},
	}
}

// purgeRows returns the rows of an object that holds the purge of hash.
func purgeRows(hash string) sqlstore.RowSet {
	return sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: hash, Time: 1}}}
}

// putRows puts an object of rs, sealed with key1, under live/, and returns its key.
func putRows(t *testing.T, b bucket.Bucket, rs sqlstore.RowSet) string {
	t.Helper()
	return putPlain(t, b, key1, sqlstore.EncodeRows(rs))
}

// bucketRows returns every row of every object of b under prefix, opened with key1, and the count of objects. The
// prefix "" means live/ and archive/.
func bucketRows(t *testing.T, b bucket.Bucket, prefix string) (sqlstore.RowSet, int) {
	t.Helper()
	var out sqlstore.RowSet
	keys := list(t, b, prefix)
	if prefix == "" {
		keys = append(list(t, b, "live/"), list(t, b, "archive/")...)
	}
	for _, key := range keys {
		rs := rowsOf(t, get(t, b, key), key1)
		out.Bodies = append(out.Bodies, rs.Bodies...)
		out.Purges = append(out.Purges, rs.Purges...)
		out.Sessions = append(out.Sessions, rs.Sessions...)
		out.Versions = append(out.Versions, rs.Versions...)
		out.Accepts = append(out.Accepts, rs.Accepts...)
	}
	return out, len(keys)
}

// hasBody reports whether rs holds the body of hash.
func hasBody(rs sqlstore.RowSet, hash string) bool {
	for _, b := range rs.Bodies {
		if sqlstore.BodyHash(b) == hash {
			return true
		}
	}
	return false
}

// wantRewritten checks that b holds no object of the key gone, and that archive/ holds one bundle with the rows of
// leakRows but the purged body.
func wantRewritten(t *testing.T, b bucket.Bucket, gone string) {
	t.Helper()
	for _, key := range list(t, b, "") {
		if key == gone {
			t.Errorf("the object %s with the purged body is still in the bucket", gone)
		}
	}
	rs, n := bucketRows(t, b, "archive/")
	want := leakRows()
	want.Bodies = want.Bodies[1:]
	if n != 1 || !bytes.Equal(sqlstore.EncodeRows(rs), sqlstore.EncodeRows(want)) {
		t.Errorf("archive/ holds %d objects with %+v, want one bundle with %+v", n, rs, want)
	}
}

func TestFetchRewritesAnObjectWithAPurgedBody(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	purge := putRows(t, b, purgeRows(secretHash))
	leak := putRows(t, b, leakRows())
	r := fetch(t, s, b)
	if r.Bundles != 1 || r.Deleted != 1 || len(r.Refused) != 0 {
		t.Errorf("Fetch reports %+v, want one bundle and one deleted object", r)
	}
	wantRewritten(t, b, leak)
	if got := list(t, b, "live/"); !reflect.DeepEqual(got, []string{purge}) {
		t.Errorf("live/ holds %v, want only the purge %s", got, purge)
	}
	if _, err := s.Body(secretHash); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("the store holds the purged body: %v", err)
	}
	if hs := headsOf(t, s); len(hs) != 2 {
		t.Errorf("the store holds %d heads, want the 2 versions of the object", len(hs))
	}
}

func TestFetchRecordsItsBundleAsIngested(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	putRows(t, b, purgeRows(secretHash))
	putRows(t, b, leakRows())
	fetch(t, s, b)
	archive := list(t, b, "archive/")
	if len(archive) != 1 || !isIngested(t, s, archive[0]) {
		t.Fatalf("archive/ holds %v, want one bundle that the store records as ingested", archive)
	}
	got, err := s.Ingested(archive)
	if err != nil {
		t.Fatal(err)
	}
	if plain := rowsPlain(t, get(t, b, archive[0])); got[archive[0]] != int64(plain) {
		t.Errorf("the store records %d plain bytes for the bundle, want %d", got[archive[0]], plain)
	}
	if r := fetch(t, s, b); r.Got != 0 || r.Passes != 0 || r.Bundles != 0 || r.Deleted != 0 {
		t.Errorf("a second Fetch reports %+v, want nothing", r)
	}
}

// rowsPlain returns the count of plain bytes of the row object data, opened with key1.
func rowsPlain(t *testing.T, data []byte) int {
	t.Helper()
	compressed, err := sealed.OpenRows([]sealed.DataKey{key1}, data)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := decompress(compressed)
	if err != nil {
		t.Fatal(err)
	}
	return len(plain)
}

func TestFetchKeepsTheObjectWhenThePutFails(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	putRows(t, folder, purgeRows(secretHash))
	leak := putRows(t, folder, leakRows())
	failure := errors.New("the network is down")
	b := &hooked{Bucket: folder, put: func(string, []byte) error { return failure }}
	if _, err := Fetch(context.Background(), s, b, testRoot); !errors.Is(err, failure) {
		t.Fatalf("Fetch returned %v, want the failure of the put", err)
	}
	if got := list(t, folder, "archive/"); len(got) != 0 {
		t.Errorf("archive/ holds %v after the failed put", got)
	}
	if got := list(t, folder, "live/"); len(got) != 2 || isIngested(t, s, leak) {
		t.Errorf("live/ holds %v, want the object %s kept and not ingested", got, leak)
	}

	// The next fetch rewrites it.
	fetch(t, s, folder)
	wantRewritten(t, folder, leak)
}

// hiding is a bucket whose list of archive/ shows nothing.
type hiding struct {
	bucket.Bucket
}

func (h *hiding) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	if prefix == "archive/" {
		return nil, nil
	}
	return h.Bucket.List(ctx, prefix)
}

func TestFetchKeepsTheObjectWhenTheBundleIsNotListed(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	putRows(t, folder, purgeRows(secretHash))
	leak := putRows(t, folder, leakRows())
	r, err := Fetch(context.Background(), s, &hiding{Bucket: folder}, testRoot)
	if err == nil || !strings.Contains(err.Error(), "archive/") {
		t.Fatalf("Fetch returned %v, want an error about the list of archive/", err)
	}
	if r.Deleted != 0 {
		t.Errorf("Fetch deleted %d objects, want none", r.Deleted)
	}
	if got := list(t, folder, "live/"); len(got) != 2 || isIngested(t, s, leak) {
		t.Errorf("live/ holds %v, want the object %s kept and not ingested", got, leak)
	}
	for _, key := range list(t, folder, "archive/") {
		if isIngested(t, s, key) {
			t.Errorf("the store records the bundle %s that no list showed", key)
		}
	}
}

func TestFetchWithoutADataKeyLeavesTheObject(t *testing.T) {
	root := sealed.RootKeyOf(3, key32(0x11)) // the floor 3, and the bucket holds only the key 1
	s, b := newStore(t), newBucket(t, root, key1)
	putRows(t, b, purgeRows(secretHash))
	leak := putRows(t, b, leakRows())
	r, err := Fetch(context.Background(), s, b, root)
	if err != nil {
		t.Fatalf("Fetch returned %v", err)
	}
	want := []Refused{{Key: leak, Reason: "holds a purged body, and no data key seals its rewrite", Class: "seal"}}
	if !reflect.DeepEqual(r.Refused, want) || r.Bundles != 0 || r.Deleted != 0 {
		t.Errorf("Fetch reports %+v, want only the refused %+v", r, want)
	}
	if got := list(t, b, "live/"); len(got) != 2 || isIngested(t, s, leak) {
		t.Errorf("live/ holds %v, want the object %s kept and not ingested", got, leak)
	}
	if got := list(t, b, "archive/"); len(got) != 0 {
		t.Errorf("archive/ holds %v, want nothing", got)
	}
	// The other rows of the object are in the store.
	if hs := headsOf(t, s); len(hs) != 2 {
		t.Errorf("the store holds %d heads, want 2", len(hs))
	}
}

func TestAPurgeThatArrivesLaterRewritesAnIngestedObject(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	leak := putRows(t, b, leakRows())
	fetch(t, s, b)
	if !isIngested(t, s, leak) {
		t.Fatalf("the object %s is not ingested", leak)
	}
	putRows(t, b, purgeRows(secretHash))
	r := fetch(t, s, b)
	if r.Bundles != 1 || r.Deleted != 1 || !r.Ended {
		t.Errorf("Fetch reports %+v, want one bundle and one deleted object", r)
	}
	wantRewritten(t, b, leak)
}

func TestAPurgeInALaterPassRewritesInTheSameFetch(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	leak := putRows(t, folder, leakRows())
	shown := false
	b := &hooked{Bucket: folder, get: func(key string) {
		if key == leak && !shown {
			// The purge object shows after the first list.
			shown = true
			putRows(t, folder, purgeRows(secretHash))
		}
	}}
	r := fetch(t, s, b)
	if r.Bundles != 1 || r.Deleted != 1 || !r.Ended || r.Passes != 3 {
		t.Errorf("Fetch reports %+v, want one bundle and one deleted object after 3 passes", r)
	}
	wantRewritten(t, folder, leak)
}

func TestAPurgeInTheLastPassWaitsForTheNextFetch(t *testing.T) {
	a, s, folder := newStore(t), newStore(t), newBucket(t, testRoot, key1)
	leak := putRows(t, folder, leakRows())
	n := 0
	b := &hooked{Bucket: folder, list: func(prefix string) {
		if prefix != "live/" {
			return
		}
		// Another machine delivers before each list, and the purge comes before the last pass.
		if n++; n == maxPasses {
			putRows(t, folder, purgeRows(secretHash))
		} else if n < maxPasses {
			write(t, a, first("memory", "fact"+strings.Repeat("x", n), "fact\n"))
			deliver(t, a, folder)
		}
	}}
	r := fetch(t, s, b)
	if r.Passes != maxPasses || r.Ended || r.Bundles != 0 || r.Deleted != 0 {
		t.Errorf("Fetch reports %+v, want %d passes, no end and no rewrite", r, maxPasses)
	}
	if isIngested(t, s, leak) {
		t.Errorf("the object %s of the purged body is still ingested", leak)
	}
	r = fetch(t, s, folder)
	if r.Bundles != 1 || r.Deleted != 1 {
		t.Errorf("the next Fetch reports %+v, want one bundle and one deleted object", r)
	}
	wantRewritten(t, folder, leak)
}

func TestARewriteKeepsThePurgeRow(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	rows := leakRows()
	rows.Purges = purgeRows(secretHash).Purges
	leak := putRows(t, b, rows)
	if r := fetch(t, s, b); r.Bundles != 1 || r.Deleted != 1 {
		t.Errorf("Fetch reports %+v, want one bundle and one deleted object", r)
	}
	all, _ := bucketRows(t, b, "")
	if !reflect.DeepEqual(all.Purges, rows.Purges) {
		t.Errorf("the bucket holds the purges %+v, want %+v", all.Purges, rows.Purges)
	}
	if hasBody(all, secretHash) {
		t.Errorf("the bucket holds the purged body")
	}
	if got := list(t, b, "live/"); len(got) != 0 {
		t.Errorf("live/ holds %v, want the object %s gone", got, leak)
	}
}

func TestDeliverStillSealsAsBefore(t *testing.T) {
	s, b := newStore(t), newBucket(t, testRoot, key1)
	c := first("memory", "fact", "hello\n")
	c.Sessions = []string{"claude:1"}
	v := write(t, s, c)
	deliver(t, s, b)
	live := list(t, b, "live/")
	if len(live) != 1 {
		t.Fatalf("live/ holds %v, want one object", live)
	}
	o, err := openObject([]sealed.DataKey{key1}, live[0], get(t, b, live[0]))
	if err != nil {
		t.Fatalf("the delivered object fails a check: %v", err)
	}
	want := sqlstore.EncodeRows(sqlstore.RowSet{
		Bodies:   [][]byte{[]byte("hello\n")},
		Sessions: []sqlstore.Provenance{{Doc: v.Doc, Session: "claude:1"}},
		Versions: []sqlstore.Version{v},
	})
	if !bytes.Equal(sqlstore.EncodeRows(o.Rows), want) || o.Plain != int64(len(want)) {
		t.Errorf("the delivered object holds %d plain bytes with %+v, want %d bytes of the write", o.Plain, o.Rows, len(want))
	}
	if id, err := sealed.KeyIDOf(get(t, b, live[0])); err != nil || id != key1.ID {
		t.Errorf("the object names the data key %x, %v; want %x", id, err, key1.ID)
	}
}

// puttingBack is a bucket that puts the old bytes of key back right after their first delete, as a machine that
// was offline repeats an old put.
type puttingBack struct {
	bucket.Bucket
	key  string
	done bool
}

func (p *puttingBack) Delete(ctx context.Context, key string) error {
	if key != p.key || p.done {
		return p.Bucket.Delete(ctx, key)
	}
	data, err := p.Bucket.Get(ctx, key)
	if err != nil {
		return err
	}
	if err := p.Bucket.Delete(ctx, key); err != nil {
		return err
	}
	p.done = true
	return p.Bucket.Put(ctx, key, data)
}

func TestALatePutOfARewrittenObjectIsRewrittenAgain(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	putRows(t, folder, purgeRows(secretHash))
	leak := putRows(t, folder, leakRows())
	b := &puttingBack{Bucket: folder, key: leak}
	r := fetch(t, s, b)
	if !b.done || r.Deleted != 2 || !r.Ended {
		t.Errorf("Fetch reports %+v, want two deletes of the object %s and an end", r, leak)
	}
	all, _ := bucketRows(t, folder, "")
	if hasBody(all, secretHash) {
		t.Errorf("an object of the bucket holds the purged body after the fetch")
	}
	if got := list(t, folder, "live/"); len(got) != 1 {
		t.Errorf("live/ holds %v, want only the purge", got)
	}
}

func TestWriteBundlesReportsTheBundlesBeforeAFailedPut(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	// Two bodies of 17 MiB make two bundles.
	big := bytes.Repeat([]byte("a"), 17<<20)
	rows := sqlstore.RowSet{Bodies: [][]byte{big, append(big[:len(big)-1:len(big)-1], 'b')}}
	failure := errors.New("the network is down")
	puts := 0
	b := &hooked{Bucket: folder, put: func(string, []byte) error {
		if puts++; puts == 2 {
			return failure
		}
		return nil
	}}
	bundles, err := writeBundles(context.Background(), s, b, key1, rows)
	if !errors.Is(err, failure) {
		t.Fatalf("writeBundles returned %v, want the failure of the second put", err)
	}
	archive := list(t, folder, "archive/")
	if len(bundles) != 1 || len(archive) != 1 || bundles[0].Key != archive[0] || bundles[0].Plain <= 17<<20 {
		t.Errorf("writeBundles returned %+v, want the one bundle %v that it put", bundles, archive)
	}
}

// missingOnce is a bucket whose first get of key finds no object: a compaction removed it after the list, and a
// late put brings it back right after the get.
type missingOnce struct {
	bucket.Bucket
	key  string
	done bool
}

func (m *missingOnce) Get(ctx context.Context, key string) ([]byte, error) {
	if key != m.key || m.done {
		return m.Bucket.Get(ctx, key)
	}
	m.done = true
	data, err := m.Bucket.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if err := m.Bucket.Delete(ctx, key); err != nil {
		return nil, err
	}
	if err := m.Bucket.Put(ctx, key, data); err != nil {
		return nil, err
	}
	return nil, bucket.ErrNotFound
}

func TestAnObjectThatComesBackAfterAMissedGetIsFetched(t *testing.T) {
	s, folder := newStore(t), newBucket(t, testRoot, key1)
	putRows(t, folder, purgeRows(secretHash))
	leak := putRows(t, folder, leakRows())
	b := &missingOnce{Bucket: folder, key: leak}
	r := fetch(t, s, b)
	if !b.done || !r.Ended || r.Deleted != 1 {
		t.Errorf("Fetch reports %+v, want an end and the rewrite of the object %s that came back", r, leak)
	}
	wantRewritten(t, folder, leak)
}
