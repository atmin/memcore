package sqlstore

import (
	"cmp"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ConflictType names the kind of a conflict.
type ConflictType string

const (
	// ConflictOfHeads is a document with two or more heads.
	ConflictOfHeads ConflictType = "heads"
	// ConflictOfPaths is two or more documents whose heads hold one path, and none of these heads is a forget.
	ConflictOfPaths ConflictType = "paths"
)

// Conflict is one conflict of the store.
type Conflict struct {
	Type  ConflictType
	Doc   string    // the document of a conflict of heads
	Level string    // the level of a conflict of paths
	Kind  string    // the kind of a conflict of paths
	Name  string    // the name of a conflict of paths
	Heads []Version // every head of the document, or the heads at the path
}

// ConflictError is the error of Head at a path in conflict. A command shows it to an agent.
type ConflictError struct {
	Conflict
}

func (e *ConflictError) Error() string {
	var heads []string
	for _, h := range e.Heads {
		if e.Type == ConflictOfPaths {
			heads = append(heads, fmt.Sprintf("%s of the document %s", h.ID, h.Doc))
		} else {
			heads = append(heads, h.ID)
		}
	}
	if e.Type == ConflictOfPaths {
		docs := map[string]bool{}
		for _, h := range e.Heads {
			docs[h.Doc] = true
		}
		return fmt.Sprintf("a conflict of paths: %d documents hold %s, with the heads %s. A move or a forget of all of them but one ends the conflict",
			len(docs), where(e.Level, e.Kind, e.Name), strings.Join(heads, ", "))
	}
	return fmt.Sprintf("a conflict of heads: the document %s has %d heads, %s. A version that names all of them as parents ends the conflict",
		e.Doc, len(e.Heads), strings.Join(heads, ", "))
}

// where names a path for a message, as "the memory payments/fact in ~/dev/app".
func where(level, kind, name string) string {
	dir := "~"
	if level != "" {
		dir += "/" + level
	}
	return fmt.Sprintf("the %s %s in %s", kind, name, dir)
}

// at reports whether v holds the path of level, kind and name.
func (v Version) at(level, kind, name string) bool {
	return v.Level == level && v.Kind == kind && v.Name == name
}

// Head returns the one current version at the path of level, kind and name. It returns ErrNotFound when no
// document holds the path, or when its document is forgotten. It returns a *ConflictError when two documents
// hold the path, or when the document of the path has two or more heads.
func (s *Store) Head(level, kind, name string) (Version, error) {
	cp, err := s.openCopy()
	if err != nil {
		return Version{}, fmt.Errorf("read the head of %s: %w", where(level, kind, name), err)
	}
	if cp != nil {
		defer cp.Close()
	}
	docs, err := docsAt(s.db, cp, level, kind, name)
	if err != nil {
		return Version{}, fmt.Errorf("read the head of %s: %w", where(level, kind, name), err)
	}
	live := docs.live(level, kind, name)
	switch {
	case len(live) == 0:
		return Version{}, fmt.Errorf("read the head of %s: %w", where(level, kind, name), ErrNotFound)
	case len(live) > 1:
		var hs []Version
		for _, doc := range live {
			for _, h := range docs[doc] {
				if !h.Forgotten && h.at(level, kind, name) {
					hs = append(hs, h)
				}
			}
		}
		return Version{}, &ConflictError{Conflict{Type: ConflictOfPaths, Level: level, Kind: kind, Name: name, Heads: hs}}
	}
	hs := docs[live[0]]
	if len(hs) > 1 {
		return Version{}, &ConflictError{Conflict{Type: ConflictOfHeads, Doc: live[0], Heads: hs}}
	}
	return hs[0], nil
}

// Conflicts returns every conflict of the store: the conflicts of heads, ordered by document, then the
// conflicts of paths, ordered by path.
func (s *Store) Conflicts() ([]Conflict, error) {
	hs, err := s.Heads()
	if err != nil {
		return nil, fmt.Errorf("read the conflicts: %w", err)
	}
	return conflicts(hs), nil
}

// conflicts returns the conflicts of the heads hs, which Heads orders.
func conflicts(hs []Version) []Conflict {
	byDoc := map[string][]Version{}
	type path struct{ level, kind, name string }
	byPath := map[path][]Version{}
	var paths []path
	for _, h := range hs {
		byDoc[h.Doc] = append(byDoc[h.Doc], h)
		if h.Forgotten {
			continue
		}
		p := path{h.Level, h.Kind, h.Name}
		if byPath[p] == nil {
			paths = append(paths, p)
		}
		byPath[p] = append(byPath[p], h)
	}
	var out []Conflict
	for _, doc := range slices.Sorted(maps.Keys(byDoc)) {
		if len(byDoc[doc]) > 1 {
			out = append(out, Conflict{Type: ConflictOfHeads, Doc: doc, Heads: byDoc[doc]})
		}
	}
	for _, p := range paths {
		docs := map[string]bool{}
		for _, h := range byPath[p] {
			docs[h.Doc] = true
		}
		if len(docs) > 1 {
			out = append(out, Conflict{Type: ConflictOfPaths, Level: p.level, Kind: p.kind, Name: p.name, Heads: byPath[p]})
		}
	}
	return out
}

// docHeads maps each document to its heads.
type docHeads map[string][]Version

// live returns the documents with a head at the path that is not a forget, sorted.
func (d docHeads) live(level, kind, name string) []string {
	var out []string
	for doc, hs := range d {
		if slices.ContainsFunc(hs, func(h Version) bool { return !h.Forgotten && h.at(level, kind, name) }) {
			out = append(out, doc)
		}
	}
	slices.Sort(out)
	return out
}

// forgotten returns the documents whose heads are all forgets, one of them at the path, sorted.
func (d docHeads) forgotten(level, kind, name string) []string {
	var out []string
	for doc, hs := range d {
		all := !slices.ContainsFunc(hs, func(h Version) bool { return !h.Forgotten })
		if all && slices.ContainsFunc(hs, func(h Version) bool { return h.at(level, kind, name) }) {
			out = append(out, doc)
		}
	}
	slices.Sort(out)
	return out
}

// docsAt returns the heads of each document that has a version at the path of level, kind and name, from the
// outbox and the copy, which may be nil.
func docsAt(outbox querier, cp *sql.DB, level, kind, name string) (docHeads, error) {
	const where = `level = ? AND kind = ? AND name = ?`
	at, err := joinVersions(outbox, cp, where, level, kind, name)
	if err != nil {
		return nil, err
	}
	var docs []any
	for _, v := range at {
		if !slices.Contains(docs, any(v.Doc)) {
			docs = append(docs, v.Doc)
		}
	}
	out := docHeads{}
	if len(docs) == 0 {
		return out, nil
	}
	all, err := joinVersions(outbox, cp, `doc IN (?`+strings.Repeat(", ?", len(docs)-1)+`)`, docs...)
	if err != nil {
		return nil, err
	}
	for _, h := range heads(all) {
		out[h.Doc] = append(out[h.Doc], h)
	}
	for doc := range out {
		slices.SortFunc(out[doc], func(a, b Version) int { return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(a.ID, b.ID)) })
	}
	return out, nil
}
