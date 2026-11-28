package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/store"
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

// writeLog replaces the use log of a memory repo with lines.
func writeLog(t *testing.T, repo string, lines ...string) {
	t.Helper()
	text := strings.Join(lines, "\n")
	if text != "" {
		text += "\n"
	}
	if err := os.WriteFile(filepath.Join(store.StateDir(repo), "log.jsonl"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMeasure(t *testing.T) {
	end1, end2, end3 := statsNow.Add(-7*day), statsNow.Add(-14*day), statsNow.Add(-21*day)
	for _, c := range []struct {
		name   string
		events []Event
		want   []week
	}{
		{
			name: "a line at the edge of a week",
			events: []Event{
				{Time: ago(0), Command: "help", Outcome: "ok"},
				{Time: ago(7*day - time.Second), Command: "help", Outcome: "ok"},
				{Time: ago(7 * day), Command: "help", Outcome: "ok"},
				{Time: ago(22 * day), Command: "help", Outcome: "ok"},
				{Time: ago(-time.Minute), Command: "help", Outcome: "ok"},
			},
			want: []week{{end: statsNow, lines: 2}, {end: end1, lines: 1}, {end: end2}, {end: end3, lines: 1}},
		},
		{
			name: "a young log leaves out the weeks before it",
			events: []Event{
				{Time: ago(day), Command: "help", Outcome: "ok"},
				{Time: ago(10 * day), Command: "help", Outcome: "ok"},
			},
			want: []week{{end: statsNow, lines: 1}, {end: end1, lines: 1}},
		},
		{
			name:   "an empty log has no week",
			events: nil,
			want:   nil,
		},
		{
			name: "capture",
			events: []Event{
				{Time: ago(day), Session: "s1", Command: "remember", Paths: []string{"dev/memories/a.md"}, Outcome: "ok", Made: []string{"c1"}},
				{Time: ago(day), Command: "revise", Paths: []string{"dev/memories/a.md"}, Outcome: "ok", Made: []string{"c2"}},
				{Time: ago(day), Command: "revise", Paths: []string{"dev/plans/p.md"}, Outcome: "ok", Made: []string{"c3"}},
				{Time: ago(day), Command: "revise", Paths: []string{"dev/memories/a.md"}, Outcome: "ok"},
				{Time: ago(day), Command: "forget", Paths: []string{"dev/memories/b.md"}, Outcome: "ok", Made: []string{"c4"}},
				{Time: ago(day), Command: "draft", Paths: []string{"dev/plans/q.md"}, Outcome: "ok", Made: []string{"c5"}},
				{Time: ago(day), Command: "forget", Paths: []string{"dev/skills/deploy"}, Outcome: "ok", Made: []string{"c6"}},
				{Time: ago(day), Command: "remember", Paths: []string{"dev/memories/c.md"}, Outcome: "error", Error: "index the level", Made: []string{"c7"}},
			},
			want: []week{{
				end: statsNow, lines: 8, sessions: 1,
				memories: tally{remembered: 2, revised: 1, forgotten: 1},
				others:   tally{drafted: 1, revised: 1, forgotten: 1},
				review:   review{created: 7, missing: 7},
				failed:   1, errors: []ranked{{1, "remember: index the level"}},
			}},
		},
		{
			name: "use",
			events: []Event{
				{Time: ago(day), Session: "s1", Command: "show", Paths: []string{"dev/memories/a.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s1", Command: "show", Paths: []string{"dev/memories/a.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s1", Command: "show", Paths: []string{"dev/memories/a.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s2", Command: "show", Paths: []string{"dev/memories/b.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s1", Command: "show", Paths: []string{"skills/voice/SKILL.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s1", Command: "show", Paths: []string{"dev/memories/z.md"}, Outcome: "error", Error: "no document dev/memories/z.md"},
				{Time: ago(day), Command: "show", Paths: []string{"dev/memories/a.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s2", Command: "hook", Hook: "tool", Paths: []string{"dev/memories/b.md", "dev/memories/c.md"}, Outcome: "ok"},
				{Time: ago(day), Command: "hook", Hook: "tool", Paths: []string{"dev/memories/c.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s3", Command: "hook", Hook: "session-end", Outcome: "ok"},
			},
			want: []week{{
				end: statsNow, lines: 10, sessions: 3, reads: 7, around: 2,
				top:    []ranked{{3, "dev/memories/a.md"}, {2, "dev/memories/b.md"}, {1, "dev/memories/c.md"}},
				failed: 1, errors: []ranked{{1, "show: no document <path>"}},
			}},
		},
		{
			name: "the five most-read memories, ties by path",
			events: []Event{
				{Time: ago(day), Session: "s1", Command: "hook", Hook: "tool", Paths: []string{"m/memories/f.md", "m/memories/e.md", "m/memories/d.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s1", Command: "hook", Hook: "tool", Paths: []string{"m/memories/c.md", "m/memories/b.md", "m/memories/a.md"}, Outcome: "ok"},
				{Time: ago(day), Session: "s1", Command: "show", Paths: []string{"m/memories/e.md"}, Outcome: "ok"},
			},
			want: []week{{
				end: statsNow, lines: 3, sessions: 1, reads: 7, around: 6,
				top: []ranked{{2, "m/memories/e.md"}, {1, "m/memories/a.md"}, {1, "m/memories/b.md"}, {1, "m/memories/c.md"}, {1, "m/memories/d.md"}},
			}},
		},
		{
			name: "context cost",
			events: []Event{
				{Time: ago(3 * day), Session: "s1", Command: "orient", Outcome: "ok", Words: map[string]int{"header": 500, "~": 100, "~/dev": 50}, Lines: map[string]int{"~": 10, "~/dev": 3}},
				{Time: ago(2 * day), Session: "s2", Command: "hook", Outcome: "ok", Words: map[string]int{"header": 575, "~": 120}},
				{Time: ago(day), Command: "orient", Outcome: "ok", Words: map[string]int{"header": 580, "~/dev/app": 954}, Lines: map[string]int{"~/dev/app": 48}},
				{Time: ago(5 * day), Session: "s1", Command: "orient", Outcome: "ok", Words: map[string]int{"header": 1, "~": 1}, Lines: map[string]int{"~": 1}},
			},
			want: []week{{
				end: statsNow, lines: 4, sessions: 2,
				printed: 1347, prints: 3, printers: 2, // s1 prints twice, 650 and 2 words, and s2 once, 695 words
				costs: []cost{{"header", 580, -1}, {"~", 120, -1}, {"~/dev", 50, 3}, {"~/dev/app", 954, 48}},
			}},
		},
		{
			name: "a session of Codex",
			events: []Event{
				{Time: ago(day), Session: "t1", Agent: "codex", Command: "orient", Outcome: "ok", Words: map[string]int{"header": 500, "~": 100}},
				{Time: ago(day), Session: "t1", Agent: "codex", Command: "show", Paths: []string{"dev/memories/a.md"}, Outcome: "ok"},
			},
			want: []week{{
				end: statsNow, lines: 2, sessions: 1, reads: 1,
				top:     []ranked{{1, "dev/memories/a.md"}},
				printed: 600, prints: 1, printers: 1,
				costs: []cost{{"header", 500, -1}, {"~", 100, -1}},
			}},
		},
		{
			name: "friction groups errors that differ in a path, a commit or a number",
			events: []Event{
				{Time: ago(day), Command: "revise", Paths: []string{"dev/memories/a.md"}, Outcome: "error", Error: "dev/memories/a.md: 2 faults, so revise wrote nothing"},
				{Time: ago(day), Command: "revise", Paths: []string{"dev/plans/b.md"}, Outcome: "error", Error: "dev/plans/b.md: 13 faults, so revise wrote nothing"},
				{Time: ago(day), Command: "drop", Outcome: "error", Error: "no commit 1a2b3c4 in the queue"},
				{Time: ago(day), Command: "drop", Outcome: "error", Error: "no commit 9f8e7d6c5b4a3f2e1d0c9b8a7f6e5d4c3b2a1f0e in the queue"},
				{Time: ago(day), Command: "drop", Outcome: "error", Error: "no commit deadbeef in the queue"},
				{Time: ago(day), Command: "push", Outcome: "error", Error: "push e"},
				{Time: ago(day), Command: "push", Outcome: "error", Error: "push f"},
				{Time: ago(day), Command: "push", Outcome: "error", Error: "push g"},
				{Time: ago(day), Session: "s1", Command: "push", Outcome: "ok"},
			},
			want: []week{{
				end: statsNow, lines: 9, sessions: 1, failed: 8,
				errors: []ranked{
					{2, "drop: no commit <commit> in the queue"},
					{2, "revise: <path>: <n> faults, so revise wrote nothing"},
					{1, "drop: no commit deadbeef in the queue"},
					{1, "push: push e"},
					{1, "push: push f"},
				},
				moreErrors: 1,
			}},
		},
		{
			name: "marks",
			events: []Event{
				{Time: ago(day), Session: "s1", Command: "hook", Hook: "prompt", Outcome: "ok", Marks: []string{"wrong"}},
				{Time: ago(day), Command: "hook", Hook: "prompt", Outcome: "ok", Marks: []string{"again", "wrong"}},
				{Time: ago(day), Session: "s2", Command: "hook", Hook: "prompt", Outcome: "ok"},
			},
			want: []week{{end: statsNow, lines: 3, sessions: 2, marks: [3]int{1, 2, 0}}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := measure(c.events, nil, statsNow)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("measure:\n got %+v\nwant %+v", got, c.want)
			}
		})
	}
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

func TestStats(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	setClock(t, statsNow)
	writeT(t, repo, "dev/memories/older.md", memoryText("older", "Read when you test stats.", "A fact."))
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "remember: dev/memories/older.md")
	older := strings.TrimSpace(gitT(t, repo, "rev-parse", "HEAD"))

	t.Run("a fixture log", func(t *testing.T) {
		writeLog(t, repo,
			`{"time":"`+ago(15*day+time.Hour)+`","session":"s0","command":"orient","outcome":"ok","words":{"header":575,"~":200},"lines":{"~":12}}`,
			`{"time":"`+ago(26*time.Hour)+`","session":"s1","level":"~/dev/app","command":"hook","hook":"session-start","outcome":"ok","words":{"header":575,"~/dev/app":954,"~":300},"lines":{"~/dev/app":48,"~":12}}`,
			`{"time":"`+ago(25*time.Hour)+`","session":"s1","command":"show","paths":["dev/app/memories/small-commits.md"],"outcome":"ok"}`,
			`{"time":"`+ago(25*time.Hour)+`","session":"s1","command":"show","paths":["dev/app/memories/small-commits.md"],"outcome":"ok"}`,
			`{"time":"`+ago(24*time.Hour)+`","session":"s2","command":"orient","outcome":"ok","words":{"header":575,"~":300},"lines":{"~":12}}`,
			`{"time": "2026-12-09T`,
			`{"time":"`+ago(23*time.Hour)+`","session":"s2","command":"hook","hook":"tool","paths":["dev/app/memories/small-commits.md","dev/memories/older.md"],"outcome":"ok"}`,
			`{"time":"`+ago(22*time.Hour)+`","session":"s1","command":"remember","paths":["dev/app/memories/new.md"],"outcome":"ok","made":["1111111111111111111111111111111111111111"]}`,
			`{"time":"`+ago(21*time.Hour)+`","session":"s1","command":"revise","paths":["dev/app/plans/launch.md"],"outcome":"ok","made":["2222222222222222222222222222222222222222"]}`,
			`{"time":"`+ago(20*time.Hour)+`","session":"s2","command":"revise","paths":["skills/plan/SKILL.md"],"outcome":"error","error":"2 faults, so revise wrote nothing; memcore help revise shows the input"}`,
			`{"time":"`+ago(19*time.Hour)+`","session":"s2","command":"hook","hook":"prompt","outcome":"ok","marks":["wrong"]}`,
			`{"time":"`+ago(18*time.Hour)+`","command":"push","outcome":"ok","pushed":["`+older+`"]}`,
		)
		out, err := run(t, home, "", "stats")
		if err != nil {
			t.Fatalf("stats: %v\n%s", err, out)
		}
		want := `memcore stats to 2026-12-10 10:00 UTC, in weeks of 7 days, newest first.
1 line of the use log does not parse, so stats leaves it out.

The 7 days to 2026-12-10 10:00 UTC:
  Capture of memories: 1 remembered, 0 revised, 0 forgotten. Other documents: 0 drafted, 1 revised, 0 forgotten.
  Review: 2 commits created, 0 of them fixups. 1 pushed, 0 dropped, 0 of them fixups.
  Accepted memories: 1, with 0 mistakes so far. Precision: 100%.
  2 logged commits are missing from git.
  Use: 2 sessions, 4 reads, 2.0 per session, 2 of them around memcore.
      3  dev/app/memories/small-commits.md
      1  dev/memories/older.md
  Context: orient printed 1.0 times per session, 1352 words each, about 1803 tokens.
    header: 575 words, about 767 tokens
    ~: 300 words, about 400 tokens, 12 lines of 40
    ~/dev/app: 954 words, about 1272 tokens, 48 lines of 40, over the budget
  Friction: 1 failed call.
      1  revise: <n> faults, so revise wrote nothing; memcore help revise shows the input
  Marks: 0 #again, 1 #wrong, 0 #stale.
  Misses: no judged session. memcore reflect judges them.

The 7 days to 2026-12-03 10:00 UTC:
  No call of memcore.

The 7 days to 2026-11-26 10:00 UTC:
  Capture of memories: 0 remembered, 0 revised, 0 forgotten. Other documents: 0 drafted, 0 revised, 0 forgotten.
  Review: 0 commits created, 0 of them fixups. 0 pushed, 0 dropped, 0 of them fixups.
  Accepted memories: 0.
  Use: 1 session, 0 reads, 0.0 per session, 0 of them around memcore.
  Context: orient printed 1.0 times per session, 775 words each, about 1033 tokens.
    header: 575 words, about 767 tokens
    ~: 200 words, about 267 tokens, 12 lines of 40
  Friction: 0 failed calls.
  Marks: 0 #again, 0 #wrong, 0 #stale.
  Misses: no judged session. memcore reflect judges them.

Memories with no logged read in 30 days:
  The use log starts on 2026-11-25, so this needs 30 days of it.
The log holds reads around memcore since 2026-12-09 11:00 UTC.
`
		if out != want {
			t.Errorf("output:\n%s\nwant:\n%s", out, want)
		}
	})

	t.Run("five groups of friction and the rest", func(t *testing.T) {
		var lines []string
		for _, e := range []string{"a", "b", "c", "d", "e", "f", "f"} {
			lines = append(lines, `{"time":"`+ago(time.Hour)+`","command":"push","outcome":"error","error":"`+e+`"}`)
		}
		writeLog(t, repo, lines...)
		out, err := run(t, home, "", "stats")
		if err != nil {
			t.Fatalf("stats: %v\n%s", err, out)
		}
		want := "  Friction: 7 failed calls.\n      2  push: f\n      1  push: a\n      1  push: b\n      1  push: c\n      1  push: d\n      and 1 more\n"
		if !strings.Contains(out, want) {
			t.Errorf("output:\n%s\nwant it to hold:\n%s", out, want)
		}
	})

	t.Run("an empty log", func(t *testing.T) {
		want := "memcore stats to 2026-12-10 10:00 UTC, in weeks of 7 days, newest first.\n\nThe use log is empty.\n"
		writeLog(t, repo)
		if out, err := run(t, home, "", "stats"); err != nil || out != want {
			t.Errorf("stats of an empty log: %v, output %q, want %q", err, out, want)
		}
		if err := os.Remove(filepath.Join(store.StateDir(repo), "log.jsonl")); err != nil {
			t.Fatal(err)
		}
		if out, err := run(t, home, "", "stats"); err != nil || out != want {
			t.Errorf("stats without a log: %v, output %q, want %q", err, out, want)
		}
	})

	t.Run("blank lines do not parse", func(t *testing.T) {
		writeLog(t, repo, "", "  ")
		want := "memcore stats to 2026-12-10 10:00 UTC, in weeks of 7 days, newest first.\n2 lines of the use log do not parse, so stats leaves them out.\n"
		if out, err := run(t, home, "", "stats"); err != nil || out != want {
			t.Errorf("stats of blank lines: %v, output %q, want %q", err, out, want)
		}
	})

	t.Run("stats writes nothing", func(t *testing.T) {
		before := gitT(t, repo, "rev-parse", "HEAD")
		if _, err := run(t, home, "", "stats", "extra"); err == nil || !strings.HasSuffix(err.Error(), "memcore help stats shows the input") {
			t.Errorf("stats extra: error = %v, want the usage", err)
		}
		if out, err := run(t, home, "", "stats"); err != nil {
			t.Fatalf("stats: %v\n%s", err, out)
		}
		if after := gitT(t, repo, "rev-parse", "HEAD"); after != before {
			t.Errorf("HEAD moved from %s to %s", before, after)
		}
		clean(t, repo)
	})
}

// facts builds the facts of commits for a test: a subject, then changes as "<status> <path>".
func factOf(subject string, changes ...string) fact {
	f := fact{subject: subject}
	for _, c := range changes {
		status, p, _ := strings.Cut(c, " ")
		f.changes = append(f.changes, fileStatus{status, p})
	}
	return f
}

func TestReview(t *testing.T) {
	a, b := "m/memories/a.md", "m/memories/b.md"
	remembered := map[string]fact{
		"r1": factOf("remember: "+a, "A "+a, "M m/README.md"),
		"r2": factOf("remember: "+b, "A "+b, "M m/README.md"),
	}
	with := func(more map[string]fact) map[string]fact {
		all := map[string]fact{}
		for k, v := range remembered {
			all[k] = v
		}
		for k, v := range more {
			all[k] = v
		}
		return all
	}
	for _, c := range []struct {
		name   string
		events []Event
		facts  map[string]fact
		want   []review
	}{
		{
			name: "a revise 13 days after a push is a mistake, and one 15 days after is not",
			events: []Event{
				{Time: ago(20 * day), Command: "remember", Paths: []string{a}, Outcome: "ok", Made: []string{"r1"}},
				{Time: ago(20 * day), Command: "remember", Paths: []string{b}, Outcome: "ok", Made: []string{"r2"}},
				{Time: ago(16 * day), Command: "push", Outcome: "ok", Pushed: []string{"r1", "r2"}},
				{Time: ago(3 * day), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"r3"}},
				{Time: ago(1 * day), Command: "revise", Paths: []string{b}, Outcome: "ok", Made: []string{"r4"}},
			},
			facts: with(map[string]fact{"r3": factOf("revise: "+a, "M "+a), "r4": factOf("revise: "+b, "M "+b)}),
			want:  []review{{created: 2}, {}, {created: 2, pushed: 2, accepted: 2, mistakes: 1}},
		},
		{
			name: "two revisions of one memory count once, and a revise without a commit counts as none",
			events: []Event{
				{Time: ago(10 * day), Command: "push", Outcome: "ok", Pushed: []string{"r1", "r2"}},
				{Time: ago(9 * day), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"r3"}},
				{Time: ago(8 * day), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"r4"}},
				{Time: ago(9 * day), Command: "revise", Paths: []string{b}, Outcome: "ok"},
			},
			facts: with(map[string]fact{"r3": factOf("revise: "+a, "M "+a), "r4": factOf("fixup! revise: "+a, "M "+a)}),
			want:  []review{{}, {created: 2, createdFixups: 1, pushed: 2, accepted: 2, mistakes: 1}},
		},
		{
			name: "a move counts as a queue commit, created, pushed and dropped",
			events: []Event{
				{Time: ago(3 * day), Command: "move", Paths: []string{a, "m/memories/c.md"}, Outcome: "ok", Made: []string{"m1"}},
				{Time: ago(2 * day), Command: "move", Paths: []string{b, "m/memories/d.md"}, Outcome: "ok", Made: []string{"m2"}},
				{Time: ago(2 * day), Command: "push", Outcome: "ok", Pushed: []string{"m1"}},
				{Time: ago(1 * day), Command: "drop", Outcome: "ok", Dropped: []string{"m2"}},
			},
			facts: with(map[string]fact{
				"m1": factOf("move: "+a+" to m/memories/c.md", "D "+a, "A m/memories/c.md"),
				"m2": factOf("move: "+b+" to m/memories/d.md", "D "+b, "A m/memories/d.md"),
			}),
			want: []review{{created: 2, pushed: 1, dropped: 1, accepted: 1}},
		},
		{
			name: "a revised plan is no mistake, and a forgotten memory is one",
			events: []Event{
				{Time: ago(5 * day), Command: "push", Outcome: "ok", Pushed: []string{"d1", "r1"}},
				{Time: ago(4 * day), Command: "revise", Paths: []string{"m/plans/p.md"}, Outcome: "ok", Made: []string{"r3"}},
				{Time: ago(4 * day), Command: "forget", Paths: []string{a}, Outcome: "ok", Made: []string{"r4"}},
			},
			facts: with(map[string]fact{
				"d1": factOf("draft: m/plans/p.md", "A m/plans/p.md"),
				"r3": factOf("revise: m/plans/p.md", "M m/plans/p.md"),
				"r4": factOf("forget: "+a, "D "+a),
			}),
			want: []review{{created: 2, pushed: 2, accepted: 1, mistakes: 1}},
		},
		{
			name: "an import counts no queue commit, but adds its memories",
			events: []Event{
				{Time: ago(6 * day), Command: "init", Outcome: "ok", Made: []string{"i1"}},
				{Time: ago(5 * day), Command: "push", Outcome: "ok", Pushed: []string{"i0", "i1"}},
				{Time: ago(2 * day), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"r3"}},
			},
			facts: map[string]fact{
				"i0": factOf("init: create the memory repo", "A README.md", "A skills/voice/SKILL.md"),
				"i1": factOf("init: import the auto-memory of ~/m", "A "+a, "A m/README.md"),
				"r3": factOf("revise: "+a, "M "+a),
			},
			want: []review{{created: 1, accepted: 1, mistakes: 1}},
		},
		{
			name: "in the second of a push, a revise after it in the log is a mistake, and one before it is not",
			events: []Event{
				{Time: ago(day), Command: "revise", Paths: []string{b}, Outcome: "ok", Made: []string{"r3"}},
				{Time: ago(day), Command: "push", Outcome: "ok", Pushed: []string{"r1", "r2"}},
				{Time: ago(day), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"r4"}},
			},
			facts: with(map[string]fact{"r3": factOf("revise: "+b, "M "+b), "r4": factOf("revise: "+a, "M "+a)}),
			want:  []review{{created: 2, pushed: 2, accepted: 2, mistakes: 1}},
		},
		{
			name: "a revise after the call counts nowhere",
			events: []Event{
				{Time: ago(day), Command: "push", Outcome: "ok", Pushed: []string{"r1"}},
				{Time: ago(-time.Minute), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"r3"}},
			},
			facts: with(map[string]fact{"r3": factOf("revise: "+a, "M "+a)}),
			want:  []review{{pushed: 1, accepted: 1}},
		},
		{
			name: "the commits of a push by an agent count apart",
			events: []Event{
				{Time: ago(2 * day), Command: "push", Outcome: "ok", Pushed: []string{"r1"}},
				{Time: ago(day), Command: "push", Outcome: "ok", By: "agent", Pushed: []string{"r2"}},
			},
			facts: remembered,
			want:  []review{{pushed: 2, byAgent: 1, accepted: 2}},
		},
		{
			name: "a push that failed after git push still counts its pushed",
			events: []Event{
				{Time: ago(day), Command: "push", Outcome: "error", Error: "move the accepted history to the pushed tip", Pushed: []string{"r1"}},
			},
			facts: remembered,
			want:  []review{{pushed: 1, accepted: 1}},
		},
		{
			name: "fixups count as created, and a dropped fixup counts as dropped, alone and with its target",
			events: []Event{
				{Time: ago(day), Command: "remember", Paths: []string{a}, Outcome: "ok", Made: []string{"r1"}},
				{Time: ago(day), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"f1"}},
				{Time: ago(day), Command: "revise", Paths: []string{a}, Outcome: "ok", Made: []string{"f2"}},
				{Time: ago(day), Command: "remember", Paths: []string{b}, Outcome: "ok", Made: []string{"r2"}},
				{Time: ago(day), Command: "revise", Paths: []string{b}, Outcome: "ok", Made: []string{"f3"}},
				{Time: ago(day), Command: "drop", Outcome: "ok", Dropped: []string{"f1"}},
				{Time: ago(day), Command: "drop", Outcome: "ok", Dropped: []string{"r2", "f3"}},
			},
			facts: with(map[string]fact{
				"f1": factOf("fixup! remember: "+a, "M "+a),
				"f2": factOf("fixup! remember: "+a, "M "+a),
				"f3": factOf("fixup! remember: "+b, "M "+b),
			}),
			want: []review{{created: 5, createdFixups: 3, dropped: 3, droppedFixups: 2}},
		},
		{
			name: "a plain post counts as a queue commit, created, pushed and dropped",
			events: []Event{
				{Time: ago(3 * day), Command: "post", Paths: []string{"m/notes/talk.md"}, Outcome: "ok", Made: []string{"p1"}},
				{Time: ago(2 * day), Command: "post", Paths: []string{"m/notes/other.md"}, Outcome: "ok", Made: []string{"p2"}},
				{Time: ago(2 * day), Command: "push", Outcome: "ok", Pushed: []string{"p1"}},
				{Time: ago(1 * day), Command: "drop", Outcome: "ok", Dropped: []string{"p2"}},
			},
			facts: with(map[string]fact{
				"p1": factOf("post: m/notes/talk.md", "M m/notes/talk.md"),
				"p2": factOf("post: m/notes/other.md", "M m/notes/other.md"),
			}),
			want: []review{{created: 2, pushed: 1, dropped: 1}},
		},
		{
			name: "a post that is a fixup counts as a created fixup",
			events: []Event{
				{Time: ago(day), Command: "draft", Paths: []string{"m/notes/talk.md"}, Outcome: "ok", Made: []string{"d1"}},
				{Time: ago(day), Command: "post", Paths: []string{"m/notes/talk.md"}, Outcome: "ok", Made: []string{"p1"}},
			},
			facts: with(map[string]fact{
				"d1": factOf("draft: m/notes/talk.md", "A m/notes/talk.md"),
				"p1": factOf("fixup! draft: m/notes/talk.md", "M m/notes/talk.md"),
			}),
			want: []review{{created: 2, createdFixups: 1}},
		},
		{
			name: "a remember that failed after its commit counts as created",
			events: []Event{
				{Time: ago(day), Command: "remember", Paths: []string{a}, Outcome: "error", Error: "index the level", Made: []string{"r1"}},
			},
			facts: remembered,
			want:  []review{{created: 1}},
		},
		{
			name: "an index commit in pushed counts nowhere, and neither does the dropped of recover",
			events: []Event{
				{Time: ago(day), Command: "push", Outcome: "ok", Made: []string{"x1"}, Pushed: []string{"x1"}},
				{Time: ago(day), Command: "recover", Outcome: "ok", Dropped: []string{"r1"}},
			},
			facts: with(map[string]fact{"x1": factOf("index: m/README.md", "M m/README.md")}),
			want:  []review{{}},
		},
		{
			name: "commits that git lacks",
			events: []Event{
				{Time: ago(day), Command: "remember", Paths: []string{a}, Outcome: "ok", Made: []string{"gone1"}},
				{Time: ago(day), Command: "push", Outcome: "ok", Pushed: []string{"gone2"}},
				{Time: ago(day), Command: "drop", Outcome: "ok", Dropped: []string{"gone1"}},
			},
			want: []review{{created: 1, missing: 2}},
		},
		{
			name: "logged commits that git lacks count as missing, though no number needs them",
			events: []Event{
				{Time: ago(day), Command: "init", Outcome: "ok", Made: []string{"gone1"}},
				{Time: ago(day), Command: "push", Outcome: "ok", Made: []string{"gone2"}},
				{Time: ago(day), Command: "recover", Outcome: "ok", Dropped: []string{"gone3"}},
				{Time: ago(day), Command: "drop", Outcome: "error", Error: "the person said no", Dropped: []string{"gone4"}},
			},
			want: []review{{missing: 4}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []review
			for _, w := range measure(c.events, c.facts, statsNow) {
				got = append(got, w.review)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("reviews:\n got %+v\nwant %+v", got, c.want)
			}
		})
	}

	t.Run("weeks 0 and 1 say so far, and week 2 does not", func(t *testing.T) {
		events := []Event{
			{Time: ago(day), Command: "push", Outcome: "ok", Pushed: []string{"r1"}},
			{Time: ago(8 * day), Command: "push", Outcome: "ok", Pushed: []string{"r1"}},
			{Time: ago(15 * day), Command: "push", Outcome: "ok", Pushed: []string{"r1"}},
		}
		for k, w := range measure(events, remembered, statsNow) {
			var out strings.Builder
			writeWeek(&out, w, k)
			want := "  Accepted memories: 1, with 0 mistakes so far. Precision: 100%.\n"
			if k == 2 {
				want = "  Accepted memories: 1, with 0 mistakes. Precision: 100%.\n"
			}
			if !strings.Contains(out.String(), want) {
				t.Errorf("week %d:\n%s\nwant it to hold %q", k, out.String(), want)
			}
		}
	})

	t.Run("the line of a week with pushes by an agent", func(t *testing.T) {
		w := week{end: statsNow, lines: 1, review: review{created: 12, createdFixups: 3, pushed: 10, byAgent: 6}}
		var out strings.Builder
		writeWeek(&out, w, 2)
		if want := "  Review: 12 commits created, 3 of them fixups. 10 pushed, 6 of them by an agent, 0 dropped, 0 of them fixups.\n"; !strings.Contains(out.String(), want) {
			t.Errorf("output:\n%s\nwant it to hold %q", out.String(), want)
		}
	})

	t.Run("the precision", func(t *testing.T) {
		w := week{end: statsNow, lines: 1, review: review{accepted: 9, mistakes: 1}}
		var out strings.Builder
		writeWeek(&out, w, 2)
		if want := "  Accepted memories: 9, with 1 mistake. Precision: 89%.\n"; !strings.Contains(out.String(), want) {
			t.Errorf("output:\n%s\nwant it to hold %q", out.String(), want)
		}
	})
}

func TestCommitFacts(t *testing.T) {
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	commit := func(subject string, allowEmpty bool) string {
		gitT(t, repo, "add", "-A")
		args := []string{"commit", "-q", "-m", subject}
		if allowEmpty {
			args = append(args, "--allow-empty")
		}
		gitT(t, repo, args...)
		return strings.TrimSpace(gitT(t, repo, "rev-parse", "HEAD"))
	}
	doc := "my café/memories/a b.md"
	writeT(t, repo, "README.md", "x\n")
	first := commit("init: create the memory repo", false)
	writeT(t, repo, doc, "a\n")
	second := commit("remember: "+doc, false)
	writeT(t, repo, doc, "b\n")
	if err := os.Remove(filepath.Join(repo, "README.md")); err != nil {
		t.Fatal(err)
	}
	third := commit("fixup! remember: "+doc, false)
	fourth := commit("revise: nothing", true)
	gone := strings.Repeat("0123456789", 4)

	facts, missing, err := commitFacts(repo, []string{first, second, third, fourth, gone, second})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]fact{
		first:  factOf("init: create the memory repo", "A README.md"),
		second: factOf("remember: "+doc, "A "+doc),
		third:  factOf("fixup! remember: "+doc, "D README.md", "M "+doc),
		fourth: factOf("revise: nothing"),
	}
	if !reflect.DeepEqual(facts, want) || missing != 1 {
		t.Errorf("commitFacts:\n got %+v, %d missing\nwant %+v, 1 missing", facts, missing, want)
	}

	if facts, missing, err := commitFacts(repo, nil); err != nil || len(facts) != 0 || missing != 0 {
		t.Errorf("commitFacts of no commit = %v, %d, %v; want none", facts, missing, err)
	}
}

func TestUnread(t *testing.T) {
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	commitAt := func(when time.Time, subject string) {
		t.Helper()
		t.Setenv("GIT_AUTHOR_DATE", when.Format(time.RFC3339))
		gitT(t, repo, "add", "-A")
		gitT(t, repo, "commit", "-q", "-m", subject)
	}
	for _, p := range []string{
		"m/memories/old.md", "m/memories/read.md", "m/memories/around.md", "m/memories/long-ago.md",
		"m/memories/back.md", "my café/memories/menu.md", "m/plans/p.md", "m/README.md",
	} {
		writeT(t, repo, p, "A fact.\n")
	}
	commitAt(statsNow.Add(-40*day), "init: the memories of 40 days ago")
	if err := os.Remove(filepath.Join(repo, "m", "memories", "back.md")); err != nil {
		t.Fatal(err)
	}
	commitAt(statsNow.Add(-35*day), "forget: m/memories/back.md")
	writeT(t, repo, "m/memories/back.md", "A fact again.\n")
	writeT(t, repo, "m/memories/new.md", "A new fact.\n")
	commitAt(statsNow.Add(-10*day), "remember: m/memories/new.md")

	events := []Event{
		{Time: ago(31 * day), Command: "show", Paths: []string{"m/memories/long-ago.md"}, Outcome: "ok"},
		{Time: ago(10 * day), Session: "s1", Command: "show", Paths: []string{"m/memories/read.md"}, Outcome: "ok"},
		{Time: ago(5 * day), Session: "s1", Command: "hook", Hook: "tool", Paths: []string{"m/memories/around.md"}, Outcome: "ok"},
		{Time: ago(3 * day), Command: "hook", Hook: "tool", Outcome: "error", Error: "read the hook input: unexpected end of JSON input"},
		{Time: ago(4 * day), Command: "show", Paths: []string{"m/memories/old.md"}, Outcome: "error", Error: "no document"},
	}

	t.Run("the memories with no read", func(t *testing.T) {
		got, err := unread(repo, events, statsNow)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"m/memories/long-ago.md", "m/memories/old.md", "my café/memories/menu.md"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("unread = %q, want %q", got, want)
		}
	})

	t.Run("the first read around memcore", func(t *testing.T) {
		var out strings.Builder
		if err := writeUnread(&out, repo, events, statsNow); err != nil {
			t.Fatal(err)
		}
		want := "\nMemories with no logged read in 30 days: 3.\n" +
			"  m/memories/long-ago.md\n  m/memories/old.md\n  my café/memories/menu.md\n" +
			"The log holds reads around memcore since 2026-12-05 10:00 UTC.\n"
		if out.String() != want {
			t.Errorf("output:\n%q\nwant:\n%q", out.String(), want)
		}
	})

	t.Run("a young log lists nothing, and a log without hook tool says so", func(t *testing.T) {
		young := []Event{{Time: ago(20 * day), Command: "show", Paths: []string{"m/memories/read.md"}, Outcome: "ok"}}
		var out strings.Builder
		if err := writeUnread(&out, repo, young, statsNow); err != nil {
			t.Fatal(err)
		}
		want := "\nMemories with no logged read in 30 days:\n" +
			"  The use log starts on 2026-11-20, so this needs 30 days of it.\n" +
			"The log holds no read around memcore yet.\n"
		if out.String() != want {
			t.Errorf("output:\n%q\nwant:\n%q", out.String(), want)
		}
	})

	t.Run("20 paths at most, then the count of the rest", func(t *testing.T) {
		for i := range 20 {
			writeT(t, repo, fmt.Sprintf("n/memories/fact-%02d.md", i), "A fact.\n")
		}
		commitAt(statsNow.Add(-40*day), "init: 20 more memories")
		var out strings.Builder
		if err := writeUnread(&out, repo, events, statsNow); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if len(lines) != 24 || lines[1] != "Memories with no logged read in 30 days: 23." ||
			lines[2] != "  m/memories/long-ago.md" || lines[21] != "  n/memories/fact-16.md" || lines[22] != "  and 3 more" {
			t.Errorf("output:\n%s", out.String())
		}
	})
}

func TestInboxSummary(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	setClock(t, statsNow)
	home, remote := newHome(t), bareRemote(t)
	repo := filepath.Join(home, "memory")
	out, err := run(t, home, "", "init", remote)
	if err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	if strings.Contains(out, "This week:") {
		t.Errorf("init printed a summary:\n%s", out)
	}
	dev := mkdirT(t, filepath.Join(home, "dev"))
	remember(t, dev, "a-fact", "Read when you test a fact.")
	pushed := strings.TrimSpace(gitT(t, repo, "rev-parse", "HEAD"))
	remember(t, dev, "b-fact", "Read before you deploy on Fridays.")
	dropped := strings.TrimSpace(gitT(t, repo, "rev-parse", "HEAD"))
	if out, err := run(t, dev, memoryText("a-fact", "Read when you test a fact.", "Sharper."), "revise", "a-fact", "--reason", "Sharper."); err != nil {
		t.Fatalf("revise: %v\n%s", err, out)
	}
	revised := strings.TrimSpace(gitT(t, repo, "rev-parse", "HEAD"))

	for _, c := range []struct {
		name  string
		lines []string
		want  string
	}{
		{
			name: "a scripted log",
			lines: []string{
				`{"time":"` + ago(8*day) + `","session":"s0","command":"show","paths":["dev/memories/a-fact.md"],"outcome":"ok"}`,
				`{"time":"` + ago(26*time.Hour) + `","session":"s1","command":"hook","hook":"session-start","outcome":"ok","words":{"header":575,"~/dev":100}}`,
				`{"time":"` + ago(25*time.Hour) + `","session":"s1","command":"show","paths":["dev/memories/a-fact.md"],"outcome":"ok"}`,
				`{"time":"` + ago(25*time.Hour) + `","session":"s2","command":"orient","outcome":"ok","words":{"header":575,"~":300}}`,
				`{"time":"` + ago(24*time.Hour) + `","session":"s2","command":"hook","hook":"tool","paths":["dev/memories/a-fact.md","dev/memories/b-fact.md"],"outcome":"ok"}`,
				`{"time":"` + ago(23*time.Hour) + `","session":"s2","command":"revise","paths":["skills/plan/SKILL.md"],"outcome":"error","error":"2 faults, so revise wrote nothing; memcore help revise shows the input"}`,
				`{"time":"` + ago(22*time.Hour) + `","session":"s2","command":"hook","hook":"prompt","outcome":"ok","marks":["wrong"]}`,
				`{"time":"` + ago(21*time.Hour) + `","command":"push","outcome":"ok","pushed":["` + pushed + `"]}`,
				`{"time":"` + ago(20*time.Hour) + `","command":"drop","outcome":"ok","dropped":["` + dropped + `"]}`,
				`{"time":"` + ago(19*time.Hour) + `","session":"s1","command":"revise","paths":["dev/memories/a-fact.md"],"outcome":"ok","made":["` + revised + `"]}`,
			},
			want: "This week: 2 sessions, 1.5 reads per session, 2 reads around memcore, 1.0 prints of orient per session, about 1033 tokens each.\n" +
				"Review: 1 commit pushed, 1 dropped. Accepted memories: 1, with 1 mistake so far.\n" +
				"Friction: 1 failed call. Marks: 0 #again, 1 #wrong, 0 #stale. memcore stats shows more.\n\n",
		},
		{
			name: "a push by an agent",
			lines: []string{
				`{"time":"` + ago(21*time.Hour) + `","command":"push","outcome":"ok","pushed":["` + pushed + `"],"by":"agent"}`,
				`{"time":"` + ago(20*time.Hour) + `","command":"drop","outcome":"ok","dropped":["` + dropped + `"]}`,
			},
			want: "This week: 0 sessions, 0.0 reads per session, 0 reads around memcore, 0.0 prints of orient per session, about 0 tokens each.\n" +
				"Review: 1 commit pushed, 1 of them by an agent, 1 dropped. Accepted memories: 1, with 0 mistakes so far.\n" +
				"Friction: 0 failed calls. Marks: 0 #again, 0 #wrong, 0 #stale. memcore stats shows more.\n\n",
		},
		{
			name:  "an empty log",
			lines: nil,
			want: "This week: 0 sessions, 0.0 reads per session, 0 reads around memcore, 0.0 prints of orient per session, about 0 tokens each.\n" +
				"Review: 0 commits pushed, 0 dropped. Accepted memories: 0.\n" +
				"Friction: 0 failed calls. Marks: 0 #again, 0 #wrong, 0 #stale. memcore stats shows more.\n\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			writeLog(t, repo, c.lines...)
			out, err := run(t, home, "", "inbox")
			if err != nil {
				t.Fatalf("inbox: %v\n%s", err, out)
			}
			if !strings.HasPrefix(out, c.want+"The review queue holds 4 unpushed commits. The fold at push leaves 3, newest first:\n") {
				t.Errorf("output:\n%s\nwant it to start with:\n%s", out, c.want)
			}
		})
	}

	t.Run("a log that cannot be read warns, and inbox lists the queue", func(t *testing.T) {
		log := filepath.Join(store.StateDir(repo), "log.jsonl")
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		mkdirT(t, log)
		out, err := run(t, home, "", "inbox")
		if err != nil {
			t.Fatalf("inbox: %v\n%s", err, out)
		}
		if !strings.HasPrefix(out, "warning: read the use log: ") || strings.Contains(out, "This week:") ||
			!strings.Contains(out, "The review queue holds 4 unpushed commits") {
			t.Errorf("output:\n%s\nwant a warning, no summary, and the queue", out)
		}
	})
}

func TestMeasureEndToEnd(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	dev := mkdirT(t, filepath.Join(home, "dev"))
	memory := "dev/memories/a-fact.md"
	var asked string
	yes := Env{Dir: home, Confirm: answer(true, &asked)}
	// as runs one command in a session, or as the person when the session is empty. It fails the test on an
	// error.
	as := func(session string, env Env, stdin string, args ...string) string {
		t.Helper()
		t.Setenv("CLAUDE_CODE_SESSION_ID", session)
		env.In = strings.NewReader(stdin)
		out, err := runWith(t, env, args...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}
	start := func(session string) string {
		return hookJSON(map[string]string{"session_id": session, "cwd": dev, "hook_event_name": "SessionStart", "source": "startup"})
	}
	in := func(dir string) Env { return Env{Dir: dir} }

	first := as("s1", in(home), start("s1"), "hook", "session-start")
	as("s1", in(dev), memoryText("a-fact", "Read when you test a fact.", "A fact."), "remember")
	as("s1", in(home), "", "show", memory)
	as("s1", in(dev), memoryText("a-fact", "Read when you test a fact.", "A sharper fact."), "revise", "a-fact", "--reason", "Sharper.")
	second := as("s2", in(home), start("s2"), "hook", "session-start")
	as("s2", in(home), "", "show", memory)
	as("s2", in(home), toolJSON("PostToolUse", dev, "Bash", map[string]string{"command": "sed -n 1,5p ~/memory/" + memory},
		map[string]any{"session_id": "s2"}), "hook", "tool")
	as("s2", in(home), hookJSON(map[string]string{"session_id": "s2", "cwd": dev, "hook_event_name": "UserPromptSubmit", "prompt": "That is #wrong."}), "hook", "prompt")
	as("s2", in(dev), memoryText("b-fact", "Read before you deploy on Fridays.", "Never on Fridays."), "remember")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s2")
	if out, err := run(t, dev, "no frontmatter\n", "revise", "b-fact", "--reason", "A test."); err == nil {
		t.Fatalf("revise of a document without frontmatter succeeded:\n%s", out)
	}
	as("", yes, "", "push")
	as("s1", in(dev), "", "draft", "plan", "launch", "--description", "Read when you launch the app.")
	as("", yes, "", "drop", sha(t, repo, "draft: dev/plans/launch.md"), "--reason", "Not yet.")
	as("s2", in(dev), memoryText("a-fact", "Read when you test a fact.", "The sharpest fact."), "revise", "a-fact", "--reason", "Sharpest.")

	all := events(t, repo)
	var tool Event
	for _, e := range all {
		if e.Hook == "tool" {
			tool = e
		}
		if e.Command == "push" && len(e.Folded) == 0 {
			t.Errorf("push = %+v, want a fold of the fixup", e)
		}
	}
	now := eventTime(all[len(all)-1]).Add(time.Minute)
	setClock(t, now)

	// The words of orient follow its text, so the test counts them in what the session starts printed.
	// The second print is the last one: the header, then the level of ~/dev, then the root.
	atDev, atRoot := strings.Index(second, "\n~/dev\n"), strings.Index(second, "\n~\n")
	if atDev < 0 || atRoot < atDev {
		t.Fatalf("the second session start printed no ~/dev before ~:\n%s", second)
	}
	estimate := func(n int) int { return (n*4 + 1) / 3 }                           // words × 4 ÷ 3, rounded
	perPrint := (len(strings.Fields(first)) + len(strings.Fields(second)) + 1) / 2 // each of two sessions printed orient once
	context := fmt.Sprintf("  Context: orient printed 1.0 times per session, %d words each, about %d tokens.\n", perPrint, estimate(perPrint))
	header := len(strings.Fields(second[:atDev]))
	context += fmt.Sprintf("    header: %d words, about %d tokens\n", header, estimate(header))
	for _, level := range []struct{ name, block string }{{"~", second[atRoot:]}, {"~/dev", second[atDev:atRoot]}} {
		n := len(strings.Fields(level.block))
		context += fmt.Sprintf("    %s: %d words, about %d tokens, %s of 40\n", level.name, n, estimate(n), plural(strings.Count(level.block, "\n- "), "line"))
	}

	out := as("", in(home), "", "stats")
	want := "memcore stats to " + stamp(now) + ", in weeks of 7 days, newest first.\n" +
		"\nThe 7 days to " + stamp(now) + ":\n" +
		"  Capture of memories: 2 remembered, 2 revised, 0 forgotten. Other documents: 1 drafted, 0 revised, 0 forgotten.\n" +
		"  Review: 5 commits created, 1 of them a fixup. 2 pushed, 1 dropped, 0 of them fixups.\n" +
		"  Accepted memories: 2, with 1 mistake so far. Precision: 50%.\n" +
		"  Use: 2 sessions, 3 reads, 1.5 per session, 1 of them around memcore.\n" +
		"      3  dev/memories/a-fact.md\n" +
		context +
		"  Friction: 1 failed call.\n" +
		"      1  revise: parse the memory: no frontmatter: the first line is not ---; memcore help revise shows the input\n" +
		"  Marks: 0 #again, 1 #wrong, 0 #stale.\n" +
		"  Misses: no judged session. memcore reflect judges them.\n" +
		"\nMemories with no logged read in 30 days:\n" +
		"  The use log starts on " + eventTime(all[0]).Format("2006-01-02") + ", so this needs 30 days of it.\n" +
		"The log holds reads around memcore since " + stamp(eventTime(tool)) + ".\n"
	if out != want {
		t.Errorf("stats:\n%s\nwant:\n%s", out, want)
	}

	wantSummary := "This week: 2 sessions, 1.5 reads per session, 1 read around memcore, " +
		fmt.Sprintf("1.0 prints of orient per session, about %d tokens each.\n", estimate(perPrint)) +
		"Review: 2 commits pushed, 1 dropped. Accepted memories: 2, with 1 mistake so far.\n" +
		"Friction: 1 failed call. Marks: 0 #again, 1 #wrong, 0 #stale. memcore stats shows more.\n\n"
	if out := as("", in(home), "", "inbox"); !strings.HasPrefix(out, wantSummary+"The review queue holds 1 unpushed commit, newest first:\n") {
		t.Errorf("inbox:\n%s\nwant it to start with:\n%s", out, wantSummary)
	}
}

func TestMeasureFollowsMoves(t *testing.T) {
	a, b, c := "m/memories/a.md", "m/memories/b.md", "m/memories/t/c.md"
	events := []Event{
		{Time: ago(3 * day), Session: "s1", Command: "show", Paths: []string{a}, Outcome: "ok"},
		{Time: ago(2 * day), Command: "move", Paths: []string{a, b}, Outcome: "ok", Made: []string{"m1"}},
		{Time: ago(day), Session: "s1", Command: "hook", Hook: "tool", Paths: []string{b}, Outcome: "ok"},
		{Time: ago(day / 2), Command: "move", Paths: []string{b, c}, Outcome: "ok", Made: []string{"m2"}},
		{Time: ago(day / 4), Session: "s1", Command: "show", Paths: []string{c}, Outcome: "ok"},
		{Time: ago(day / 4), Command: "remember", Paths: []string{a}, Outcome: "ok", Made: []string{"r1"}},
		{Time: ago(day / 8), Session: "s1", Command: "show", Paths: []string{a}, Outcome: "ok"},
		{Time: ago(day / 8), Command: "move", Paths: []string{"m/memories/x.md", "m/memories/y.md"}, Outcome: "error", Error: "a fault"},
	}
	got := measure(events, nil, statsNow)
	if want := []ranked{{3, c}, {1, a}}; len(got) != 1 || !reflect.DeepEqual(got[0].top, want) {
		t.Errorf("most read = %+v, want %+v", got, want)
	}

	p, q := "m/memories/p.md", "m/memories/q.md"
	dropped := []Event{
		{Time: ago(4 * day), Session: "s1", Command: "show", Paths: []string{p}, Outcome: "ok"},
		{Time: ago(3 * day), Command: "move", Paths: []string{p, q}, Outcome: "ok", Made: []string{"d1"}},
		{Time: ago(2 * day), Session: "s1", Command: "hook", Hook: "tool", Paths: []string{q}, Outcome: "ok"},
		{Time: ago(day), Command: "drop", Outcome: "ok", Dropped: []string{"d1"}},
		{Time: ago(day / 2), Session: "s1", Command: "show", Paths: []string{p}, Outcome: "ok"},
	}
	got = measure(dropped, nil, statsNow)
	if want := []ranked{{3, p}}; len(got) != 1 || !reflect.DeepEqual(got[0].top, want) {
		t.Errorf("most read after a dropped move = %+v, want %+v", got[0].top, want)
	}

	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	commitAt := func(when time.Time, subject string) {
		t.Helper()
		t.Setenv("GIT_AUTHOR_DATE", when.Format(time.RFC3339))
		gitT(t, repo, "add", "-A")
		gitT(t, repo, "commit", "-q", "-m", subject)
	}
	writeT(t, repo, "n/memories/round.md", "A fact that moves away and back again, with enough text.\n")
	writeT(t, repo, "n/memories/reused.md", "A fact whose old path a new fact takes, with enough text.\n")
	writeT(t, repo, "n/memories/x.md", "A fact.\n")
	writeT(t, repo, "n/memories/y.md", "Another fact.\n")
	commitAt(statsNow.Add(-40*day), "init: two memories")
	mkdirT(t, filepath.Join(repo, "n", "memories", "t"))
	gitT(t, repo, "mv", "n/memories/x.md", "n/memories/t/x.md")
	gitT(t, repo, "mv", "n/memories/y.md", "n/memories/z.md")
	commitAt(statsNow.Add(-5*day), "move: two memories")
	gitT(t, repo, "mv", "n/memories/round.md", "n/memories/away.md")
	gitT(t, repo, "mv", "n/memories/reused.md", "n/memories/kept.md")
	commitAt(statsNow.Add(-4*day), "move: away")
	gitT(t, repo, "mv", "n/memories/away.md", "n/memories/round.md")
	writeT(t, repo, "n/memories/reused.md", "A new fact at an old path.\n")
	commitAt(statsNow.Add(-3*day), "move: back")
	moved := []Event{
		{Time: ago(31 * day), Command: "show", Paths: []string{"n/memories/y.md"}, Outcome: "ok"},
		{Time: ago(10 * day), Session: "s1", Command: "show", Paths: []string{"n/memories/x.md"}, Outcome: "ok"},
		{Time: ago(5 * day), Command: "move", Paths: []string{"n/memories/x.md", "n/memories/t/x.md"}, Outcome: "ok", Made: []string{"m1"}},
		{Time: ago(5 * day), Command: "move", Paths: []string{"n/memories/y.md", "n/memories/z.md"}, Outcome: "ok", Made: []string{"m2"}},
	}
	unreadPaths, err := unread(repo, moved, statsNow)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"n/memories/kept.md", "n/memories/round.md", "n/memories/z.md"}; !reflect.DeepEqual(unreadPaths, want) {
		t.Errorf("unread = %q, want %q: a read before a move counts, and a move keeps the age", unreadPaths, want)
	}
}

func TestStatsPath(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	setClock(t, statsNow)
	note := func(name string) string {
		return "---\nname: " + name + "\ndescription: \"Read when you test " + name + ".\"\n---\n\nText.\n"
	}
	writeT(t, repo, "dev/memories/old-fact.md", memoryText("old-fact", "Read when you test a moved fact.", "A fact that moves, with enough text to keep its identity."))
	writeT(t, repo, "dev/plans/launch.md", note("launch"))
	writeT(t, repo, "dev/notes/quiet.md", note("quiet"))
	writeT(t, repo, "dev-tools/memories/other-fact.md", memoryText("other-fact", "Read when you test a sibling folder.", "A fact."))
	writeT(t, repo, "memories/root-fact.md", memoryText("root-fact", "Read when you test the root.", "A fact."))
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "remember: facts")
	gitT(t, repo, "mv", "dev/memories/old-fact.md", "dev/memories/moved-fact.md")
	gitT(t, repo, "commit", "-q", "-m", "move: dev/memories/old-fact.md to dev/memories/moved-fact.md")
	writeLog(t, repo,
		`{"time":"`+ago(40*day)+`","session":"s0","command":"show","paths":["dev/memories/old-fact.md"],"outcome":"ok"}`,
		`{"time":"`+ago(20*day)+`","command":"move","paths":["dev/memories/old-fact.md","dev/memories/moved-fact.md"],"outcome":"ok","made":["1111111111111111111111111111111111111111"]}`,
		`{"time":"`+ago(10*day)+`","session":"s1","command":"hook","hook":"tool","paths":["dev/memories/moved-fact.md","dev/plans/launch.md"],"outcome":"ok"}`,
		`{"time":"`+ago(5*day)+`","session":"s2","command":"show","paths":["dev/plans/launch.md"],"outcome":"ok"}`,
		`{"time":"`+ago(4*day)+`","session":"s2","command":"show","paths":["dev-tools/memories/other-fact.md"],"outcome":"ok"}`,
		`{"time":"`+ago(3*day)+`","session":"s2","command":"show","paths":["memories/root-fact.md"],"outcome":"ok"}`,
		`{"time":"`+ago(2*day)+`","session":"s2","command":"show","paths":["dev/notes/quiet.md"],"outcome":"error","error":"no such file"}`,
		`{"time": "2026-12-09T`,
	)

	t.Run("a level", func(t *testing.T) {
		out, err := run(t, home, "", "stats", "dev")
		if err != nil {
			t.Fatalf("stats: %v\n%s", err, out)
		}
		want := "Reads of the memories, notes and plans under dev, in the whole use log, by the path each one has now:\n" +
			"1 line of the use log does not parse, so stats leaves it out.\n" +
			"   2 dev/memories/moved-fact.md\n" +
			"   2 dev/plans/launch.md\n" +
			"   0 dev/notes/quiet.md\n"
		if out != want {
			t.Errorf("stats dev =\n%s\nwant\n%s", out, want)
		}
	})

	t.Run("the whole repo", func(t *testing.T) {
		out, err := run(t, home, "", "stats", ".")
		if err != nil {
			t.Fatalf("stats: %v\n%s", err, out)
		}
		for _, want := range []string{"under the whole memory repo", "   1 memories/root-fact.md\n", "   1 dev-tools/memories/other-fact.md\n", "   2 dev/plans/launch.md\n"} {
			if !strings.Contains(out, want) {
				t.Errorf("stats . =\n%s\nwant it to hold %q", out, want)
			}
		}
	})

	t.Run("a path with no document refuses", func(t *testing.T) {
		if out, err := run(t, home, "", "stats", "nowhere"); err == nil || !strings.Contains(err.Error(), "no memory, note or plan") {
			t.Errorf("error = %v, output %q, want a refusal", err, out)
		}
	})

	t.Run("two paths refuse", func(t *testing.T) {
		if _, err := run(t, home, "", "stats", "dev", "memories"); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("error = %v, want the usage", err)
		}
	})
}

func TestMisses(t *testing.T) {
	start := func(session string, d time.Duration) Event {
		return Event{Time: ago(d), Session: session, Command: "hook", Hook: "session-start", Outcome: "ok"}
	}
	events := []Event{
		start("this-week", 2*day),
		start("this-week", day), // a resume counts no second session
		start("this-week-unjudged", 3*day),
		start("last-week", 8*day),
		start("last-week-no-correction", 9*day),
		{Time: ago(2 * day), Session: "no-start", Command: "show", Outcome: "ok"},
		start("oldest", 20*day), // the log starts here, so three weeks print
	}
	correction := func(d time.Duration, quote, verdict string) reflectCorrection {
		return reflectCorrection{Time: ago(d), Quote: quote, Summary: "s", Verdict: verdict}
	}
	records := []reflectRecord{
		{Session: "this-week", File: "claude/p/this-week.jsonl", Blob: "b1", Corrections: []reflectCorrection{
			correction(2*day, "a", verdictCapture), correction(2*day, "b", verdictCapture), correction(2*day, "c", verdictRetrieval), correction(2*day, "d", verdictUnrelated),
			correction(2*day, "before memcore saw the session", verdictBefore)}},
		{Session: "this-week", File: "claude/p/this-week.0123abcd.jsonl", Blob: "b2", Corrections: []reflectCorrection{
			correction(2*day, "a", verdictCapture), correction(day, "e", verdictStale)}},
		// A session of last week that went on into this week: its late correction counts in this week.
		{Session: "last-week", File: "claude/p/last-week.jsonl", Blob: "b3", Corrections: []reflectCorrection{
			correction(8*day, "f", verdictApplication), correction(6*day, "g", verdictApplication), correction(-day, "after the call", verdictCapture)}},
		{Session: "last-week-no-correction", File: "claude/p/last-week-no-correction.jsonl", Blob: "b4", Corrections: []reflectCorrection{}},
		{Session: "no-start", File: "claude/p/no-start.jsonl", Blob: "b5", Corrections: []reflectCorrection{correction(30*day, "before the weeks", verdictCapture)}},
	}
	weeks := measure(events, nil, statsNow)
	if len(weeks) != 3 {
		t.Fatalf("%d weeks, want 3", len(weeks))
	}
	countMisses(weeks, events, records, statsNow)
	type counted struct {
		misses          verdictCounts
		judged, started int
	}
	want := []counted{
		{verdictCounts{capture: 2, retrieval: 1, application: 1, stale: 1, unrelated: 1, before: 1}, 1, 2},
		{verdictCounts{application: 1}, 2, 2},
		{verdictCounts{}, 0, 1},
	}
	for k, w := range weeks {
		if got := (counted{w.misses, w.judged, w.started}); got != want[k] {
			t.Errorf("week %d: got %+v, want %+v", k, got, want[k])
		}
	}
	// A record of a Codex session adds its miss to the week, and adds nothing to the started and the judged sessions.
	codexEvents := append(append([]Event{}, events...), Event{Time: ago(2 * day), Session: "t-codex", Agent: "codex", Command: "orient", Outcome: "ok"})
	codexRecords := append(append([]reflectRecord{}, records...), reflectRecord{Session: "t-codex", File: "codex/p/t-codex.jsonl", Blob: "b6",
		Corrections: []reflectCorrection{correction(2*day, "h", verdictRetrieval)}})
	codexWeeks := measure(codexEvents, nil, statsNow)
	countMisses(codexWeeks, codexEvents, codexRecords, statsNow)
	if got, want := (counted{codexWeeks[0].misses, codexWeeks[0].judged, codexWeeks[0].started}),
		(counted{verdictCounts{capture: 2, retrieval: 2, application: 1, stale: 1, unrelated: 1, before: 1}, 1, 2}); got != want {
		t.Errorf("with a Codex record, week 0: got %+v, want %+v", got, want)
	}
	// A week without a call prints its misses when it has some, and no line of misses otherwise.
	quiet := week{end: statsNow}
	var q strings.Builder
	writeWeek(&q, quiet, 0)
	if strings.Contains(q.String(), "Misses") {
		t.Errorf("a week without a call and without a miss:\n%s", q.String())
	}
	quiet.misses.add(verdictStale)
	q.Reset()
	writeWeek(&q, quiet, 0)
	if !strings.Contains(q.String(), "  No call of memcore.\n  Misses: 0 capture, 0 retrieval, 0 application, 1 stale, in 0 judged sessions of 0.\n") {
		t.Errorf("a week without a call, with a miss:\n%s", q.String())
	}
	var b strings.Builder
	for k, w := range weeks {
		writeWeek(&b, w, k)
	}
	for _, line := range []string{
		"  Misses: 2 capture, 1 retrieval, 1 application, 1 stale, in 1 judged session of 2.\n",
		"  Misses: 0 capture, 0 retrieval, 1 application, 0 stale, in 2 judged sessions of 2.\n",
		"  Misses: no judged session. memcore reflect judges them.\n",
	} {
		if strings.Count(b.String(), line) != 1 {
			t.Errorf("the weeks lack %q once:\n%s", line, b.String())
		}
	}
}

func TestStatsReadsTheRecordsOfReflect(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	now := time.Now().UTC()
	e := Event{Time: now.Add(-time.Hour).Format(time.RFC3339), Session: "s1", Command: "hook", Hook: "session-start", Outcome: "ok"}
	if err := appendEvent(repo, &e); err != nil {
		t.Fatal(err)
	}
	if err := appendReflect(repo, reflectRecord{Session: "s1", File: "claude/p/s1.jsonl", Blob: "b1", Corrections: []reflectCorrection{
		{Time: now.Add(-30 * time.Minute).Format(time.RFC3339), Quote: "q", Summary: "s", Verdict: verdictCapture}}}); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, home, "", "stats")
	if err != nil || !strings.Contains(out, "  Misses: 1 capture, 0 retrieval, 0 application, 0 stale, in 1 judged session of ") {
		t.Errorf("stats: %v\n%s", err, out)
	}
}
