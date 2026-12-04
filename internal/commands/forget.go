package commands

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// forgetTarget returns what forget removes, and the files of the target. The target is one of these:
//   - a document, named by its path or, for a memory, by its name
//   - the folder of a skill, named by the folder or its SKILL.md
//
// The files of a skill are those that git does not ignore.
func forgetTarget(t store.Tree, arg string) (string, []string, error) {
	repo := t.Root()
	if !strings.Contains(arg, "/") {
		found, err := findMemory(t, arg)
		if err != nil {
			return "", nil, err
		}
		if found != "" {
			return found, []string{found}, nil
		}
	}
	p, err := cleanPath(arg)
	if err != nil {
		return "", nil, err
	}
	if err := noSymlink(repo, p); err != nil {
		return "", nil, err
	}
	info, err := os.Stat(filepath.Join(repo, filepath.FromSlash(p)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, inputErrf("no document at %s: memcore orient lists the documents", arg)
	}
	if err != nil {
		return "", nil, fmt.Errorf("read %s: %w", p, err)
	}
	if err := exactCase(repo, p); err != nil {
		return "", nil, err
	}
	dir := ""
	switch {
	case info.IsDir() && path.Base(path.Dir(p)) == "skills":
		dir = p
	case info.IsDir():
		return "", nil, inputErrf("%s is a folder: forget removes a document, or the folder of a skill", p)
	case path.Base(p) == "SKILL.md" && path.Base(path.Dir(path.Dir(p))) == "skills":
		dir = path.Dir(p)
	default:
		return p, []string{p}, nil
	}
	var files []string
	err = t.WalkDir(dir, func(f string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && f == filepath.Join(repo, filepath.FromSlash(dir)) {
			return fs.SkipAll // a folder of only ignored files, which git ignores as a whole
		}
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s holds a symlink, which memcore refuses", dir)
		}
		if !d.IsDir() {
			rel, err := filepath.Rel(repo, f)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return "", nil, fmt.Errorf("list the skill %s: %w", dir, err)
	}
	return dir, files, nil
}

// wouldPrune returns the folders that a removal of files leaves empty, deepest first, as apply removes them.
// These are the folders that hold only removed files and emptied folders, and the levels that keep only
// their index. An empty folder inside counts as gone only where apply removes it too. That is inside a
// level that empties, or inside a pruned folder, such as the folder of a skill. A link into such a folder
// breaks too.
// An ignored file does not count.
func wouldPrune(t store.Tree, files, prune []string) ([]string, error) {
	var dirs []string
	for _, f := range files {
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	slices.SortFunc(dirs, func(a, b string) int { return strings.Count(b, "/") - strings.Count(a, "/") })
	var emptied []string
	for _, d := range dirs {
		entries, err := t.ReadDir(d)
		if err != nil {
			return nil, fmt.Errorf("check whether %s empties: %w", d, err)
		}
		_, isLevel := store.LevelOf(d)
		isTopic := store.IsTopicIndex(path.Join(d, "README.md"))
		empty := true
		for _, e := range entries {
			p := path.Join(d, e.Name())
			switch {
			case slices.Contains(files, p), slices.Contains(emptied, p):
			case (isLevel || isTopic) && e.Name() == "README.md":
			case e.IsDir() && !holdsAny(t, p, files) && (isLevel || isTopic || inside(d, prune)):
			default:
				empty = false
			}
		}
		if empty {
			emptied = append(emptied, d)
		}
	}
	return emptied, nil
}

// holdsAny reports whether a folder holds a file anywhere inside it, apart from the files that go. An ignored
// file does not count.
func holdsAny(t store.Tree, dir string, gone []string) bool {
	found := false
	t.WalkDir(dir, func(f string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, err := filepath.Rel(t.Root(), f); err == nil && slices.Contains(gone, filepath.ToSlash(rel)) {
			return nil
		}
		found = true
		return fs.SkipAll
	})
	return found
}

// inside reports whether a folder is one of the roots, or inside one.
func inside(dir string, roots []string) bool {
	for _, r := range roots {
		if dir == r || strings.HasPrefix(dir, r+"/") {
			return true
		}
	}
	return false
}

// runForget forgets a document of the SQLite store, or each file of the folder of a skill, with the reason.
// doc:<id> forgets exactly that one document, also at a path in conflict of paths, and never the
// folder of a skill. It runs no git.
func runForget(env Env, args []string) error {
	flags := flag.NewFlagSet("forget", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	reason := flags.String("reason", "", "why the document goes")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return usageErr(err.Error())
	}
	if len(pos) != 1 || strings.TrimSpace(*reason) == "" {
		return usageErr("usage: memcore forget <path or name> --reason <text>")
	}
	env.event().Reason = *reason
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	doc, err := docIDArg(s, pos[0], "forget")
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
	var target string
	var files, docs []string
	var ends func(sqlstore.Conflict) bool
	if doc != "" {
		docs = []string{doc}
		if target, err = w.livePath(doc, "forget"); err != nil {
			return err
		}
		files = []string{target}
		ends = func(c sqlstore.Conflict) bool {
			return c.Type == sqlstore.ConflictOfPaths && slices.ContainsFunc(c.Heads, func(h sqlstore.Version) bool { return h.Doc == doc })
		}
	} else {
		if target, files, err = forgetTarget(t, pos[0]); err != nil {
			return err
		}
		for _, f := range files {
			d, err := w.pathDoc(f, "forget")
			if err != nil {
				return err
			}
			if _, err := w.livePath(d, "forget"); err != nil {
				return err
			}
			if !slices.Contains(docs, d) {
				docs = append(docs, d)
			}
		}
	}
	env.event().Paths, env.event().Docs = []string{target}, docs
	if err := refuseConflicts(s, "forget", ends); err != nil {
		return err
	}
	// A topic index that another document keeps, in a conflict of paths, stays, so its folder needs no check.
	if store.IsTopicIndex(target) && (doc == "" || len(w.removed([]string{target}, doc)) > 0) {
		empty, err := topicEmpty(t, path.Dir(target))
		if err != nil {
			return err
		}
		if !empty {
			return inputErrf("%s holds documents, so forget removed nothing: move or forget them first, and the folder goes with the last one", path.Dir(target))
		}
	}

	before, err := guards.Faults(repo, nil)
	if err != nil {
		return err
	}
	var prune []string
	if target != files[0] {
		prune = []string{target}
	}
	// A path that another document keeps, in a conflict of paths, stays.
	gone := files
	if doc != "" {
		gone = w.removed(files, doc)
	}
	var emptied []string
	if len(gone) > 0 {
		if emptied, err = wouldPrune(t, gone, prune); err != nil {
			return err
		}
	}
	removed := slices.Clone(emptied)
	if len(gone) > 0 {
		removed = append([]string{target}, emptied...)
	}
	after, err := guards.Faults(repo, removed)
	if err != nil {
		return err
	}
	var linked []string
	for _, f := range after {
		if !slices.Contains(before, f) {
			fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
			if !slices.Contains(linked, f.Path) {
				linked = append(linked, f.Path)
			}
		}
	}
	if len(linked) > 0 {
		return inputErrf("%s links to %s, so forget removed nothing: revise %s first", strings.Join(linked, ", "), target, series(linked))
	}

	made, err := applyStore(s, w, storeChange{forgets: files, reason: *reason})
	if err != nil {
		return err
	}
	env.event().Made = versionIDs(made)
	fmt.Fprintf(env.Out, "Forgot %s.\n", target)
	return nil
}
