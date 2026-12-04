package commands

import (
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/atmin/memcore/internal/store"
)

// topicEmpty reports whether a topic folder holds no file but its own index. An ignored file does not count.
func topicEmpty(t store.Tree, folder string) (bool, error) {
	dir := filepath.Join(t.Root(), filepath.FromSlash(folder))
	empty := true
	err := t.WalkDir(folder, func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && f != filepath.Join(dir, "README.md") {
			empty = false
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("check whether %s is empty: %w", folder, err)
	}
	return empty, nil
}
