package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/klauspost/compress/zstd"
)

// removeT removes the family of root from the archive of m at when, and fails the test on an error.
func (m tmachine) removeT(t *testing.T, root string, when int64) {
	t.Helper()
	if _, err := m.a.Remove(root, when); err != nil {
		t.Fatal(err)
	}
}

// removalOf opens the removal object under key in b with keys, and returns its root and its time.
func removalOf(t *testing.T, b bucket.Bucket, key string, keys ...sealed.DataKey) (string, int64) {
	t.Helper()
	data := get(t, b, key)
	if key != removedFolder+sealed.Name(data) {
		t.Errorf("the object %s is not named by the hash of its bytes", key)
	}
	compressed, err := sealed.OpenRows(keys, data)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := decompress(compressed)
	if err != nil {
		t.Fatal(err)
	}
	root, when, err := archive.DecodeRemoval(plain)
	if err != nil {
		t.Fatal(err)
	}
	return root, when
}

// putRemovalPlain compresses plain, seals it with k, puts it under removed/ and its name, and returns its key.
func putRemovalPlain(t *testing.T, b bucket.Bucket, k sealed.DataKey, plain []byte) string {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	object, err := sealed.SealRows(k, enc.EncodeAll(plain, nil))
	if err != nil {
		t.Fatal(err)
	}
	key := removedFolder + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// wantRemovalRefused checks that a fetch of b into a machine that holds one transcript of the family of tRoot
// refuses the object key with class, keeps every transcript, and records no row of the object.
func wantRemovalRefused(t *testing.T, b bucket.Bucket, key, class string) {
	t.Helper()
	m := newTMachine(t)
	m.appendT(t, tRoot, lines("kept"), 100)
	before, _ := m.contents(t)
	r := m.fetchT(t, b)
	if len(r.Refused) != 1 || r.Refused[0].Key != key || r.Refused[0].Class != class {
		t.Errorf("FetchTranscripts refused %+v, want %s of the class %s", r.Refused, key, class)
	}
	if after, _ := m.contents(t); !reflect.DeepEqual(after, before) {
		t.Errorf("the refused removal changed the archive from %v to %v", before, after)
	}
	if m.isKnown(t, key) {
		t.Errorf("the refused object %s is recorded", key)
	}
	if r := m.fetchT(t, b); r.Removals != 1 || len(r.Refused) != 1 {
		t.Errorf("a second fetch reports %+v, want the refused removal again", r)
	}
}

func TestDeliverPutsTheRemovalObject(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	m.removeT(t, tRoot, 1234)
	if r := m.deliverT(t, b); r.Removals != 1 || r.Put != 0 {
		t.Errorf("DeliverTranscripts reports %+v, want one removal object", r)
	}
	objects := list(t, b, "removed/")
	if len(objects) != 1 {
		t.Fatalf("removed/ holds %v, want one object", objects)
	}
	if root, when := removalOf(t, b, objects[0], key1); root != tRoot || when != 1234 {
		t.Errorf("the removal object holds %q at %d, want %s at 1234", root, when, tRoot)
	}
	if !m.isKnown(t, objects[0]) {
		t.Errorf("the archive holds no row of the removal object %s", objects[0])
	}
	if got := list(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing", got)
	}
}

func TestDeliverPutsTheRemovalBeforeATranscriptThatFails(t *testing.T) {
	m, folder := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, "claude/p/s-222.jsonl", lines("other"), 100)
	m.removeT(t, tRoot, 1234)
	var puts []string
	failure := errors.New("the network is down")
	b := &hooked{Bucket: folder, put: func(key string, _ []byte) error {
		puts = append(puts, key)
		if strings.HasPrefix(key, "session/") {
			return failure
		}
		return nil
	}}
	if _, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, rest); !errors.Is(err, failure) {
		t.Fatalf("DeliverTranscripts returned %v, want the failure of the transcript", err)
	}
	if len(puts) != 2 || !strings.HasPrefix(puts[0], "removed/") || !strings.HasPrefix(puts[1], "session/") {
		t.Errorf("the delivery put %v, want the removal and then the transcript", puts)
	}
	if objects := list(t, folder, "removed/"); len(objects) != 1 || !m.isKnown(t, objects[0]) {
		t.Errorf("removed/ holds %v, want the recorded removal object", objects)
	}
}

func TestDeliverPutsTheRemovalBeforeAMergeThatFails(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	m, b := tmachine{a: a, st: newStore(t)}, newBucket(t, testRoot, key1)
	// A covered transcript, so the delivery merges its family and deletes a transcript.
	m.appendT(t, tRoot, lines("one"), 0)
	m.appendT(t, tGit, lines("one", "two"), 0)
	m.removeT(t, "claude/p/s-222.jsonl", 1234)
	db, err := sql.Open("sqlite", filepath.Join(dir, archive.File))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_merge BEFORE DELETE ON transcript BEGIN SELECT RAISE(FAIL, 'the merge fails'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, rest); err == nil {
		t.Fatal("DeliverTranscripts with a failed merge returned no error")
	}
	objects := list(t, b, "removed/")
	if len(objects) != 1 || !m.isKnown(t, objects[0]) {
		t.Errorf("removed/ holds %v, want the recorded removal object before the failed merge", objects)
	}
	if got := list(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing", got)
	}
}

func TestDeliverPutsARemovalObjectOnce(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.removeT(t, tRoot, 1234)
	m.deliverT(t, b)
	c := &counting{Bucket: b}
	if r := m.deliverT(t, c); r.Removals != 0 || len(c.requests) != 0 {
		t.Errorf("a second delivery reports %+v and sent %v, want nothing", r, c.requests)
	}
	if got := list(t, b, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v, want one object", got)
	}
}

func TestDeliverPutsTheRemovalObjectAgainWhenTheListLacksIt(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.removeT(t, tRoot, 1234)
	m.deliverT(t, b)
	lost := list(t, b, "removed/")[0]
	if err := b.Delete(context.Background(), lost); err != nil {
		t.Fatal(err)
	}
	m.fetchT(t, b)
	if m.isKnown(t, lost) {
		t.Errorf("the archive keeps the row of the lost removal object")
	}
	if r := m.deliverT(t, b); r.Removals != 1 {
		t.Errorf("the delivery after the fetch reports %+v, want the removal again", r)
	}
	if got := list(t, b, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v, want the removal object again", got)
	}
}

func TestFetchGetsEachOfTwoRemovalObjectsOfOneFamilyOnce(t *testing.T) {
	m1, m2, m3, b := newTMachine(t), newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.removeT(t, tRoot, 200)
	m1.deliverT(t, b)
	m2.removeT(t, tRoot, 100)
	m2.deliverT(t, b)
	if got := list(t, b, "removed/"); len(got) != 2 {
		t.Fatalf("removed/ holds %v, want two removal objects", got)
	}
	m3.appendT(t, tRoot, lines("one"), 100)
	if r := m3.fetchT(t, b); r.Removals != 2 {
		t.Errorf("the first fetch reports %+v, want two removal objects", r)
	}
	for i := range 2 {
		c := &counting{Bucket: b}
		if r, err := FetchTranscripts(context.Background(), m3.a, m3.st, c, testRoot); err != nil || r.Removals != 0 {
			t.Errorf("fetch %d reports %+v, %v; want no removal object", i+2, r, err)
		}
		for _, req := range c.requests {
			if strings.HasPrefix(req, "get removed/") {
				t.Errorf("fetch %d sent %s", i+2, req)
			}
		}
	}
	if got, _ := m3.contents(t); len(got) != 0 {
		t.Errorf("the archive holds %v, want nothing", got)
	}
	if r := m3.deliverT(t, b); r.Removals != 0 {
		t.Errorf("the delivery of the third machine reports %+v, want no removal object", r)
	}
}

func TestFetchAppliesARemoval(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m2.appendT(t, tGit, lines("one", "two"), 100)
	m2.appendT(t, "claude/p/s-222.jsonl", lines("kept"), 100)
	m1.removeT(t, tRoot, 1234)
	m1.deliverT(t, b)
	if r := m2.fetchT(t, b); r.Removals != 1 {
		t.Errorf("FetchTranscripts reports %+v, want one removal", r)
	}
	if got, keys := m2.contents(t); len(got) != 1 || keys[0] != "claude/p/s-222.jsonl" {
		t.Errorf("the archive holds %v under %v, want only the other family", got, keys)
	}
	m2.appendT(t, tRoot, lines("one", "two", "three"), 200)
	if got, _ := m2.contents(t); len(got) != 1 {
		t.Errorf("an append after the fetched removal stored %v", got)
	}
}

func TestFetchDeletesTheObjectsOfARemovedFamily(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.appendT(t, tOther, lines("other"), 100)
	m1.appendT(t, "claude/p/s-222.jsonl", lines("kept"), 100)
	m1.deliverT(t, b)
	m2.fetchT(t, b)
	if got := list(t, b, "session/"); len(got) != 3 {
		t.Fatalf("session/ holds %v, want three objects", got)
	}
	m2.removeT(t, tRoot, 1234)
	r := m2.fetchT(t, b)
	if r.Deleted != 2 {
		t.Errorf("FetchTranscripts reports %+v, want two deletes", r)
	}
	objects := list(t, b, "session/")
	if len(objects) != 1 {
		t.Fatalf("session/ holds %v, want the object of the other family", objects)
	}
	if k, _, _ := transcriptOf(t, b, objects[0], key1); k != "claude/p/s-222.jsonl" {
		t.Errorf("the object left holds %s", k)
	}
	if got, _ := m2.contents(t); len(got) != 1 {
		t.Errorf("the archive holds %v, want the other family", got)
	}
}

func TestFetchDeletesAnOwnObjectOfARemovedFamilyWithoutANewerOne(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	m.deliverT(t, b)
	m.removeT(t, tRoot, 1234)
	if r := m.fetchT(t, b); r.Deleted != 1 {
		t.Errorf("FetchTranscripts reports %+v, want one delete", r)
	}
	if got := list(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing", got)
	}
}

func TestFetchDeletesALateObjectOfARemovedFamily(t *testing.T) {
	m1, m2, offline, b := newTMachine(t), newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.removeT(t, tRoot, 1234)
	m1.deliverT(t, b)
	m2.fetchT(t, b)
	// A machine that never fetched the removal delivers a transcript of the family.
	offline.appendT(t, tGit, lines("late", "secret"), 100)
	if r := offline.deliverT(t, b); r.Put != 1 {
		t.Fatalf("the late delivery reports %+v", r)
	}
	if r := m2.fetchT(t, b); r.Deleted != 1 || r.Got != 1 {
		t.Errorf("FetchTranscripts reports %+v, want the late object got and deleted", r)
	}
	if got := list(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing", got)
	}
	if got, _ := m2.contents(t); len(got) != 0 {
		t.Errorf("the archive holds %v, want nothing", got)
	}
	if hits, err := m2.a.Search([]string{"secret"}, 10, archive.Header{}); err != nil || len(hits) != 0 {
		t.Errorf("a search finds %v, %v", hits, err)
	}
}

func TestFetchAppliesTheRemovalBeforeTheTranscripts(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, b)
	// The removal object of another machine that never fetched the transcript.
	other := newTMachine(t)
	other.removeT(t, tRoot, 1234)
	other.deliverT(t, b)
	r := m2.fetchT(t, b)
	if r.Removals != 1 || r.Deleted != 1 {
		t.Errorf("FetchTranscripts reports %+v, want the removal and one delete", r)
	}
	if hits, err := m2.a.Search([]string{"one"}, 10, archive.Header{}); err != nil || len(hits) != 0 {
		t.Errorf("a search finds %v, %v; want nothing", hits, err)
	}
	if got, _ := m2.contents(t); len(got) != 0 {
		t.Errorf("the archive holds %v, want nothing", got)
	}
}

func TestFetchRefusesAChangedRemovalObject(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putRemovalPlain(t, b, key1, archive.EncodeRemoval(tRoot, 5))
	data := get(t, b, key)
	if err := b.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	wrong := "removed/" + strings.Repeat("0", 64)
	if err := b.Put(context.Background(), wrong, data); err != nil {
		t.Fatal(err)
	}
	wantRemovalRefused(t, b, wrong, "name")
}

func TestFetchRefusesARemovalThatIsTooLarge(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	plain := append(archive.EncodeRemoval(tRoot, 5), []byte(strings.Repeat("x", sqlstore.MaxObjectPlain))...)
	key := putRemovalPlain(t, b, key1, plain)
	wantRemovalRefused(t, b, key, "size")
}

func TestFetchRefusesARemovalWithABrokenLine(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putRemovalPlain(t, b, key1, []byte("memcore removal 1\n{\"root\": \""+tRoot+"\", \"time\": \n"))
	wantRemovalRefused(t, b, key, "rows")
}

func TestARemovalObjectStaysInTheBucket(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, b)
	m1.removeT(t, tRoot, 1234)
	m1.deliverT(t, b)
	removal := list(t, b, "removed/")
	for range 2 {
		for _, m := range []tmachine{m1, m2} {
			m.fetchT(t, b)
			m.deliverT(t, b)
		}
	}
	if got := list(t, b, "removed/"); !slices.Equal(got, removal) || len(got) != 1 {
		t.Errorf("removed/ holds %v, want %v", got, removal)
	}
}
