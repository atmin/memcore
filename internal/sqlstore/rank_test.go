package sqlstore

import (
	"reflect"
	"strings"
	"testing"
)

// filler holds documents that match no word of the tests, so each word of a test is rare in the index.
var filler = []RankDoc{
	{Path: "notes/zeta", Description: "omega", Body: "kappa"},
	{Path: "notes/theta", Description: "sigma", Body: "lambda"},
	{Path: "notes/iota", Description: "upsilon", Body: "rho"},
}

// rankPaths ranks docs with the filler appended, and returns the paths of the hits in their order.
func rankPaths(t *testing.T, docs []RankDoc, words []string, prefix bool, limit int) []string {
	t.Helper()
	all := append(append([]RankDoc{}, docs...), filler...)
	hits, err := Rank(all, words, prefix, limit)
	if err != nil {
		t.Fatalf("rank %q: %v", words, err)
	}
	var paths []string
	for _, h := range hits {
		paths = append(paths, all[h.Index].Path)
	}
	return paths
}

func TestRankNeedsEveryWord(t *testing.T) {
	docs := []RankDoc{
		{Path: "a", Body: "apple banana"},
		{Path: "b", Body: "apple cherry"},
		{Path: "c", Body: "banana cherry"},
	}
	if got := rankPaths(t, docs, []string{"apple", "banana"}, false, 10); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("hits = %q, want [a]", got)
	}
	if got := rankPaths(t, docs, []string{"durian"}, false, 10); got != nil {
		t.Errorf("hits of no match = %q, want none", got)
	}
	if _, err := Rank(docs, []string{" ", ""}, false, 10); err == nil {
		t.Error("rank with no word: no error")
	}
}

func TestRankPutsAPathMatchFirst(t *testing.T) {
	testRankColumns(t, []string{"in/path", "in/description", "in/body"})
}

func TestRankPutsADescriptionMatchAboveABodyMatch(t *testing.T) {
	testRankColumns(t, []string{"in/description", "in/body"})
}

// testRankColumns ranks the documents of want, each of which holds the word "alpha" in the column of its name, and
// checks that their order is want. The documents of equal length differ only in the column of the word.
func testRankColumns(t *testing.T, want []string) {
	t.Helper()
	all := map[string]RankDoc{
		"in/path":        {Path: "in/path alpha", Description: "beta gamma", Body: "delta epsilon"},
		"in/description": {Path: "in/path beta", Description: "alpha gamma", Body: "delta epsilon"},
		"in/body":        {Path: "in/path beta", Description: "gamma delta", Body: "alpha epsilon"},
	}
	// Reverse the input, so the index cannot give the order.
	var docs []RankDoc
	for i := len(want) - 1; i >= 0; i-- {
		d := all[want[i]]
		docs = append(docs, d)
	}
	hits, err := Rank(append(docs, filler...), []string{"alpha"}, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hits {
		for name, d := range all {
			if docs[h.Index] == d {
				got = append(got, name)
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %q, want %q", got, want)
	}
}

func TestRankFindsAPhrase(t *testing.T) {
	docs := []RankDoc{
		{Path: "a", Body: "a red apple"},
		{Path: "b", Body: "an apple red"},
	}
	if got := rankPaths(t, docs, []string{"red apple"}, false, 10); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("hits = %q, want [a]", got)
	}
}

func TestRankTakesAQuoteAndAnOperatorAsText(t *testing.T) {
	docs := []RankDoc{
		{Path: "a", Body: "this or that"},
		{Path: "b", Body: "near the end"},
		{Path: "c", Body: "say hi there"},
	}
	cases := []struct {
		words []string
		want  []string
	}{
		{[]string{"OR"}, []string{"a"}},
		{[]string{"NEAR("}, []string{"b"}},
		{[]string{`"hi`}, []string{"c"}},
		{[]string{`say"hi`}, []string{"c"}},
		{[]string{"*"}, nil},
		{[]string{"this", "-that"}, []string{"a"}},
	}
	for _, c := range cases {
		all := append(append([]RankDoc{}, docs...), filler...)
		hits, err := Rank(all, c.words, false, 10)
		if err != nil {
			t.Errorf("rank %q: %v", c.words, err)
			continue
		}
		var got []string
		for _, h := range hits {
			got = append(got, all[h.Index].Path)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("rank %q = %q, want %q", c.words, got, c.want)
		}
	}
}

func TestRankMatchesAPrefixOfTheLastWord(t *testing.T) {
	docs := []RankDoc{
		{Path: "a", Body: "memory search"},
		{Path: "b", Body: "memo searching"},
	}
	cases := []struct {
		words  []string
		prefix bool
		want   []string
	}{
		{[]string{"memo", "sear"}, false, nil},
		{[]string{"memo", "sear"}, true, []string{"b"}},
		{[]string{"memo", "search"}, true, []string{"b"}},
		{[]string{"memo", "search"}, false, nil},
		{[]string{"mem", "search"}, true, nil},
	}
	for _, c := range cases {
		got := rankPaths(t, docs, c.words, c.prefix, 10)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("rank %q prefix %v = %q, want %q", c.words, c.prefix, got, c.want)
		}
	}
}

func TestRankPutsANearDocumentFirst(t *testing.T) {
	docs := []RankDoc{
		{Path: "far", Body: "alpha beta"},
		{Path: "near", Body: "alpha beta", Near: true},
	}
	if got := rankPaths(t, docs, []string{"alpha"}, false, 10); !reflect.DeepEqual(got, []string{"near", "far"}) {
		t.Errorf("order = %q, want [near far]", got)
	}
	// With no boost, the index decides a tie.
	docs[1].Near = false
	if got := rankPaths(t, docs, []string{"alpha"}, false, 10); !reflect.DeepEqual(got, []string{"far", "near"}) {
		t.Errorf("order with no boost = %q, want [far near]", got)
	}
}

func TestRankKeepsTheLimit(t *testing.T) {
	var docs []RankDoc
	for i := 0; i < 30; i++ {
		docs = append(docs, RankDoc{Path: "p", Body: "alpha"})
	}
	hits, err := Rank(docs, []string{"alpha"}, false, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 20 {
		t.Fatalf("hits = %d, want 20", len(hits))
	}
	for i, h := range hits {
		if h.Index != i {
			t.Errorf("hit %d has index %d, want %d", i, h.Index, i)
		}
	}
}

func TestRankFoldsTheCaseOfCyrillic(t *testing.T) {
	docs := []RankDoc{{Path: "a", Body: "Паметта на агента"}}
	if got := rankPaths(t, docs, []string{"ПАМЕТТА"}, false, 10); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("hits = %q, want [a]", got)
	}
}

func TestRankGivesTheTextOfTheMatch(t *testing.T) {
	long := strings.Repeat("filler ", 40) + "the needle is here " + strings.Repeat("filler ", 40)
	hits, err := Rank([]RankDoc{{Path: "a", Body: long}}, []string{"needle"}, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want 1", len(hits))
	}
	if !strings.Contains(hits[0].Text, "needle") || len(hits[0].Text) >= len(long) || !strings.Contains(hits[0].Text, "…") {
		t.Errorf("text = %q, want a cut around the needle", hits[0].Text)
	}
}

func TestRankGivesNoPathAsTheText(t *testing.T) {
	docs := []RankDoc{
		{Path: "memories/compost.md", Description: "Read when you make it.", Body: "Turn it weekly."},
		{Path: "memories/garden.md", Description: "Read when you make compost.", Body: "The soil."},
		{Path: "memories/heap.md", Description: "Read when you plant.", Body: "The heap wants compost."},
		{Path: "memories/compost-bin.md"},
	}
	want := map[string]string{
		"memories/compost.md":     "Turn it weekly.",
		"memories/garden.md":      "Read when you make compost.",
		"memories/heap.md":        "The heap wants compost.",
		"memories/compost-bin.md": "memories/compost-bin.md",
	}
	hits, err := Rank(docs, []string{"compost"}, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != len(docs) {
		t.Fatalf("hits = %d, want %d", len(hits), len(docs))
	}
	for _, h := range hits {
		if p := docs[h.Index].Path; h.Text != want[p] {
			t.Errorf("the text of %s is %q, want %q", p, h.Text, want[p])
		}
	}
}

func TestRankKeepsTheBytesOfTheMarks(t *testing.T) {
	docs := []RankDoc{
		{Path: "a", Description: "Read when you make compost.", Body: "A \x01 and a \x02 alone."},
		{Path: "b", Body: "The \x01\x01 heap wants compost."},
	}
	hits, err := Rank(docs, []string{"compost"}, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": "Read when you make compost.", "b": "The \x01\x01 heap wants compost."}
	if len(hits) != 2 {
		t.Fatalf("hits = %d, want 2", len(hits))
	}
	for _, h := range hits {
		if p := docs[h.Index].Path; h.Text != want[p] {
			t.Errorf("the text of %s is %q, want %q", p, h.Text, want[p])
		}
	}
}

func TestRankMarksAreTheShortestRunsThatNoDocumentHolds(t *testing.T) {
	cases := []struct {
		docs        []RankDoc
		open, close string
	}{
		{nil, "\x01", "\x02"},
		{[]RankDoc{{Body: "a \x01 b"}}, "\x01\x01", "\x02"},
		{[]RankDoc{{Path: "\x01\x01"}, {Description: "\x02 \x02\x02\x02"}, {Body: "\x01"}}, "\x01\x01\x01", "\x02\x02\x02\x02"},
		{[]RankDoc{{Body: strings.Repeat("\x01", 1<<20)}}, strings.Repeat("\x01", 1<<20+1), "\x02"},
	}
	for i, c := range cases {
		gotOpen, gotClose := rankMarks(c.docs)
		if gotOpen != c.open || gotClose != c.close {
			t.Errorf("case %d: the marks have %d and %d bytes, want %d and %d", i, len(gotOpen), len(gotClose), len(c.open), len(c.close))
		}
	}
}

// longRankDocs returns a long document whose column of the word "roadmap" is given by long, and five short
// documents that hold the word once in their body. The body of the long document has 4,000 words, and holds the
// word 3 times.
func longRankDocs(long func(body string) RankDoc) []RankDoc {
	words := make([]string, 4000)
	for i := range words {
		words[i] = "word" + strings.Repeat("x", i%7)
	}
	words[10], words[2000], words[3990] = "roadmap", "roadmap", "roadmap"
	docs := []RankDoc{long(strings.Join(words, " "))}
	for _, name := range []string{"one", "two", "three", "four", "five"} {
		short := make([]string, 50)
		for i := range short {
			short[i] = "filler" + name
		}
		short[25] = "roadmap"
		docs = append(docs, RankDoc{Path: "notes/" + name + ".md", Description: "Read when you need " + name + ".", Body: strings.Join(short, " ")})
	}
	return docs
}

func TestRankPutsAPathMatchFirstInALongDocument(t *testing.T) {
	docs := longRankDocs(func(body string) RankDoc {
		return RankDoc{Path: "plans/roadmap.md", Description: "Read when you plan the work.", Body: body}
	})
	if got := rankPaths(t, docs, []string{"roadmap"}, false, 10); len(got) != 6 || got[0] != "plans/roadmap.md" {
		t.Errorf("order = %q, want plans/roadmap.md first of 6", got)
	}
}

func TestRankPutsADescriptionMatchFirstInALongDocument(t *testing.T) {
	docs := longRankDocs(func(body string) RankDoc {
		return RankDoc{Path: "plans/milestones.md", Description: "Read when you need the roadmap.", Body: body}
	})
	if got := rankPaths(t, docs, []string{"roadmap"}, false, 10); len(got) != 6 || got[0] != "plans/milestones.md" {
		t.Errorf("order = %q, want plans/milestones.md first of 6", got)
	}
}
