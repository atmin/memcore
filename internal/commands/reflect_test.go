package commands

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/thinking"
)

// transcriptText returns a trimmed transcript: its header, then one line for each "who|text", a minute apart from at.
func transcriptText(session string, at time.Time, lines ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "{\"agent\":\"claude\",\"session\":%q,\"dir\":\"/home/me/dev\"}\n", session)
	for i, l := range lines {
		who, text, _ := strings.Cut(l, "|")
		fmt.Fprintf(&b, "{\"time\":%q,\"who\":%q,\"text\":%q}\n", at.Add(time.Duration(i)*time.Minute).UTC().Format(time.RFC3339), who, text)
	}
	return b.String()
}

// startEvent returns the logged start of a session.
func startEvent(session string, at time.Time, commit string) Event {
	return Event{Time: at.UTC().Format(time.RFC3339), Session: session, Agent: "claude", Command: "hook", Hook: "session-start",
		Level: "~/dev", Dir: "~/dev", Commit: commit, Outcome: "ok"}
}

func TestVerdicts(t *testing.T) {
	at := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	stamp := func(minutes int) string { return at.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339) }
	events := []Event{
		{Time: stamp(-5), Session: "s1", Command: "show", Outcome: "ok", Paths: []string{"dev/memories/read-before.md"}},
		{Time: stamp(-4), Session: "s1", Command: "hook", Hook: "tool", Outcome: "ok", Paths: []string{"dev/memories/read-around.md"}},
		{Time: stamp(-3), Session: "s1", Command: "show", Outcome: "error", Paths: []string{"dev/memories/failed-show.md"}},
		{Time: stamp(-2), Session: "s2", Command: "show", Outcome: "ok", Paths: []string{"dev/memories/other-session.md"}},
		{Time: stamp(0), Session: "s1", Command: "show", Outcome: "ok", Paths: []string{"dev/memories/read-at.md"}},
		{Time: stamp(5), Session: "s1", Command: "show", Outcome: "ok", Paths: []string{"dev/memories/read-after.md"}},
	}
	cases := []struct {
		name    string
		finding thinking.Finding
		verdict string
		path    string
	}{
		{"no memory", thinking.Finding{Kind: thinking.None, Reason: "r"}, verdictCapture, ""},
		{"contradicts", thinking.Finding{Kind: thinking.Contradicts, Path: "dev/memories/read-before.md", Reason: "r"}, verdictStale, "dev/memories/read-before.md"},
		{"unrelated", thinking.Finding{Kind: thinking.Unrelated, Reason: "r"}, verdictUnrelated, ""},
		{"read before", thinking.Finding{Kind: thinking.Holds, Path: "dev/memories/read-before.md", Reason: "r"}, verdictApplication, "dev/memories/read-before.md"},
		{"read around memcore", thinking.Finding{Kind: thinking.Holds, Path: "dev/memories/read-around.md", Reason: "r"}, verdictApplication, "dev/memories/read-around.md"},
		{"read at the time", thinking.Finding{Kind: thinking.Holds, Path: "dev/memories/read-at.md", Reason: "r"}, verdictApplication, "dev/memories/read-at.md"},
		{"read after", thinking.Finding{Kind: thinking.Holds, Path: "dev/memories/read-after.md", Reason: "r"}, verdictRetrieval, "dev/memories/read-after.md"},
		{"a failed show", thinking.Finding{Kind: thinking.Holds, Path: "dev/memories/failed-show.md", Reason: "r"}, verdictRetrieval, "dev/memories/failed-show.md"},
		{"read by another session", thinking.Finding{Kind: thinking.Holds, Path: "dev/memories/other-session.md", Reason: "r"}, verdictRetrieval, "dev/memories/other-session.md"},
		{"never read", thinking.Finding{Kind: thinking.Holds, Path: "dev/memories/unread.md", Reason: "r"}, verdictRetrieval, "dev/memories/unread.md"},
	}
	var corrections []thinking.Correction
	var findings []thinking.Finding
	for _, c := range cases {
		corrections = append(corrections, thinking.Correction{Time: stamp(0), Quote: c.name, Summary: "s"})
		findings = append(findings, c.finding)
	}
	got := verdicts(corrections, findings, events, "s1")
	for i, c := range cases {
		want := reflectCorrection{Time: stamp(0), Quote: c.name, Summary: "s", Verdict: c.verdict, Path: c.path, Reason: "r"}
		if got[i] != want {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got[i], want)
		}
	}
}

func TestCorrectionID(t *testing.T) {
	id := correctionID("s-first", "2026-11-18T10:05:00Z", "Use small commits.")
	if len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" {
		t.Errorf("id = %q, want 64 hexadecimal digits", id)
	}
	if again := correctionID("s-first", "2026-11-18T10:05:00Z", "Use small commits."); again != id {
		t.Errorf("the id is not stable: %q, then %q", id, again)
	}
	for name, other := range map[string]string{
		"quote":            correctionID("s-first", "2026-11-18T10:05:00Z", "Use small commits!"),
		"time":             correctionID("s-first", "2026-11-18T10:05:01Z", "Use small commits."),
		"session":          correctionID("s-second", "2026-11-18T10:05:00Z", "Use small commits."),
		"a moved boundary": correctionID("s-first2026", "-11-18T10:05:00Z", "Use small commits."),
	} {
		if other == id {
			t.Errorf("another %s gives the same id", name)
		}
	}

	// The short id has 7 digits, and more while another recorded correction shares them.
	a, b, c := "abcdef1"+strings.Repeat("0", 57), "abcdef1"+"23"+strings.Repeat("0", 55), "1234567"+strings.Repeat("0", 57)
	got := shortIDs([]string{a, b, c, a})
	if got[a] != "abcdef10" || got[b] != "abcdef12" || got[c] != "1234567" {
		t.Errorf("short ids = %v, want abcdef10, abcdef12 and 1234567", got)
	}
}
