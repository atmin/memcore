package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// exportFile is one file of an export: its path in the tree, its bytes and its executable flag.
type exportFile struct {
	path string
	data []byte
	exec bool
}

// runSQLExport writes the documents of the SQLite store that are not forgotten as a tree, and prints the count
// of files. It refuses a folder that holds anything, and a store with a conflict. It writes no level index.
func runSQLExport(env Env, args []string) error {
	root, err := treeArg(env, "export", args)
	if err != nil {
		return err
	}
	if err := checkEmpty(root); err != nil {
		return err
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	s, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	files, err := exportFiles(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create the folder: %w", err)
	}
	for _, f := range files {
		if err := writeExported(root, f); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(env.Out, "exported files: %d\n", len(files))
	return err
}

// checkEmpty refuses a folder that holds a file or a folder. A folder that does not exist is empty.
func checkEmpty(root string) error {
	entries, err := os.ReadDir(root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("read the folder: %w", err)
	case len(entries) > 0:
		return fmt.Errorf("%s holds %s: export writes only into an empty folder", root, entries[0].Name())
	}
	return nil
}

// exportFiles returns the file of each document of the store that is not forgotten. It refuses a store with
// a conflict, with the list of the conflicts, and a row that has no path in a tree.
func exportFiles(s *sqlstore.Store) ([]exportFile, error) {
	cs, err := s.Conflicts()
	if err != nil {
		return nil, err
	}
	if len(cs) > 0 {
		var lines []string
		for _, c := range cs {
			lines = append(lines, "- "+(&sqlstore.ConflictError{Conflict: c}).Error())
		}
		return nil, fmt.Errorf("the store has %d conflicts, so export writes nothing:\n%s", len(cs), strings.Join(lines, "\n"))
	}
	heads, err := s.Heads()
	if err != nil {
		return nil, err
	}
	var files []exportFile
	for _, h := range heads {
		if h.Forgotten {
			continue
		}
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			return nil, fmt.Errorf("export the version %s: %w", h.ID, err)
		}
		b, err := s.Render(h)
		if err != nil {
			return nil, err
		}
		sessions, err := s.Sessions(h.Doc)
		if err != nil {
			return nil, err
		}
		files = append(files, exportFile{path: p, data: withSessions(h.Kind, b, sessions), exec: h.Exec})
	}
	return files, nil
}

// withSessions puts the session list of a memory, a plan or a note last into its frontmatter. A document with
// no session gets no key sessions.
func withSessions(kind string, body []byte, sessions []string) []byte {
	if len(sessions) == 0 || !slices.Contains([]string{"memory", "plan", "note"}, kind) || !store.HasFrontmatter(string(body)) {
		return body
	}
	lines := strings.SplitAfter(string(body), "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \r\n") != "---" {
			continue
		}
		fm := store.Frontmatter{Keys: []string{"sessions"}, Lists: map[string][]string{"sessions": sessions}}
		list := strings.TrimSuffix(strings.TrimPrefix(string(fm.Bytes()), "---\n"), "---\n")
		if strings.HasSuffix(lines[0], "\r\n") {
			list = strings.ReplaceAll(list, "\n", "\r\n")
		}
		return []byte(strings.Join(lines[:i], "") + list + strings.Join(lines[i:], ""))
	}
	return body
}

// writeExported writes one file of an export under root, with the mode 0755 when it is executable, and 0644
// otherwise. It never writes over a file.
func writeExported(root string, f exportFile) error {
	p := filepath.Join(root, filepath.FromSlash(f.path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("create the folder of %s: %w", f.path, err)
	}
	mode := os.FileMode(0o644)
	if f.exec {
		mode = 0o755
	}
	w, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("write %s: %w", f.path, err)
	}
	if _, err := w.Write(f.data); err != nil {
		w.Close()
		return fmt.Errorf("write %s: %w", f.path, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("write %s: %w", f.path, err)
	}
	if err := os.Chmod(p, mode); err != nil {
		return fmt.Errorf("set the mode of %s: %w", f.path, err)
	}
	return nil
}
