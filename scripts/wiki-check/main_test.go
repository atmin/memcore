package main

import (
	"bytes"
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
