package archive

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The keys of a family in the tests of the sync: the root, a variant with a short hash of git, and another variant.
const (
	rootKey  = "claude/p/s-111.jsonl"
	gitKey   = "claude/p/s-111.0a1b2c3d.jsonl"
	otherKey = "claude/p/s-111.feedface.jsonl"
)

// receiveOK receives the transcript object name, and fails the test on an error.
func receiveOK(t *testing.T, a *Archive, name, key string, h Header, lines []Line) int {
	t.Helper()
	n, err := a.Receive(name, key, h, lines)
	if err != nil {
		t.Fatalf("receive %s: %v", name, err)
	}
	return n
}

// unsentOK returns the keys of the unsent transcripts that rest at before, and fails the test on an error.
func unsentOK(t *testing.T, a *Archive, before int64) []string {
	t.Helper()
	ts, err := a.Unsent(before)
	if err != nil {
		t.Fatalf("Unsent: %v", err)
	}
	var out []string
	for _, tr := range ts {
		out = append(out, tr.Key)
	}
	return out
}

// everything is a time after each time of the tests.
const everything = int64(1) << 62

// content returns a text for the header and the lines of one transcript, for the comparison of sets.
func content(h Header, lines []Line) string {
	return fmt.Sprintf("%+v %+v", h, lines)
}

// contents returns the content of each transcript of a, sorted, and their keys in the same order.
func contents(t *testing.T, a *Archive) ([]string, []string) {
	t.Helper()
	rows, err := a.db.Query(`SELECT ` + transcriptColumns + ` FROM transcript ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	all, err := scanTranscripts(rows)
	if err != nil {
		t.Fatal(err)
	}
	type pair struct{ content, key string }
	var pairs []pair
	for _, tr := range all {
		lines, err := a.Lines(tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(lines) != tr.Lines {
			t.Errorf("the transcript %s counts %d lines, and holds %d", tr.Key, tr.Lines, len(lines))
		}
		pairs = append(pairs, pair{content(tr.Header, lines), tr.Key})
	}
	slices.SortFunc(pairs, func(x, y pair) int { return strings.Compare(x.content, y.content) })
	var cs, ks []string
	for _, p := range pairs {
		cs = append(cs, p.content)
		ks = append(ks, p.key)
	}
	return cs, ks
}

// objectRow returns the key, the lines and own of the row of object name, and false when the archive holds none.
func objectRow(t *testing.T, a *Archive, name string) (string, int, bool, bool) {
	t.Helper()
	var key string
	var lines int
	var own bool
	err := a.db.QueryRow(`SELECT key, lines, own FROM object WHERE name = ?`, name).Scan(&key, &lines, &own)
	if err != nil {
		return "", 0, false, false
	}
	return key, lines, own, true
}

// searchFiles returns the files of dir whose bytes hold marker.
func searchFiles(t *testing.T, dir, marker string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte(marker)) {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRootCutsAtTheFirstDot(t *testing.T) {
	for _, c := range []struct{ key, want string }{
		{rootKey, rootKey},
		{gitKey, rootKey},
		{"claude/p/s-111." + strings.Repeat("ab", 32) + ".jsonl", rootKey},
		{"claude/p/s-111.one.two.jsonl", rootKey},
		{"claude/p.q/s-111.0a1b2c3d.jsonl", "claude/p.q/s-111.jsonl"},
		{"claude/p/s-111/subagents/agent-1.jsonl", "claude/p/s-111/subagents/agent-1.jsonl"},
	} {
		if got := Root(c.key); got != c.want {
			t.Errorf("Root(%q) = %q, want %q", c.key, got, c.want)
		}
	}
}

func TestEncodeAndDecodeATranscript(t *testing.T) {
	h := Header{Agent: "claude", Session: "s-111", Parent: "s-000", Dir: "/work/garden", Source: "cli"}
	lines := says("Use <small> commits & tags.", "Done.")
	plain := EncodeTranscript(rootKey, h, lines)
	if !bytes.HasPrefix(plain, []byte("memcore transcript 1\n{\"key\":\""+rootKey+"\"}\n")) {
		t.Errorf("the plain bytes start with %q, want the first line and the key", plain)
	}
	if !bytes.Contains(plain, []byte("<small> commits & tags")) {
		t.Errorf("the plain bytes escape the text: %q", plain)
	}
	key, gh, gl, err := DecodeTranscript(plain)
	if err != nil || key != rootKey || gh != h || !reflect.DeepEqual(gl, lines) {
		t.Errorf("DecodeTranscript = %q, %+v, %+v, %v; want the key, the header and the lines", key, gh, gl, err)
	}
}

func TestEncodeAndDecodeAKeyWithALineBreak(t *testing.T) {
	key := "claude/p/s\n111.jsonl"
	plain := EncodeTranscript(key, mainHeader, says("hello"))
	if n := bytes.Count(plain, []byte("\n")); n != 4 {
		t.Errorf("the plain bytes hold %d line breaks, want 4: %q", n, plain)
	}
	got, _, _, err := DecodeTranscript(plain)
	if err != nil || got != key {
		t.Errorf("DecodeTranscript = %q, %v; want %q", got, err, key)
	}
}

func TestDecodeRefusesAnotherFirstLine(t *testing.T) {
	good := EncodeTranscript(rootKey, mainHeader, says("hello"))
	for name, plain := range map[string][]byte{
		"a row object":    append([]byte("memcore object 1\n"), good[len("memcore transcript 1\n"):]...),
		"another version": append([]byte("memcore transcript 2\n"), good[len("memcore transcript 1\n"):]...),
		"no line break":   []byte("memcore transcript 1"),
		"nothing":         nil,
	} {
		if _, _, _, err := DecodeTranscript(plain); err == nil {
			t.Errorf("DecodeTranscript of %s returned no error", name)
		}
	}
}

func TestDecodeRefusesAnEmptyKey(t *testing.T) {
	for name, plain := range map[string][]byte{
		"an empty key":     EncodeTranscript("", mainHeader, says("hello")),
		"no field key":     []byte("memcore transcript 1\n{}\n" + `{"agent":"claude"}` + "\n" + `{"time":"t","who":"you","text":"x"}` + "\n"),
		"a key of no JSON": []byte("memcore transcript 1\nkey\n" + `{"agent":"claude"}` + "\n" + `{"time":"t","who":"you","text":"x"}` + "\n"),
		"no header":        []byte("memcore transcript 1\n{\"key\":\"a/b.jsonl\"}\n"),
		"a broken line":    []byte("memcore transcript 1\n{\"key\":\"a/b.jsonl\"}\n" + `{"agent":"claude"}` + "\n{\"time\":\n"),
		"a line of null":   []byte("memcore transcript 1\n{\"key\":\"a/b.jsonl\"}\n" + `{"agent":"claude"}` + "\nnull\n"),
		"an empty line":    []byte("memcore transcript 1\n{\"key\":\"a/b.jsonl\"}\n" + `{"agent":"claude"}` + "\n{}\n"),
		"a line of no who": []byte("memcore transcript 1\n{\"key\":\"a/b.jsonl\"}\n" + `{"agent":"claude"}` + "\n" + `{"time":"t","text":"x"}` + "\n"),
		"a later null":     []byte("memcore transcript 1\n{\"key\":\"a/b.jsonl\"}\n" + `{"agent":"claude"}` + "\n" + `{"time":"t","who":"you","text":"x"}` + "\nnull\n"),
	} {
		if _, _, _, err := DecodeTranscript(plain); err == nil {
			t.Errorf("DecodeTranscript of %s returned no error", name)
		}
	}
}

func TestUnsentHoldsANewTranscript(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), &SourceFile{PathHash: "h1", Size: 1, MTime: 100})
	if got := unsentOK(t, a, 100); !reflect.DeepEqual(got, []string{rootKey}) {
		t.Errorf("Unsent = %v, want %s", got, rootKey)
	}
}

func TestUnsentLeavesOutATranscriptThatDoesNotRest(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), &SourceFile{PathHash: "h1", Size: 1, MTime: 100})
	// A second source file of the same transcript changed later.
	appendOK(t, a, rootKey, mainHeader, says("one", "two"), &SourceFile{PathHash: "h2", Size: 1, MTime: 300})
	if got := unsentOK(t, a, 200); len(got) != 0 {
		t.Errorf("Unsent at 200 = %v, want nothing", got)
	}
	if got := unsentOK(t, a, 300); !reflect.DeepEqual(got, []string{rootKey}) {
		t.Errorf("Unsent at 300 = %v, want %s", got, rootKey)
	}
}

func TestUnsentHoldsAnImportedTranscript(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, gitKey, mainHeader, says("one"), nil)
	if got := unsentOK(t, a, 0); !reflect.DeepEqual(got, []string{gitKey}) {
		t.Errorf("Unsent = %v, want the imported %s, which has no source file", got, gitKey)
	}
}

func TestUnsentHoldsATranscriptThatGrew(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one", "two"), nil)
	if err := a.RecordOwn("session/o1", rootKey, 2); err != nil {
		t.Fatal(err)
	}
	if got := unsentOK(t, a, everything); len(got) != 0 {
		t.Errorf("Unsent after the record = %v, want nothing", got)
	}
	appendOK(t, a, rootKey, mainHeader, says("one", "two", "three"), nil)
	if got := unsentOK(t, a, everything); !reflect.DeepEqual(got, []string{rootKey}) {
		t.Errorf("Unsent after a growth = %v, want %s", got, rootKey)
	}
}

func TestReceiveStoresATranscript(t *testing.T) {
	a := newArchive(t)
	if n := receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one", "two")); n != 2 {
		t.Errorf("Receive added %d lines, want 2", n)
	}
	if got := linesOf(t, a, rootKey); !reflect.DeepEqual(got, says("one", "two")) {
		t.Errorf("the lines are %v", got)
	}
	if key, lines, own, ok := objectRow(t, a, "session/o1"); !ok || key != rootKey || lines != 2 || own {
		t.Errorf("the row of the object is %q, %d, %v, %v; want %s, 2, not own", key, lines, own, ok, rootKey)
	}
	if got := texts(search(t, a, "two")); !reflect.DeepEqual(got, []string{"two"}) {
		t.Errorf("a search finds %v, want the received line", got)
	}
}

func TestReceiveOfFewerLinesAddsNothing(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one", "two"), nil)
	if n := receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one")); n != 0 {
		t.Errorf("Receive added %d lines, want none", n)
	}
	if got, _ := contents(t, a); len(got) != 1 {
		t.Errorf("the archive holds %v, want one transcript", got)
	}
	if key, lines, _, ok := objectRow(t, a, "session/o1"); !ok || key != rootKey || lines != 1 {
		t.Errorf("the row of the object is %q, %d, %v; want %s and 1", key, lines, ok, rootKey)
	}
}

func TestReceiveExtendsATranscript(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	if n := receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one", "two")); n != 1 {
		t.Errorf("Receive added %d lines, want 1", n)
	}
	if got := linesOf(t, a, rootKey); !reflect.DeepEqual(got, says("one", "two")) {
		t.Errorf("the lines are %v", got)
	}
}

func TestReceiveOfOtherLinesMakesAVariant(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one", "two"), nil)
	receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one", "other"))
	variant := "claude/p/s-111." + contentHash(mainHeader, says("one", "other")) + ".jsonl"
	if got := linesOf(t, a, variant); !reflect.DeepEqual(got, says("one", "other")) {
		t.Errorf("the variant holds %v", got)
	}
	if key, _, _, _ := objectRow(t, a, "session/o1"); key != variant {
		t.Errorf("the row of the object names %q, want %q", key, variant)
	}
}

func TestReceiveOfAVariantFindsTheTranscriptOfTheRoot(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	receiveOK(t, a, "session/o1", gitKey, mainHeader, says("one", "two"))
	if _, keys := contents(t, a); !reflect.DeepEqual(keys, []string{rootKey}) {
		t.Errorf("the archive holds %v, want only %s", keys, rootKey)
	}
	if got := linesOf(t, a, rootKey); !reflect.DeepEqual(got, says("one", "two")) {
		t.Errorf("the lines are %v", got)
	}
}

func TestReceiveOfTheRootFindsAVariant(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, gitKey, mainHeader, says("one"), nil)
	receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one", "two"))
	if _, keys := contents(t, a); !reflect.DeepEqual(keys, []string{gitKey}) {
		t.Errorf("the archive holds %v, want only %s", keys, gitKey)
	}
}

func TestReceiveExtendsTheLongestTranscript(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	appendOK(t, a, gitKey, mainHeader, says("one", "two"), nil)
	receiveOK(t, a, "session/o1", otherKey, mainHeader, says("one", "two", "three"))
	if got := linesOf(t, a, gitKey); !reflect.DeepEqual(got, says("one", "two", "three")) {
		t.Errorf("the longest transcript holds %v, want the three lines", got)
	}
	if _, keys := contents(t, a); !reflect.DeepEqual(keys, []string{gitKey}) {
		t.Errorf("the archive holds %v, want only %s", keys, gitKey)
	}

	// Two of the same length: the one stored first gets the rest.
	a = newArchive(t)
	appendOK(t, a, gitKey, mainHeader, says("one"), nil)
	appendOK(t, a, otherKey, mainHeader, says("one"), nil)
	receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one", "two"))
	if _, keys := contents(t, a); !reflect.DeepEqual(keys, []string{gitKey}) {
		t.Errorf("the archive holds %v, want only %s, which was stored first", keys, gitKey)
	}
}

func TestReceiveDeletesACoveredTranscript(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	receiveOK(t, a, "session/o1", gitKey, mainHeader, says("one", "two", "three"))
	appendOK(t, a, otherKey, mainHeader, says("one", "two"), nil)
	receiveOK(t, a, "session/o2", otherKey, mainHeader, says("one", "two"))
	if got, keys := contents(t, a); len(got) != 1 || keys[0] != rootKey {
		t.Errorf("the archive holds %v, want only %s with three lines", keys, rootKey)
	}
	if key, _, _, _ := objectRow(t, a, "session/o2"); key != rootKey {
		t.Errorf("the row of the object names %q, want %q", key, rootKey)
	}
}

// receiveAll receives each content of objects into a new archive in the order of order, and returns the contents.
func receiveAll(t *testing.T, objects []struct {
	key   string
	lines []Line
}, order []int) []string {
	t.Helper()
	a := newArchive(t)
	for _, i := range order {
		receiveOK(t, a, fmt.Sprintf("session/o%d", i), objects[i].key, mainHeader, objects[i].lines)
	}
	got, _ := contents(t, a)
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
			next := append(append(slices.Clone(o[:i]), n-1), o[i:]...)
			out = append(out, next)
		}
	}
	return out
}

func TestReceiveInEachOrderHoldsTheSameContents(t *testing.T) {
	objects := []struct {
		key   string
		lines []Line
	}{
		{rootKey, says("a")},
		{gitKey, says("a", "b")},
		{otherKey, says("a", "c")},
	}
	want := []string{content(mainHeader, says("a", "b")), content(mainHeader, says("a", "c"))}
	slices.Sort(want)
	all := orders(len(objects))
	if len(all) != 6 {
		t.Fatalf("%d orders, want 6", len(all))
	}
	for _, order := range all {
		if got := receiveAll(t, objects, order); !reflect.DeepEqual(got, want) {
			t.Errorf("the order %v ends with %v, want %v", order, got, want)
		}
	}
}

func TestReceiveFromAnImportedArchiveInBothOrders(t *testing.T) {
	a, b, c, d := Line{Time: "1", Who: "you", Text: "a"}, Line{Time: "2", Who: "agent", Text: "b"}, Line{Time: "2", Who: "agent", Text: "c"}, Line{Time: "3", Who: "you", Text: "d"}
	want := []string{content(mainHeader, []Line{a, c}), content(mainHeader, []Line{a, b, d})}
	slices.Sort(want)
	for _, first := range []bool{true, false} {
		arch := newArchive(t)
		appendOK(t, arch, rootKey, mainHeader, []Line{a}, nil)
		appendOK(t, arch, gitKey, mainHeader, []Line{a, b}, nil)
		objects := []func(){
			func() { receiveOK(t, arch, "session/o1", gitKey, mainHeader, []Line{a, c}) },
			func() { receiveOK(t, arch, "session/o2", rootKey, mainHeader, []Line{a, b, d}) },
		}
		if !first {
			slices.Reverse(objects)
		}
		for _, receive := range objects {
			receive()
		}
		if got, keys := contents(t, arch); !reflect.DeepEqual(got, want) {
			t.Errorf("with the first object first %v, the archive holds %v under %v, want %v", first, got, keys, want)
		}
	}
}

// exchange delivers each unsent transcript of from into to, as a fetch receives them.
func exchange(t *testing.T, from, to *Archive, prefix string) {
	t.Helper()
	ts, err := from.Unsent(everything)
	if err != nil {
		t.Fatal(err)
	}
	for i, tr := range ts {
		lines, err := from.Lines(tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("session/%s%d", prefix, i)
		if err := from.RecordOwn(name, tr.Key, len(lines)); err != nil {
			t.Fatal(err)
		}
		receiveOK(t, to, name, tr.Key, tr.Header, lines)
	}
}

func TestTwoArchivesWithOtherImportsEndWithTheSameSet(t *testing.T) {
	x, y := newArchive(t), newArchive(t)
	appendOK(t, x, rootKey, mainHeader, says("a"), nil)
	appendOK(t, x, gitKey, mainHeader, says("a", "b"), nil)
	appendOK(t, y, rootKey, mainHeader, says("a", "c"), nil)
	appendOK(t, y, otherKey, mainHeader, says("a", "b", "d"), nil)
	appendOK(t, y, gitKey, mainHeader, says("a"), nil)
	exchange(t, x, y, "x")
	exchange(t, y, x, "y")
	exchange(t, x, y, "x2")
	gx, kx := contents(t, x)
	gy, ky := contents(t, y)
	want := []string{content(mainHeader, says("a", "b", "d")), content(mainHeader, says("a", "c"))}
	slices.Sort(want)
	if !reflect.DeepEqual(gx, want) || !reflect.DeepEqual(gy, want) {
		t.Errorf("the archives hold %v under %v and %v under %v, want %v in each", gx, kx, gy, ky, want)
	}
	for _, a := range []*Archive{x, y} {
		if got := unsentOK(t, a, everything); len(got) != 0 {
			t.Errorf("after the exchange, an archive holds the unsent %v", got)
		}
	}
}

func TestAHeaderThatDiffersIsNotCovered(t *testing.T) {
	a := newArchive(t)
	other := Header{Agent: "claude", Session: "s-111", Dir: "/work/barn"}
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	appendOK(t, a, gitKey, other, says("one", "two"), nil)
	if err := a.Merge(rootKey); err != nil {
		t.Fatal(err)
	}
	if _, keys := contents(t, a); len(keys) != 2 {
		t.Errorf("the archive holds %v, want both transcripts", keys)
	}
	receiveOK(t, a, "session/o1", rootKey, other, says("one", "two", "three"))
	if got := linesOf(t, a, rootKey); !reflect.DeepEqual(got, says("one")) {
		t.Errorf("the transcript of another header holds %v, want one line", got)
	}
	if got := linesOf(t, a, gitKey); len(got) != 3 {
		t.Errorf("the transcript of the same header holds %v, want three lines", got)
	}
}

func TestMergeMovesTheObjectsAndTheSourceFiles(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), &SourceFile{PathHash: "h1", Size: 1, MTime: 1})
	if err := a.RecordOwn("session/o1", rootKey, 1); err != nil {
		t.Fatal(err)
	}
	appendOK(t, a, gitKey, mainHeader, says("one", "two"), nil)
	if err := a.Merge(rootKey); err != nil {
		t.Fatal(err)
	}
	if _, keys := contents(t, a); !reflect.DeepEqual(keys, []string{gitKey}) {
		t.Errorf("the archive holds %v, want only %s", keys, gitKey)
	}
	if s, ok, err := a.SourceFile("h1"); err != nil || !ok || s.Key != gitKey {
		t.Errorf("the source file names %q, %v, %v; want %s", s.Key, ok, err, gitKey)
	}
	if key, lines, own, ok := objectRow(t, a, "session/o1"); !ok || key != gitKey || lines != 1 || !own {
		t.Errorf("the row of the object is %q, %d, %v, %v; want %s, 1, own", key, lines, own, ok, gitKey)
	}
	if got := texts(search(t, a, "one")); len(got) != 1 {
		t.Errorf("a search finds %v, want one line", got)
	}
}

func TestMergeKeepsTheFirstOfTwoEqualTranscripts(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, gitKey, mainHeader, says("one"), nil)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	if err := a.Merge(rootKey); err != nil {
		t.Fatal(err)
	}
	if _, keys := contents(t, a); !reflect.DeepEqual(keys, []string{gitKey}) {
		t.Errorf("the archive holds %v, want only %s, which was stored first", keys, gitKey)
	}
}

func TestUnsentHoldsNoCoveredTranscript(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	appendOK(t, a, gitKey, mainHeader, says("one", "two"), nil)
	if got := unsentOK(t, a, everything); !reflect.DeepEqual(got, []string{gitKey}) {
		t.Errorf("Unsent = %v, want only %s", got, gitKey)
	}
	if _, keys := contents(t, a); !reflect.DeepEqual(keys, []string{gitKey}) {
		t.Errorf("the archive holds %v after Unsent, want only %s", keys, gitKey)
	}
}

func TestADeletedLineIsInNoFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "zanzibarquokka"
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	appendOK(t, a, gitKey, mainHeader, says("one", "the "+marker+" word"), nil)
	appendOK(t, a, otherKey, mainHeader, says("other"), nil)
	if got := searchFiles(t, dir, marker); len(got) == 0 {
		t.Fatalf("no file holds the marker before the delete")
	}
	// The merge deletes a covered transcript with deleteTranscript. A covered transcript holds no line of its own,
	// so the test deletes a transcript with a line that no other holds.
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := tx.QueryRow(`SELECT id FROM transcript WHERE key = ?`, gitKey).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := deleteTranscript(tx, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := search(t, a, marker); len(got) != 0 {
		t.Errorf("a search finds %v after the delete", got)
	}
	if got := texts(search(t, a, "one")); len(got) != 1 {
		t.Errorf("a search finds %v, want the line of the other transcript", got)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if got := searchFiles(t, dir, marker); len(got) != 0 {
		t.Errorf("the files %v hold the deleted word", got)
	}
}

func TestOpenSetsTheSecureDeleteOfTheIndex(t *testing.T) {
	a := newArchive(t)
	var v int
	if err := a.db.QueryRow(`SELECT v FROM line_fts_config WHERE k = 'secure-delete'`).Scan(&v); err != nil || v != 1 {
		t.Errorf("the option secure-delete of line_fts is %d, %v; want 1", v, err)
	}
}

func TestAReceivedTranscriptIsNotUnsent(t *testing.T) {
	a := newArchive(t)
	receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one", "two"))
	if got := unsentOK(t, a, everything); len(got) != 0 {
		t.Errorf("Unsent = %v, want nothing", got)
	}
}

func TestAReceivedTranscriptThatGrewHereIsUnsent(t *testing.T) {
	a := newArchive(t)
	receiveOK(t, a, "session/o1", rootKey, mainHeader, says("one", "two"))
	appendOK(t, a, rootKey, mainHeader, says("one", "two", "three"), nil)
	if got := unsentOK(t, a, everything); !reflect.DeepEqual(got, []string{rootKey}) {
		t.Errorf("Unsent = %v, want %s", got, rootKey)
	}
}

func TestSupersededNamesTheOlderOwnObject(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one", "two", "three"), nil)
	for name, lines := range map[string]int{"session/o1": 1, "session/o2": 2, "session/o3": 3} {
		if err := a.RecordOwn(name, rootKey, lines); err != nil {
			t.Fatal(err)
		}
	}
	got, err := a.Superseded()
	if err != nil || !reflect.DeepEqual(got, []string{"session/o1", "session/o2"}) {
		t.Errorf("Superseded = %v, %v; want o1 and o2", got, err)
	}
	if err := a.Drop(got); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Superseded(); err != nil || len(got) != 0 {
		t.Errorf("Superseded after the drop = %v, %v; want nothing", got, err)
	}
	if _, _, _, ok := objectRow(t, a, "session/o3"); !ok {
		t.Errorf("the drop removed the newest row")
	}
}

func TestSupersededLeavesAnObjectOfAnotherMachine(t *testing.T) {
	a := newArchive(t)
	receiveOK(t, a, "session/theirs1", rootKey, mainHeader, says("one"))
	appendOK(t, a, rootKey, mainHeader, says("one", "two"), nil)
	if err := a.RecordOwn("session/mine", rootKey, 2); err != nil {
		t.Fatal(err)
	}
	receiveOK(t, a, "session/theirs2", rootKey, mainHeader, says("one", "two", "three"))
	if got, err := a.Superseded(); err != nil || len(got) != 0 {
		t.Errorf("Superseded = %v, %v; want nothing: only an own object supersedes an own object", got, err)
	}
}

func TestPruneMakesATranscriptUnsent(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("two"), nil)
	if err := a.RecordOwn("session/o1", rootKey, 1); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordOwn("session/o2", "claude/p/s-222.jsonl", 1); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordOwn("other/o3", rootKey, 1); err != nil {
		t.Fatal(err)
	}
	known, err := a.Known([]string{"session/o1", "session/o2", "session/o4"})
	if err != nil || !reflect.DeepEqual(known, map[string]bool{"session/o1": true, "session/o2": true}) {
		t.Errorf("Known = %v, %v; want o1 and o2", known, err)
	}
	if err := a.Prune("session/", []string{"session/o2", "session/o9"}); err != nil {
		t.Fatal(err)
	}
	if got := unsentOK(t, a, everything); !reflect.DeepEqual(got, []string{rootKey}) {
		t.Errorf("Unsent after the prune = %v, want %s", got, rootKey)
	}
	if _, _, _, ok := objectRow(t, a, "other/o3"); !ok {
		t.Errorf("the prune of session/ dropped a row of another folder")
	}
}
