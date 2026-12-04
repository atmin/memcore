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
	"strconv"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// faultKey names a fault apart from where the move puts its document. A fault of the moved document counts
// at from. A dead link counts by the path that it resolves to, from the folder of its document.
func faultKey(f guards.Finding, from, to string) string {
	doc := f.Path
	if doc == to {
		doc = from
	}
	msg := f.Message
	if target, ok := strings.CutPrefix(msg, "dead link to "); ok {
		if t, err := strconv.Unquote(target); err == nil {
			if i := strings.IndexAny(t, "#?"); i >= 0 {
				t = t[:i]
			}
			if !strings.HasPrefix(t, "/") {
				t = path.Join(path.Dir(f.Path), t)
			}
			msg = "dead link to " + path.Clean(strings.TrimPrefix(t, "/"))
		}
	}
	return fmt.Sprintf("%s:%d: %s", doc, f.Line, msg)
}

// moveTarget returns the new path of a document from the second argument of move. An argument without a /
// is a new name in the same folder. A path that ends in / names a folder, and keeps the name. A path that ends
// in .md names the new path. The folder is the kind folder of from at any level, or a topic folder in it.
func moveTarget(repo, from, arg string) (string, error) {
	if !strings.Contains(arg, "/") {
		return path.Join(path.Dir(from), strings.TrimSuffix(arg, ".md")+".md"), nil
	}
	var to string
	switch {
	case strings.HasSuffix(arg, "/"):
		to = path.Join(path.Clean(arg), path.Base(from))
	case strings.HasSuffix(arg, ".md"):
		to = path.Clean(arg)
	default:
		return "", inputErrf("%s ends in neither / nor .md: a folder ends in /, and a new path in .md", arg)
	}
	if path.IsAbs(to) || to == ".." || strings.HasPrefix(to, "../") {
		return "", inputErrf("%s is not a path in the store", arg)
	}
	toLevel, ok := docLevel(to)
	if !ok {
		return "", inputErrf("%s is at no level: name a kind folder, as dev/memories/", arg)
	}
	kind := docKind(from)
	if docKind(to) != kind {
		return "", inputErrf("%s is not in the %s folder of %s: move keeps the kind of a document", arg, kind, title(toLevel))
	}
	dir := path.Dir(to)
	if top := path.Join(store.Folder(toLevel), kind); dir != top {
		if kind == "plans" {
			return "", inputErrf("%s is a folder inside plans: a plan has no topic folder", dir)
		}
		if err := needTopic(repo, toLevel, kind, strings.TrimPrefix(dir, top+"/")); err != nil {
			return "", err
		}
	}
	return to, nil
}

// renamed sets the name in the frontmatter of a document. It replaces only the name line, so every other line
// keeps its place. A document without a name keeps its frontmatter.
func renamed(content []byte, name string) ([]byte, error) {
	text := string(content)
	if !store.HasFrontmatter(text) {
		return content, nil
	}
	if _, _, err := store.ParseFrontmatter(strings.NewReader(text)); err != nil {
		return nil, fmt.Errorf("read the frontmatter: %w", err)
	}
	lines := strings.SplitAfter(text, "\n")
	for i := 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r\n")
		if line == "---" {
			break
		}
		if strings.HasPrefix(line, "name:") {
			lines[i] = "name: " + name + lines[i][len(line):]
			return []byte(strings.Join(lines, "")), nil
		}
	}
	return content, nil
}

// runMove renames a memory, a note or a plan of the SQLite store, or moves it to a topic folder or another
// level, and rewrites every link to it, in one transaction. The moved document keeps its id.
// move doc:<id> ends a conflict of paths, and a conflict of heads whose heads lie at different paths. It runs no
// git.
func runMove(env Env, args []string) error {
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
