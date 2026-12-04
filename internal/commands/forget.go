package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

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
