package sqlstore

import (
	"fmt"
	"path/filepath"
	"testing"
)

// benchDocs and benchVersions give the size of the store of the benchmarks: 5,000 documents with 3 versions each.
// The first benchSmall documents lie in the 3 levels of benchLevels, and the others in dev/app.
const (
	benchDocs     = 5000
	benchVersions = 3
	benchSmall    = 100
)

// benchLevels are the levels that BenchmarkHeadsAt reads.
var benchLevels = []string{"dev/small0", "dev/small1", "dev/small2"}

// benchStore opens a store that holds benchDocs documents with benchVersions versions each, in a chain, as
// a fetch inserts them. It returns the head of each document.
func benchStore(b *testing.B) (*Store, []Version) {
	b.Helper()
	s, err := Open(filepath.Join(b.TempDir(), "memcore"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	tx, err := s.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	heads := make([]Version, 0, benchDocs)
	for d := range benchDocs {
		doc := NewDocID()
		level := "dev/app"
		if d < benchSmall {
			level = benchLevels[d%len(benchLevels)]
		}
		var parents []string
		var v Version
		for n := range benchVersions {
			body := fmt.Appendf(nil, "---\ndescription: Read when you need fact %d.\ntype: project\n---\n\nVersion %d of fact %d.\n", d, n, d)
			if _, err := insertBody(tx, body, "memory", describe("memory", body)); err != nil {
				b.Fatal(err)
			}
			v = Version{Fields: Fields{Doc: doc, Parents: parents, Level: level, Kind: "memory", Name: fmt.Sprintf("fact-%d", d), Body: BodyHash(body)},
				Machine: "elsewhere", Time: int64(d*benchVersions + n)}
			v.ID = VersionID(v.Fields)
			if err := insertVersion(tx, v); err != nil {
				b.Fatal(err)
			}
			parents = []string{v.ID}
		}
		heads = append(heads, v)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	return s, heads
}

func BenchmarkHeads(b *testing.B) {
	s, _ := benchStore(b)
	for b.Loop() {
		hs, err := s.Heads()
		if err != nil {
			b.Fatal(err)
		}
		if len(hs) != benchDocs {
			b.Fatalf("Heads returned %d heads, want %d", len(hs), benchDocs)
		}
	}
}

func BenchmarkHeadsAt(b *testing.B) {
	s, _ := benchStore(b)
	for b.Loop() {
		hs, err := s.HeadsAt(benchLevels)
		if err != nil {
			b.Fatal(err)
		}
		if len(hs) != benchSmall {
			b.Fatalf("HeadsAt returned %d heads, want %d", len(hs), benchSmall)
		}
	}
}

func BenchmarkScopeHistory(b *testing.B) {
	s, _ := benchStore(b)
	for b.Loop() {
		list, err := s.ScopeHistory("dev", "", true)
		if err != nil {
			b.Fatal(err)
		}
		if want := benchDocs * benchVersions; len(list.Versions) != want {
			b.Fatalf("ScopeHistory returned %d versions, want %d", len(list.Versions), want)
		}
	}
}

// BenchmarkWrite measures a new version of a document, and a first version at a new path.
func BenchmarkWrite(b *testing.B) {
	b.Run("next", func(b *testing.B) {
		s, heads := benchStore(b)
		i := 0
		for b.Loop() {
			h := heads[i%len(heads)]
			v, err := s.Write(Change{Parents: []string{h.ID}, Level: h.Level, Kind: h.Kind, Name: h.Name,
				Body: fmt.Appendf(nil, "---\ndescription: Read when you need it.\ntype: project\n---\n\nWrite %d.\n", i)})
			if err != nil {
				b.Fatal(err)
			}
			heads[i%len(heads)] = v
			i++
		}
	})
	b.Run("first", func(b *testing.B) {
		s, _ := benchStore(b)
		i := 0
		for b.Loop() {
			_, err := s.Write(Change{Doc: NewDocID(), Level: "dev/app", Kind: "memory", Name: fmt.Sprintf("new-%d", i),
				Body: fmt.Appendf(nil, "---\ndescription: Read when you need it.\ntype: project\n---\n\nWrite %d.\n", i)})
			if err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}
