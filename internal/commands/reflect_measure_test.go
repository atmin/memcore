package commands

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/thinking"
)

// tl returns one line of a trimmed transcript, from "who|text".
func tl(at int, l string) transcriptLine {
	who, text, _ := strings.Cut(l, "|")
	return transcriptLine{Time: fmt.Sprintf("2026-11-20T12:%02d:00Z", at), Who: who, Text: text}
}

// tls returns the lines of a trimmed transcript, one for each "who|text", a minute apart.
func tls(lines ...string) []transcriptLine {
	var out []transcriptLine
	for i, l := range lines {
		out = append(out, tl(i, l))
	}
	return out
}

func TestMeasureRules(t *testing.T) {
	long := func(n int) string { return "you|" + strings.Repeat("z", n) }
	cases := []struct {
		rule  string
		lines []transcriptLine
		i     int
		want  bool
	}{
		{"first", tls("agent|Hello.", "you|Fix it."), 1, true},
		{"first", tls("you|Fix it.", "agent|Done.", "you|Again."), 2, false},
		{"first", tls("you|", "you|Fix it."), 1, true}, // a line of the person with no text is no line of the person
		{"reply", tls("you|Fix it.", "agent|Should I push? ", "call|git status", "you|Yes."), 3, true},
		{"reply", tls("you|Fix it.", "agent|Should I push?", "agent|Done.", "you|Good."), 3, false},
		{"reply", tls("agent|Should I push?", "you|Wait.", "you|No."), 2, false},
		{"reply", tls("you|Fix it."), 0, false},
		{"long", tls(long(2001)), 0, true},
		{"long", tls(long(2000)), 0, false},
		{"approval", tls("you|  Go ahead! "), 0, true},
		{"approval", tls("you|LGTM."), 0, true},
		{"approval", tls("you|yes please"), 0, true},
		{"approval", tls("you|Yes, but add a test."), 0, false},
		{"approval", tls("you|ok!!"), 0, false}, // only one final mark goes
		{"harness", tls("you| /compact"), 0, true},
		{"harness", tls("you|<command-name>/clear</command-name>"), 0, true},
		{"harness", tls("you|Run /compact."), 0, false},
		{"after-rejected", tls("you|Fix it.", "rejected|rm -rf build", "you|Keep the build."), 2, true},
		{"after-rejected", tls("rejected|rm -rf build", "agent|Fine.", "you|Keep the build."), 2, false},
		{"mark", tls("you|That is #wrong again."), 0, true},
		{"mark", tls("you|#stale"), 0, true},
		{"mark", tls("you|That is wrong."), 0, false},
		{"negation", tls("you|Don't push."), 0, true},
		{"negation", tls("you|Don’t push."), 0, true},
		{"negation", tls("you|I'd RATHER keep it."), 0, true},
		{"negation", tls("you|'no' is the answer."), 0, true},
		{"negation", tls("you|Note the nothing button."), 0, false},
		{"negation", tls("you|Add a retry."), 0, false},
	}
	for _, c := range cases {
		t.Run(c.rule+" "+c.lines[c.i].Text[:min(20, len(c.lines[c.i].Text))], func(t *testing.T) {
			i := slices.IndexFunc(measureRules, func(r measureRule) bool { return r.name == c.rule })
			if i < 0 {
				t.Fatalf("no rule %q", c.rule)
			}
			if got := measureRules[i].hits(c.lines, c.i); got != c.want {
				t.Errorf("%s(%.40q) = %v, want %v", c.rule, c.lines[c.i].Text, got, c.want)
			}
		})
	}
	if got := slices.Collect(func(yield func(string) bool) {
		for _, r := range measureRules {
			if r.drop && !yield(r.name) {
				return
			}
		}
	}); !slices.Equal(got, []string{"first", "reply", "long", "approval", "harness"}) {
		t.Errorf("drop rules = %v", got)
	}
	if got := longer(1000)(tls(long(1001)), 0); !got {
		t.Error("longer(1000) misses a line of 1001 bytes")
	}
}

// noModel fails the test when the stage calls the agent.
func noModel(t *testing.T) {
	t.Helper()
	fakeAgent(t, func(int, thinking.Request) (thinking.Reply, error) {
		t.Error("the stage called the agent")
		return thinking.Reply{}, errors.New("no call")
	}, func(thinking.Request) (thinking.Reply, error) {
		t.Error("the stage called the agent")
		return thinking.Reply{}, errors.New("no call")
	})
}
