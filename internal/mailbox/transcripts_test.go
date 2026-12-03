package mailbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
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
