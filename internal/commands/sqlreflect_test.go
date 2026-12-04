package commands

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/archive"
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
