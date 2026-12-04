package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/thinking"
)

// reflectNow is the time of the call in the tests of a reflect pass on the store.
var reflectNow = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

// personLines returns the lines of the person, one for each text, a minute apart from at.
func personLines(at time.Time, texts ...string) []archive.Line {
	var lines []archive.Line
	for i, text := range texts {
		lines = append(lines, archive.Line{Time: at.Add(time.Duration(i) * time.Minute).UTC().Format(time.RFC3339), Who: "you", Text: text})
	}
	return lines
}

// putTranscript appends lines to the transcript with key and header h in the archive of the store in dir.
func putTranscript(t *testing.T, dir, key string, h archive.Header, lines []archive.Line) {
	t.Helper()
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Append(key, h, lines, nil); err != nil {
		t.Fatal(err)
	}
}

// unitsOf returns the due transcripts of the archive of the store in dir.
func unitsOf(t *testing.T, dir string, events []Event, records []reflectRecord, now time.Time) []reflectUnit {
	t.Helper()
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	units, err := storeReflectUnits(a, events, records, now)
	if err != nil {
		t.Fatal(err)
	}
	return units
}

// claudeHeader returns the header of an invented session of Claude Code.
func claudeHeader(session string) archive.Header {
	return archive.Header{Agent: "claude", Session: session, Dir: "/work/dev"}
}

func TestArchiveTextIsATrimmedTranscript(t *testing.T) {
	h := archive.Header{Agent: "claude", Session: "s1", Dir: "/work/<dev>"}
	lines := []archive.Line{{Time: "2026-11-18T10:00:00Z", Who: "you", Text: "Use <b> & small commits."}, {Time: "2026-11-18T10:01:00Z", Who: "agent", Text: "Yes."}}
	text := archiveText(h, lines)
	want := `{"agent":"claude","session":"s1","dir":"/work/<dev>"}` + "\n" +
		`{"time":"2026-11-18T10:00:00Z","who":"you","text":"Use <b> & small commits."}` + "\n" +
		`{"time":"2026-11-18T10:01:00Z","who":"agent","text":"Yes."}` + "\n"
	if text != want {
		t.Errorf("archiveText is\n%s\nwant\n%s", text, want)
	}
	gotH, gotLines, err := archive.Parse([]byte(text))
	if err != nil || gotH != h || !reflect.DeepEqual(gotLines, lines) {
		t.Errorf("archive.Parse reads back %+v, %+v, %v; want %+v, %+v", gotH, gotLines, err, h, lines)
	}
}

func TestStoreReflectUnits(t *testing.T) {
	old := reflectNow.Add(-48 * time.Hour)
	key := "claude/p1/s1.jsonl"
	start := startEvent("s1", old, "")
	for _, tt := range []struct {
		name    string
		put     func(t *testing.T, dir string)
		events  []Event
		records []reflectRecord
		want    []string
	}{
		{"a due transcript", func(t *testing.T, dir string) {
			putTranscript(t, dir, key, claudeHeader("s1"), personLines(old, "Use small commits."))
		}, []Event{start}, nil, []string{key}},
		{"no logged start", func(t *testing.T, dir string) {
			putTranscript(t, dir, key, claudeHeader("s1"), personLines(old, "Use small commits."))
		}, []Event{{Time: old.Format(time.RFC3339), Session: "s1", Command: "show", Outcome: "ok"}}, nil, nil},
		{"a young last line", func(t *testing.T, dir string) {
			putTranscript(t, dir, key, claudeHeader("s1"), personLines(reflectNow.Add(-10*time.Minute), "Still running."))
		}, []Event{start}, nil, nil},
		{"a subagent", func(t *testing.T, dir string) {
			putTranscript(t, dir, "claude/p1/s1/subagents/agent-1.jsonl", archive.Header{Agent: "claude", Session: "s1", Parent: "s1"}, personLines(old, "Do it."))
		}, []Event{start}, nil, nil},
		{"a codex exec run", func(t *testing.T, dir string) {
			putTranscript(t, dir, "codex/p1/t1.jsonl", archive.Header{Agent: "codex", Session: "t1", Source: "exec"}, personLines(old, "Run it."))
		}, []Event{{Time: old.Format(time.RFC3339), Session: "t1", Agent: "codex", Command: "orient", Outcome: "ok"}}, nil, nil},
		{"a record with the same count", func(t *testing.T, dir string) {
			putTranscript(t, dir, key, claudeHeader("s1"), personLines(old, "One.", "Two."))
		}, []Event{start}, []reflectRecord{{Session: "s1", File: key, Lines: 2}}, nil},
		{"a record with a smaller count", func(t *testing.T, dir string) {
			putTranscript(t, dir, key, claudeHeader("s1"), personLines(old, "One.", "Two."))
		}, []Event{start}, []reflectRecord{{Session: "s1", File: key, Lines: 1}}, []string{key}},
		{"two sessions in the order of their starts", func(t *testing.T, dir string) {
			putTranscript(t, dir, key, claudeHeader("s1"), personLines(old, "One."))
			putTranscript(t, dir, "claude/p1/s0.jsonl", claudeHeader("s0"), personLines(old, "Zero."))
			putTranscript(t, dir, "claude/p1/s1.0123abcd.jsonl", archive.Header{Agent: "claude", Session: "s1", Dir: "/elsewhere"}, personLines(old, "Beside."))
		}, []Event{start, startEvent("s0", old.Add(-time.Hour), "")}, nil, []string{"claude/p1/s0.jsonl", "claude/p1/s1.0123abcd.jsonl", key}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.put(t, dir)
			var got []string
			for _, u := range unitsOf(t, dir, tt.events, tt.records, reflectNow) {
				got = append(got, u.File)
				if u.Blob != "" || u.Level != "~/dev" && u.Session == "s1" {
					t.Errorf("the unit %+v holds a blob, or another level than ~/dev", u)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("the due transcripts are %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStoreReflectUnitTakesTheDirectoryOfCodexFromTheHeader(t *testing.T) {
	home := newHome(t)
	dir := t.TempDir()
	old := reflectNow.Add(-48 * time.Hour)
	putTranscript(t, dir, "codex/p1/t1.jsonl", archive.Header{Agent: "codex", Session: "t1", Dir: filepath.Join(home, "dev", "shop")}, personLines(old, "Run it."))
	events := []Event{{Time: old.Format(time.RFC3339), Session: "t1", Agent: "codex", Command: "orient", Level: "~/dev", Dir: "~/elsewhere", Outcome: "ok"}}
	units := unitsOf(t, dir, events, nil, reflectNow)
	if len(units) != 1 || units[0].Dir != "~/dev/shop" || units[0].Level != "~/dev" || !units[0].Start.Equal(old) {
		t.Errorf("the units are %+v, want one at ~/dev/shop with the level ~/dev", units)
	}
}

// memoryAt returns the stored body of an invented memory with a description and a body.
func memoryAt(description, body string) string {
	return "---\ndescription: " + description + "\n---\n\n" + body + "\n"
}

// bodiesOf returns the body of each memory by its path.
func bodiesOf(memories []thinking.Memory) map[string]string {
	out := map[string]string{}
	for _, m := range memories {
		out[m.Path] = m.Body
	}
	return out
}

// memoriesAt returns the memories on the path of level at the time at, from the store in dir.
func memoriesAt(t *testing.T, dir, level string, at time.Time) []thinking.Memory {
	t.Helper()
	s := openSQL(t, dir)
	memories, err := storeMemories(s, level, at.UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	return memories
}

func TestStoreMemoriesAtATime(t *testing.T) {
	dir := t.TempDir()
	at := reflectNow.Add(-24 * time.Hour)
	before, after := at.Add(-time.Hour), at.Add(time.Hour)
	putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/before.md", memoryAt("Read before.", "Before."), before)
	putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/after.md", memoryAt("Read after.", "After."), after)
	v1 := putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/revised.md", memoryAt("Read revised.", "Old."), before)
	putVersion(t, dir, v1.Doc, &v1, "dev/memories/revised.md", memoryAt("Read revised.", "New."), after)
	gone := putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/gone.md", memoryAt("Read gone.", "Gone."), before.Add(-time.Hour))
	putVersion(t, dir, gone.Doc, &gone, "dev/memories/gone.md", "", before)
	putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/root.md", memoryAt("Read at the root.", "Root."), before)
	putVersion(t, dir, sqlstore.NewDocID(), nil, "other/memories/other.md", memoryAt("Read other.", "Other."), before)
	putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/notes/idea.md", memoryAt("Read an idea.", "Idea."), before)
	got := memoriesAt(t, dir, "~/dev", at)
	want := map[string]string{"dev/memories/before.md": "Before.", "dev/memories/revised.md": "Old.", "memories/root.md": "Root."}
	if !reflect.DeepEqual(bodiesOf(got), want) {
		t.Errorf("the memories at the time are %q, want %q", bodiesOf(got), want)
	}
	for _, m := range got {
		if m.Path == "dev/memories/before.md" && m.Description != "Read before." {
			t.Errorf("the description of %s is %q", m.Path, m.Description)
		}
	}
}

func TestStoreMemoriesSkipAPurgedBody(t *testing.T) {
	dir := t.TempDir()
	at := reflectNow.Add(-24 * time.Hour)
	purged := putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/purged.md", memoryAt("Read purged.", "Secret."), at.Add(-time.Hour))
	putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/kept.md", memoryAt("Read kept.", "Kept."), at.Add(-time.Hour))
	s := openSQL(t, dir)
	if err := s.Purge(purged.Body, 1); err != nil {
		t.Fatal(err)
	}
	if got, want := bodiesOf(memoriesAt(t, dir, "~", at)), map[string]string{"memories/kept.md": "Kept."}; !reflect.DeepEqual(got, want) {
		t.Errorf("the memories are %q, want %q", got, want)
	}
}

func TestStoreMemoriesKeepTheNewestHeadOfAPath(t *testing.T) {
	dir := t.TempDir()
	at := reflectNow.Add(-24 * time.Hour)
	putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/shared.md", memoryAt("Read shared.", "Older document."), at.Add(-3*time.Hour))
	putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/shared.md", memoryAt("Read shared.", "Newer document."), at.Add(-2*time.Hour))
	v1 := putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/conflict.md", memoryAt("Read conflict.", "One."), at.Add(-3*time.Hour))
	putVersion(t, dir, v1.Doc, &v1, "memories/conflict.md", memoryAt("Read conflict.", "Left."), at.Add(-time.Hour))
	putVersion(t, dir, v1.Doc, &v1, "memories/conflict.md", memoryAt("Read conflict.", "Right."), at.Add(-2*time.Hour))
	// A newer forget of another document at the same path hides no live memory.
	putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/kept.md", memoryAt("Read kept.", "Kept."), at.Add(-3*time.Hour))
	gone := putVersion(t, dir, sqlstore.NewDocID(), nil, "memories/kept.md", memoryAt("Read kept.", "Gone."), at.Add(-150*time.Minute))
	putVersion(t, dir, gone.Doc, &gone, "memories/kept.md", "", at.Add(-time.Hour))
	want := map[string]string{"memories/shared.md": "Newer document.", "memories/conflict.md": "Left.", "memories/kept.md": "Kept."}
	if got := bodiesOf(memoriesAt(t, dir, "~", at)); !reflect.DeepEqual(got, want) {
		t.Errorf("the memories are %q, want %q", got, want)
	}
}

// correctionsAt returns a correction for each time.
func correctionsAt(times ...time.Time) []thinking.Correction {
	var out []thinking.Correction
	for i, at := range times {
		out = append(out, thinking.Correction{Time: at.UTC().Format(time.RFC3339), Quote: "q" + string(rune('a'+i)), Summary: "s"})
	}
	return out
}

func TestCorrectionsGroupByTheirHeads(t *testing.T) {
	dir := t.TempDir()
	old := reflectNow.Add(-48 * time.Hour)
	first := putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/fact.md", memoryAt("Read the fact.", "One."), old.Add(-time.Hour))
	second := putVersion(t, dir, first.Doc, &first, "dev/memories/fact.md", memoryAt("Read the fact.", "Two."), old.Add(30*time.Minute))
	events := []Event{startEvent("s1", old, "")}
	corrections := correctionsAt(old.Add(10*time.Minute), old.Add(40*time.Minute), old.Add(20*time.Minute))
	s := openSQL(t, dir)
	groups, err := groupByHeads(s, events, "s1", "~/dev", corrections)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("%d groups, want 2: %+v", len(groups), groups)
	}
	if g := groups[0]; g.before || !reflect.DeepEqual(g.indices, []int{0, 2}) || len(g.heads) != 1 || g.heads[0].ID != first.ID {
		t.Errorf("the first group is %+v, want the corrections 0 and 2 with the head %s", g, first.ID)
	}
	if g := groups[1]; g.before || !reflect.DeepEqual(g.indices, []int{1}) || len(g.heads) != 1 || g.heads[0].ID != second.ID {
		t.Errorf("the second group is %+v, want the correction 1 with the head %s", g, second.ID)
	}
	if want := old.Add(20 * time.Minute); !groups[0].latest.Equal(want) {
		t.Errorf("the latest time of the first group is %v, want %v", groups[0].latest, want)
	}
}

func TestACorrectionBeforeTheFirstEventIsBefore(t *testing.T) {
	dir := t.TempDir()
	old := reflectNow.Add(-48 * time.Hour)
	putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/fact.md", memoryAt("Read the fact.", "One."), old.Add(-2*time.Hour))
	events := []Event{{Time: old.Format(time.RFC3339), Session: "s1", Command: "show", Outcome: "ok"}, startEvent("s1", old.Add(time.Hour), "")}
	corrections := correctionsAt(old.Add(-time.Minute), old.Add(time.Minute))
	s := openSQL(t, dir)
	groups, err := groupByHeads(s, events, "s1", "~/dev", corrections)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 || !groups[0].before || !reflect.DeepEqual(groups[0].indices, []int{0}) || groups[0].heads != nil {
		t.Fatalf("the groups are %+v, want the correction 0 in the group of before", groups)
	}
	if groups[1].before || !reflect.DeepEqual(groups[1].indices, []int{1}) {
		t.Errorf("the second group is %+v, want the correction 1 for the judge", groups[1])
	}
	// A session that the use log does not hold saw nothing.
	if groups, err := groupByHeads(s, nil, "s1", "~/dev", corrections); err != nil || len(groups) != 1 || !groups[0].before {
		t.Errorf("the groups of an unseen session are %+v, %v; want one group of before", groups, err)
	}
}

func TestAStoreRecordHoldsLinesAndNoBlob(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, storeReflectFile)
	r := reflectRecord{Session: "s1", File: "claude/p1/s1.jsonl", Lines: 9, Corrections: []reflectCorrection{}}
	if err := appendReflectFile(p, r, true); err != nil {
		t.Fatal(err)
	}
	text := readT(t, p)
	if !strings.Contains(text, `"file":"claude/p1/s1.jsonl"`) || !strings.Contains(text, `"lines":9`) || strings.Contains(text, `"blob"`) {
		t.Errorf("the record of the store is %s, want its key and its lines, and no blob", text)
	}
	records, err := readReflectFile(p)
	if err != nil || len(records) != 1 || !reflect.DeepEqual(records[0], r) {
		t.Errorf("the records read back as %+v, %v; want %+v", records, err, r)
	}
	b, err := json.Marshal(reflectRecord{Session: "s1", File: "claude/p1/s1.jsonl", Blob: "b1"})
	if err != nil || strings.Contains(string(b), `"lines"`) || !strings.Contains(string(b), `"blob":"b1"`) {
		t.Errorf("a record of the git store encodes as %s, %v; want its blob and no lines", b, err)
	}
}

func TestAStoreAppendSetsTheMode(t *testing.T) {
	for _, tt := range []struct {
		name   string
		file   string
		append func(p string) error
	}{
		{"a records file", storeReflectFile, func(p string) error {
			return appendReflectFile(p, reflectRecord{Session: "s1", File: "claude/p1/s1.jsonl", Lines: 1}, true)
		}},
		{"an answers file", storeAnswersFile, func(p string) error {
			return appendAnswersFile(p, []reflectAnswer{{ID: "abc", Session: "s1", Answered: "t"}}, true)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), tt.file)
			if err := os.WriteFile(p, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := tt.append(p); err != nil {
				t.Fatal(err)
			}
			wantPrivate(t, p)
		})
	}
}

func TestAGitAppendKeepsTheModeOfAnExistingFile(t *testing.T) {
	_, repo, _ := newMemory(t)
	for _, p := range []string{reflectPath(repo), answersPath(repo)} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := appendReflect(repo, reflectRecord{Session: "s1", File: "claude/p1/s1.jsonl", Blob: "b1"}); err != nil {
		t.Fatal(err)
	}
	if err := appendAnswers(repo, []reflectAnswer{{ID: "abc", Session: "s1", Answered: "t"}}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{reflectPath(repo), answersPath(repo)} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("an append of the git store left %s with %v, %v; want the mode 0644", p, info.Mode(), err)
		}
	}
}

// passOld is the time of the first line of s-first in passFixture.
var passOld = reflectNow.Add(-48 * time.Hour)

// passMemory is the path of the memory of passFixture.
const passMemory = "dev/memories/ask-before-push.md"

// passFixture makes a store with one memory at ~/dev, and an archive with two old sessions there: s-first with
// three lines of the person, and s-second with one. The use log holds the start of each. It returns the home, the
// folder of the store and the version of the memory.
func passFixture(t *testing.T) (home, dir string, memory sqlstore.Version) {
	t.Helper()
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home = newHome(t)
	dir = sqlEnv(t)
	return home, dir, passStore(t, dir)
}

// passStore fills the store in dir as passFixture says, and sets the clock to reflectNow.
func passStore(t *testing.T, dir string) sqlstore.Version {
	t.Helper()
	setClock(t, reflectNow)
	v := putVersion(t, dir, sqlstore.NewDocID(), nil, passMemory, memoryAt("Read before you push: ask the person first.", "Push only when the person asks."), passOld.Add(-time.Hour))
	putTranscript(t, dir, "claude/p1/s-first.jsonl", claudeHeader("s-first"), personLines(passOld, "Add a retry.", "Never push without asking.", "Use small commits."))
	putTranscript(t, dir, "claude/p1/s-second.jsonl", claudeHeader("s-second"), personLines(passOld.Add(time.Hour), "Rename the flag."))
	writeStoreLog(t, dir, startEvent("s-first", passOld, ""), startEvent("s-second", passOld.Add(time.Hour), ""))
	return v
}

// reflectT runs reflect with args, and fails the test on an error.
func reflectT(t *testing.T, home string, args ...string) string {
	t.Helper()
	out, err := run(t, home, "", append([]string{"reflect"}, args...)...)
	if err != nil {
		t.Fatalf("reflect %v: %v\n%s", args, err, out)
	}
	return out
}

// storeRecords returns the records of the store in dir.
func storeRecords(t *testing.T, dir string) []reflectRecord {
	t.Helper()
	records, err := readReflectFile(filepath.Join(dir, storeReflectFile))
	if err != nil {
		t.Fatal(err)
	}
	return records
}

// noAgent fails the test at any call of the agent.
func noAgent(t *testing.T) *[]thinking.Request {
	t.Helper()
	fail := func(thinking.Request) (thinking.Reply, error) {
		t.Error("a call of the agent")
		return thinking.Reply{}, errors.New("no agent")
	}
	return fakeAgent(t, func(_ int, req thinking.Request) (thinking.Reply, error) { return fail(req) }, fail)
}

// wantLines checks that out holds each of lines.
func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out, line) {
			t.Errorf("the output lacks %q:\n%s", line, out)
		}
	}
}

func TestStoreReflectPass(t *testing.T) {
	home, dir, _ := passFixture(t)
	calls := fakeAgent(t, twoCorrections(0.10), heldAndNone(0.05))
	out := reflectT(t, home)
	wantLines(t, out,
		"2026-11-18 ~/dev s-first: 2 corrections: 1 capture, 1 retrieval, 0 application, 0 stale, 0 unrelated.\n",
		"2026-11-18 ~/dev s-secon: 0 corrections.\n",
		"Judged 2 sessions with 2 corrections: 1 capture, 1 retrieval, 0 application, 0 stale, 0 unrelated.\n",
		"The pass cost about 0.25 dollars at API prices. No session waits.\n")
	if len(*calls) != 3 {
		t.Fatalf("%d calls of the agent, want 3: two extractions and one judge", len(*calls))
	}
	for i, req := range *calls {
		if req.Model != "sonnet" {
			t.Errorf("call %d uses the model %q, want sonnet", i, req.Model)
		}
	}
	if in := (*calls)[1].Input; !strings.Contains(in, "Push only when the person asks.") || !strings.Contains(in, passMemory) {
		t.Errorf("the judge does not see the memory of the session:\n%s", in)
	}
	records := storeRecords(t, dir)
	if len(records) != 2 {
		t.Fatalf("records = %+v, want 2", records)
	}
	first := records[0]
	if first.Session != "s-first" || first.File != "claude/p1/s-first.jsonl" || first.Lines != 3 || first.Blob != "" || first.Agent != "claude" ||
		first.Model != "sonnet" || first.Level != "~/dev" || first.Time != reflectNow.Format(time.RFC3339) || first.Cost < 0.149 || first.Cost > 0.151 {
		t.Errorf("record = %+v", first)
	}
	if c := first.Corrections; len(c) != 2 || c[0].Verdict != verdictRetrieval || c[0].Path != passMemory || c[0].Quote != "Never push without asking." ||
		c[1].Verdict != verdictCapture || c[0].Time != passOld.Add(time.Minute).Format(time.RFC3339) {
		t.Errorf("corrections = %+v", c)
	}
	if second := records[1]; second.Session != "s-second" || second.Lines != 1 || second.Corrections == nil || len(second.Corrections) != 0 {
		t.Errorf("record of the session without a correction = %+v", second)
	}

	// A second pass judges nothing new.
	noAgent(t)
	if out := reflectT(t, home); out != "No session waits for a reflect pass.\n" {
		t.Errorf("a second pass prints:\n%s", out)
	}
}

func TestStoreReflectGivesTheJudgeTheMemoriesOfTheTime(t *testing.T) {
	home, dir, v := passFixture(t)
	// The memory changes, and a new one appears, after the corrections of s-first.
	putVersion(t, dir, v.Doc, &v, passMemory, memoryAt("Read before you push: ask the person first.", "Push only after a yes."), passOld.Add(30*time.Minute))
	putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/later.md", memoryAt("Read later.", "Later."), passOld.Add(30*time.Minute))
	var judged []string
	fakeAgent(t, twoCorrections(0), func(req thinking.Request) (thinking.Reply, error) {
		judged = append(judged, req.Input)
		return heldAndNone(0)(req)
	})
	reflectT(t, home)
	if len(judged) != 1 {
		t.Fatalf("%d calls of the judge, want 1", len(judged))
	}
	in := judged[0]
	if !strings.Contains(in, "Push only when the person asks.") || strings.Contains(in, "Push only after a yes.") || strings.Contains(in, "dev/memories/later.md") {
		t.Errorf("the judge does not get the memories at the time of the corrections:\n%s", in)
	}
}

func TestStoreReflectTellsARetrievalFromAnApplicationMiss(t *testing.T) {
	home, dir, v := passFixture(t)
	writeStoreLog(t, dir, startEvent("s-first", passOld, ""), startEvent("s-second", passOld.Add(time.Hour), ""),
		Event{Time: passOld.Add(30 * time.Second).Format(time.RFC3339), Session: "s-first", Command: "show", Paths: []string{passMemory}, Docs: []string{v.Doc}, Outcome: "ok"})
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	out := reflectT(t, home)
	wantLines(t, out, " ~/dev s-first: 2 corrections: 1 capture, 0 retrieval, 1 application, 0 stale, 0 unrelated.\n")
}

func TestStoreReflectJudgesNoCorrectionFromBefore(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home := newHome(t)
	dir := sqlEnv(t)
	setClock(t, reflectNow)
	putTranscript(t, dir, "claude/p1/s-early.jsonl", claudeHeader("s-early"), personLines(passOld, "Never push without asking.", "Use small commits."))
	// memcore saw the session first after both corrections.
	writeStoreLog(t, dir, startEvent("s-early", passOld.Add(time.Hour), ""))
	calls := fakeAgent(t, func(int, thinking.Request) (thinking.Reply, error) {
		return thinking.Reply{Output: []byte(`{"corrections":[{"time":"","quote":"Never push without asking.","summary":"Ask before a push."},{"time":"","quote":"Use small commits.","summary":"Commit small."}]}`)}, nil
	}, func(thinking.Request) (thinking.Reply, error) {
		t.Error("a call of the judge")
		return thinking.Reply{}, errors.New("no judge")
	})
	out := reflectT(t, home)
	wantLines(t, out, " ~/dev s-early: 2 corrections: 0 capture, 0 retrieval, 0 application, 0 stale, 0 unrelated, 2 before memory.\n")
	if len(*calls) != 1 {
		t.Errorf("%d calls of the agent, want 1: the extraction", len(*calls))
	}
	records := storeRecords(t, dir)
	if len(records) != 1 || len(records[0].Corrections) != 2 || records[0].Corrections[0].Verdict != verdictBefore || records[0].Corrections[1].Verdict != verdictBefore {
		t.Errorf("records = %+v, want two corrections before memory", records)
	}
}

func TestStoreReflectReadsAGrownTranscriptAgain(t *testing.T) {
	home, dir, _ := passFixture(t)
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	reflectT(t, home)
	putTranscript(t, dir, "claude/p1/s-first.jsonl", claudeHeader("s-first"), personLines(passOld, "Add a retry.", "Never push without asking.", "Use small commits.", "Run the tests first."))
	calls := fakeAgent(t, func(_ int, req thinking.Request) (thinking.Reply, error) {
		if !strings.Contains(req.Input, `"session":"s-first"`) {
			t.Errorf("the pass reads another transcript again:\n%s", req.Input)
		}
		return thinking.Reply{Output: []byte(`{"corrections":[{"time":"","quote":"Never push without asking.","summary":"Ask before a push."},{"time":"","quote":"Use small commits.","summary":"Commit small."},{"time":"","quote":"Run the tests first.","summary":"Test first."}]}`)}, nil
	}, func(thinking.Request) (thinking.Reply, error) {
		return thinking.Reply{Output: []byte(`{"findings":[{"index":0,"kind":"holds","path":"` + passMemory + `","reason":"The memory says so."},{"index":1,"kind":"none","reason":"No memory holds it."},{"index":2,"kind":"none","reason":"No memory holds it."}]}`)}, nil
	})
	out := reflectT(t, home)
	wantLines(t, out,
		" ~/dev s-first: 1 correction: 1 capture, 0 retrieval, 0 application, 0 stale, 0 unrelated.\n",
		"Judged 1 session with 1 correction: 1 capture,")
	if len(*calls) != 2 {
		t.Errorf("%d calls of the agent, want 2", len(*calls))
	}
	// The newer record of a key replaces the older one, so each correction counts once.
	records := storeRecords(t, dir)
	if len(records) != 2 || records[1].File != "claude/p1/s-first.jsonl" || records[1].Lines != 4 || len(records[1].Corrections) != 3 {
		t.Errorf("records = %+v, want a newer record of s-first with 4 lines", records)
	}
	if n := len(reflectCorrections(records)); n != 3 {
		t.Errorf("the records hold %d corrections, want 3", n)
	}
	if b, err := os.ReadFile(filepath.Join(dir, storeReflectFile)); err != nil || strings.Count(string(b), "\n") != 3 {
		t.Errorf("reflect.jsonl holds %q, %v; want 3 lines", b, err)
	}
}

func TestStoreReflectSkipsAJudgedTranscript(t *testing.T) {
	home, dir, _ := passFixture(t)
	for _, r := range []reflectRecord{{Session: "s-first", File: "claude/p1/s-first.jsonl", Lines: 3}, {Session: "s-second", File: "claude/p1/s-second.jsonl", Lines: 1}} {
		if err := appendReflectFile(filepath.Join(dir, storeReflectFile), r, true); err != nil {
			t.Fatal(err)
		}
	}
	noAgent(t)
	if out := reflectT(t, home); out != "No session waits for a reflect pass.\n" {
		t.Errorf("reflect prints:\n%s", out)
	}
}

func TestStoreReflectSkipsATranscriptThatLeftTheArchive(t *testing.T) {
	for _, args := range [][]string{nil, {"--sessions", "2"}} {
		t.Run(strings.Join(append([]string{"reflect"}, args...), " "), func(t *testing.T) {
			skipsALeftTranscript(t, args...)
		})
	}
}

// skipsALeftTranscript runs a pass with args, in which s-second leaves the archive. A session that left takes no
// place among the sessions of --sessions.
func skipsALeftTranscript(t *testing.T, args ...string) {
	home, dir, _ := passFixture(t)
	putTranscript(t, dir, "claude/p1/s-third.jsonl", claudeHeader("s-third"), personLines(passOld.Add(2*time.Hour), "Name it well."))
	writeStoreLog(t, dir, startEvent("s-first", passOld, ""), startEvent("s-second", passOld.Add(time.Hour), ""), startEvent("s-third", passOld.Add(2*time.Hour), ""))
	extract := twoCorrections(0)
	var sessions []string
	fakeAgent(t, func(n int, req thinking.Request) (thinking.Reply, error) {
		h, _, _ := archive.Parse([]byte(req.Input[strings.Index(req.Input, `{"agent"`):]))
		sessions = append(sessions, h.Session)
		if n == 1 {
			// s-second leaves the archive after the pass listed its units, while no pass holds the archive.
			a, err := archive.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			if _, err := a.Remove(archive.Root("claude/p1/s-second.jsonl"), reflectNow.UnixNano()); err != nil {
				t.Fatal(err)
			}
		}
		return extract(n, req)
	}, heldAndNone(0))
	out := reflectT(t, home, args...)
	if !reflect.DeepEqual(sessions, []string{"s-first", "s-third"}) {
		t.Errorf("the extractions read %q, want s-first and s-third", sessions)
	}
	var got []string
	for _, r := range storeRecords(t, dir) {
		got = append(got, r.Session)
	}
	if !reflect.DeepEqual(got, []string{"s-first", "s-third"}) {
		t.Errorf("the records are of %q, want s-first and s-third", got)
	}
	wantLines(t, out, "Judged 2 sessions with 2 corrections", "No session waits.\n")
	if strings.Contains(out, "The pass stopped") {
		t.Errorf("the pass names a stop, and it judged every session:\n%s", out)
	}
}

func TestStoreReflectStopsAtItsBudget(t *testing.T) {
	home, dir, _ := passFixture(t)
	fakeAgent(t, twoCorrections(0.20), heldAndNone(0.07))
	out := reflectT(t, home, "--budget", "0.25")
	wantLines(t, out, "Judged 1 session with 2 corrections", "about 0.27 dollars at API prices. 1 session waits.\n", "The pass stopped at its budget of 0.25 dollars.\n")
	if records := storeRecords(t, dir); len(records) != 1 {
		t.Errorf("%d records, want 1", len(records))
	}
}

func TestStoreReflectTakesTheModelOfTheFlag(t *testing.T) {
	home, dir, _ := passFixture(t)
	calls := fakeAgent(t, twoCorrections(0), heldAndNone(0))
	reflectT(t, home, "--model", "haiku")
	for i, req := range *calls {
		if req.Model != "haiku" {
			t.Errorf("call %d uses the model %q, want haiku", i, req.Model)
		}
	}
	for _, r := range storeRecords(t, dir) {
		if r.Model != "haiku" {
			t.Errorf("record %+v, want the model haiku", r)
		}
	}
}

func TestStoreReflectRefusesBadFlags(t *testing.T) {
	home, dir, _ := passFixture(t)
	calls := noAgent(t)
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"a budget of 0", []string{"--budget", "0"}, "--budget: the value \"0\" is no amount of dollars above 0"},
		{"an empty model", []string{"--model="}, "--model: the value is empty"},
		{"--model with --list", []string{"--list", "--model", "haiku"}, "--list takes no --budget, no --model and no --sessions"},
		{"--model with --answer", []string{"--answer", "abcdef0", "--reason", "No.", "--model", "haiku"}, "--answer takes only --with and --reason: no --budget, --model,"},
		{"an argument", []string{"now"}, "usage: memcore reflect [--budget <dollars>] [--model <model>]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := run(t, home, "", append([]string{"reflect"}, tt.args...)...); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
	if len(*calls) != 0 || len(storeRecords(t, dir)) != 0 {
		t.Errorf("a refused flag called the agent or wrote a record")
	}
}

func TestStoreReflectReadsNoStoredSetting(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	gitT(t, repo, "config", "memcore.reflectbudget", "0.01")
	gitT(t, repo, "config", "memcore.reflectmodel", "haiku")
	gitT(t, repo, "config", "memcore.reflectagent", "llama")
	dir := sqlEnv(t)
	passStore(t, dir)
	calls := fakeAgent(t, twoCorrections(0.10), heldAndNone(0.05))
	out := reflectT(t, home)
	wantLines(t, out, "Judged 2 sessions with 2 corrections", "No session waits.\n")
	for i, req := range *calls {
		if req.Model != "sonnet" {
			t.Errorf("call %d uses the model %q, want sonnet", i, req.Model)
		}
	}
}

func TestStoreReflectRefusesAnAgent(t *testing.T) {
	home, dir, _ := passFixture(t)
	calls := noAgent(t)
	t.Setenv("CLAUDECODE", "1")
	if _, err := run(t, home, "", "reflect"); err == nil || !strings.Contains(err.Error(), "only the person runs a reflect pass") {
		t.Errorf("err = %v, want a refusal", err)
	}
	if len(*calls) != 0 || len(storeRecords(t, dir)) != 0 {
		t.Errorf("an agent ran a pass")
	}
}

func TestStoreReflectRefusesASecondPass(t *testing.T) {
	home, dir, _ := passFixture(t)
	unlock, ok, err := lockStoreFile(dir, reflectLock)
	if err != nil || !ok {
		t.Fatalf("lock: %v, %v", ok, err)
	}
	defer unlock()
	calls := noAgent(t)
	if _, err := run(t, home, "", "reflect"); err == nil || err.Error() != "a reflect pass already runs: wait until it ends" || len(*calls) != 0 {
		t.Errorf("err = %v with %d calls, want a refusal", err, len(*calls))
	}
}

func TestStoreReflectKeepsTheFinishedSessionsAfterAFailure(t *testing.T) {
	home, dir, _ := passFixture(t)
	fakeAgent(t, func(n int, req thinking.Request) (thinking.Reply, error) {
		if n == 2 {
			return thinking.Reply{Cost: 0.01}, errors.New("run the agent: the agent reports an error: Not logged in")
		}
		return twoCorrections(0.10)(n, req)
	}, heldAndNone(0.05))
	out, err := run(t, home, "", "reflect")
	if err == nil || !strings.Contains(err.Error(), "Not logged in") || !strings.Contains(err.Error(), "keeps the sessions that it finished") {
		t.Fatalf("err = %v, want the cause", err)
	}
	wantLines(t, out, "Judged 1 session with 2 corrections", "about 0.16 dollars at API prices. 1 session waits.")
	if records := storeRecords(t, dir); len(records) != 1 || records[0].Session != "s-first" {
		t.Errorf("records = %+v, want the first session", records)
	}
}

func TestStoreReflectWithoutAnArchive(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home := newHome(t)
	dir := sqlEnv(t)
	setClock(t, reflectNow)
	writeStoreLog(t, dir, startEvent("s-first", passOld, ""))
	noAgent(t)
	if out := reflectT(t, home); out != "No session waits for a reflect pass.\n" {
		t.Errorf("reflect prints:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, archive.File)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("reflect created the archive, or the check failed: %v", err)
	}
}

func TestStoreReflectStartsFromNothing(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	if err := appendReflect(repo, reflectRecord{Session: "s-first", File: "claude/p1/s-first.jsonl", Blob: "b1", Corrections: []reflectCorrection{}}); err != nil {
		t.Fatal(err)
	}
	dir := sqlEnv(t)
	passStore(t, dir)
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	wantLines(t, reflectT(t, home), "Judged 2 sessions with 2 corrections")
	if records := storeRecords(t, dir); len(records) != 2 || records[0].Session != "s-first" {
		t.Errorf("records = %+v, want both sessions", records)
	}
}

func TestStoreReflectFilesArePrivate(t *testing.T) {
	home, dir, _ := passFixture(t)
	for _, name := range []string{storeReflectFile, storeAnswersFile} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	reflectT(t, home)
	wantPrivate(t, filepath.Join(dir, storeReflectFile))
	c := reflectCorrections(storeRecords(t, dir))[0]
	reflectT(t, home, "--answer", short(c.id()), "--reason", "Handled.")
	wantPrivate(t, filepath.Join(dir, storeAnswersFile))
}

func TestStoreReflectRunsNoGit(t *testing.T) {
	home, dir, _ := passFixture(t)
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	marker := markerGit(t)
	tmp := emptyTmp(t)
	reflectT(t, home)
	reflectT(t, home, "--list", "--all")
	c := reflectCorrections(storeRecords(t, dir))[0]
	reflectT(t, home, "--answer", short(c.id()), "--with", passMemory)
	wantNoGit(t, marker, tmp)
}

func TestStoreReflectLogsItsEventOnANewMachine(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home := newHome(t)
	dir := sqlEnv(t)
	for _, args := range [][]string{{"--list"}, {"--answer", "abcdef0", "--reason", "No."}} {
		run(t, home, "", append([]string{"reflect"}, args...)...)
		if e := lastStoreEvent(t, dir); e.Command != "reflect" {
			t.Errorf("reflect %v logs %+v, want its event", args, e)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, archive.File)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("reflect created the archive, or the check failed: %v", err)
	}
}

func TestStoreReflectLogsItsEvent(t *testing.T) {
	home, dir, _ := passFixture(t)
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	for _, args := range [][]string{nil, {"--list"}} {
		reflectT(t, home, args...)
		e := lastStoreEvent(t, dir)
		if e.Command != "reflect" || e.Outcome != "ok" || e.Paths != nil || e.Docs != nil || e.Made != nil {
			t.Errorf("reflect %v logs %+v, want an ok reflect with no path, document or version", args, e)
		}
	}
}

func TestStoreReflectList(t *testing.T) {
	home, dir, _ := passFixture(t)
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	reflectT(t, home)
	// An agent may list.
	t.Setenv("CLAUDECODE", "1")
	calls := noAgent(t)
	cs := reflectCorrections(storeRecords(t, dir))
	out := reflectT(t, home, "--list")
	want := "2 corrections in 2 judged sessions: 1 capture, 1 retrieval, 0 application, 0 stale, 0 unrelated. 2 open.\n" +
		"\n" + short(cs[0].id()) + " 2026-11-18 12:01 ~/dev s-first: retrieval miss, " + passMemory + "\n" +
		"  You: Never push without asking.\n  Rule: Ask before a push.\n  Why: The memory says so.\n" +
		"\n" + short(cs[1].id()) + " 2026-11-18 12:02 ~/dev s-first: capture miss\n" +
		"  You: Use small commits.\n  Rule: Commit small.\n  Why: No memory holds it.\n"
	if out != want {
		t.Errorf("--list prints:\n%s\nwant:\n%s", out, want)
	}
	if len(*calls) != 0 {
		t.Errorf("the list called the agent")
	}
}

// turnStore makes a store with no memory, and returns its home and folder.
func turnStore(t *testing.T) (home, dir string) {
	t.Helper()
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home = newHome(t)
	dir = sqlEnv(t)
	setClock(t, reflectNow)
	return home, dir
}

// saveTurn stores the transcript of a session with the lines of the person texts, and a record with one
// correction of its second line.
func saveTurn(t *testing.T, dir, session string, start int, quote string, texts ...string) {
	t.Helper()
	key := "claude/p/" + session + ".jsonl"
	putTranscript(t, dir, key, claudeHeader(session), personLines(passOld, texts...))
	c := reflectCorrection{Time: passOld.Add(time.Minute).Format(time.RFC3339), Quote: quote, Summary: quote, Verdict: verdictCapture, Reason: "No memory holds it."}
	r := reflectRecord{Session: session, File: key, Lines: len(texts), Level: "~/dev", Start: passOld.Add(time.Duration(start) * time.Hour).Format(time.RFC3339), Corrections: []reflectCorrection{c}}
	if err := appendReflectFile(filepath.Join(dir, storeReflectFile), r, true); err != nil {
		t.Fatal(err)
	}
}

func TestStoreReflectListCopiesATurnFromTheArchive(t *testing.T) {
	home, dir := turnStore(t)
	const turn = "Use the project template. Include the impact."
	saveTurn(t, dir, "s-shop", 2, "Use the project template.", "Open the file.", turn)
	saveTurn(t, dir, "s-api", 1, "Include the impact.", "Open the file.", turn)
	out := reflectT(t, home, "--list", "--all")
	wantLines(t, out, "\n2026-11-18 12:01  Copied turn\n  You: "+turn+"\n", "  session s-shop: capture miss\n", "  session s-api: capture miss\n")
}

func TestStoreReflectListKeepsTwoTranscriptsApart(t *testing.T) {
	home, dir := turnStore(t)
	const turn = "Use the project template."
	saveTurn(t, dir, "s-shop", 2, turn, "Open the file.", turn)
	saveTurn(t, dir, "s-api", 1, turn, "Close the file.", turn)
	out := reflectT(t, home, "--list", "--all")
	if strings.Contains(out, "Copied turn") || strings.Count(out, "  You: "+turn+"\n") != 2 {
		t.Errorf("two unrelated transcripts share a turn:\n%s", out)
	}
}

func TestStoreReflectListOfAMissingTranscript(t *testing.T) {
	home, dir := turnStore(t)
	const turn = "Use the project template."
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, session := range []string{"s-shop", "s-api"} {
		c := reflectCorrection{Time: passOld.Format(time.RFC3339), Quote: turn, Summary: turn, Verdict: verdictCapture}
		r := reflectRecord{Session: session, File: "claude/p/" + session + ".jsonl", Lines: 2, Level: "~/dev", Corrections: []reflectCorrection{c}}
		if err := appendReflectFile(filepath.Join(dir, storeReflectFile), r, true); err != nil {
			t.Fatal(err)
		}
	}
	out := reflectT(t, home, "--list", "--all")
	if strings.Contains(out, "Copied turn") || strings.Count(out, "  You: "+turn+"\n") != 2 {
		t.Errorf("the list of corrections with no transcript:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, archive.File)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the list created the archive, or the check failed: %v", err)
	}
}

// judgedStore runs a pass on passFixture, and returns the home, the folder of the store, the memory and the
// two corrections of s-first.
func judgedStore(t *testing.T) (home, dir string, memory sqlstore.Version, cs []judged) {
	t.Helper()
	home, dir, memory = passFixture(t)
	fakeAgent(t, twoCorrections(0), heldAndNone(0))
	reflectT(t, home)
	return home, dir, memory, reflectCorrections(storeRecords(t, dir))
}

func TestStoreReflectAnswer(t *testing.T) {
	home, dir, _, cs := judgedStore(t)
	a, b := short(cs[0].id()), short(cs[1].id())
	for _, tt := range []struct {
		name    string
		args    []string
		want    string
		wantErr string
	}{
		{"--with", []string{"--answer", a, "--with", passMemory}, "Answered " + a + " with " + passMemory + ".\n", ""},
		{"--reason", []string{"--answer", b, "--reason", "It concerns only its task."}, "Answered " + b + ": It concerns only its task.\n", ""},
		{"both", []string{"--answer", a, "--with", "./" + passMemory, "--reason", "Moved."}, "Answered " + a + " with " + passMemory + ": Moved.\n", ""},
		{"two ids", []string{"--answer", a + "," + b, "--reason", "Handled."}, "Answered " + a + ": Handled.\nAnswered " + b + ": Handled.\n", ""},
		{"a short id", []string{"--answer", a[:6], "--reason", "No."}, "", "is too short"},
		{"an unknown id", []string{"--answer", "0000000", "--reason", "No."}, "", "no recorded correction has the id 0000000"},
		{"no --with and no --reason", []string{"--answer", a}, "", "an answer needs --with <path>, --reason <text> or both"},
		{"a path outside the store", []string{"--answer", a, "--with", "../x.md"}, "", "is not a path in the store"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := run(t, home, "", append([]string{"reflect"}, tt.args...)...)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || out != tt.want {
				t.Errorf("reflect %v: %v\n%s\nwant:\n%s", tt.args, err, out, tt.want)
			}
		})
	}
	answers, err := readAnswersFile(filepath.Join(dir, storeAnswersFile))
	if err != nil || len(answers) != 2 || answers[cs[0].id()].Reason != "Handled." {
		t.Errorf("answers = %+v, %v; want two, the newest of each", answers, err)
	}
}

func TestStoreReflectAnswerNeedsALiveDocument(t *testing.T) {
	home, _, _, cs := judgedStore(t)
	_, err := run(t, home, "", "reflect", "--answer", short(cs[0].id()), "--with", "dev/memories/none.md")
	if err == nil || !strings.Contains(err.Error(), "--with: no document at dev/memories/none.md") {
		t.Errorf("err = %v, want no document", err)
	}
}

func TestStoreReflectAnswerRefusesAForgottenDocument(t *testing.T) {
	home, dir, v, cs := judgedStore(t)
	putVersion(t, dir, v.Doc, &v, passMemory, "", passOld)
	_, err := run(t, home, "", "reflect", "--answer", short(cs[0].id()), "--with", passMemory)
	if err == nil || !strings.Contains(err.Error(), "--with: no document at "+passMemory+": an answer after forget takes only --reason") {
		t.Errorf("err = %v, want no document", err)
	}
}

func TestStoreReflectAnswerRefusesASharedPath(t *testing.T) {
	home, dir, v, cs := judgedStore(t)
	other := putVersion(t, dir, sqlstore.NewDocID(), nil, passMemory, memoryAt("Read another.", "Another."), passOld)
	_, err := run(t, home, "", "reflect", "--answer", short(cs[0].id()), "--with", passMemory)
	if err == nil || !strings.Contains(err.Error(), "doc:"+v.Doc) || !strings.Contains(err.Error(), "doc:"+other.Doc) || !strings.Contains(err.Error(), "move one of them") {
		t.Errorf("err = %v, want both ids and a move", err)
	}
}

func TestStoreReflectAnswerRecordsItsDocument(t *testing.T) {
	home, dir, v, cs := judgedStore(t)
	reflectT(t, home, "--answer", short(cs[0].id()), "--with", passMemory)
	b, err := os.ReadFile(filepath.Join(dir, storeAnswersFile))
	if err != nil {
		t.Fatal(err)
	}
	var a reflectAnswer
	if err := json.Unmarshal(b, &a); err != nil || a.Doc != v.Doc || a.Path != passMemory || a.ID != cs[0].id() || a.Answered != reflectNow.Format(time.RFC3339) {
		t.Errorf("the answer is %s, %v; want the document %s", b, err, v.Doc)
	}
	reflectT(t, home, "--answer", short(cs[1].id()), "--reason", "No change.")
	if b, _ := os.ReadFile(filepath.Join(dir, storeAnswersFile)); strings.Count(string(b), `"doc"`) != 1 {
		t.Errorf("an answer with no document holds the field doc:\n%s", b)
	}
}

func TestStoreReflectListFollowsAMovedAnswer(t *testing.T) {
	home, dir, v, cs := judgedStore(t)
	reflectT(t, home, "--answer", short(cs[0].id()), "--with", passMemory)
	putVersion(t, dir, v.Doc, &v, "dev/memories/git/ask-before-push.md", memoryAt("Read before you push: ask the person first.", "Push only when the person asks."), passOld)
	wantLines(t, reflectT(t, home, "--list", "--all"), "  Answer: dev/memories/git/ask-before-push.md\n")
}

func TestStoreReflectListKeepsThePathOfAForgottenAnswer(t *testing.T) {
	home, dir, v, cs := judgedStore(t)
	reflectT(t, home, "--answer", short(cs[0].id()), "--with", passMemory)
	putVersion(t, dir, v.Doc, &v, passMemory, "", passOld)
	wantLines(t, reflectT(t, home, "--list", "--all"), "  Answer: "+passMemory+"\n")
}

func TestStoreHelpListsReflect(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	out, err := run(t, home, "", "help")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	if !strings.Contains(out, "\n  memcore reflect [--budget <dollars>] [--model <model>] [--sessions <n>] | --list [--all] | --answer <id>[,<id>] [--with <path>] [--reason <text>] Finds the corrections") {
		t.Errorf("help does not list reflect:\n%s", out)
	}
	if i, j := strings.Index(out, "memcore stats"), strings.Index(out, "memcore reflect"); i < 0 || j < i {
		t.Errorf("help does not list reflect after stats:\n%s", out)
	}
}

func TestStoreOrientLeavesOutReflect(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	out, err := run(t, home, "", "orient")
	if err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	if strings.Contains(out, "memcore reflect") {
		t.Errorf("orient lists reflect:\n%s", out)
	}
}

func TestStoreHelpOfReflectNamesNoBranch(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	for _, args := range [][]string{{"help", "reflect"}, {"reflect", "--help"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !strings.HasPrefix(out, "memcore reflect [--budget <dollars>] [--model <model>]") {
			t.Errorf("%v prints another help:\n%s", args, out)
		}
		for _, word := range []string{"branch", "commit", "git config"} {
			if strings.Contains(strings.ToLower(out), word) {
				t.Errorf("%v names %q:\n%s", args, word, out)
			}
		}
		for _, word := range []string{"archive", "reflect.jsonl", "answers.jsonl", "--model"} {
			if !strings.Contains(out, word) {
				t.Errorf("%v does not name %q:\n%s", args, word, out)
			}
		}
	}
}

// recordOf returns a record of the transcript key of session, with one correction that quotes quote.
func recordOf(session, key, quote string) reflectRecord {
	c := reflectCorrection{Time: passOld.Format(time.RFC3339), Quote: quote, Summary: "s", Verdict: verdictCapture}
	return reflectRecord{Session: session, File: key, Lines: 1, Level: "~", Corrections: []reflectCorrection{c}}
}

// writeRecords replaces reflect.jsonl of the store in dir with the records, and then the extra lines.
func writeRecords(t *testing.T, dir string, records []reflectRecord, extra ...string) {
	t.Helper()
	var b strings.Builder
	for _, r := range records {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	for _, line := range extra {
		b.WriteString(line + "\n")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, storeReflectFile), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// recordsText returns the text of reflect.jsonl of the store in dir.
func recordsText(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, storeReflectFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// shopRecords writes the records of the session s1, of its variant and of the session s2 to the store in dir.
func shopRecords(t *testing.T, dir string) {
	t.Helper()
	writeRecords(t, dir, []reflectRecord{
		recordOf("s1", shopKey, purgedText),
		recordOf("s1", shopVariant, "Another "+purgedWord+"."),
		recordOf("s2", sessionKey("s2"), "Water the beans."),
	})
}

// wantNoShopRecord checks that reflect.jsonl of the store in dir holds no record of s1, and the record of s2.
func wantNoShopRecord(t *testing.T, dir string) {
	t.Helper()
	text := recordsText(t, dir)
	if strings.Contains(text, purgedText) || strings.Contains(text, purgedWord) || strings.Contains(text, `"session":"s1"`) {
		t.Errorf("reflect.jsonl holds a record of s1:\n%s", text)
	}
	if !strings.Contains(text, "Water the beans.") {
		t.Errorf("reflect.jsonl lost the record of s2:\n%s", text)
	}
}

func TestPurgeSessionDropsItsRecords(t *testing.T) {
	_, dir := purgedSessionStore(t)
	writeRecords(t, dir, []reflectRecord{recordOf("s1", shopKey, purgedText), recordOf("s2", sessionKey("s2"), "Water the beans.")})
	purgeSessionT(t, "s1")
	wantNoShopRecord(t, dir)
}

func TestPurgeSessionDropsTheRecordOfEachVariant(t *testing.T) {
	_, dir := purgedSessionStore(t)
	shopRecords(t, dir)
	purgeSessionT(t, "s1")
	wantNoShopRecord(t, dir)
}

func TestPurgeSessionFailsWhileAReflectPassRuns(t *testing.T) {
	_, dir := purgedSessionStore(t)
	shopRecords(t, dir)
	unlock, ok, err := lockStoreFile(dir, reflectLock)
	if err != nil || !ok {
		t.Fatalf("take the lock: %v, %v", ok, err)
	}
	out, err := purgeSessionRun(t, "s1")
	unlock()
	if !errors.Is(err, errReflectRuns) || !strings.Contains(err.Error(), "a reflect pass runs") {
		t.Errorf("purge while a reflect pass runs returned %v, want errReflectRuns:\n%s", err, out)
	}
	if got := sessionKeys(t, dir); len(got) != 2 {
		t.Errorf("the archive holds %v, want both transcripts", got)
	}
	if text := recordsText(t, dir); !strings.Contains(text, purgedText) {
		t.Errorf("the refused purge changed reflect.jsonl:\n%s", text)
	}
}

func TestPurgeSessionDropsItsRecordsBeforeAFailedRequest(t *testing.T) {
	home, dir, _, folder := transcriptStore(t, purgedText)
	restNow(t)
	writeSession(t, home, "s2", "Water the beans.")
	syncT(t, dir)
	shopRecords(t, dir)
	fail := func(string) error { return errors.New("the invented request failed") }
	withBucket(t, &hookedBucket{Bucket: folder, put: fail, get: fail, list: fail})
	if out, err := purgeSessionRun(t, "s1"); err == nil {
		t.Fatalf("purge with failed requests returned no error:\n%s", out)
	}
	wantNoShopRecord(t, dir)
}

func TestPurgeSessionDropsItsRecordsWhenTheFetchRefusesAnObject(t *testing.T) {
	home, dir, _, folder := transcriptStore(t, purgedText)
	restNow(t)
	writeSession(t, home, "s2", "Water the beans.")
	syncT(t, dir)
	shopRecords(t, dir)
	if err := folder.Put(context.Background(), "session/broken", []byte("no object")); err != nil {
		t.Fatal(err)
	}
	if out, err := purgeSessionRun(t, "s1"); err == nil {
		t.Fatalf("purge with a refused object returned no error:\n%s", out)
	}
	wantNoShopRecord(t, dir)
}

// removedOnB makes two machines that hold the sessions s1 and s2, and purges s2 on the second machine, so the
// bucket holds its removal. The first machine holds a record of each session, and has not fetched the removal.
func removedOnB(t *testing.T) (a, b machine, folder *bucket.Folder) {
	t.Helper()
	a, b, _, folder = twoMachines(t)
	restNow(t)
	writeSession(t, a.home, "s1", purgedText)
	writeSession(t, a.home, "s2", "Water the beans.")
	a.sync(t)
	b.sync(t)
	writeRecords(t, a.dir, []reflectRecord{recordOf("s1", shopKey, purgedText), recordOf("s2", sessionKey("s2"), "Water the beans.")})
	b.use(t)
	purgeSessionT(t, "s2")
	a.use(t)
	return a, b, folder
}

func TestPurgeSessionDropsTheRecordsOfAFetchedRemoval(t *testing.T) {
	a, _, _ := removedOnB(t)
	purgeSessionT(t, "s1")
	if text := recordsText(t, a.dir); text != "" {
		t.Errorf("reflect.jsonl holds records of the removed sessions:\n%s", text)
	}
}

func TestPurgeSessionDropsAgainAfterAStoppedBucketWork(t *testing.T) {
	a, _, folder := removedOnB(t)
	// The fetch brings the removal of s2, and the put of the removal of s1 fails.
	withBucket(t, &hookedBucket{Bucket: folder, put: func(key string) error {
		if strings.HasPrefix(key, "removed/") {
			return errors.New("the invented request failed")
		}
		return nil
	}})
	if out, err := purgeSessionRun(t, "s1"); err == nil {
		t.Fatalf("purge with a failed request returned no error:\n%s", out)
	}
	if text := recordsText(t, a.dir); text != "" {
		t.Errorf("reflect.jsonl holds records of the removed sessions:\n%s", text)
	}
}

func TestPurgeSessionReportsAFailedDrop(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, purgedText)
	restNow(t)
	syncT(t, dir)
	shopRecords(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, storeReflectFile+".new", "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := purgeSessionRun(t, "s1")
	if err == nil || !strings.Contains(err.Error(), "reflect.jsonl still holds its records") || !strings.Contains(err.Error(), "next sync") {
		t.Fatalf("purge with a failed drop returned %v, want the next sync:\n%s", err, out)
	}
	if got := sessionKeys(t, dir); len(got) != 0 {
		t.Errorf("the archive holds %v, want the session removed", got)
	}
	if got := listKeys(t, folder, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v, want the removal of the bucket work", got)
	}
	if !strings.Contains(out, "The bucket holds the removal") {
		t.Errorf("the bucket work did not end:\n%s", out)
	}
}

func TestAFetchedRemovalDropsItsRecords(t *testing.T) {
	a, _, _ := removedOnB(t)
	a.sync(t)
	text := recordsText(t, a.dir)
	if strings.Contains(text, "Water the beans.") || !strings.Contains(text, purgedText) {
		t.Errorf("reflect.jsonl after the fetch of the removal of s2:\n%s", text)
	}
}

// removedLocally makes a store with no bucket whose archive holds the session s1 and the removal of s2, and a
// record of each. It returns the folder of the store.
func removedLocally(t *testing.T) string {
	t.Helper()
	home := newHome(t)
	dir := sqlEnv(t)
	writeSession(t, home, "s1", purgedText)
	writeSession(t, home, "s2", "Water the beans.")
	syncT(t, dir)
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Remove(archive.Root(sessionKey("s2")), 100); err != nil {
		t.Fatal(err)
	}
	a.Close()
	writeRecords(t, dir, []reflectRecord{recordOf("s1", shopKey, purgedText), recordOf("s2", sessionKey("s2"), "Water the beans.")})
	if _, err := os.Stat(filepath.Join(dir, bucketFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the store has a bucket, or the check failed: %v", err)
	}
	return dir
}

// wantS2Dropped checks that reflect.jsonl of the store in dir holds the record of s1, and none of s2.
func wantS2Dropped(t *testing.T, dir string) {
	t.Helper()
	if text := recordsText(t, dir); strings.Contains(text, "Water the beans.") || !strings.Contains(text, purgedText) {
		t.Errorf("reflect.jsonl holds:\n%s\nwant only the record of s1", text)
	}
}

func TestASyncWithNoBucketDropsTheRecords(t *testing.T) {
	dir := removedLocally(t)
	syncT(t, dir)
	wantS2Dropped(t, dir)
}

func TestASyncDropsTheRecordsAfterAFailedRewrite(t *testing.T) {
	dir := removedLocally(t)
	held := filepath.Join(dir, storeReflectFile+".new")
	if err := os.MkdirAll(filepath.Join(held, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := runSync(t, dir)
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, out)
	}
	if !strings.Contains(out, "The next sync tries again") || !strings.Contains(recordsText(t, dir), "Water the beans.") {
		t.Errorf("the failed drop warns %q, and reflect.jsonl holds:\n%s", out, recordsText(t, dir))
	}
	if err := os.RemoveAll(held); err != nil {
		t.Fatal(err)
	}
	syncT(t, dir)
	wantS2Dropped(t, dir)
}

func TestASyncSkipsTheDropWhileAReflectPassRuns(t *testing.T) {
	dir := removedLocally(t)
	unlock, ok, err := lockStoreFile(dir, reflectLock)
	if err != nil || !ok {
		t.Fatalf("take the lock: %v, %v", ok, err)
	}
	syncT(t, dir)
	if text := recordsText(t, dir); !strings.Contains(text, "Water the beans.") {
		t.Errorf("a sync beside a pass dropped a record:\n%s", text)
	}
	unlock()
	syncT(t, dir)
	wantS2Dropped(t, dir)
}

// dropDir makes a folder of a store whose archive holds the removal of the session s1, and reflect.jsonl with a
// record of s1, a record of s2 and a broken line.
func dropDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	putTranscript(t, dir, "claude/p/s1.jsonl", claudeHeader("s1"), personLines(passOld, purgedText))
	putTranscript(t, dir, "claude/p/s2.jsonl", claudeHeader("s2"), personLines(passOld, "Water the beans."))
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Remove("claude/p/s1.jsonl", 100); err != nil {
		t.Fatal(err)
	}
	a.Close()
	writeRecords(t, dir, []reflectRecord{recordOf("s1", "claude/p/s1.jsonl", purgedText), recordOf("s2", "claude/p/s2.jsonl", "Water the beans.")}, "not a record")
	return dir
}

func TestTheDropTwiceChangesNothing(t *testing.T) {
	dir := dropDir(t)
	if err := dropRemovedRecords(dir); err != nil {
		t.Fatal(err)
	}
	first := recordsText(t, dir)
	if strings.Contains(first, purgedText) || !strings.Contains(first, "Water the beans.") {
		t.Fatalf("the first drop leaves:\n%s", first)
	}
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := filepath.Join(dir, storeReflectFile)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	if err := dropRemovedRecords(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil || recordsText(t, dir) != first || !info.ModTime().Equal(old) {
		t.Errorf("the second drop wrote the file: %v, %v", info, err)
	}
}

func TestTheDropKeepsTheFilePrivate(t *testing.T) {
	dir := dropDir(t)
	p := filepath.Join(dir, storeReflectFile)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dropRemovedRecords(dir); err != nil {
		t.Fatal(err)
	}
	wantPrivate(t, p)
	if _, err := os.Stat(p + ".new"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the drop left the new file, or the check failed: %v", err)
	}
}

func TestTheDropKeepsABrokenLine(t *testing.T) {
	dir := dropDir(t)
	if err := dropRemovedRecords(dir); err != nil {
		t.Fatal(err)
	}
	if text := recordsText(t, dir); !strings.HasSuffix(text, "\nnot a record\n") {
		t.Errorf("the drop lost the broken line:\n%s", text)
	}
}

func TestTheDropWithoutRecordsWritesNothing(t *testing.T) {
	dir := dropDir(t)
	if err := os.Remove(filepath.Join(dir, storeReflectFile)); err != nil {
		t.Fatal(err)
	}
	if err := dropRemovedRecords(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{storeReflectFile, storeReflectFile + ".new"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the drop created %s, or the check failed: %v", name, err)
		}
	}
}

func TestTheDropWithoutAnArchiveCreatesNone(t *testing.T) {
	dir := t.TempDir()
	writeRecords(t, dir, []reflectRecord{recordOf("s1", "claude/p/s1.jsonl", purgedText)})
	if err := dropRemovedRecords(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, archive.File)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the drop created the archive, or the check failed: %v", err)
	}
	if text := recordsText(t, dir); !strings.Contains(text, purgedText) {
		t.Errorf("the drop changed reflect.jsonl:\n%s", text)
	}
}
