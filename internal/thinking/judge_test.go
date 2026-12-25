package thinking

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestJudge(t *testing.T) {
	corrections := []Correction{
		{"t0", "Use small commits.", "Commit small."},
		{"t1", "Never push.", "Ask before a push."},
		{"t2", "We use tabs now.", "Indent with tabs."},
		{"t3", "Not that file.", "A detail of the task."},
		{"t4", "Use the staging host.", "Use staging."},
		{"t5", "Run the linter.", "Lint before a commit."},
		{"t6", "Keep it short.", "Write short replies."},
		{"t7", "Twice.", "Answered twice."},
	}
	memories := []Memory{
		{"dev/memories/push.md", "Read before you push.", "Push only when asked."},
		{"memories/indent.md", "Read before you format.", "Indent with spaces."},
	}

	t.Run("each finding", func(t *testing.T) {
		calls := fakeRun(t, answer(`{"findings":[
			{"index":1,"kind":"holds","path":"dev/memories/push.md","reason":"The memory  says so."},
			{"index":0,"kind":"none","reason":"No memory holds it."},
			{"index":2,"kind":"contradicts","path":"memories/indent.md","reason":"The memory says spaces."},
			{"index":3,"kind":"unrelated","path":"dev/memories/push.md","reason":"Only this task."},
			{"index":4,"kind":"holds","path":"dev/memories/hosts.md","reason":"A path outside the input."},
			{"index":5,"kind":"none","path":"dev/memories/absent.md","reason":"A none finding checks no path."},
			{"index":6,"kind":"maybe","reason":"An unknown kind."},
			{"index":7,"kind":"none","reason":"First."},
			{"index":7,"kind":"unrelated","reason":"Second."},
			{"index":9,"kind":"none","reason":"No such correction."},
			{"kind":"none","reason":"No index."}
		]}`, 0.3))
		got, cost, err := Judge(JudgeRequest{Corrections: corrections, Memories: memories, Model: "sonnet"})
		if err != nil {
			t.Fatal(err)
		}
		want := []Finding{
			{None, "", "No memory holds it."},
			{Holds, "dev/memories/push.md", "The memory says so."},
			{Contradicts, "memories/indent.md", "The memory says spaces."},
			{Unrelated, "", "Only this task."},
			{Unrelated, "", `The judge named "dev/memories/hosts.md", which is no memory of the request.`},
			{None, "", "A none finding checks no path."},
			{Unrelated, "", `The judge gave the unknown finding "maybe".`},
			{None, "", "First."},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("findings:\n got %+v\nwant %+v", got, want)
		}
		if cost != 0.3 {
			t.Errorf("cost = %v, want 0.3", cost)
		}
		req := (*calls)[0]
		if req.Model != "sonnet" || req.Schema != judgeSchema || req.Prompt != judgePrompt {
			t.Errorf("request = %+v", req)
		}
		var in struct {
			Corrections []struct {
				Index   int
				Quote   string
				Summary string
			}
			Memories []Memory
		}
		if err := json.Unmarshal([]byte(req.Input), &in); err != nil {
			t.Fatal(err)
		}
		if len(in.Corrections) != len(corrections) || in.Corrections[2].Index != 2 || in.Corrections[2].Quote != "We use tabs now." || !reflect.DeepEqual(in.Memories, memories) {
			t.Errorf("input = %+v", in)
		}
	})

	t.Run("a missing finding", func(t *testing.T) {
		fakeRun(t, answer(`{"findings":[]}`, 0))
		got, _, err := Judge(JudgeRequest{Corrections: corrections[:1]})
		if err != nil || len(got) != 1 || got[0].Kind != Unrelated {
			t.Errorf("got %+v, %v; want one unrelated finding", got, err)
		}
	})

	// An answer with no list of findings is an error, and never a list of unrelated findings.
	for _, c := range []struct{ name, output string }{
		{"an answer with no list", `{}`},
		{"an answer with a null list", `{"findings":null}`},
		{"an answer wrapped in the schema", `{"type":"object","properties":{"findings":[{"index":0,"kind":"none","reason":"None."}]},"required":["findings"]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeRun(t, answer(c.output, 0.2))
			got, cost, err := Judge(JudgeRequest{Corrections: corrections[:1]})
			if err == nil || !strings.Contains(err.Error(), `no list "findings"`) || got != nil || cost != 0.2 {
				t.Errorf("got %+v, cost %v, err = %v; want an error about the list, with the cost", got, cost, err)
			}
		})
	}

	t.Run("no correction", func(t *testing.T) {
		fakeRun(t)
		if got, cost, err := Judge(JudgeRequest{Memories: memories}); err != nil || got != nil || cost != 0 {
			t.Errorf("got %v, %v, %v; want nothing and no call", got, cost, err)
		}
	})
}

func TestJudgeEndpoint(t *testing.T) {
	calls := fakeRun(t, answer(`{"findings":[]}`, 0))
	if _, _, err := Judge(JudgeRequest{Corrections: []Correction{{"t0", "Never push.", "Ask before a push."}}, Model: "small", Endpoint: "http://127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	if req := (*calls)[0]; req.Endpoint != "http://127.0.0.1:0" || req.Model != "small" {
		t.Errorf("endpoint %q, model %q", req.Endpoint, req.Model)
	}
}

// The prompt shows the answer itself, as for extract, and Judge must read what the prompt shows.
func TestJudgePromptShowsTheAnswer(t *testing.T) {
	shown := examples(judgePrompt)
	if len(shown) != 1 || !strings.HasPrefix(shown[0], `{"findings":[{"index":0,`) {
		t.Fatalf("the examples of the prompt = %q, want one answer", shown)
	}
	corrections := []Correction{{Quote: "Never push without asking.", Summary: "Ask before a push."}, {Quote: "Use small commits.", Summary: "Commit small."}}
	fakeRun(t, answer(shown[0], 0))
	got, _, err := Judge(JudgeRequest{Corrections: corrections, Memories: []Memory{{Path: "<path>", Description: "d", Body: "b"}}})
	if err != nil {
		t.Fatalf("Judge refuses the example of its own prompt: %v", err)
	}
	// The example names a memory for the first correction, and none for the second.
	if len(got) != 2 || got[0].Kind != Holds || got[0].Path != "<path>" || got[1].Kind != None ||
		got[0].Reason != "<reason>" || got[1].Reason != "<reason>" {
		t.Errorf("findings = %+v, want a holds finding and a none finding, each with the reason of the example", got)
	}
	if strings.Contains(judgePrompt, `"properties"`) {
		t.Error("the prompt shows a schema, which a model copies")
	}
}
