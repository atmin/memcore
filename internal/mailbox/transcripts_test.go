package mailbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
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

// A machine of the tests of transcripts: an archive and a store in one folder.
type tmachine struct {
	a  *archive.Archive
	st *sqlstore.Store
}

// newTMachine opens an archive and a store in a new temporary folder, and closes them at the end of the test.
func newTMachine(t *testing.T) tmachine {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return tmachine{a: a, st: newStore(t)}
}

// The keys and the header of the tests of transcripts.
const (
	tRoot  = "claude/p/s-111.jsonl"
	tGit   = "claude/p/s-111.0a1b2c3d.jsonl"
	tOther = "claude/p/s-111.feedface.jsonl"
)

var tHeader = archive.Header{Agent: "claude", Session: "s-111", Dir: "/work/garden"}

// lines returns one line for each text.
func lines(texts ...string) []archive.Line {
	var out []archive.Line
	for i, text := range texts {
		out = append(out, archive.Line{Time: "2026-11-02T10:00:0" + string(rune('0'+i%10)) + "Z", Who: "you", Text: text})
	}
	return out
}

// appendT appends lines under key to the archive of m, with the state of a source file of the time mtime when it is
// not 0, and fails the test on an error.
func (m tmachine) appendT(t *testing.T, key string, ls []archive.Line, mtime int64) {
	t.Helper()
	var state *archive.SourceFile
	if mtime != 0 {
		state = &archive.SourceFile{PathHash: "h-" + key, Size: int64(len(ls)), MTime: mtime}
	}
	if _, err := m.a.Append(key, tHeader, ls, state); err != nil {
		t.Fatal(err)
	}
}

// rest is a time after each time of a source file in the tests.
const rest = int64(1) << 62

// deliverT runs DeliverTranscripts for m at rest, and fails the test on an error.
func (m tmachine) deliverT(t *testing.T, b bucket.Bucket) TranscriptReport {
	t.Helper()
	r, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, rest)
	if err != nil {
		t.Fatalf("DeliverTranscripts: %v", err)
	}
	return r
}

// transcriptOf opens the transcript object under key in b with keys, and returns its key, header and lines.
func transcriptOf(t *testing.T, b bucket.Bucket, key string, keys ...sealed.DataKey) (string, archive.Header, []archive.Line) {
	t.Helper()
	data := get(t, b, key)
	if key != sessionFolder+sealed.Name(data) {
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
	k, h, ls, err := archive.DecodeTranscript(plain)
	if err != nil {
		t.Fatal(err)
	}
	return k, h, ls
}

// isKnown reports whether the archive of m holds a row of the object name.
func (m tmachine) isKnown(t *testing.T, name string) bool {
	t.Helper()
	known, err := m.a.Known([]string{name})
	if err != nil {
		t.Fatal(err)
	}
	return known[name]
}

func TestDeliverPutsATranscriptObject(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("Use small commits.", "Done."), 100)
	if r := m.deliverT(t, b); r.Put != 1 || r.Large != 0 {
		t.Errorf("DeliverTranscripts reports %+v, want one object", r)
	}
	objects := list(t, b, "session/")
	if len(objects) != 1 {
		t.Fatalf("session/ holds %v, want one object", objects)
	}
	k, h, ls := transcriptOf(t, b, objects[0], key1)
	if k != tRoot || h != tHeader || !reflect.DeepEqual(ls, lines("Use small commits.", "Done.")) {
		t.Errorf("the object holds %q, %+v, %+v; want the key, the header and the lines", k, h, ls)
	}
	if !m.isKnown(t, objects[0]) {
		t.Errorf("the archive holds no row of the object %s", objects[0])
	}
}

func TestTheObjectHoldsNoPlainText(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bucket")
	b, err := bucket.NewFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	putKey(t, b, testRoot, key1)
	m := newTMachine(t)
	m.appendT(t, tRoot, lines("the zanzibarquokka sleeps"), 100)
	if r := m.deliverT(t, b); r.Put != 1 {
		t.Fatalf("DeliverTranscripts reports %+v, want one object", r)
	}
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, s := range []string{"zanzibarquokka", tRoot, "s-111", "/work/garden", "memcore transcript"} {
			if bytes.Contains(data, []byte(s)) {
				t.Errorf("the file %s of the bucket holds %q in plain bytes", p, s)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestASecondDeliveryPutsNothing(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	m.deliverT(t, b)
	if r := m.deliverT(t, b); r.Put != 0 {
		t.Errorf("a second delivery reports %+v, want nothing", r)
	}
	if got := list(t, b, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v, want one object", got)
	}
}

func TestDeliverPutsAGrownTranscriptWhole(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one", "two"), 100)
	m.deliverT(t, b)
	first := list(t, b, "session/")
	m.appendT(t, tRoot, lines("one", "two", "three"), 200)
	if r := m.deliverT(t, b); r.Put != 1 {
		t.Fatalf("the delivery after a growth reports %+v, want one object", r)
	}
	for _, key := range list(t, b, "session/") {
		if key == first[0] {
			continue
		}
		if _, _, ls := transcriptOf(t, b, key, key1); !reflect.DeepEqual(ls, lines("one", "two", "three")) {
			t.Errorf("the new object holds %v, want every line", ls)
		}
	}
}

func TestAFailedPutKeepsTheRow(t *testing.T) {
	m, folder := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	failure := errors.New("the network is down")
	var puts []string
	b := &hooked{Bucket: folder, put: func(key string, _ []byte) error {
		puts = append(puts, key)
		return failure
	}}
	if _, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, rest); !errors.Is(err, failure) {
		t.Fatalf("DeliverTranscripts returned %v, want the failure of the put", err)
	}
	if len(puts) != 1 || !m.isKnown(t, puts[0]) {
		t.Errorf("after the failed put of %v, the archive holds no row of it", puts)
	}
	// The row stays until a fetch finds no object of it: a delivery puts nothing.
	if r := m.deliverT(t, folder); r.Put != 0 {
		t.Errorf("a delivery after the failed put reports %+v, want nothing", r)
	}
}

func TestDeliverAfterARefillSealsWithTheNewDataKey(t *testing.T) {
	m, folder := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	b := &hooked{Bucket: folder, put: func(string, []byte) error { return errors.New("the network is down") }}
	if _, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, rest); err == nil {
		t.Fatal("DeliverTranscripts returned no error")
	}
	// The person fills an empty bucket with another data key. A fetch drops the row of the lost object, as the
	// fetch of a sync does before its delivery.
	refilled := newBucket(t, testRoot, key2)
	if err := m.a.Prune("session/", nil); err != nil {
		t.Fatal(err)
	}
	if r := m.deliverT(t, refilled); r.Put != 1 {
		t.Fatalf("the delivery into the refilled bucket reports %+v, want one object", r)
	}
	objects := list(t, refilled, "session/")
	if len(objects) != 1 {
		t.Fatalf("session/ holds %v, want one object", objects)
	}
	if _, _, ls := transcriptOf(t, refilled, objects[0], key2); !reflect.DeepEqual(ls, lines("one")) {
		t.Errorf("the object holds %v", ls)
	}
}

func TestDeliverPutsNoCoveredTranscript(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 0)
	m.appendT(t, tGit, lines("one", "two"), 0)
	if r := m.deliverT(t, b); r.Put != 1 {
		t.Errorf("DeliverTranscripts reports %+v, want one object", r)
	}
	objects := list(t, b, "session/")
	if len(objects) != 1 {
		t.Fatalf("session/ holds %v, want one object", objects)
	}
	if k, _, ls := transcriptOf(t, b, objects[0], key1); k != tGit || len(ls) != 2 {
		t.Errorf("the object holds %s with %d lines, want %s with 2", k, len(ls), tGit)
	}
}

func TestDeliverCountsATranscriptThatIsTooLarge(t *testing.T) {
	old := maxTranscriptPlain
	maxTranscriptPlain = 300
	t.Cleanup(func() { maxTranscriptPlain = old })
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines(strings.Repeat("long ", 100)), 100)
	m.appendT(t, "claude/p/s-222.jsonl", lines("short"), 100)
	r := m.deliverT(t, b)
	if r.Put != 1 || r.Large != 1 {
		t.Errorf("DeliverTranscripts reports %+v, want one object and one large transcript", r)
	}
	for _, key := range list(t, b, "session/") {
		if k, _, _ := transcriptOf(t, b, key, key1); k != "claude/p/s-222.jsonl" {
			t.Errorf("the bucket holds the large transcript %s", k)
		}
	}
}

func TestDeliverLeavesATranscriptThatDoesNotRest(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 500)
	r, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, 400)
	if err != nil || r.Put != 0 {
		t.Errorf("DeliverTranscripts at 400 reports %+v, %v; want nothing", r, err)
	}
	if got := list(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing", got)
	}
	if r, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, 500); err != nil || r.Put != 1 {
		t.Errorf("DeliverTranscripts at 500 reports %+v, %v; want one object", r, err)
	}
}

func TestDeliverWithoutADataKeyFails(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot)
	m.appendT(t, tRoot, lines("one"), 100)
	if _, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, rest); !errors.Is(err, sealed.ErrHiddenKey) {
		t.Errorf("DeliverTranscripts without a data key returned %v, want ErrHiddenKey", err)
	}
	if got := list(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing", got)
	}
	// The rows wait for no object: a delivery with a data key puts the transcript.
	putKey(t, b, testRoot, key1)
	if r := m.deliverT(t, b); r.Put != 1 {
		t.Errorf("the delivery with a data key reports %+v, want one object", r)
	}
}

// fetchT runs FetchTranscripts for m, and fails the test on an error.
func (m tmachine) fetchT(t *testing.T, b bucket.Bucket) TranscriptReport {
	t.Helper()
	r, err := FetchTranscripts(context.Background(), m.a, m.st, b, testRoot)
	if err != nil {
		t.Fatalf("FetchTranscripts: %v", err)
	}
	return r
}

// contents returns the header and the lines of each transcript of m as one text each, sorted, and their keys.
func (m tmachine) contents(t *testing.T) ([]string, []string) {
	t.Helper()
	ts, err := m.a.Transcripts("s-")
	if err != nil {
		t.Fatal(err)
	}
	type pair struct{ content, key string }
	var pairs []pair
	for _, tr := range ts {
		ls, err := m.a.Lines(tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, pair{fmt.Sprintf("%+v %+v", tr.Header, ls), tr.Key})
	}
	slices.SortFunc(pairs, func(x, y pair) int { return strings.Compare(x.content, y.content) })
	var cs, ks []string
	for _, p := range pairs {
		cs = append(cs, p.content)
		ks = append(ks, p.key)
	}
	return cs, ks
}

// tcontent returns the text of contents for lines under tHeader.
func tcontent(ls []archive.Line) string {
	return fmt.Sprintf("%+v %+v", tHeader, ls)
}

// putTranscriptPlain compresses plain, seals it with k, puts it under session/ and its name, and returns its key.
func putTranscriptPlain(t *testing.T, b bucket.Bucket, k sealed.DataKey, plain []byte) string {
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
	key := "session/" + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// wantTranscriptRefused checks that a fetch of b into a machine that holds one transcript refuses the object key
// with class, changes no row of the archive, and records no row of the object.
func wantTranscriptRefused(t *testing.T, b bucket.Bucket, key, class string) {
	t.Helper()
	m := newTMachine(t)
	m.appendT(t, "claude/p/s-222.jsonl", lines("kept"), 100)
	before, _ := m.contents(t)
	r := m.fetchT(t, b)
	if len(r.Refused) != 1 || r.Refused[0].Key != key || r.Refused[0].Class != class {
		t.Errorf("FetchTranscripts refused %+v, want %s of the class %s", r.Refused, key, class)
	}
	if after, _ := m.contents(t); !reflect.DeepEqual(after, before) {
		t.Errorf("the refused object changed the archive from %v to %v", before, after)
	}
	if m.isKnown(t, key) {
		t.Errorf("the refused object %s is recorded", key)
	}
	// Each fetch gets it again.
	if r := m.fetchT(t, b); r.Got != 1 || len(r.Refused) != 1 {
		t.Errorf("a second fetch reports %+v, want the refused object again", r)
	}
}

// showing is a bucket whose list of session/ shows only the keys of shown.
type showing struct {
	bucket.Bucket
	shown map[string]bool
}

func (s *showing) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	objects, err := s.Bucket.List(ctx, prefix)
	if err != nil || prefix != "session/" {
		return objects, err
	}
	var out []bucket.Object
	for _, o := range objects {
		if s.shown[o.Key] {
			out = append(out, o)
		}
	}
	return out, nil
}

// fetchInOrder fetches the objects keys of b into a new machine, one more object in each fetch, and returns its
// contents.
func fetchInOrder(t *testing.T, b bucket.Bucket, keys []string) []string {
	t.Helper()
	m := newTMachine(t)
	shown := map[string]bool{}
	for _, key := range keys {
		shown[key] = true
		m.fetchT(t, &showing{Bucket: b, shown: shown})
	}
	got, _ := m.contents(t)
	return got
}

// orders returns each order of 0 to n-1.
func orders(n int) [][]int {
	if n == 0 {
		return [][]int{nil}
	}
	var out [][]int
	for _, o := range orders(n - 1) {
		for i := 0; i <= len(o); i++ {
			out = append(out, append(append(slices.Clone(o[:i]), n-1), o[i:]...))
		}
	}
	return out
}

func TestFetchStoresATranscript(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("Use small commits.", "Done."), 100)
	m1.deliverT(t, b)
	if r := m2.fetchT(t, b); r.Got != 1 || len(r.Refused) != 0 {
		t.Errorf("FetchTranscripts reports %+v, want one object", r)
	}
	if got, keys := m2.contents(t); !reflect.DeepEqual(got, []string{tcontent(lines("Use small commits.", "Done."))}) || keys[0] != tRoot {
		t.Errorf("the archive holds %v under %v", got, keys)
	}
	if hits, err := m2.a.Search([]string{"small"}, 5, archive.Header{}); err != nil || len(hits) != 1 {
		t.Errorf("a search finds %v, %v; want the fetched line", hits, err)
	}
	if !m2.isKnown(t, list(t, b, "session/")[0]) {
		t.Error("the fetched object is not recorded")
	}
}

func TestASecondFetchGetsNothing(t *testing.T) {
	m1, m2, folder := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, folder)
	m2.fetchT(t, folder)
	var requests []string
	b := &hooked{Bucket: folder,
		put: func(key string, _ []byte) error { requests = append(requests, "put "+key); return nil },
		get: func(key string) {
			if strings.HasPrefix(key, "session/") {
				requests = append(requests, "get "+key)
			}
		},
	}
	if r := m2.fetchT(t, b); r.Got != 0 || r.Deleted != 0 || len(requests) != 0 {
		t.Errorf("a second fetch reports %+v after %v, want nothing", r, requests)
	}
	if r := m1.fetchT(t, b); r.Got != 0 || r.Deleted != 0 || len(requests) != 0 {
		t.Errorf("a fetch of the own object reports %+v after %v, want nothing", r, requests)
	}
}

func TestFetchInAnyOrderEndsWithTheLongestTranscript(t *testing.T) {
	m1, b := newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, b)
	short := list(t, b, "session/")[0]
	m1.appendT(t, tRoot, lines("one", "two"), 200)
	m1.deliverT(t, b)
	var long string
	for _, key := range list(t, b, "session/") {
		if key != short {
			long = key
		}
	}
	want := []string{tcontent(lines("one", "two"))}
	for _, order := range [][]string{{short, long}, {long, short}} {
		if got := fetchInOrder(t, b, order); !reflect.DeepEqual(got, want) {
			t.Errorf("the fetch in the order %v ends with %v, want %v", order, got, want)
		}
	}
}

func TestFetchOfTheSameTranscriptFromTwoMachinesStoresItOnce(t *testing.T) {
	m1, m2, m3, b := newTMachine(t), newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	for _, m := range []tmachine{m1, m2} {
		m.appendT(t, tRoot, lines("one", "two"), 100)
		m.deliverT(t, b)
	}
	if got := list(t, b, "session/"); len(got) != 2 {
		t.Fatalf("session/ holds %v, want an object of each machine", got)
	}
	want := []string{tcontent(lines("one", "two"))}
	for _, m := range []tmachine{m1, m2, m3} {
		m.fetchT(t, b)
		if got, keys := m.contents(t); !reflect.DeepEqual(got, want) || keys[0] != tRoot {
			t.Errorf("a machine holds %v under %v, want one transcript under %s", got, keys, tRoot)
		}
		if r := m.deliverT(t, b); r.Put != 0 {
			t.Errorf("a machine delivers %+v after the fetch, want nothing", r)
		}
	}
}

func TestFetchOfVariantsInEachOrderHoldsTheSameContents(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	var keys []string
	for _, c := range []struct {
		key string
		ls  []archive.Line
	}{{tRoot, lines("a")}, {tGit, lines("a", "b")}, {tOther, lines("a", "c")}} {
		m := newTMachine(t)
		m.appendT(t, c.key, c.ls, 0)
		m.deliverT(t, b)
		for _, key := range list(t, b, "session/") {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	want := []string{tcontent(lines("a", "b")), tcontent(lines("a", "c"))}
	slices.Sort(want)
	for _, order := range orders(3) {
		var ordered []string
		for _, i := range order {
			ordered = append(ordered, keys[i])
		}
		if got := fetchInOrder(t, b, ordered); !reflect.DeepEqual(got, want) {
			t.Errorf("the order %v ends with %v, want %v", order, got, want)
		}
	}
}

func TestFetchRefusesAChangedName(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putTranscriptPlain(t, b, key1, archive.EncodeTranscript(tRoot, tHeader, lines("one")))
	data := get(t, b, key)
	if err := b.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	wrong := "session/" + strings.Repeat("0", 64)
	if err := b.Put(context.Background(), wrong, data); err != nil {
		t.Fatal(err)
	}
	wantTranscriptRefused(t, b, wrong, "name")
}

func TestFetchRefusesAnObjectOfAnotherKey(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putTranscriptPlain(t, b, key2, archive.EncodeTranscript(tRoot, tHeader, lines("one")))
	wantTranscriptRefused(t, b, key, "seal")
}

func TestFetchRefusesAnObjectThatIsTooLarge(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	plain := archive.EncodeTranscript(tRoot, tHeader, lines(strings.Repeat("x", sqlstore.MaxObjectPlain)))
	key := putTranscriptPlain(t, b, key1, plain)
	wantTranscriptRefused(t, b, key, "size")
}

func TestFetchRefusesATranscriptWithoutAHeader(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putTranscriptPlain(t, b, key1, []byte("memcore transcript 1\n{\"key\":\""+tRoot+"\"}\n"))
	wantTranscriptRefused(t, b, key, "rows")
}

func TestFetchRefusesATranscriptWithABrokenLine(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	plain := append(archive.EncodeTranscript(tRoot, tHeader, lines("one")), []byte("{\"time\": \n")...)
	key := putTranscriptPlain(t, b, key1, plain)
	wantTranscriptRefused(t, b, key, "rows")
}

func TestFetchRefusesARowObjectUnderSession(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putTranscriptPlain(t, b, key1, goodPlain())
	wantTranscriptRefused(t, b, key, "rows")
}

func TestTheFetchOfRowsRefusesATranscriptObjectUnderLive(t *testing.T) {
	b := newBucket(t, testRoot, key1)
	key := putPlain(t, b, key1, archive.EncodeTranscript(tRoot, tHeader, lines("one")))
	wantRefused(t, b, key, "", "rows")
}

func TestFetchSkipsAnObjectThatIsGone(t *testing.T) {
	m1, m2, folder := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, folder)
	b := &hooked{Bucket: folder, get: func(key string) {
		if strings.HasPrefix(key, "session/") {
			folder.Delete(context.Background(), key) // another machine deletes it after the list
		}
	}}
	if r := m2.fetchT(t, b); r.Got != 0 || len(r.Refused) != 0 {
		t.Errorf("FetchTranscripts reports %+v, want nothing", r)
	}
	if got, _ := m2.contents(t); len(got) != 0 {
		t.Errorf("the archive holds %v", got)
	}
}

func TestAFetchedTranscriptIsNotDeliveredAgain(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, b)
	m2.fetchT(t, b)
	if r := m2.deliverT(t, b); r.Put != 0 {
		t.Errorf("the delivery after the fetch reports %+v, want nothing", r)
	}
}

func TestFetchDropsARowThatTheListLacks(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	m.deliverT(t, b)
	key := list(t, b, "session/")[0]
	if err := b.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	m.fetchT(t, b)
	if m.isKnown(t, key) {
		t.Errorf("the archive keeps the row of the lost object %s", key)
	}
	if r := m.deliverT(t, b); r.Put != 1 {
		t.Errorf("the delivery after the fetch reports %+v, want the transcript again", r)
	}
}

func TestFetchDeletesTheOlderOwnObject(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	m.deliverT(t, b)
	older := list(t, b, "session/")[0]
	m.appendT(t, tRoot, lines("one", "two"), 200)
	m.deliverT(t, b)
	if r := m.fetchT(t, b); r.Deleted != 1 {
		t.Errorf("FetchTranscripts reports %+v, want one delete", r)
	}
	objects := list(t, b, "session/")
	if len(objects) != 1 || objects[0] == older {
		t.Errorf("session/ holds %v, want only the newer object", objects)
	}
	if m.isKnown(t, older) {
		t.Errorf("the archive keeps the row of the deleted %s", older)
	}
	if r := m.fetchT(t, b); r.Deleted != 0 || r.Got != 0 {
		t.Errorf("a second fetch reports %+v, want nothing", r)
	}
}

func TestFetchKeepsTheOlderObjectWhenTheListLacksTheNewerOne(t *testing.T) {
	m, folder := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	m.deliverT(t, folder)
	older := list(t, folder, "session/")[0]
	m.appendT(t, tRoot, lines("one", "two"), 200)
	m.deliverT(t, folder)
	b := &showing{Bucket: folder, shown: map[string]bool{older: true}}
	if r := m.fetchT(t, b); r.Deleted != 0 {
		t.Errorf("FetchTranscripts reports %+v, want no delete", r)
	}
	if got := list(t, folder, "session/"); !slices.Contains(got, older) {
		t.Errorf("session/ holds %v, want the older object kept", got)
	}
}

func TestFetchDeletesNoObjectOfAnotherMachine(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, b)
	theirs := list(t, b, "session/")[0]
	m2.fetchT(t, b)
	m2.appendT(t, tRoot, lines("one", "two"), 200)
	if r := m2.deliverT(t, b); r.Put != 1 {
		t.Fatalf("the delivery of the grown transcript reports %+v", r)
	}
	for _, m := range []tmachine{m2, m1, m2} {
		if r := m.fetchT(t, b); r.Deleted != 0 {
			t.Errorf("a fetch reports %+v, want no delete", r)
		}
	}
	if got := list(t, b, "session/"); len(got) != 2 || !slices.Contains(got, theirs) {
		t.Errorf("session/ holds %v, want both objects", got)
	}
}

func TestFetchDeletesTheOwnObjectOfACoveredTranscript(t *testing.T) {
	m, b := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	m.deliverT(t, b)
	covered := list(t, b, "session/")[0]
	// The person imports a variant that extends the transcript: the delivery merges the family, and puts the variant.
	m.appendT(t, tGit, lines("one", "two"), 0)
	if r := m.deliverT(t, b); r.Put != 1 {
		t.Fatalf("the delivery of the variant reports %+v", r)
	}
	if r := m.fetchT(t, b); r.Deleted != 1 {
		t.Errorf("FetchTranscripts reports %+v, want one delete", r)
	}
	objects := list(t, b, "session/")
	if len(objects) != 1 || objects[0] == covered {
		t.Fatalf("session/ holds %v, want only the object of the variant", objects)
	}
	if k, _, _ := transcriptOf(t, b, objects[0], key1); k != tGit {
		t.Errorf("the object left holds %s, want %s", k, tGit)
	}
}

func TestARefusedObjectHoldsBackNoOtherObject(t *testing.T) {
	m1, m2, b := newTMachine(t), newTMachine(t), newBucket(t, testRoot, key1)
	var refused []string
	for i := 1; i <= 40; i++ {
		key := "session/" + strings.Repeat("0", i)
		if err := b.Put(context.Background(), key, []byte("not an object")); err != nil {
			t.Fatal(err)
		}
		refused = append(refused, key)
	}
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, b)
	good := list(t, b, "session/")
	if good[0] != refused[0] {
		t.Fatalf("the refused objects do not sort first: %v", good)
	}
	r := m2.fetchT(t, b)
	if len(r.Refused) != len(refused) {
		t.Errorf("FetchTranscripts refused %d objects, want %d", len(r.Refused), len(refused))
	}
	if got, _ := m2.contents(t); !reflect.DeepEqual(got, []string{tcontent(lines("one"))}) {
		t.Errorf("the archive holds %v, want the good transcript", got)
	}
}

// storingFailure is a bucket whose put of an object under session/ stores it, and then returns err.
type storingFailure struct {
	bucket.Bucket
	err error
}

func (s *storingFailure) Put(ctx context.Context, key string, body []byte) error {
	if err := s.Bucket.Put(ctx, key, body); err != nil {
		return err
	}
	if strings.HasPrefix(key, "session/") {
		return s.err
	}
	return nil
}

func TestAPutThatStoresAndThenFailsKeepsItsObjectOwn(t *testing.T) {
	m, folder := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	failure := errors.New("the answer was lost")
	if _, err := DeliverTranscripts(context.Background(), m.a, m.st, &storingFailure{Bucket: folder, err: failure}, testRoot, rest); !errors.Is(err, failure) {
		t.Fatalf("DeliverTranscripts returned %v, want the failure", err)
	}
	stored := list(t, folder, "session/")
	if len(stored) != 1 {
		t.Fatalf("session/ holds %v, want the stored object", stored)
	}
	if r := m.fetchT(t, folder); r.Got != 0 || r.Deleted != 0 || !m.isKnown(t, stored[0]) {
		t.Errorf("the fetch after the lost answer reports %+v, want the own object kept and known", r)
	}
	m.appendT(t, tRoot, lines("one", "two"), 200)
	m.deliverT(t, folder)
	if r := m.fetchT(t, folder); r.Deleted != 1 {
		t.Errorf("the fetch after the growth reports %+v, want the older own object deleted", r)
	}
	if got := list(t, folder, "session/"); len(got) != 1 || got[0] == stored[0] {
		t.Errorf("session/ holds %v, want only the newer object", got)
	}
}

func TestAFailedPutThenGrowthWaitsForTheRest(t *testing.T) {
	m, folder := newTMachine(t), newBucket(t, testRoot, key1)
	m.appendT(t, tRoot, lines("one"), 100)
	b := &hooked{Bucket: folder, put: func(string, []byte) error { return errors.New("the network is down") }}
	if _, err := DeliverTranscripts(context.Background(), m.a, m.st, b, testRoot, rest); err == nil {
		t.Fatal("DeliverTranscripts returned no error")
	}
	m.fetchT(t, folder)
	// The session goes on: its source file changed at 500.
	m.appendT(t, tRoot, lines("one", "two"), 500)
	if r, err := DeliverTranscripts(context.Background(), m.a, m.st, folder, testRoot, 400); err != nil || r.Put != 0 {
		t.Errorf("the delivery at 400 reports %+v, %v; want nothing until the transcript rests", r, err)
	}
	if r, err := DeliverTranscripts(context.Background(), m.a, m.st, folder, testRoot, 500); err != nil || r.Put != 1 {
		t.Fatalf("the delivery at 500 reports %+v, %v; want one object", r, err)
	}
	objects := list(t, folder, "session/")
	if len(objects) != 1 {
		t.Fatalf("session/ holds %v, want one object", objects)
	}
	if _, _, ls := transcriptOf(t, folder, objects[0], key1); len(ls) != 2 {
		t.Errorf("the object holds %d lines, want 2", len(ls))
	}
}

// counting is a bucket that records each request, as its kind and its key or prefix.
type counting struct {
	bucket.Bucket
	requests []string
}

func (c *counting) Put(ctx context.Context, key string, body []byte) error {
	c.requests = append(c.requests, "put "+key)
	return c.Bucket.Put(ctx, key, body)
}

func (c *counting) Get(ctx context.Context, key string) ([]byte, error) {
	c.requests = append(c.requests, "get "+key)
	return c.Bucket.Get(ctx, key)
}

func (c *counting) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	c.requests = append(c.requests, "list "+prefix)
	return c.Bucket.List(ctx, prefix)
}

func (c *counting) Delete(ctx context.Context, key string) error {
	c.requests = append(c.requests, "delete "+key)
	return c.Bucket.Delete(ctx, key)
}

func TestAFailedGetOfAKeySendsNoRequestUnderSession(t *testing.T) {
	m1, m2, folder := newTMachine(t), newTMachine(t), newBucket(t, testRoot)
	low := putKey(t, folder, testRoot, key1)
	high := putKey(t, folder, testRoot, key2)
	m1.appendT(t, tRoot, lines("one"), 100)
	m1.deliverT(t, folder)
	failure := errors.New("the network is down")
	c := &counting{Bucket: &failingGet{Bucket: folder, key: low, err: failure}}
	if _, err := FetchTranscripts(context.Background(), m2.a, m2.st, c, testRoot); !errors.Is(err, failure) {
		t.Fatalf("FetchTranscripts returned %v, want the failure of the get", err)
	}
	want := []string{"list keys/"}
	for _, k := range list(t, folder, "keys/") {
		want = append(want, "get "+k)
	}
	if !reflect.DeepEqual(c.requests, want) {
		t.Errorf("FetchTranscripts sent %v, want %v: the key objects, and no request under session/", c.requests, want)
	}
	if n, err := m2.st.SeenKeyNumber(); err != nil || n != 2 {
		t.Errorf("the store saw the key number %d, %v; want 2 of %s", n, err, high)
	}
}
