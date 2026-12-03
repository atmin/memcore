package commands

import (
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// runSQLMove renames a memory, a note or a plan of the SQLite store, or moves it to a topic folder or another
// level, and rewrites every link to it, in one transaction, as runMove does. The moved document keeps its id.
// move doc:<id> ends a conflict of paths, and a conflict of heads whose heads lie at different paths. It runs no
// git.
func runSQLMove(env Env, args []string) error {
	flags := flag.NewFlagSet("move", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	reason := flags.String("reason", "", "why the document moves")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return usageErr(err.Error())
	}
	if len(pos) != 2 || strings.TrimSpace(*reason) == "" {
		return usageErr("usage: memcore move <path or name> <new name or path> --reason <text>")
	}
	env.event().Reason = *reason
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	doc, err := docIDArg(s, pos[0], "move")
	if err != nil {
		return err
	}
	w, err := openWorkTree(s, doc)
	if err != nil {
		return err
	}
	defer w.close()
	repo := w.dir
	t, err := store.OpenTree(repo)
	if err != nil {
		return err
	}
	var from string
	var ends func(sqlstore.Conflict) bool
	if doc != "" {
		if from, err = w.heldPath(doc, "move"); err != nil {
			return err
		}
		ends = func(c sqlstore.Conflict) bool {
			switch c.Type {
			case sqlstore.ConflictOfPaths:
				return slices.ContainsFunc(c.Heads, func(h sqlstore.Version) bool { return h.Doc == doc })
			case sqlstore.ConflictOfHeads:
				_, err := w.livePath(doc, "move")
				return c.Doc == doc && err != nil
			}
			return false
		}
	} else {
		if from, err = resolve(t, pos[0]); err != nil {
			return err
		}
		if doc, err = w.pathDoc(from, "move"); err != nil {
			return err
		}
		if _, err := w.livePath(doc, "move"); err != nil {
			return err
		}
	}
	env.event().Paths = []string{from}
	if err := refuseConflicts(s, "move", ends); err != nil {
		return err
	}
	kind := store.Kind(from)
	if !slices.Contains([]string{"memories", "notes", "plans"}, kind) || !strings.HasSuffix(from, ".md") || path.Base(from) == "README.md" {
		return inputErrf("%s is no memory, note or plan: move moves a memory, a note or a plan", from)
	}
	memory := store.IsMemory(from)
	oldName := strings.TrimSuffix(path.Base(from), ".md")

	to, err := moveTarget(repo, from, pos[1])
	if err != nil {
		return err
	}
	newName := strings.TrimSuffix(path.Base(to), ".md")
	if to == from {
		return inputErrf("%s and %s are the same path: move needs a new name or a new folder", from, to)
	}
	env.event().Paths = []string{from, to}
	if newName != oldName {
		if !docNameRE.MatchString(newName) {
			return inputErrf("the name %s is not lower case with hyphens", newName)
		}
		if memory {
			taken, err := findMemory(t, newName)
			if err != nil {
				return err
			}
			if taken != "" {
				return inputErrf("the name %s is taken by %s: choose another name", newName, taken)
			}
		}
	}
	if err := noSymlink(repo, to); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(to))); err == nil ||
		slices.ContainsFunc(w.live[to], func(d string) bool { return d != doc }) {
		return inputErrf("a file exists at %s: choose another name", to)
	}

	// The other paths of the live heads of the document empty too, as it moves to one path. The tree holds no
	// file there, so the move writes one for each, and the checks see the links to it.
	others, err := w.otherPaths(s, doc, from, to)
	if err != nil {
		return err
	}
	before, err := guards.Faults(repo, nil)
	if err != nil {
		return err
	}
	relinked, err := guards.Relink(repo, from, to, oldName, newName, memory)
	if err != nil {
		return err
	}
	// Another document keeps from, in a conflict of paths. So a link to from still names a document, and stays.
	leaves := len(w.removed([]string{from}, doc)) > 0
	if !leaves {
		relinked = map[string][]byte{from: relinked[from]}
		if relinked[from] == nil {
			delete(relinked, from)
		}
	}
	for _, p := range others {
		// Each relink reads the tree, so the tree takes the rewrites of the one before it.
		if err := w.writeFiles(relinked); err != nil {
			return err
		}
		more, err := guards.Relink(repo, p, to, strings.TrimSuffix(path.Base(p), ".md"), newName, memory)
		if err != nil {
			return err
		}
		delete(more, p)
		maps.Copy(relinked, more)
	}
	content, ok := relinked[from]
	if !ok {
		if content, err = os.ReadFile(filepath.Join(repo, filepath.FromSlash(from))); err != nil {
			return fmt.Errorf("read %s: %w", from, err)
		}
	}
	delete(relinked, from)
	content, err = renamed(content, newName)
	if err != nil {
		return err
	}
	writes := map[string][]byte{to: content}
	for p, c := range relinked {
		writes[p] = c
	}

	// The removal of from and of the other paths can empty folders: a topic folder, a kind folder or a level.
	// They count as removed, unless they hold the target.
	var vacated []string
	if leaves {
		vacated = append(vacated, from)
	}
	vacated = append(vacated, others...)
	var removed []string
	if len(vacated) > 0 {
		emptied, err := wouldPrune(t, vacated, nil)
		if err != nil {
			return err
		}
		removed = vacated
		for _, d := range emptied {
			if !strings.HasPrefix(to, d+"/") {
				removed = append(removed, d)
			}
		}
	}
	after, err := guards.FaultsWith(repo, writes, removed)
	if err != nil {
		return err
	}
	// A fault keeps its identity across the move: its document, its line, and for a dead link the path that
	// the link resolves to. So a dead link that the move only rewrites counts as the same fault.
	had := map[string]bool{}
	for _, f := range before {
		had[faultKey(f, from, to)] = true
	}
	var added []guards.Finding
	for _, f := range after {
		if !had[faultKey(f, from, to)] {
			added = append(added, f)
		}
	}
	if len(added) > 0 {
		for _, f := range added {
			fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
		}
		return inputErrf("%d faults, so move moved nothing", len(added))
	}

	c := storeChange{moves: map[string]string{from: to}, reason: *reason}
	for _, p := range slices.Sorted(maps.Keys(writes)) {
		info, err := os.Stat(filepath.Join(repo, filepath.FromSlash(p)))
		mode := os.FileMode(0o644)
		if err == nil {
			mode = info.Mode().Perm()
		}
		c.writes = append(c.writes, file{path: p, content: writes[p], mode: mode})
	}
	made, err := applyStore(s, w, c)
	if err != nil {
		return err
	}
	env.event().Made = versionIDs(made)
	fmt.Fprintf(env.Out, "Moved %s to %s.\n", from, to)
	return nil
}

// heldPath returns the path where the tree holds the file of the document doc. It refuses a forgotten
// document.
func (w *workTree) heldPath(doc, command string) (string, error) {
	for p, h := range w.files {
		if h.Doc == doc {
			return p, nil
		}
	}
	return "", inputErrf("the document %s is forgotten, so %s wrote nothing", doc, command)
}

// otherPaths returns the paths of the live heads of the document doc other than from and to, which no other
// document keeps. It writes the file of a head at each into the tree.
func (w *workTree) otherPaths(s *sqlstore.Store, doc, from, to string) ([]string, error) {
	heads := map[string]sqlstore.Version{}
	for _, h := range w.docs[doc] {
		if h.Forgotten {
			continue
		}
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			return nil, fmt.Errorf("place the version %s in a tree: %w", h.ID, err)
		}
		if _, held := w.files[p]; p == from || p == to || held || len(w.removed([]string{p}, doc)) == 0 {
			continue
		}
		if c, ok := heads[p]; !ok || h.ID < c.ID {
			heads[p] = h
		}
	}
	others := slices.Sorted(maps.Keys(heads))
	for _, p := range others {
		files, err := headFiles(s, []sqlstore.Version{heads[p]})
		if err != nil {
			return nil, err
		}
		if err := writeExported(w.dir, files[0]); err != nil {
			return nil, fmt.Errorf("write the temporary tree: %w", err)
		}
	}
	return others, nil
}

// writeFiles replaces files of the tree with the given bytes, and keeps their modes.
func (w *workTree) writeFiles(files map[string][]byte) error {
	for p, b := range files {
		full := filepath.Join(w.dir, filepath.FromSlash(p))
		info, err := os.Stat(full)
		if err != nil {
			return fmt.Errorf("write the temporary tree: %w", err)
		}
		if err := os.WriteFile(full, b, info.Mode().Perm()); err != nil {
			return fmt.Errorf("write the temporary tree: %w", err)
		}
	}
	return nil
}
