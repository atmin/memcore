package commands

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/thinking"
)

// fakeAgent replaces the headless agent for a test. extract answers a call of the extraction, by the number of
// the call, and judge answers a call of the judge. It returns the requests that the agent got.
func fakeAgent(t *testing.T, extract func(n int, req thinking.Request) (thinking.Reply, error), judge func(req thinking.Request) (thinking.Reply, error)) *[]thinking.Request {
	t.Helper()
	var calls []thinking.Request
	extracts := 0
	prev := thinking.Run
	t.Cleanup(func() { thinking.Run = prev })
	thinking.Run = func(req thinking.Request) (thinking.Reply, error) {
		calls = append(calls, req)
		if strings.Contains(req.Schema, `"findings"`) {
			return judge(req)
		}
		extracts++
		return extract(extracts, req)
	}
	return &calls
}

// twoCorrections is the extraction of s-first, and nothing for any other transcript.
func twoCorrections(cost float64) func(int, thinking.Request) (thinking.Reply, error) {
	return func(_ int, req thinking.Request) (thinking.Reply, error) {
		out := `{"corrections":[]}`
		if strings.Contains(req.Input, `"session":"s-first"`) {
			out = `{"corrections":[{"time":"","quote":"Never push without asking.","summary":"Ask before a push."},{"time":"","quote":"Use small commits.","summary":"Commit small."}]}`
		}
		return thinking.Reply{Output: []byte(out), Cost: cost}, nil
	}
}

// heldAndNone judges the first correction as held by the memory of the fixture, and the second as held by none.
func heldAndNone(cost float64) func(thinking.Request) (thinking.Reply, error) {
	return func(thinking.Request) (thinking.Reply, error) {
		return thinking.Reply{Output: []byte(`{"findings":[{"index":0,"kind":"holds","path":"dev/memories/ask-before-push.md","reason":"The memory says so."},{"index":1,"kind":"none","reason":"No memory holds it."}]}`), Cost: cost}, nil
	}
}

var nearestPaths = []string{
	"dev/memories/ask-before-push.md", "dev/memories/frost.md", "dev/memories/push-a.md",
	"dev/memories/push-b.md", "dev/memories/push-c.md", "dev/memories/push-d.md",
}

func checkJudgePaths(t *testing.T, req thinking.Request, want []string) {
	t.Helper()
	var in struct{ Memories []thinking.Memory }
	if err := json.Unmarshal([]byte(req.Input), &in); err != nil {
		t.Fatal(err)
	}
	if in.Memories == nil {
		t.Fatal("the judge must receive a JSON array of memories")
	}
	var paths []string
	for _, m := range in.Memories {
		paths = append(paths, m.Path)
	}
	if !slices.Equal(paths, want) {
		t.Errorf("judge got %v, want %v", paths, want)
	}
}
