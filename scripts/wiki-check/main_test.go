package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
)

func TestLimitsFixture(t *testing.T) {
	st, err := sqlstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := limitsFixture(st); err != nil {
		t.Fatal(err)
	}
	cases := map[string][2]int{"bytes.sh": {1048576, 0}, "bytes-over.sh": {1048577, 0}, "lines.sh": {0, 10000}, "lines-over.sh": {0, 10001}, "prism.sh": {262144, 0}, "prism-over.sh": {262145, 0}}
	list, err := st.ScopeHistory("boundary", "", false)
	if err != nil || len(list.Versions) != 2*len(cases) {
		t.Fatalf("%v %v", list.Versions, err)
	}
	for _, v := range list.Versions {
		want, ok := cases[v.Name]
		body, err := st.Render(v)
		if !ok || err != nil || list.Held[v.ID] != (len(v.Parents) == 1) || want[0] != 0 && len(body) != want[0] || want[1] != 0 && bytes.Count(body, []byte("\n"))+1 != want[1] {
			t.Errorf("%+v %v %d bytes", v, err, len(body))
		}
	}
	heads, err := st.HeadsAt([]string{"limits"})
	if err != nil || len(heads) != 1 {
		t.Fatalf("heads at limits: %v, %v", heads, err)
	}
	versions, err := st.History(heads[0].Doc)
	if err != nil || len(versions) != 3 {
		t.Fatalf("history: %v, %v", versions, err)
	}
	var second []byte
	for i, want := range []int{1048577, 1048576, 1048576} {
		v := versions[i]
		if v.Kind != "memory" || v.Level != "limits" || (i < 2 && (len(v.Parents) != 1 || v.Parents[0] != versions[i+1].ID)) {
			t.Fatalf("unexpected version %d: %+v", i, v)
		}
		_, text, err := st.RenderVersion(v.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(text) != want || bytes.Count(text, []byte("\n"))+1 >= 10000 {
			t.Errorf("version %d has %d bytes, want %d and fewer than 10,000 lines", 3-i, len(text), want)
		}
		if i == 1 {
			second = text
		}
		if i == 2 && (bytes.Equal(text, second) || !bytes.Equal(bytes.Replace(text, []byte("Step one."), []byte("Step two."), 1), second)) {
			t.Error("only the step line should change in the second version")
		}
	}
}

func TestRangeFixture(t *testing.T) {
	st, err := sqlstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := rangeFixture(st); err != nil {
		t.Fatal(err)
	}
	list, err := st.ScopeHistory("range", "", false)
	if err != nil || len(list.Versions) != 9 {
		t.Fatalf("%d versions: %v", len(list.Versions), err)
	}
	ids := make([]string, 9)
	for i, tc := range []struct {
		doc, name, text string
		parent          int
		held            bool
	}{
		{"a", "one.sh", "base", -1, false}, {"a", "one.sh", "edit", 0, false},
		{"b", "one.sh", "another", -1, false}, {"a", "two.sh", "edit", 1, false},
		{"a", "two.sh", "base", 3, false}, {"a", "two.sh", "left", 4, true},
		{"a", "two.sh", "right", 4, true}, {"a", "two.sh", "gap", -2, true},
		{"b", "three.sh", "another", 2, true},
	} {
		var parents []string
		if tc.parent >= 0 {
			parents = []string{ids[tc.parent]}
		} else if tc.parent == -2 {
			parents = []string{strings.Repeat("f", 64)}
		}
		v := list.Versions[8-i]
		ids[i] = sqlstore.VersionID(sqlstore.Fields{Doc: strings.Repeat(tc.doc, 32), Level: "range", Kind: "script", Name: tc.name, Parents: parents, Body: sqlstore.BodyHash([]byte("echo " + tc.text + "\n"))})
		if v.ID != ids[i] || !slices.Equal(v.Parents, parents) || list.Held[v.ID] != tc.held {
			t.Errorf("%d: %+v", i, v)
		}
	}
	if _, found := list.Parents[strings.Repeat("f", 64)]; found {
		t.Fatal("the gap has a known parent")
	}
	accepted, err := st.AcceptedOf(strings.Repeat("b", 32))
	if err != nil || len(accepted) != 1 || accepted[0].ID != ids[2] {
		t.Fatalf("move baseline: %v %v", accepted, err)
	}
}

func TestHeldMarkdown(t *testing.T) {
	for _, sample := range []string{"<script>", "[a link](https://example.com/)", "![an image](https://example.com/image.png)"} {
		if !strings.Contains(skillTwo, sample) || strings.Contains(skillOne, sample) {
			t.Errorf("the change must add %q", sample)
		}
	}
}
