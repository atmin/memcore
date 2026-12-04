package commands

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/readers"
	"github.com/atmin/memcore/internal/store"
)

// importAutoMemory imports the auto-memory of Claude Code into the memory repo, one commit per project, by the
// rules of docs/install.md. It returns whether the import is complete. The import is complete when each source
// file is imported as it is now, or the person accepted it.
func importAutoMemory(env Env, repo, claude string) (bool, error) {
	h, err := home()
	if err != nil {
		return false, err
	}
	rec, err := readImportRecord(repo)
	if err != nil {
		return false, err
	}
	unlock, err := lockWrite(repo)
	if err != nil {
		return false, err
	}
	err = settlePending(repo, &rec)
	unlock()
	if err != nil {
		return false, err
	}
	projects := filepath.Join(claude, "projects")
	folders, err := os.ReadDir(projects)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("read the projects of Claude Code: %w", err)
	}
	for _, f := range folders {
		if f.IsDir() {
			if err := importProject(env, repo, h, &rec, projects, f.Name()); err != nil {
				return false, err
			}
		}
	}
	blockers, err := importBlockers(rec, claude)
	if err != nil {
		return false, err
	}
	for _, b := range blockers {
		if b.changed {
			fmt.Fprintf(env.Out, "%s: %s.\n", tilde(b.file), b.reason)
		}
	}
	return len(blockers) == 0, nil
}

// importProject imports the auto-memory of one project folder in one commit.
func importProject(env Env, repo, h string, rec *importRecord, projects, folder string) error {
	dir := filepath.Join(projects, folder, "memory")
	todo, err := importTodo(dir, *rec)
	if err != nil || len(todo) == 0 {
		return err
	}
	p := newProjectImport(env, folder)
	finish := func() error {
		p.record(rec)
		return writeImportRecord(repo, *rec)
	}

	where, reason := projectLevel(folder, h)
	if reason != "" {
		for _, c := range todo {
			p.leave(c, reason)
		}
		return finish()
	}
	projectDir, level := where[0], where[1]

	unlock, err := lockWrite(repo)
	if err != nil {
		return err
	}
	defer unlock()
	set, files, err := p.plan(repo, dir, level, *rec, todo)
	if err != nil {
		return err
	}
	if len(set) == 0 {
		return finish()
	}

	// The record of the project comes before its commit. So a rerun after a crash finds the commit by its token.
	token, err := newToken()
	if err != nil {
		return err
	}
	planned := p.planned(set, files, level)
	var writes []file
	for _, c := range set {
		path := memoryPath(level, c.name)
		writes = append(writes, file{path: path, content: files[path], mode: 0o644})
	}
	if rec.Pending == nil {
		rec.Pending = map[string]pendingProject{}
	}
	rec.Pending[folder] = pendingProject{Token: token, Files: planned}
	if err := writeImportRecord(repo, *rec); err != nil {
		return err
	}
	msg := "init: import the auto-memory of " + tilde(projectDir)
	if len(p.notes) > 0 {
		msg += "\n\n" + guards.Redact(strings.Join(p.notes, "\n")) // a note may quote a name or a link
	}
	msg += "\n\nImport: " + token
	made, err := apply(repo, change{writes: writes, message: msg})
	if err != nil {
		delete(rec.Pending, folder)
		writeImportRecord(repo, *rec)
		return err
	}
	env.event().Made = append(env.event().Made, made)
	delete(rec.Pending, folder)
	p.outcome = planned
	fmt.Fprintf(env.Out, "Imported %s from %s.\n", count(len(set), "memory"), tilde(projectDir))
	return finish()
}

// projectLevel finds the directory of a project folder and its level, or the reason that the folder stays out.
func projectLevel(folder, h string) ([2]string, string) {
	dirs, err := readers.ProjectDirs(folder, string(filepath.Separator))
	switch {
	case err != nil:
		return [2]string{}, "its directory cannot be found: " + err.Error()
	case len(dirs) == 0:
		return [2]string{}, "the folder " + folder + " names no directory"
	case len(dirs) > 1:
		for i := range dirs {
			dirs[i] = tilde(dirs[i])
		}
		return [2]string{}, fmt.Sprintf("the folder %s names %d directories: %s", folder, len(dirs), strings.Join(dirs, ", "))
	}
	level, err := store.Level(dirs[0], h)
	if errors.Is(err, store.ErrOutsideHome) {
		return [2]string{}, "the directory " + dirs[0] + " is outside home"
	}
	if err != nil {
		return [2]string{}, "its level cannot be found: " + err.Error()
	}
	return [2]string{dirs[0], level}, ""
}

// settlePending marks a pending project done when its commit is in the history of HEAD. Otherwise the import
// stopped before its commit. Then settlePending puts back each file that it planned, and the indexes on their
// paths.
// The caller holds the write lock.
func settlePending(repo string, rec *importRecord) error {
	for folder, p := range rec.Pending {
		out, err := store.Git(repo, "log", "--format=%H", "-F", "--grep=Import: "+p.Token, "HEAD")
		if err != nil {
			return fmt.Errorf("look for the import of %s: %w", folder, err)
		}
		if strings.TrimSpace(out) != "" {
			for f, o := range p.Files {
				rec.Files[f] = o
			}
			delete(rec.Pending, folder)
			continue
		}
		for _, o := range p.Files {
			if o.Path == "" {
				continue
			}
			restore(repo, o.Path)
			if level, ok := docLevel(o.Path); ok {
				for _, l := range store.Path(level) {
					restore(repo, path.Join(store.Folder(l), "README.md"))
				}
			}
			for d := path.Dir(o.Path); d != "." && d != "/"; d = path.Dir(d) {
				if os.Remove(filepath.Join(repo, filepath.FromSlash(d))) != nil {
					break // the folder holds more, or is gone
				}
			}
		}
		delete(rec.Pending, folder)
	}
	return writeImportRecord(repo, *rec)
}

// newToken returns a random token that names one import commit.
func newToken() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make the token of an import: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// readImportRecord reads .git/memcore/import.json, or returns an empty record when it does not exist.
func readImportRecord(repo string) (importRecord, error) {
	return readImportRecordFile(filepath.Join(store.StateDir(repo), "import.json"))
}

// writeImportRecord writes .git/memcore/import.json through a temporary file.
func writeImportRecord(repo string, rec importRecord) error {
	return writeImportRecordFile(filepath.Join(store.StateDir(repo), "import.json"), rec)
}

// acceptExclusions is acceptExclusionsIn for the record of the memory repo, under its write lock.
func acceptExclusions(env Env, repo string) (bool, error) {
	unlock, err := lockWrite(repo)
	if err != nil {
		return false, err
	}
	defer unlock()
	return acceptExclusionsIn(env, filepath.Join(store.StateDir(repo), "import.json"), "the memory repo")
}
