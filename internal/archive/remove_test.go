package archive

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// removeOK removes the family of root at when, and fails the test on an error.
func removeOK(t *testing.T, a *Archive, root string, when int64) int {
	t.Helper()
	n, err := a.Remove(root, when)
	if err != nil {
		t.Fatalf("remove %s: %v", root, err)
	}
	return n
}

// unsentRemovals returns the unsent removals of a, and fails the test on an error.
func unsentRemovals(t *testing.T, a *Archive) []Removal {
	t.Helper()
	rs, err := a.UnsentRemovals()
	if err != nil {
		t.Fatalf("UnsentRemovals: %v", err)
	}
	return rs
}

// removedRow returns the time and the mark of the cleanup of the row of removed for root, and false when the
// archive holds none.
func removedRow(t *testing.T, a *Archive, root string) (int64, bool, bool) {
	t.Helper()
	var when int64
	var scrubbed bool
	err := a.db.QueryRow(`SELECT time, scrubbed FROM removed WHERE key = ?`, root).Scan(&when, &scrubbed)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return when, scrubbed, true
}

// allKeys returns the key of each transcript of a, in the order of their store.
func allKeys(t *testing.T, a *Archive) []string {
	t.Helper()
	_, ks := contents(t, a)
	return ks
}

// The markers of the tests of a removal: a text of a whole line, and a word inside another line.
const (
	removedText = "the marmalade quokka sleeps in the zanzibar attic"
	removedWord = "xylophonebadger"
)

func TestRemoveDeletesTheFamily(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one", "two"), nil)
	appendOK(t, a, otherKey, mainHeader, says("other"), nil)
	if n := removeOK(t, a, rootKey, 100); n != 2 {
		t.Errorf("Remove deleted %d transcripts, want 2", n)
	}
	if got := allKeys(t, a); len(got) != 0 {
		t.Errorf("the archive holds %v after the removal, want nothing", got)
	}
	if f, err := a.Family(rootKey); err != nil || len(f) != 0 {
		t.Errorf("Family = %v, %v; want nothing", f, err)
	}
	var lines int
	if err := a.db.QueryRow(`SELECT count(*) FROM line`).Scan(&lines); err != nil || lines != 0 {
		t.Errorf("the table line holds %d rows, %v; want none", lines, err)
	}
}

func TestRemoveDeletesAVariantWithAShortHash(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, gitKey, mainHeader, says("imported"), nil)
	f, err := a.Family(Root(gitKey))
	if err != nil || len(f) != 1 || f[0].Key != gitKey {
		t.Fatalf("Family = %v, %v; want the variant", f, err)
	}
	if n := removeOK(t, a, Root(gitKey), 100); n != 1 {
		t.Errorf("Remove deleted %d transcripts, want 1", n)
	}
	if got := allKeys(t, a); len(got) != 0 {
		t.Errorf("the archive holds %v, want nothing", got)
	}
}

func TestRemoveDeletesEveryKeyOfTheRoot(t *testing.T) {
	a := newArchive(t)
	empty := "claude/p/s-111..jsonl" // a variant with an empty text, which Append does not take as a candidate
	for _, key := range []string{empty, "claude/p/s-111.a.b.jsonl", "claude/p/s-111.jsonl.jsonl"} {
		appendOK(t, a, key, mainHeader, says("in "+removedWord), nil)
	}
	appendOK(t, a, "claude/p/s-1110.jsonl", mainHeader, says("kept"), nil)
	f, err := a.Family(rootKey)
	if err != nil || len(f) != 3 {
		t.Errorf("Family = %v, %v; want the three keys of the root", f, err)
	}
	if n := removeOK(t, a, rootKey, 100); n != 3 {
		t.Errorf("Remove deleted %d transcripts, want 3", n)
	}
	if got := allKeys(t, a); !reflect.DeepEqual(got, []string{"claude/p/s-1110.jsonl"}) {
		t.Errorf("the archive holds %v, want only the other root", got)
	}
	if got := search(t, a, removedWord); len(got) != 0 {
		t.Errorf("a search finds %v after the removal", got)
	}
}

func TestRemoveKeepsAnotherTranscript(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	kept := []string{"claude/p/s-222.jsonl", "claude/p/s-111/subagents/agent-1.jsonl", "claude/q/s-111.jsonl", "claude/p/s-1111.jsonl"}
	for _, key := range kept {
		appendOK(t, a, key, mainHeader, says("kept"), nil)
	}
	removeOK(t, a, rootKey, 100)
	got := allKeys(t, a)
	if len(got) != len(kept) {
		t.Errorf("the archive holds %v, want %v", got, kept)
	}
	for _, key := range kept {
		if lines := linesOf(t, a, key); !reflect.DeepEqual(lines, says("kept")) {
			t.Errorf("the transcript %s holds %v", key, lines)
		}
	}
}

func TestRemoveLeavesNoByteInTheFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	long := strings.Repeat("filler words for many pages ", 400)
	appendOK(t, a, rootKey, mainHeader, says(removedText, "a "+removedWord+" here", long), nil)
	appendOK(t, a, gitKey, mainHeader, says(removedText, "another "+removedWord), nil)
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("kept line"), nil)
	for _, marker := range []string{removedText, removedWord} {
		if got := searchFiles(t, dir, marker); len(got) == 0 {
			t.Fatalf("no file holds %q before the removal", marker)
		}
	}
	removeOK(t, a, rootKey, 100)
	for _, marker := range []string{removedText, removedWord} {
		if got := searchFiles(t, dir, marker); len(got) != 0 {
			t.Errorf("the files %v hold %q while the archive is open", got, marker)
		}
	}
	if _, scrubbed, ok := removedRow(t, a, rootKey); !ok || !scrubbed {
		t.Errorf("the row of the removal is %v, %v; want it cleaned", scrubbed, ok)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{removedText, removedWord} {
		if got := searchFiles(t, dir, marker); len(got) != 0 {
			t.Errorf("the files %v hold %q after a close", got, marker)
		}
	}
	a, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := linesOf(t, a, "claude/p/s-222.jsonl"); !reflect.DeepEqual(got, says("kept line")) {
		t.Errorf("the other transcript holds %v after the removal", got)
	}
}

func TestSearchFindsNothingAfterARemoval(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("a "+removedWord+" here"), nil)
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("another "+removedWord), nil)
	removeOK(t, a, rootKey, 100)
	if got := texts(search(t, a, removedWord)); !reflect.DeepEqual(got, []string{"another " + removedWord}) {
		t.Errorf("a search finds %v, want only the line of the other transcript", got)
	}
	if got := transcripts(t, a, "s-111"); len(got) != 1 || got[0].Key != "claude/p/s-222.jsonl" {
		t.Errorf("the transcripts of the session are %v", got)
	}
}

func TestAppendAddsNothingToARemovedFamily(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	removeOK(t, a, rootKey, 100)
	for _, key := range []string{rootKey, gitKey, otherKey} {
		if n := appendOK(t, a, key, mainHeader, says("one", "two"), nil); n != 0 {
			t.Errorf("Append to %s added %d lines, want none", key, n)
		}
	}
	if got := allKeys(t, a); len(got) != 0 {
		t.Errorf("the archive holds %v, want nothing", got)
	}
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("other"), nil)
	if got := allKeys(t, a); !reflect.DeepEqual(got, []string{"claude/p/s-222.jsonl"}) {
		t.Errorf("the archive holds %v, want the other family", got)
	}
}

func TestAppendOfTheRootAfterARemovalByAVariantAddsNothing(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, gitKey, mainHeader, says("imported"), nil)
	removeOK(t, a, Root(gitKey), 100)
	if n := appendOK(t, a, rootKey, mainHeader, says("imported", "grown"), nil); n != 0 {
		t.Errorf("Append of the root added %d lines, want none", n)
	}
	if got := allKeys(t, a); len(got) != 0 {
		t.Errorf("the archive holds %v, want nothing", got)
	}
}

func TestAppendToARemovedFamilyStoresTheStateOfTheSourceFile(t *testing.T) {
	a := newArchive(t)
	removeOK(t, a, rootKey, 100)
	state := SourceFile{PathHash: "h1", Size: 10, MTime: 20, Partial: true}
	appendOK(t, a, rootKey, mainHeader, says("one"), &state)
	got, ok, err := a.SourceFile("h1")
	if err != nil || !ok || got.Size != 10 || got.MTime != 20 || !got.Partial || got.Key != rootKey {
		t.Errorf("the state of the source file is %+v, %v, %v; want it stored with its key", got, ok, err)
	}
	if keys := allKeys(t, a); len(keys) != 0 {
		t.Errorf("the archive holds %v, want nothing", keys)
	}
}

func TestReceiveAddsNothingToARemovedFamily(t *testing.T) {
	a := newArchive(t)
	removeOK(t, a, rootKey, 100)
	for _, key := range []string{rootKey, gitKey} {
		if n, err := a.Receive("session/"+key, key, mainHeader, says("one")); !errors.Is(err, ErrRemoved) || n != 0 {
			t.Errorf("Receive of %s returned %d, %v; want ErrRemoved", key, n, err)
		}
		if _, _, _, ok := objectRow(t, a, "session/"+key); ok {
			t.Errorf("Receive of %s recorded its object", key)
		}
	}
	if got := allKeys(t, a); len(got) != 0 {
		t.Errorf("the archive holds %v, want nothing", got)
	}
}

func TestRemoveTwiceKeepsTheSmallerTime(t *testing.T) {
	a := newArchive(t)
	removeOK(t, a, rootKey, 200)
	removeOK(t, a, rootKey, 100)
	removeOK(t, a, rootKey, 300)
	if when, _, ok := removedRow(t, a, rootKey); !ok || when != 100 {
		t.Errorf("the row of the removal holds the time %d, %v; want 100", when, ok)
	}
	if got := unsentRemovals(t, a); !reflect.DeepEqual(got, []Removal{{rootKey, 100}}) {
		t.Errorf("UnsentRemovals = %v, want one removal at 100", got)
	}
}

func TestRemoveDropsTheRowsOfItsObjects(t *testing.T) {
	a := newArchive(t)
	receiveOK(t, a, "session/theirs", gitKey, mainHeader, says("one", "two"))
	appendOK(t, a, rootKey, mainHeader, says("other"), nil)
	if err := a.RecordOwn("session/mine", rootKey, 1); err != nil {
		t.Fatal(err)
	}
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("kept"), nil)
	if err := a.RecordOwn("session/kept", "claude/p/s-222.jsonl", 1); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordRemoval("claude/p/s-333.jsonl", "removed/earlier"); err != nil {
		t.Fatal(err)
	}
	removeOK(t, a, rootKey, 100)
	for name, want := range map[string]bool{"session/theirs": false, "session/mine": false, "session/kept": true, "removed/earlier": true} {
		if _, _, _, ok := objectRow(t, a, name); ok != want {
			t.Errorf("the row of %s is held %v, want %v", name, ok, want)
		}
	}
}

func TestTwoRemovalObjectsOfOneRootAreBothKnown(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	if n, err := a.ReceiveRemoval("removed/r1", rootKey, 300); err != nil || n != 1 {
		t.Fatalf("ReceiveRemoval of r1 = %d, %v; want one transcript", n, err)
	}
	if n, err := a.ReceiveRemoval("removed/r2", rootKey, 200); err != nil || n != 0 {
		t.Fatalf("ReceiveRemoval of r2 = %d, %v; want none", n, err)
	}
	known, err := a.Known([]string{"removed/r1", "removed/r2", "removed/r3"})
	if err != nil || !reflect.DeepEqual(known, map[string]bool{"removed/r1": true, "removed/r2": true}) {
		t.Errorf("Known = %v, %v; want r1 and r2", known, err)
	}
	for _, name := range []string{"removed/r1", "removed/r2"} {
		if key, lines, own, ok := objectRow(t, a, name); !ok || key != rootKey || lines != 0 || own {
			t.Errorf("the row of %s is %q, %d, %v, %v; want the root, 0 lines, not own", name, key, lines, own, ok)
		}
	}
	if when, _, ok := removedRow(t, a, rootKey); !ok || when != 200 {
		t.Errorf("the row of the removal holds %d, %v; want the smaller time 200", when, ok)
	}
	if got := unsentRemovals(t, a); len(got) != 0 {
		t.Errorf("UnsentRemovals = %v, want nothing: the bucket holds the removal", got)
	}
}

func TestPruneOfRemovedMakesARemovalUnsent(t *testing.T) {
	a := newArchive(t)
	removeOK(t, a, rootKey, 100)
	removeOK(t, a, "claude/p/s-222.jsonl", 200)
	if got := unsentRemovals(t, a); len(got) != 2 {
		t.Fatalf("UnsentRemovals = %v, want both", got)
	}
	if err := a.RecordRemoval(rootKey, "removed/r1"); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordRemoval("claude/p/s-222.jsonl", "removed/r2"); err != nil {
		t.Fatal(err)
	}
	if got := unsentRemovals(t, a); len(got) != 0 {
		t.Fatalf("UnsentRemovals after the records = %v, want nothing", got)
	}
	if err := a.Prune(RemovedFolder, []string{"removed/r2"}); err != nil {
		t.Fatal(err)
	}
	if got := unsentRemovals(t, a); !reflect.DeepEqual(got, []Removal{{rootKey, 100}}) {
		t.Errorf("UnsentRemovals after the prune = %v, want the removal whose object is gone", got)
	}
}

func TestARemovalObjectDoesNotMakeATranscriptSent(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("one", "two"), nil)
	// A row under removed/ whose key equals the key of a transcript, with more lines, counts for no transcript.
	if _, err := a.db.Exec(`INSERT INTO object (name, key, lines, own) VALUES ('removed/r1', 'claude/p/s-222.jsonl', 5, 1)`); err != nil {
		t.Fatal(err)
	}
	if got := unsentOK(t, a, everything); !reflect.DeepEqual(got, []string{"claude/p/s-222.jsonl"}) {
		t.Errorf("Unsent = %v, want the transcript", got)
	}
	if got, err := a.Superseded(); err != nil || len(got) != 0 {
		t.Errorf("Superseded = %v, %v; want nothing", got, err)
	}
}

func TestRemoveAfterAMergeLeavesNoByteInTheFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	appendOK(t, a, rootKey, mainHeader, says(removedText), &SourceFile{PathHash: "h1", Size: 1, MTime: 1})
	if err := a.RecordOwn("session/o1", rootKey, 1); err != nil {
		t.Fatal(err)
	}
	appendOK(t, a, gitKey, mainHeader, says(removedText, "the "+removedWord+" word"), nil)
	if err := a.Merge(rootKey); err != nil {
		t.Fatal(err)
	}
	if got := allKeys(t, a); !reflect.DeepEqual(got, []string{gitKey}) {
		t.Fatalf("the archive holds %v after the merge, want %s", got, gitKey)
	}
	removeOK(t, a, rootKey, 100)
	if _, _, _, ok := objectRow(t, a, "session/o1"); ok {
		t.Errorf("the removal kept the row of the object that the merge moved")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{removedText, removedWord} {
		if got := searchFiles(t, dir, marker); len(got) != 0 {
			t.Errorf("the files %v hold %q", got, marker)
		}
	}
}

func TestRemoveOfAFamilyThatTheMachineLacksStoresTheRow(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("kept"), nil)
	if n := removeOK(t, a, rootKey, 100); n != 0 {
		t.Errorf("Remove deleted %d transcripts, want none", n)
	}
	if _, scrubbed, ok := removedRow(t, a, rootKey); !ok || !scrubbed {
		t.Errorf("the row of the removal is %v, %v; want it stored and cleaned", scrubbed, ok)
	}
	if got := unsentRemovals(t, a); !reflect.DeepEqual(got, []Removal{{rootKey, 100}}) {
		t.Errorf("UnsentRemovals = %v, want the removal", got)
	}
	if n := appendOK(t, a, rootKey, mainHeader, says("late"), nil); n != 0 {
		t.Errorf("Append after the removal added %d lines", n)
	}
}

func TestRemoveRefusesAKeyThatIsNoRoot(t *testing.T) {
	a := newArchive(t)
	appendOK(t, a, gitKey, mainHeader, says("one"), nil)
	if _, err := a.Remove(gitKey, 100); err == nil {
		t.Error("Remove of a variant returned no error")
	}
	if _, err := a.Family(gitKey); err == nil {
		t.Error("Family of a variant returned no error")
	}
	if got := allKeys(t, a); !reflect.DeepEqual(got, []string{gitKey}) {
		t.Errorf("the archive holds %v, want the variant", got)
	}
}

func TestAFailedScrubIsTriedAgain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	appendOK(t, a, rootKey, mainHeader, says(removedText), nil)
	failScrub = func() error { return errors.New("the disk is full") }
	t.Cleanup(func() { failScrub = nil })
	n, err := a.Remove(rootKey, 100)
	if err == nil || n != 1 {
		t.Fatalf("Remove with a failed cleanup returned %d, %v; want 1 and an error", n, err)
	}
	if got := allKeys(t, a); len(got) != 0 {
		t.Errorf("the archive holds %v after the failed cleanup, want the family removed", got)
	}
	if _, scrubbed, ok := removedRow(t, a, rootKey); !ok || scrubbed {
		t.Errorf("the row of the removal is %v, %v; want it stored and not cleaned", scrubbed, ok)
	}
	if err := a.Scrub(); err == nil {
		t.Error("Scrub with the hook returned no error")
	}
	failScrub = nil
	if err := a.Scrub(); err != nil {
		t.Fatalf("Scrub: %v", err)
	}
	if _, scrubbed, _ := removedRow(t, a, rootKey); !scrubbed {
		t.Error("the row of the removal is not cleaned after the Scrub")
	}
	if got := searchFiles(t, dir, removedText); len(got) != 0 {
		t.Errorf("the files %v hold the removed text", got)
	}
}

func TestEncodeAndDecodeARemoval(t *testing.T) {
	plain := EncodeRemoval(rootKey, 1234567890123)
	if !strings.HasPrefix(string(plain), "memcore removal 1\n") {
		t.Errorf("the plain bytes start with %q", plain)
	}
	root, when, err := DecodeRemoval(plain)
	if err != nil || root != rootKey || when != 1234567890123 {
		t.Errorf("DecodeRemoval = %q, %d, %v", root, when, err)
	}
}

func TestEncodeAndDecodeARootWithALineBreak(t *testing.T) {
	key := "claude/p/s-1\n11.jsonl"
	plain := EncodeRemoval(key, 5)
	if strings.Count(string(plain), "\n") != 2 {
		t.Errorf("the plain bytes %q hold more than two lines", plain)
	}
	if root, when, err := DecodeRemoval(plain); err != nil || root != key || when != 5 {
		t.Errorf("DecodeRemoval = %q, %d, %v", root, when, err)
	}
}

func TestDecodeRefusesARemovalWithoutARoot(t *testing.T) {
	for _, plain := range []string{
		"memcore removal 1\n{\"time\":5}\n",
		"memcore removal 1\n{\"root\":\"\",\"time\":5}\n",
		"memcore removal 1\n{\"root\":\"" + gitKey + "\",\"time\":5}\n",
		"memcore removal 1\n{\"root\":\"claude/p/s-111\",\"time\":5}\n",
		"memcore removal 1\n{\"root\":\"" + rootKey + "\"}\n",
		"memcore removal 1\n{\"root\":\"" + rootKey + "\",\"time\":5}\nmore\n",
		"memcore removal 1\nnot json\n",
		"memcore removal 1\n",
		"memcore transcript 1\n{\"root\":\"" + rootKey + "\",\"time\":5}\n",
		"",
	} {
		if root, _, err := DecodeRemoval([]byte(plain)); err == nil {
			t.Errorf("DecodeRemoval(%q) = %q, want an error", plain, root)
		} else if strings.Contains(err.Error(), "s-111") {
			t.Errorf("the error of DecodeRemoval(%q) quotes the key: %v", plain, err)
		}
	}
}

// firstBuildSchema is the schema of the archive that the first build of the sync of transcripts wrote.
const firstBuildSchema = `
CREATE TABLE IF NOT EXISTS transcript (
  id INTEGER PRIMARY KEY,
  key TEXT NOT NULL UNIQUE,
  agent TEXT NOT NULL,
  session TEXT NOT NULL,
  parent TEXT NOT NULL,
  dir TEXT NOT NULL,
  source TEXT NOT NULL,
  lines INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS line (
  id INTEGER PRIMARY KEY,
  transcript INTEGER NOT NULL,
  n INTEGER NOT NULL,
  time TEXT NOT NULL,
  who TEXT NOT NULL,
  text TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS line_fts USING fts5 (text, content = 'line', content_rowid = 'id', tokenize = 'unicode61');
CREATE TABLE IF NOT EXISTS source_file (
  path_hash TEXT PRIMARY KEY NOT NULL,
  size INTEGER NOT NULL,
  mtime INTEGER NOT NULL,
  partial INTEGER NOT NULL,
  key TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS line_transcript ON line (transcript, n);
CREATE INDEX IF NOT EXISTS transcript_session ON transcript (session);
CREATE TABLE IF NOT EXISTS object (
  name TEXT PRIMARY KEY NOT NULL,
  key TEXT NOT NULL,
  lines INTEGER NOT NULL,
  own INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS object_key ON object (key);
CREATE INDEX IF NOT EXISTS source_file_key ON source_file (key);
INSERT INTO line_fts (line_fts, rank) VALUES ('secure-delete', 1);
INSERT INTO transcript (id, key, agent, session, parent, dir, source, lines) VALUES (1, 'claude/p/s-111.jsonl', 'claude', 's-111', '', '/work/garden', '', 1);
INSERT INTO line (id, transcript, n, time, who, text) VALUES (1, 1, 1, '2026-11-02T10:00:00Z', 'you', 'one');
INSERT INTO line_fts (rowid, text) VALUES (1, 'one');
INSERT INTO transcript (id, key, agent, session, parent, dir, source, lines) VALUES (2, 'claude/p/s-222.jsonl', 'claude', 's-222', '', '/work/garden', '', 1);
INSERT INTO line (id, transcript, n, time, who, text) VALUES (2, 2, 1, '2026-11-02T10:00:00Z', 'you', 'two');
INSERT INTO line_fts (rowid, text) VALUES (2, 'two');
INSERT INTO source_file (path_hash, size, mtime, partial, key) VALUES ('h1', 3, 4, 0, 'claude/p/s-111.jsonl');
INSERT INTO object (name, key, lines, own) VALUES ('session/o1', 'claude/p/s-111.jsonl', 1, 1);
`

func TestAnArchiveOfTheFirstBuildOpens(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memcore")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The test writes the file that the first build wrote, with its tables and rows.
	path := filepath.Join(dir, File)
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(firstBuildSchema); err != nil {
		t.Fatal(err)
	}
	db.Close()

	a, err := Open(dir)
	if err != nil {
		t.Fatalf("Open of an archive of the first build: %v", err)
	}
	defer a.Close()
	if got := linesOf(t, a, rootKey); !reflect.DeepEqual(got, []Line{{Time: "2026-11-02T10:00:00Z", Who: "you", Text: "one"}}) {
		t.Errorf("the transcript holds %v", got)
	}
	if got := texts(search(t, a, "two")); !reflect.DeepEqual(got, []string{"two"}) {
		t.Errorf("a search finds %v", got)
	}
	if key, lines, own, ok := objectRow(t, a, "session/o1"); !ok || key != rootKey || lines != 1 || !own {
		t.Errorf("the row of the object is %q, %d, %v, %v", key, lines, own, ok)
	}
	if got := unsentOK(t, a, everything); !reflect.DeepEqual(got, []string{"claude/p/s-222.jsonl"}) {
		t.Errorf("Unsent = %v, want only the transcript that the bucket lacks", got)
	}
	if s, ok, err := a.SourceFile("h1"); err != nil || !ok || s.Key != rootKey {
		t.Errorf("the state of the source file is %+v, %v, %v", s, ok, err)
	}
	removeOK(t, a, rootKey, 100)
	if got := allKeys(t, a); !reflect.DeepEqual(got, []string{"claude/p/s-222.jsonl"}) {
		t.Errorf("the archive holds %v after a removal, want the other transcript", got)
	}
}

func TestRemovedListsTheRemovedRoots(t *testing.T) {
	a := newArchive(t)
	if got, err := a.Removed(); err != nil || len(got) != 0 {
		t.Errorf("Removed of a new archive = %v, %v; want nothing", got, err)
	}
	appendOK(t, a, rootKey, mainHeader, says("one"), nil)
	appendOK(t, a, "claude/p/s-222.jsonl", mainHeader, says("two"), nil)
	appendOK(t, a, "claude/p/s-333.jsonl", mainHeader, says("three"), nil)
	removeOK(t, a, "claude/p/s-333.jsonl", 100)
	removeOK(t, a, rootKey, 200)
	// A removal of another machine counts too.
	if _, err := a.ReceiveRemoval(RemovedFolder+"x", "claude/q/s-444.jsonl", 300); err != nil {
		t.Fatal(err)
	}
	want := []string{rootKey, "claude/p/s-333.jsonl", "claude/q/s-444.jsonl"}
	if got, err := a.Removed(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Removed = %v, %v; want %v", got, err, want)
	}
}
