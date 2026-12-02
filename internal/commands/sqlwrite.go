package commands

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// workTree is the temporary tree of one write command of the SQLite store. It holds one file for each path with
// a live head, as export writes it, a topic index as show prints it, and the index of the root and of each
// level above a live head. The checks of the git store run on it, unchanged.
type workTree struct {
	dir    string                        // the folder, from os.MkdirTemp
	levels []string                      // the root, and each level on the path of a live head to the root
	docs   map[string][]sqlstore.Version // every head of each document, as the command read them
	files  map[string]sqlstore.Version   // the head whose file the tree holds, by its path
	live   map[string][]string           // the documents with a live head at each path, sorted
}

// openWorkTree reads the heads of the store once, and writes the tree into a new temporary folder. doc names
// the document of the command, or is "". At a path in conflict of paths, the tree holds the file of doc, and
// otherwise the head with the smallest version id. For a document in conflict of heads, the tree holds the live
// head with the smallest version id, at the path of that head. The caller calls close.
func openWorkTree(s *sqlstore.Store, doc string) (*workTree, error) {
	heads, err := s.Heads()
	if err != nil {
		return nil, err
	}
	w := &workTree{levels: []string{""}, docs: map[string][]sqlstore.Version{}, files: map[string]sqlstore.Version{}, live: map[string][]string{}}
	chosen := map[string]sqlstore.Version{} // the live head of each document that the tree holds
	for _, h := range heads {
		w.docs[h.Doc] = append(w.docs[h.Doc], h)
		if h.Forgotten {
			continue
		}
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			return nil, fmt.Errorf("place the version %s in a tree: %w", h.ID, err)
		}
		if !slices.Contains(w.live[p], h.Doc) {
			w.live[p] = append(w.live[p], h.Doc)
			slices.Sort(w.live[p])
		}
		for _, l := range store.Path(h.Level) {
			if !slices.Contains(w.levels, l) {
				w.levels = append(w.levels, l)
			}
		}
		if c, ok := chosen[h.Doc]; !ok || h.ID < c.ID {
			chosen[h.Doc] = h
		}
	}
	for _, h := range chosen {
		p, _ := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		held, ok := w.files[p]
		switch {
		case !ok, h.Doc == doc:
		case held.Doc == doc, held.ID < h.ID:
			continue
		}
		w.files[p] = h
	}
	dir, err := os.MkdirTemp("", "memcore-tree-")
	if err != nil {
		return nil, fmt.Errorf("create the temporary tree: %w", err)
	}
	w.dir = dir
	if err := w.write(s); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

// write writes the files of the tree, and the indexes of the levels.
func (w *workTree) write(s *sqlstore.Store) error {
	var heads []sqlstore.Version
	for _, p := range slices.Sorted(maps.Keys(w.files)) {
		heads = append(heads, w.files[p])
	}
	files, err := headFiles(s, heads)
	if err != nil {
		return err
	}
	for i, h := range heads {
		if h.Kind == "topic" {
			text, err := topicText(s, h)
			if err != nil {
				return err
			}
			files[i].data = []byte(text)
		}
	}
	for _, l := range w.levels {
		ix, err := s.Index(l)
		if err != nil {
			return err
		}
		files = append(files, exportFile{path: path.Join(store.Folder(l), "README.md"), data: []byte(store.Render(ix))})
	}
	for _, f := range files {
		if err := writeExported(w.dir, f); err != nil {
			return fmt.Errorf("write the temporary tree: %w", err)
		}
	}
	return nil
}

// close removes the folder of the tree.
func (w *workTree) close() {
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
}

// read returns the bytes of the file at the path p of the tree.
func (w *workTree) read(p string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(w.dir, filepath.FromSlash(p)))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	return b, nil
}

// docAt returns the document at the path p: the document whose file the tree holds there, or else the one
// document with a live head there.
func (w *workTree) docAt(p string) (string, bool) {
	if h, ok := w.files[p]; ok {
		return h.Doc, true
	}
	if len(w.live[p]) == 1 {
		return w.live[p][0], true
	}
	return "", false
}

// inConflict reports whether the document doc has two or more heads, or shares the path of one of its live heads
// with another document.
func (w *workTree) inConflict(doc string) bool {
	hs := w.docs[doc]
	if len(hs) > 1 {
		return true
	}
	for _, h := range hs {
		if h.Forgotten {
			continue
		}
		if p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name); err == nil && len(w.live[p]) > 1 {
			return true
		}
	}
	return false
}

// removed returns the paths of gone that hold no live document after the change. A path that another
// document than doc keeps, in a conflict of paths, is not removed.
func (w *workTree) removed(gone []string, doc string) []string {
	var out []string
	for _, p := range gone {
		if slices.ContainsFunc(w.live[p], func(d string) bool { return d != doc }) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// storeChange is the change of one write command of the SQLite store.
type storeChange struct {
	writes   []file              // the files to write, by their paths in the tree
	forgets  []string            // the paths whose documents the change forgets
	moves    map[string]string   // the new path of each moved document, by its old path
	reason   string              // the reason of each version
	sessions map[string][]string // the sessions of the document of each written path
}

// applyStore turns c into one version for each changed document, and writes them with one call of
// Store.WriteAll. It returns errNoChange when c changes no file. Design item 3 of the plan sqlite-writes holds
// its rules:
//   - A write of an existing document names every head of that document as a parent, at whatever paths the
//     heads lie. A write at a path without a document has no parent.
//   - A forget and a move name every head of their document.
//   - A file whose stored hash, mode and path equal the one head of its document is left out, and so is a topic
//     index whose bytes equal its file in the tree.
//   - A change that leaves out every file and holds new sessions only adds the sessions.
//   - A move drops the rewrite of every topic index, and refuses to rewrite another document in conflict.
//   - A forget or a move that empties a topic folder forgets its topic index too.
func applyStore(s *sqlstore.Store, w *workTree, c storeChange) ([]sqlstore.Version, error) {
	session := ""
	if agent, id := agentSession(); id != "" {
		session = agent + ":" + id
	}
	movedFrom := map[string]string{}
	for from, to := range c.moves {
		movedFrom[to] = from
	}
	var changes []sqlstore.Change
	type leftOut struct {
		head     sqlstore.Version
		sessions []string
	}
	var left []leftOut
	var written []string
	for _, f := range c.writes {
		from, moved := movedFrom[f.path]
		if len(c.moves) > 0 && !moved && store.IsTopicIndex(f.path) {
			continue // show makes the list of a topic index from a query
		}
		level, kind, name, err := sqlstore.ParsePath(f.path)
		if err != nil {
			return nil, fmt.Errorf("write %s: %w", f.path, err)
		}
		if !moved {
			from = f.path
		}
		written = append(written, f.path)
		exec := f.mode&0o111 != 0
		ch := sqlstore.Change{Level: level, Kind: kind, Name: name, Exec: exec, Body: f.content, Reason: c.reason, Session: session, Sessions: c.sessions[f.path]}
		if doc, ok := w.docAt(from); ok {
			heads := w.docs[doc]
			if len(c.moves) > 0 && !moved && w.inConflict(doc) {
				return nil, inputErrf("move would rewrite %s, whose document %s is in conflict, so move wrote nothing: end that conflict first", f.path, doc)
			}
			if len(heads) == 1 && !moved {
				one := heads[0]
				same := one.Level == level && one.Kind == kind && one.Name == name && one.Exec == exec && one.Body == sqlstore.StoredHash(kind, f.content)
				if !same && kind == "topic" && one.Exec == exec {
					tree, err := w.read(f.path)
					if err != nil {
						return nil, err
					}
					same = string(tree) == string(f.content)
				}
				if same {
					left = append(left, leftOut{one, c.sessions[f.path]})
					continue
				}
			}
			for _, p := range heads {
				ch.Parents = append(ch.Parents, p.ID)
			}
		}
		changes = append(changes, ch)
	}
	var gone []string // the paths that hold no live document after the change
	for _, p := range append(slices.Clone(c.forgets), slices.Collect(maps.Keys(c.moves))...) {
		if doc, ok := w.docAt(p); ok && len(w.removed([]string{p}, doc)) > 0 {
			gone = append(gone, p)
		}
	}
	forgets := slices.Clone(c.forgets)
	emptied, err := emptiedTopics(w, gone, written)
	if err != nil {
		return nil, err
	}
	for _, idx := range emptied {
		if !slices.Contains(forgets, idx) {
			forgets = append(forgets, idx)
		}
	}
	for _, p := range forgets {
		doc, ok := w.docAt(p)
		if !ok {
			return nil, noDocument(p)
		}
		level, kind, name, err := sqlstore.ParsePath(p)
		if err != nil {
			return nil, fmt.Errorf("forget %s: %w", p, err)
		}
		ch := sqlstore.Change{Level: level, Kind: kind, Name: name, Forgotten: true, Reason: c.reason, Session: session}
		for _, v := range w.docs[doc] {
			ch.Parents = append(ch.Parents, v.ID)
		}
		changes = append(changes, ch)
	}
	if len(changes) == 0 {
		for _, l := range left {
			have, err := s.Sessions(l.head.Doc)
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(l.sessions, func(x string) bool { return !slices.Contains(have, x) }) {
				if err := s.AddSessions(l.head.Doc, l.sessions); err != nil {
					return nil, err
				}
			}
		}
		return nil, errNoChange
	}
	for _, l := range left {
		if len(l.sessions) == 0 {
			continue
		}
		// The same version again stores nothing, and adds the sessions in the transaction of the change.
		h := l.head
		b, err := s.Body(h.Body)
		if err != nil {
			return nil, err
		}
		changes = append(changes, sqlstore.Change{Doc: h.Doc, Parents: h.Parents, Level: h.Level, Kind: h.Kind, Name: h.Name, Exec: h.Exec,
			Body: b, Sessions: l.sessions})
	}
	return s.WriteAll(changes)
}

// emptiedTopics returns the topic indexes of the folders that the removal of the paths gone empties, deepest first, as
// wouldPrune names them. A folder that holds a path of written is not emptied.
func emptiedTopics(w *workTree, gone, written []string) ([]string, error) {
	if len(gone) == 0 {
		return nil, nil
	}
	t, err := store.OpenTree(w.dir)
	if err != nil {
		return nil, err
	}
	emptied, err := wouldPrune(t, gone, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range emptied {
		idx := path.Join(d, "README.md")
		if !store.IsTopicIndex(idx) || slices.ContainsFunc(written, func(p string) bool { return strings.HasPrefix(p, d+"/") }) {
			continue
		}
		if h, ok := w.files[idx]; ok && h.Kind == "topic" {
			out = append(out, idx)
		}
	}
	return out, nil
}

// refuseConflicts returns the error of a write command in a store with conflicts, with the list of the
// conflicts, unless the store holds none. A command that ends one of the conflicts goes on: ends reports that,
// and is nil for a command that ends no conflict.
func refuseConflicts(s *sqlstore.Store, command string, ends func(sqlstore.Conflict) bool) error {
	cs, err := s.Conflicts()
	if err != nil {
		return err
	}
	if len(cs) == 0 || (ends != nil && slices.ContainsFunc(cs, ends)) {
		return nil
	}
	return conflictsError(cs, command)
}
