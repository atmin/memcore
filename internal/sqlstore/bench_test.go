package sqlstore

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// benchDocs and benchVersions give the size of the store of the benchmarks: 5,000 documents with 3 versions each.
const (
	benchDocs     = 5000
	benchVersions = 3
)

// benchStore opens a store whose copy holds benchDocs documents with benchVersions versions each, in a chain.
// The copy holds them, because the copy holds most versions of a machine. It returns the head of each document.
func benchStore(b *testing.B) (*Store, []Version) {
	b.Helper()
	s, err := Open(filepath.Join(b.TempDir(), "memcore"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	db, err := sql.Open("sqlite", filepath.Join(s.dir, copyFile))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schema); err != nil {
		b.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	heads := make([]Version, 0, benchDocs)
	for d := range benchDocs {
		doc := NewDocID()
		var parents []string
		var v Version
		for n := range benchVersions {
			body := fmt.Appendf(nil, "---\ndescription: Read when you need fact %d.\ntype: project\n---\n\nVersion %d of fact %d.\n", d, n, d)
			if err := insertBody(tx, body, "memory", describe("memory", body)); err != nil {
				b.Fatal(err)
			}
			v = Version{Fields: Fields{Doc: doc, Parents: parents, Level: "dev/app", Kind: "memory", Name: fmt.Sprintf("fact-%d", d), Body: BodyHash(body)},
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
