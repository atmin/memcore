package sqlstore

import (
	"reflect"
	"testing"
)

// The reference digests of the plan sqlite-store, design item 6. An implementation in any language reproduces them.
const (
	helloHash = "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	refDoc    = "00112233445566778899aabbccddeeff"
	refV1     = "87f3252a82068ec28ba16053b27cc5f1ca0e60baeab17f90430b2f529741335d"
	refOther  = "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"
	refV2     = "a888039f3d0bea43cd252472bfcf83f9599575e19d9c3ff8f2140a41659387b9"
	refV3     = "023d768bb746ee5f5a5edbd443d5b2044a2fde79677a0077bb17f8ddffbaeb21"
)

func TestReferenceDigests(t *testing.T) {
	if got := BodyHash([]byte("hello\n")); got != helloHash {
		t.Errorf("BodyHash(hello) = %s, want %s", got, helloHash)
	}
	tests := []struct {
		name string
		in   Fields
		want string
	}{
		{"V1", Fields{Doc: refDoc, Kind: "memory", Name: "atanas", Body: helloHash}, refV1},
		{"V2", Fields{Doc: refDoc, Parents: []string{refV1, refOther}, Level: "dev/app", Kind: "skill", Name: "voice/SKILL.md", Exec: true, Body: helloHash}, refV2},
		{"V3", Fields{Doc: refDoc, Parents: []string{refV1}, Kind: "memory", Name: "atanas", Forgotten: true}, refV3},
	}
	for _, tt := range tests {
		if got := VersionID(tt.in); got != tt.want {
			t.Errorf("VersionID(%s) = %s, want %s", tt.name, got, tt.want)
		}
	}
}

func TestVersionIDChangesWithEachHashedField(t *testing.T) {
	base := Fields{Doc: refDoc, Parents: []string{refV1}, Level: "dev/app", Kind: "memory", Name: "atanas", Body: helloHash}
	tests := []struct {
		name   string
		change func(*Fields)
	}{
		{"doc", func(f *Fields) { f.Doc = "ffeeddccbbaa99887766554433221100" }},
		{"no parents", func(f *Fields) { f.Parents = nil }},
		{"another parent", func(f *Fields) { f.Parents = []string{refOther} }},
		{"one more parent", func(f *Fields) { f.Parents = []string{refV1, refOther} }},
		{"level", func(f *Fields) { f.Level = "dev" }},
		{"root level", func(f *Fields) { f.Level = "" }},
		{"kind", func(f *Fields) { f.Kind = "note" }},
		{"name", func(f *Fields) { f.Name = "payments/atanas" }},
		{"exec", func(f *Fields) { f.Exec = true }},
		{"forgotten", func(f *Fields) { f.Forgotten = true }},
		{"body", func(f *Fields) { f.Body = BodyHash([]byte("bye\n")) }},
		{"no body", func(f *Fields) { f.Body = "" }},
		{"a value moves to the next field", func(f *Fields) { f.Level, f.Kind = "dev/appmemory", "" }},
		{"a line feed inside a value", func(f *Fields) { f.Name = "atanas\nkind 6\nmemory" }},
	}
	seen := map[string]string{VersionID(base): "base"}
	for _, tt := range tests {
		f := base
		f.Parents = append([]string(nil), base.Parents...)
		tt.change(&f)
		id := VersionID(f)
		if other, ok := seen[id]; ok {
			t.Errorf("%s: id %s equals the id of %s", tt.name, id, other)
		}
		seen[id] = tt.name
	}
}

// The fields that describe a write are the reason, the machine, the session and the time.
// They are not part of Fields, so VersionID cannot depend on them.
func TestVersionIDHashesOnlyTheFieldsOfFields(t *testing.T) {
	var names []string
	for f := range reflect.TypeFor[Fields]().Fields() {
		names = append(names, f.Name)
	}
	want := []string{"Doc", "Parents", "Level", "Kind", "Name", "Exec", "Forgotten", "Body"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("the fields of Fields are %v, want %v", names, want)
	}
}

func TestVersionIDOrdersTheParents(t *testing.T) {
	const third = "0000000000000000000000000000000000000000000000000000000000000000"
	orders := [][]string{
		{refV1, refOther, third},
		{refOther, refV1, third},
		{third, refOther, refV1},
		{refV1, third, refOther},
	}
	want := VersionID(Fields{Doc: refDoc, Parents: orders[0], Kind: "memory", Name: "atanas", Body: helloHash})
	for _, parents := range orders {
		given := append([]string(nil), parents...)
		got := VersionID(Fields{Doc: refDoc, Parents: given, Kind: "memory", Name: "atanas", Body: helloHash})
		if got != want {
			t.Errorf("parents %v: id %s, want %s", parents, got, want)
		}
		if !reflect.DeepEqual(given, parents) {
			t.Errorf("VersionID changed the slice of parents to %v", given)
		}
	}
}

func TestBodyHash(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"hello\n", helloHash},
		{"hello", "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"},
	}
	for _, tt := range tests {
		if got := BodyHash([]byte(tt.in)); got != tt.want {
			t.Errorf("BodyHash(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}
