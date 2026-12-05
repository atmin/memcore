package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
)

// statsNow is the time of the call in the tests of stats.
var statsNow = time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

// ago returns the time of a log line d before statsNow.
func ago(d time.Duration) string {
	return statsNow.Add(-d).Format(time.RFC3339)
}

// setClock makes clock return now for one test.
func setClock(t *testing.T, now time.Time) {
	t.Helper()
	old := clock
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = old })
}

func TestContextAverages(t *testing.T) {
	for _, c := range []struct {
		name             string
		w                week
		wordsPerPrint    int
		printsPerSession float64
	}{
		{"no print", week{}, 0, 0},
		{"a print of 1.5 words rounds up", week{printed: 3, prints: 2, printers: 1}, 2, 2},
		{"a session that prints twice", week{printed: 1347, prints: 3, printers: 2}, 449, 1.5},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.w.wordsPerPrint(); got != c.wordsPerPrint {
				t.Errorf("words per print = %d, want %d", got, c.wordsPerPrint)
			}
			if got := c.w.printsPerSession(); got != c.printsPerSession {
				t.Errorf("prints per session = %.1f, want %.1f", got, c.printsPerSession)
			}
		})
	}
}

// statsStore sets up a new home, the switch of a new store and the clock of stats. It returns the home and the
// folder of the store.
func statsStore(t *testing.T) (home, dir string) {
	t.Helper()
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home = newHome(t)
	dir = storeEnv(t)
	setClock(t, statsNow)
	return home, dir
}

// statsBody is a stored body of an invented memory.
const statsBody = "---\ndescription: Read when you test stats.\n---\n\nA fact.\n"

// putVersion stores a version of doc at the path p, written at the time at, through IngestPass. It follows parent
// when parent is not nil. An empty body makes a forget.
func putVersion(t *testing.T, dir, doc string, parent *sqlstore.Version, p, body string, at time.Time) sqlstore.Version {
	t.Helper()
	level, kind, name, err := sqlstore.ParsePath(p)
	if err != nil {
		t.Fatal(err)
	}
	f := sqlstore.Fields{Doc: doc, Level: level, Kind: kind, Name: name}
	if parent != nil {
		f.Parents = []string{parent.ID}
	}
	var bodies [][]byte
	if body == "" {
		f.Forgotten = true
	} else {
		f.Body = sqlstore.BodyHash([]byte(body))
		bodies = [][]byte{[]byte(body)}
	}
	v := sqlstore.Version{Fields: f, Machine: "elsewhere", Time: at.UnixNano()}
	v.ID = sqlstore.VersionID(f)
	s := openStoreT(t, dir)
	defer s.Close()
	rows := sqlstore.RowSet{Versions: []sqlstore.Version{v}, Bodies: bodies}
	if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "test/" + v.ID, Rows: rows}}); err != nil {
		t.Fatal(err)
	}
	return v
}

// newDoc stores the first version of a new document at the path p, written at the time at.
func newDoc(t *testing.T, dir, p string, at time.Time) sqlstore.Version {
	t.Helper()
	return putVersion(t, dir, sqlstore.NewDocID(), nil, p, statsBody, at)
}

// writeStoreLog replaces the use log of the store in dir with events.
func writeStoreLog(t *testing.T, dir string, events ...Event) {
	t.Helper()
	var b strings.Builder
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, storeLogFile), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// writeStoreRecords replaces the records of the reflect passes in the folder of the store dir.
func writeStoreRecords(t *testing.T, dir string, records ...reflectRecord) {
	t.Helper()
	var b strings.Builder
	for _, r := range records {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	if err := os.WriteFile(filepath.Join(dir, storeReflectFile), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// statsT runs stats with args, and fails the test on an error.
func statsT(t *testing.T, home string, args ...string) string {
	t.Helper()
	out, err := run(t, home, "", append([]string{"stats"}, args...)...)
	if err != nil {
		t.Fatalf("stats: %v\n%s", err, out)
	}
	return out
}

// readEvent returns the event of a successful show of a document at the path p.
func readEvent(d time.Duration, session, p string, docs ...string) Event {
	return Event{Time: ago(d), Session: session, Command: "show", Paths: []string{p}, Docs: docs, Outcome: "ok"}
}

// writeEvent returns the event of a write command that wrote the version made of the document doc at the path p.
func writeEvent(d time.Duration, command, p, doc, made string) Event {
	return Event{Time: ago(d), Session: "s1", Command: command, Paths: []string{p}, Docs: []string{doc}, Outcome: "ok", Made: []string{made}}
}

// indexOf returns the documents of the store in dir.
func indexOf(t *testing.T, dir string) docIndex {
	t.Helper()
	s := openStoreT(t, dir)
	idx, err := storeDocs(s)
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

// topLines returns the lines of the most-read memories of the first week of a print of stats.
func topLines(out string) []string {
	var lines []string
	in := false
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "  Use:"):
			in = true
		case in && strings.HasPrefix(line, "      "):
			lines = append(lines, strings.TrimSpace(line))
		case in:
			return lines
		}
	}
	return lines
}

func TestStoreDocsLabelADocument(t *testing.T) {
	_, dir := statsStore(t)
	live := newDoc(t, dir, "memories/live.md", statsNow.Add(-3*day))
	old := newDoc(t, dir, "memories/old-name.md", statsNow.Add(-3*day))
	putVersion(t, dir, old.Doc, &old, "memories/new-name.md", statsBody, statsNow.Add(-2*day))
	gone := newDoc(t, dir, "memories/gone.md", statsNow.Add(-3*day))
	putVersion(t, dir, gone.Doc, &gone, "memories/gone.md", "", statsNow.Add(-2*day))
	one := newDoc(t, dir, "memories/shared.md", statsNow.Add(-3*day))
	two := newDoc(t, dir, "memories/shared.md", statsNow.Add(-2*day))
	idx := indexOf(t, dir)
	for _, tt := range []struct {
		name, key, want string
	}{
		{"a live document", docKey(live.Doc), "memories/live.md"},
		{"a moved document", docKey(old.Doc), "memories/new-name.md"},
		{"a forgotten document", docKey(gone.Doc), "memories/gone.md (forgotten doc:" + gone.Doc[:8] + ")"},
		{"the first of two live documents at one path", docKey(one.Doc), "memories/shared.md (doc:" + one.Doc[:8] + ")"},
		{"the second of two live documents at one path", docKey(two.Doc), "memories/shared.md (doc:" + two.Doc[:8] + ")"},
		{"a path with no document", "memories/none.md", "memories/none.md"},
		{"an id that the store lacks", docKey(sqlstore.NewDocID()), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if want == "" {
				want = tt.key
			}
			if got := idx.label(tt.key); got != want {
				t.Errorf("the label of %s is %q, want %q", tt.key, got, want)
			}
		})
	}
}

func TestStoreDocsGiveTheKindOfADocument(t *testing.T) {
	_, dir := statsStore(t)
	live := newDoc(t, dir, "memories/live.md", statsNow.Add(-3*day))
	gone := newDoc(t, dir, "memories/gone.md", statsNow.Add(-3*day))
	putVersion(t, dir, gone.Doc, &gone, "memories/gone.md", "", statsNow.Add(-2*day))
	note := putVersion(t, dir, sqlstore.NewDocID(), nil, "notes/idea.md", statsBody, statsNow.Add(-3*day))
	idx := indexOf(t, dir)
	for _, tt := range []struct {
		name, doc, kind string
		memory          bool
	}{
		{"a live memory", live.Doc, "memory", true},
		{"a forgotten memory", gone.Doc, "memory", true},
		{"a note", note.Doc, "note", false},
	} {
		if d := idx.docs[tt.doc]; d == nil || d.kind != tt.kind || idx.isMemory(docKey(tt.doc)) != tt.memory {
			t.Errorf("%s: the document is %+v, want the kind %s and isMemory %v", tt.name, d, tt.kind, tt.memory)
		}
	}
	if !idx.isMemory("memories/none.md") || idx.isMemory("notes/none.md") {
		t.Error("a path with no document is no memory by its path")
	}
}

func TestStoreStatsRanksAForgottenMemory(t *testing.T) {
	home, dir := statsStore(t)
	gone := newDoc(t, dir, "memories/gone.md", statsNow.Add(-5*day))
	putVersion(t, dir, gone.Doc, &gone, "memories/gone.md", "", statsNow.Add(-day))
	live := newDoc(t, dir, "memories/live.md", statsNow.Add(-5*day))
	writeStoreLog(t, dir,
		readEvent(3*day, "s1", "memories/gone.md", gone.Doc),
		readEvent(3*day, "s1", "memories/gone.md", gone.Doc),
		readEvent(3*day, "s1", "memories/live.md", live.Doc))
	out := statsT(t, home)
	want := []string{"2  memories/gone.md (forgotten doc:" + gone.Doc[:8] + ")", "1  memories/live.md"}
	if got := topLines(out); !reflect.DeepEqual(got, want) {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
	if !strings.Contains(out, "  Use: 1 session, 3 reads, 3.0 per session, 0 of them around memcore.\n") {
		t.Errorf("the count of the reads leaves out the forgotten memory:\n%s", out)
	}
}

func TestStoreStatsRanksBothMemoriesOfASharedPath(t *testing.T) {
	home, dir := statsStore(t)
	one := newDoc(t, dir, "memories/shared.md", statsNow.Add(-5*day))
	two := newDoc(t, dir, "memories/shared.md", statsNow.Add(-4*day))
	writeStoreLog(t, dir,
		readEvent(3*day, "s1", "memories/shared.md", one.Doc),
		readEvent(3*day, "s1", "memories/shared.md", one.Doc),
		readEvent(3*day, "s1", "memories/shared.md", two.Doc))
	out := statsT(t, home)
	want := []string{"2  memories/shared.md (doc:" + one.Doc[:8] + ")", "1  memories/shared.md (doc:" + two.Doc[:8] + ")"}
	if got := topLines(out); !reflect.DeepEqual(got, want) {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
}

func TestStoreStatsCountsNoReadOfANote(t *testing.T) {
	home, dir := statsStore(t)
	note := putVersion(t, dir, sqlstore.NewDocID(), nil, "notes/idea.md", statsBody, statsNow.Add(-5*day))
	writeStoreLog(t, dir, readEvent(3*day, "s1", "notes/idea.md", note.Doc), readEvent(3*day, "s1", "notes/gone.md"))
	out := statsT(t, home)
	if got := topLines(out); len(got) != 0 {
		t.Errorf("the ranked reads are %q, want none for a note\n%s", got, out)
	}
	if !strings.Contains(out, "  Use: 1 session, 2 reads, 2.0 per session, 0 of them around memcore.\n") {
		t.Errorf("the count of the reads leaves out the reads of the notes:\n%s", out)
	}
}

func TestStatsCountsAFoundDocumentAsNoRead(t *testing.T) {
	home, dir := statsStore(t)
	found := newDoc(t, dir, "memories/found.md", statsNow.Add(-5*day))
	read := newDoc(t, dir, "memories/read.md", statsNow.Add(-5*day))
	writeStoreLog(t, dir,
		Event{Time: ago(3 * day), Session: "s1", Command: "search", Found: []string{found.Doc, read.Doc}, Outcome: "ok"},
		readEvent(3*day, "s1", "memories/read.md", read.Doc))
	out := statsT(t, home)
	if got, want := topLines(out), []string{"1  memories/read.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
	if !strings.Contains(out, "  Use: 1 session, 1 read, 1.0 per session, 0 of them around memcore.\n") {
		t.Errorf("the count of the reads holds a found document:\n%s", out)
	}
}

func TestStoreDocsNameTheDocumentOfAnEvent(t *testing.T) {
	_, dir := statsStore(t)
	moved := newDoc(t, dir, "memories/old-name.md", statsNow.Add(-5*day))
	putVersion(t, dir, moved.Doc, &moved, "memories/new-name.md", statsBody, statsNow.Add(-4*day))
	// Another document now holds the old path of the moved one.
	other := newDoc(t, dir, "memories/old-name.md", statsNow.Add(-3*day))
	idx := indexOf(t, dir)
	for _, tt := range []struct {
		name string
		e    Event
		want []string
	}{
		{"an event with Docs after a move", readEvent(day, "s1", "memories/old-name.md", moved.Doc), []string{docKey(moved.Doc)}},
		{"an event with Docs whose path another document holds", readEvent(day, "s1", "memories/old-name.md", moved.Doc), []string{docKey(moved.Doc)}},
		{"an event without Docs", readEvent(day, "s1", "memories/old-name.md"), []string{docKey(other.Doc)}},
		{"an index", readEvent(day, "s1", "README.md"), []string{"README.md"}},
		{"a path that no document holds", readEvent(day, "s1", "memories/none.md"), []string{"memories/none.md"}},
		{"an id that the store lacks", readEvent(day, "s1", "memories/none.md", sqlstore.NewDocID()), []string{"memories/none.md"}},
	} {
		if got := idx.names(tt.e); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: the names are %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestStoreDocsChooseOneDocumentOfASharedPath(t *testing.T) {
	_, dir := statsStore(t)
	older := newDoc(t, dir, "memories/shared.md", statsNow.Add(-5*day))
	newer := newDoc(t, dir, "memories/shared.md", statsNow.Add(-4*day))
	if doc, ok := indexOf(t, dir).docOf("memories/shared.md"); !ok || doc != newer.Doc {
		t.Errorf("the document of a shared path is %s, want the newer head %s, not %s", doc, newer.Doc, older.Doc)
	}
	at := statsNow.Add(-3 * day)
	a := putVersion(t, dir, "aa"+strings.Repeat("0", 30), nil, "memories/tie.md", statsBody, at)
	putVersion(t, dir, "bb"+strings.Repeat("0", 30), nil, "memories/tie.md", statsBody, at)
	if doc, ok := indexOf(t, dir).docOf("memories/tie.md"); !ok || doc != a.Doc {
		t.Errorf("the document of a shared path with equal times is %s, want the smaller id %s", doc, a.Doc)
	}
}

func TestStoreStatsKeepsAForgottenDocumentApart(t *testing.T) {
	home, dir := statsStore(t)
	gone := newDoc(t, dir, "memories/fact.md", statsNow.Add(-6*day))
	putVersion(t, dir, gone.Doc, &gone, "memories/fact.md", "", statsNow.Add(-5*day))
	now := newDoc(t, dir, "memories/fact.md", statsNow.Add(-4*day))
	writeStoreLog(t, dir,
		readEvent(6*day-time.Hour, "s1", "memories/fact.md", gone.Doc),
		readEvent(6*day-time.Hour, "s1", "memories/fact.md", gone.Doc),
		readEvent(3*day, "s1", "memories/fact.md", now.Doc))
	out := statsT(t, home)
	want := []string{"2  memories/fact.md (forgotten doc:" + gone.Doc[:8] + ")", "1  memories/fact.md"}
	if got := topLines(out); !reflect.DeepEqual(got, want) {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
}

func TestStoreStatsCountsAnEventWithoutDocsAtASharedPath(t *testing.T) {
	home, dir := statsStore(t)
	newDoc(t, dir, "memories/shared.md", statsNow.Add(-5*day))
	newer := newDoc(t, dir, "memories/shared.md", statsNow.Add(-4*day))
	writeStoreLog(t, dir, readEvent(3*day, "s1", "memories/shared.md"))
	out := statsT(t, home)
	want := []string{"1  memories/shared.md (doc:" + newer.Doc[:8] + ")"}
	if got := topLines(out); !reflect.DeepEqual(got, want) {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
}

func TestStoreStatsCountsAReadOfAnOldVersionForItsDocument(t *testing.T) {
	home, dir := statsStore(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1") // stats ranks the reads of a session
	setClock(t, time.Now().Add(time.Hour))
	s := openStoreT(t, dir)
	v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(statsBody)})
	writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "renamed", Body: []byte(statsBody)})
	writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need another fact.\n---\n\nTwo.\n")})
	s.Close()
	if out, err := run(t, home, "", "show", "doc:"+v1.Doc+"@"+v1.ID[:8]); err != nil {
		t.Fatalf("show: %v\n%s", err, out)
	}
	if e := lastStoreEvent(t, dir); !slices.Equal(e.Paths, []string{"memories/fact.md"}) {
		t.Fatalf("show of an old version logs the paths %v, want its old path", e.Paths)
	}
	out := statsT(t, home)
	if got, want := topLines(out), []string{"1  memories/renamed.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
}

func TestStoreStatsCountsAnEventWithoutDocsByItsPath(t *testing.T) {
	home, dir := statsStore(t)
	newDoc(t, dir, "memories/fact.md", statsNow.Add(-5*day))
	writeStoreLog(t, dir,
		readEvent(3*day, "s1", "memories/fact.md"),
		Event{Time: ago(3 * day), Session: "s1", Command: "hook", Hook: "tool", Paths: []string{"memories/fact.md"}, Outcome: "ok"})
	out := statsT(t, home)
	if got, want := topLines(out), []string{"2  memories/fact.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
}

func TestStoreStatsFollowsAMovedMemory(t *testing.T) {
	home, dir := statsStore(t)
	v1 := newDoc(t, dir, "memories/old-name.md", statsNow.Add(-5*day))
	writeStoreLog(t, dir,
		readEvent(4*day, "s1", "memories/old-name.md", v1.Doc),
		readEvent(4*day, "s1", "memories/old-name.md"))
	putVersion(t, dir, v1.Doc, &v1, "memories/new-name.md", statsBody, statsNow.Add(-3*day))
	// The read without Docs names a path that no document holds today, so it keeps that path.
	out := statsT(t, home)
	want := []string{"1  memories/new-name.md", "1  memories/old-name.md"}
	if got := topLines(out); !slices.Contains(got, want[0]) || !slices.Contains(got, want[1]) || len(got) != 2 {
		t.Errorf("the ranked reads are %q, want %q\n%s", got, want, out)
	}
}

func TestStoreStatsPrintsTheWeeks(t *testing.T) {
	home, dir := statsStore(t)
	alpha := newDoc(t, dir, "memories/alpha.md", statsNow.Add(-40*day))
	beta := newDoc(t, dir, "dev/memories/beta.md", statsNow.Add(-10*day-2*time.Hour))
	idea := putVersion(t, dir, sqlstore.NewDocID(), nil, "notes/idea.md", statsBody, statsNow.Add(-20*day))
	failed := fmt.Sprintf("the reference 1234abcd fits no version of the document %s", alpha.Doc)
	writeStoreLog(t, dir,
		Event{Time: ago(25 * day), Session: "s0", Command: "orient", Outcome: "ok", Words: map[string]int{"header": 500, "~": 100}, Lines: map[string]int{"~": 10}},
		Event{Time: ago(10*day + time.Hour), Session: "s1", Level: "~", Command: "hook", Hook: "session-start", Outcome: "ok", Words: map[string]int{"header": 500, "~": 120}, Lines: map[string]int{"~": 11}},
		writeEvent(10*day, "remember", "dev/memories/beta.md", beta.Doc, beta.ID),
		writeEvent(9*day, "revise", "dev/memories/beta.md", beta.Doc, strings.Repeat("1", 64)),
		Event{Time: ago(3*day + time.Hour), Session: "s2", Command: "hook", Hook: "session-start", Outcome: "ok", Words: map[string]int{"header": 500, "~": 150}, Lines: map[string]int{"~": 12}},
		readEvent(3*day, "s2", "memories/alpha.md", alpha.Doc),
		readEvent(3*day, "s2", "memories/alpha.md", alpha.Doc),
		Event{Time: ago(3 * day), Session: "s2", Command: "hook", Hook: "tool", Paths: []string{"dev/memories/beta.md"}, Outcome: "ok"},
		readEvent(3*day, "s2", "notes/idea.md", idea.Doc),
		Event{Time: ago(3 * day), Session: "s2", Command: "show", Outcome: "error", Error: failed},
		Event{Time: ago(3 * day), Session: "s2", Command: "hook", Hook: "prompt", Outcome: "ok", Marks: []string{"again"}},
		Event{Time: ago(2 * day), Session: "t3", Agent: "codex", Command: "orient", Outcome: "ok"},
	)
	writeStoreRecords(t, dir, reflectRecord{Session: "s2", File: "claude/p/s2.jsonl", Corrections: []reflectCorrection{
		{Time: ago(3 * day), Quote: "q", Summary: "s", Verdict: verdictRetrieval}}})
	out := statsT(t, home)
	want := `memcore stats to 2026-12-10 10:00 UTC, in weeks of 7 days, newest first.

The 7 days to 2026-12-10 10:00 UTC:
  Capture of memories: 0 remembered, 0 revised, 0 forgotten. Other documents: 0 drafted, 0 revised, 0 forgotten.
  New memories: 0.
  Use: 2 sessions, 4 reads, 2.0 per session, 1 of them around memcore.
      2  memories/alpha.md
      1  dev/memories/beta.md
  Context: orient printed 1.0 times per session, 650 words each, about 867 tokens.
    header: 500 words, about 667 tokens
    ~: 150 words, about 200 tokens, 12 lines of 40
  Friction: 1 failed call.
      1  show: the reference <version> fits no version of the document <version>
  Marks: 1 #again, 0 #wrong, 0 #stale.
  Misses: 0 capture, 1 retrieval, 0 application, 0 stale, in 1 judged session of 2.

The 7 days to 2026-12-03 10:00 UTC:
  Capture of memories: 1 remembered, 1 revised, 0 forgotten. Other documents: 0 drafted, 0 revised, 0 forgotten.
  New memories: 1, with 1 mistake so far. Precision: 0%.
  Use: 1 session, 0 reads, 0.0 per session, 0 of them around memcore.
  Context: orient printed 1.0 times per session, 620 words each, about 827 tokens.
    header: 500 words, about 667 tokens
    ~: 120 words, about 160 tokens, 11 lines of 40
  Friction: 0 failed calls.
  Marks: 0 #again, 0 #wrong, 0 #stale.
  Misses: no judged session. memcore reflect judges them.

The 7 days to 2026-11-26 10:00 UTC:
  No call of memcore.

The 7 days to 2026-11-19 10:00 UTC:
  Capture of memories: 0 remembered, 0 revised, 0 forgotten. Other documents: 0 drafted, 0 revised, 0 forgotten.
  New memories: 0.
  Use: 1 session, 0 reads, 0.0 per session, 0 of them around memcore.
  Context: orient printed 1.0 times per session, 600 words each, about 800 tokens.
    header: 500 words, about 667 tokens
    ~: 100 words, about 133 tokens, 10 lines of 40
  Friction: 0 failed calls.
  Marks: 0 #again, 0 #wrong, 0 #stale.
  Misses: no judged session. memcore reflect judges them.

Memories with no logged read in 30 days:
  The use log starts on 2026-11-15, so this needs 30 days of it.
The log holds reads around memcore since 2026-12-07 10:00 UTC.
`
	if out != want {
		t.Errorf("stats prints:\n%s\nwant:\n%s", out, want)
	}
}

func TestStoreStatsOfAShortLog(t *testing.T) {
	home, dir := statsStore(t)
	writeStoreLog(t, dir, Event{Time: ago(10 * day), Session: "s1", Command: "orient", Outcome: "ok"})
	out := statsT(t, home)
	if n := strings.Count(out, "\nThe 7 days to "); n != 2 {
		t.Errorf("stats of a log of 10 days prints %d blocks, want 2:\n%s", n, out)
	}
}

func TestStoreStatsOfAnEmptyLog(t *testing.T) {
	home, _ := statsStore(t)
	want := "memcore stats to 2026-12-10 10:00 UTC, in weeks of 7 days, newest first.\n\nThe use log is empty.\n"
	if out := statsT(t, home); out != want {
		t.Errorf("stats of an empty log prints %q, want %q", out, want)
	}
}

func TestStoreStatsPrintsNoReview(t *testing.T) {
	home, dir := statsStore(t)
	v := newDoc(t, dir, "memories/fact.md", statsNow.Add(-2*day))
	writeStoreLog(t, dir,
		writeEvent(2*day, "remember", "memories/fact.md", v.Doc, v.ID),
		Event{Time: ago(day), Session: "s1", Command: "move", Paths: []string{"memories/fact.md", "memories/renamed.md"}, Outcome: "ok", Made: []string{strings.Repeat("2", 64)}})
	out := statsT(t, home)
	for _, word := range []string{"Review:", "commit", "pushed", "dropped", "fixup", "Accepted"} {
		if strings.Contains(out, word) {
			t.Errorf("stats prints %q:\n%s", word, out)
		}
	}
}

func TestStoreStatsCountsABrokenLine(t *testing.T) {
	home, dir := statsStore(t)
	writeStoreLog(t, dir, Event{Time: ago(day), Session: "s1", Command: "orient", Outcome: "ok"})
	f, err := os.OpenFile(filepath.Join(dir, storeLogFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"time": "2026-12-09T` + "\n")
	f.Close()
	out := statsT(t, home)
	if !strings.Contains(out, "\n1 line of the use log does not parse, so stats leaves it out.\n") {
		t.Errorf("stats does not count the broken line:\n%s", out)
	}
}

func TestStoreStatsGroupsErrorsThatNameAVersion(t *testing.T) {
	home, dir := statsStore(t)
	fail := func(id string) Event {
		return Event{Time: ago(day), Session: "s1", Command: "show", Outcome: "error", Error: "the reference " + id + " fits no version"}
	}
	writeStoreLog(t, dir, fail("1234abc"), fail(strings.Repeat("ab12", 16)), fail("deadbeef"))
	out := statsT(t, home)
	if !strings.Contains(out, "  Friction: 3 failed calls.\n      2  show: the reference <version> fits no version\n      1  show: the reference deadbeef fits no version\n") {
		t.Errorf("stats does not group the errors that name a version:\n%s", out)
	}
}

func TestStoreStatsCountsAMistake(t *testing.T) {
	const p = "memories/fact.md"
	made := strings.Repeat("3", 64)
	for _, tt := range []struct {
		name     string
		events   func(fact, second, other sqlstore.Version) []Event
		mistakes int
	}{
		{"a revise in 14 days", func(f, _, _ sqlstore.Version) []Event {
			return []Event{writeEvent(5*day, "revise", p, f.Doc, made)}
		}, 1},
		{"a forget in 14 days", func(f, _, _ sqlstore.Version) []Event {
			return []Event{writeEvent(5*day, "forget", p, f.Doc, made)}
		}, 1},
		{"a revise after 14 days", func(f, _, _ sqlstore.Version) []Event {
			return []Event{writeEvent(5*day, "revise", p, f.Doc, made)} // 15 days after the remember
		}, 0},
		{"a revise of another memory", func(_, _, o sqlstore.Version) []Event {
			return []Event{writeEvent(5*day, "revise", "memories/other.md", o.Doc, made)}
		}, 0},
		{"a revise of a second document at the same path", func(_, s, _ sqlstore.Version) []Event {
			return []Event{writeEvent(5*day, "revise", p, s.Doc, made)}
		}, 0},
		{"a failed revise", func(f, _, _ sqlstore.Version) []Event {
			return []Event{{Time: ago(5 * day), Session: "s1", Command: "revise", Paths: []string{p}, Docs: []string{f.Doc}, Outcome: "error", Error: "2 faults"}}
		}, 0},
		{"a revise that changed nothing", func(f, _, _ sqlstore.Version) []Event {
			return []Event{{Time: ago(5 * day), Session: "s1", Command: "revise", Paths: []string{p}, Docs: []string{f.Doc}, Outcome: "ok"}}
		}, 0},
		{"a failed forget", func(f, _, _ sqlstore.Version) []Event {
			return []Event{{Time: ago(5 * day), Session: "s1", Command: "forget", Paths: []string{p}, Docs: []string{f.Doc}, Outcome: "error", Error: "a link"}}
		}, 0},
		{"a move alone", func(_, _, _ sqlstore.Version) []Event {
			return []Event{{Time: ago(5 * day), Session: "s1", Command: "move", Paths: []string{p, "memories/renamed.md"}, Outcome: "ok", Made: []string{made}}}
		}, 0},
		{"a revise after a move", func(f, _, _ sqlstore.Version) []Event {
			return []Event{
				{Time: ago(6 * day), Session: "s1", Command: "move", Paths: []string{p, "memories/renamed.md"}, Outcome: "ok", Made: []string{made}},
				writeEvent(5*day, "revise", "memories/renamed.md", f.Doc, strings.Repeat("4", 64)),
			}
		}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home, dir := statsStore(t)
			// The remember lies 10 days ago, in week 1. For a revise after 14 days, it lies 20 days ago.
			at := 10 * day
			if tt.name == "a revise after 14 days" {
				at = 20 * day
			}
			fact := newDoc(t, dir, p, statsNow.Add(-at))
			second := newDoc(t, dir, p, statsNow.Add(-at+time.Hour))
			other := newDoc(t, dir, "memories/other.md", statsNow.Add(-at))
			events := append([]Event{writeEvent(at, "remember", p, fact.Doc, fact.ID)}, tt.events(fact, second, other)...)
			writeStoreLog(t, dir, events...)
			out := statsT(t, home)
			if want := fmt.Sprintf("  New memories: 1, with %s", plural(tt.mistakes, "mistake")); !strings.Contains(out, want) {
				t.Errorf("stats does not print %q:\n%s", want, out)
			}
		})
	}
}

func TestStoreStatsSaysSoFarForAYoungWeek(t *testing.T) {
	home, dir := statsStore(t)
	young := newDoc(t, dir, "memories/young.md", statsNow.Add(-10*day))
	old := newDoc(t, dir, "memories/old.md", statsNow.Add(-16*day))
	writeStoreLog(t, dir,
		writeEvent(16*day, "remember", "memories/old.md", old.Doc, old.ID),
		writeEvent(10*day, "remember", "memories/young.md", young.Doc, young.ID),
		Event{Time: ago(day), Session: "s1", Command: "orient", Outcome: "ok"})
	out := statsT(t, home)
	for _, line := range []string{
		"  New memories: 0.\n",
		"  New memories: 1, with 0 mistakes so far. Precision: 100%.\n",
		"  New memories: 1, with 0 mistakes. Precision: 100%.\n",
	} {
		if strings.Count(out, line) != 1 {
			t.Errorf("stats does not print %q once:\n%s", line, out)
		}
	}
}

func TestStoreStatsListsTheUnreadMemories(t *testing.T) {
	home, dir := statsStore(t)
	unread := newDoc(t, dir, "memories/unread.md", statsNow.Add(-40*day))
	read := newDoc(t, dir, "memories/read.md", statsNow.Add(-40*day))
	newDoc(t, dir, "memories/young.md", statsNow.Add(-10*day))
	gone := newDoc(t, dir, "memories/gone.md", statsNow.Add(-40*day))
	putVersion(t, dir, gone.Doc, &gone, "memories/gone.md", "", statsNow.Add(-20*day))
	moved := newDoc(t, dir, "memories/old-name.md", statsNow.Add(-40*day))
	putVersion(t, dir, moved.Doc, &moved, "memories/new-name.md", statsBody, statsNow.Add(-5*day))
	putVersion(t, dir, sqlstore.NewDocID(), nil, "notes/idea.md", statsBody, statsNow.Add(-40*day))
	writeStoreLog(t, dir,
		readEvent(35*day, "", "memories/unread.md", unread.Doc),
		readEvent(10*day, "", "memories/read.md", read.Doc))
	out := statsT(t, home)
	want := "\nMemories with no logged read in 30 days: 2.\n  memories/new-name.md\n  memories/unread.md\nThe log holds no read around memcore yet.\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("stats prints:\n%s\nwant it to end with:\n%s", out, want)
	}
}

func TestStoreStatsDatesAnUnreadMemoryFromItsFirstVersion(t *testing.T) {
	home, dir := statsStore(t)
	young := newDoc(t, dir, "memories/young.md", statsNow.Add(-10*day))
	// A machine with a slow clock writes the second version.
	putVersion(t, dir, young.Doc, &young, "memories/young.md", statsBody+"More.\n", statsNow.Add(-40*day))
	writeStoreLog(t, dir, Event{Time: ago(35 * day), Command: "orient", Outcome: "ok"})
	out := statsT(t, home)
	want := "\nMemories with no logged read in 30 days: 0.\n"
	if !strings.Contains(out, want) {
		t.Errorf("stats prints:\n%s\nwant it to hold:\n%s", out, want)
	}
}

func TestStoreStatsUnreadNeedsThirtyDaysOfLog(t *testing.T) {
	home, dir := statsStore(t)
	newDoc(t, dir, "memories/unread.md", statsNow.Add(-40*day))
	writeStoreLog(t, dir, Event{Time: ago(10 * day), Command: "orient", Outcome: "ok"})
	out := statsT(t, home)
	want := "\nMemories with no logged read in 30 days:\n  The use log starts on 2026-11-30, so this needs 30 days of it.\n"
	if !strings.Contains(out, want) {
		t.Errorf("stats prints:\n%s\nwant it to hold:\n%s", out, want)
	}
}

func TestStoreStatsUnderAPath(t *testing.T) {
	home, dir := statsStore(t)
	root := newDoc(t, dir, "memories/root.md", statsNow.Add(-9*day))
	beta := newDoc(t, dir, "dev/memories/beta.md", statsNow.Add(-9*day))
	note := putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/notes/old-name.md", statsBody, statsNow.Add(-9*day))
	writeStoreLog(t, dir,
		readEvent(8*day, "s1", "memories/root.md", root.Doc),
		readEvent(8*day, "s1", "memories/root.md", root.Doc),
		readEvent(8*day, "s1", "dev/memories/beta.md", beta.Doc),
		readEvent(8*day, "s1", "dev/notes/old-name.md", note.Doc))
	putVersion(t, dir, note.Doc, &note, "dev/notes/new-name.md", statsBody, statsNow.Add(-7*day))
	putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/plans/launch.md", statsBody, statsNow.Add(-9*day))
	putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/skills/deploy/SKILL.md", statsBody, statsNow.Add(-9*day))
	if got, want := statsT(t, home, "dev"), "Reads of the memories, notes and plans under dev, in the whole use log, by the path each one has now:\n"+
		"   1 dev/memories/beta.md\n   1 dev/notes/new-name.md\n   0 dev/plans/launch.md\n"; got != want {
		t.Errorf("stats dev prints:\n%s\nwant:\n%s", got, want)
	}
	if got, want := statsT(t, home, "."), "Reads of the memories, notes and plans under the whole store, in the whole use log, by the path each one has now:\n"+
		"   2 memories/root.md\n   1 dev/memories/beta.md\n   1 dev/notes/new-name.md\n   0 dev/plans/launch.md\n"; got != want {
		t.Errorf("stats . prints:\n%s\nwant:\n%s", got, want)
	}
	if out, err := run(t, home, "", "stats", "nothing/here"); err == nil || !strings.Contains(err.Error(), "no memory, note or plan is under nothing/here") {
		t.Errorf("stats of a path with no document: %v\n%s", err, out)
	}
}

func TestStoreStatsCountsTheMisses(t *testing.T) {
	home, dir := statsStore(t)
	writeStoreLog(t, dir,
		Event{Time: ago(2 * day), Session: "s1", Command: "hook", Hook: "session-start", Outcome: "ok"},
		Event{Time: ago(2 * day), Session: "s2", Command: "hook", Hook: "session-start", Outcome: "ok"})
	writeStoreRecords(t, dir, reflectRecord{Session: "s1", File: "claude/p/s1.jsonl", Corrections: []reflectCorrection{
		{Time: ago(2 * day), Quote: "a", Summary: "s", Verdict: verdictCapture},
		{Time: ago(2 * day), Quote: "b", Summary: "s", Verdict: verdictStale}}})
	out := statsT(t, home)
	if !strings.Contains(out, "  Misses: 1 capture, 0 retrieval, 0 application, 1 stale, in 1 judged session of 2.\n") {
		t.Errorf("stats does not count the misses of the records of the store:\n%s", out)
	}
}

func TestStoreStatsCountsACodexSession(t *testing.T) {
	home, dir := statsStore(t)
	writeStoreLog(t, dir,
		Event{Time: ago(2 * day), Session: "s1", Command: "hook", Hook: "session-start", Outcome: "ok"},
		Event{Time: ago(2 * day), Session: "t1", Agent: "codex", Command: "orient", Outcome: "ok"},
		Event{Time: ago(day), Session: "t1", Agent: "codex", Command: "show", Outcome: "ok", Paths: []string{"README.md"}})
	writeStoreRecords(t, dir, reflectRecord{Session: "t1", File: "codex/p/t1.jsonl", Corrections: []reflectCorrection{
		{Time: ago(2 * day), Quote: "a", Summary: "s", Verdict: verdictCapture}}})
	out := statsT(t, home)
	if !strings.Contains(out, "  Misses: 1 capture, 0 retrieval, 0 application, 0 stale, in 1 judged session of 2.\n") {
		t.Errorf("stats does not count the session of Codex:\n%s", out)
	}
}

func TestSessionStarts(t *testing.T) {
	first := Event{Time: ago(3 * day), Session: "s1", Command: "hook", Hook: "session-start", Outcome: "ok"}
	codex := Event{Time: ago(3 * day), Session: "t1", Agent: "codex", Command: "orient", Outcome: "ok"}
	for _, tt := range []struct {
		name   string
		events []Event
		want   map[string]map[string]Event
	}{
		{"a hook of Claude Code", []Event{first}, map[string]map[string]Event{"claude": {"s1": first}, "codex": {}}},
		{"a first event of Codex", []Event{codex}, map[string]map[string]Event{"claude": {}, "codex": {"t1": codex}}},
		{"a later event", []Event{
			{Time: ago(day), Session: "s1", Command: "hook", Hook: "session-start", Outcome: "ok"}, first,
			{Time: ago(day), Session: "t1", Agent: "codex", Command: "show", Outcome: "ok"}, codex,
		}, map[string]map[string]Event{"claude": {"s1": first}, "codex": {"t1": codex}}},
		{"an event with no session", []Event{{Time: ago(day), Command: "hook", Hook: "session-start", Outcome: "ok"}, {Time: ago(day), Agent: "codex", Command: "orient", Outcome: "ok"}},
			map[string]map[string]Event{"claude": {}, "codex": {}}},
	} {
		if got := sessionStarts(tt.events); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: the starts are %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

func TestStoreStatsRunsNoGit(t *testing.T) {
	home, dir := statsStore(t)
	v := newDoc(t, dir, "memories/fact.md", statsNow.Add(-40*day))
	writeStoreLog(t, dir, readEvent(35*day, "s1", "memories/fact.md", v.Doc))
	marker := markerGit(t)
	tmp := emptyTmp(t)
	statsT(t, home)
	statsT(t, home, ".")
	wantNoGit(t, marker, tmp)
}

func TestStoreStatsLogsItsEvent(t *testing.T) {
	home, dir := statsStore(t)
	statsT(t, home)
	e := lastStoreEvent(t, dir)
	if e.Command != "stats" || e.Outcome != "ok" || e.Paths != nil || e.Docs != nil || e.Made != nil {
		t.Errorf("the event of stats is %+v, want the command stats with no path, document or version", e)
	}
}

func TestStoreStatsOnAMachineWithNoStore(t *testing.T) {
	home, dir := statsStore(t)
	statsT(t, home)
	for _, name := range storeEntries(t, dir) {
		// The marks of the resident memcore come from autoServe, after every command of the store.
		if !slices.Contains([]string{"memory.db", "memory.db-wal", "memory.db-shm", serveLock, "serve.schedule", serveStarted}, name) {
			t.Errorf("stats on a machine with no store wrote %s", name)
		}
	}
	if !slices.Contains(storeEntries(t, dir), "memory.db") {
		t.Error("stats on a machine with no store made no store")
	}
	if n := len(storeEvents(t, dir)); n != 1 {
		t.Errorf("the use log holds %d events, want the one of stats", n)
	}
}

func TestStoreStatsBeforeASync(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	setClock(t, statsNow)
	dir := connectedStore(t)
	starts := syncStarts(t, nil)
	writeStoreRecords(t, dir, reflectRecord{Session: "s1", File: "claude/p/s1.jsonl"})
	answers := filepath.Join(dir, "answers.jsonl")
	writeT(t, dir, "answers.jsonl", `{"id":"abc","session":"s1","time":"t","answered":"t"}`+"\n")
	heads, versions := headIDs(t, dir), versionCount(t, dir)
	records := readT(t, filepath.Join(dir, storeReflectFile))
	answered := readT(t, answers)
	statsT(t, home)
	if want := []string{dir + " sync"}; !reflect.DeepEqual(*starts, want) {
		t.Errorf("stats started %v, want %v", *starts, want)
	}
	if _, err := os.Stat(filepath.Join(dir, syncStarted)); err != nil {
		t.Errorf("stats left no mark of the sync: %v", err)
	}
	if !reflect.DeepEqual(headIDs(t, dir), heads) || versionCount(t, dir) != versions {
		t.Error("stats changed the versions of the store")
	}
	if readT(t, filepath.Join(dir, storeReflectFile)) != records || readT(t, answers) != answered {
		t.Error("stats changed a record or an answer")
	}
}

func TestStoreHelpListsStats(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	out, err := run(t, home, "", "help")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	if !regexp.MustCompile(`\n  memcore stats \[<path>\] +Measures whether memory helps, per week, from the use log of the store\.`).MatchString(out) {
		t.Errorf("help does not list stats:\n%s", out)
	}
}

func TestStoreOrientLeavesOutStats(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	out, err := run(t, home, "", "orient")
	if err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	if strings.Contains(out, "memcore stats") {
		t.Errorf("orient lists stats:\n%s", out)
	}
}

func TestStoreHelpOfStatsNamesNoPush(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	for _, args := range [][]string{{"help", "stats"}, {"stats", "--help"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !strings.HasPrefix(out, "memcore stats [<path>]\n") {
			t.Errorf("%v prints another help:\n%s", args, out)
		}
		for _, word := range []string{"push", "commit", "queue", "git"} {
			if strings.Contains(strings.ToLower(out), word) {
				t.Errorf("%v names %q:\n%s", args, word, out)
			}
		}
	}
}
