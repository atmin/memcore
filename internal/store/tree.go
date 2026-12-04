package store

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// Tree reads a folder of documents: the work tree of a command, or a tree that import reads. Every walk of a
// tree reads through a Tree.
type Tree struct {
	root string
}

// OpenTree returns the reader of the folder at root. It reads nothing yet, and ignores no path.
func OpenTree(root string) (Tree, error) {
	return Tree{root: root}, nil
}

// Root returns the folder of the tree.
func (t Tree) Root() string {
	return t.root
}

// Exists reports whether the path rel exists. rel is relative to the root, with slashes.
func (t Tree) Exists(rel string) bool {
	_, err := os.Stat(t.abs(rel))
	return err == nil
}

// ReadDir lists the folder rel as os.ReadDir does.
func (t Tree) ReadDir(rel string) ([]fs.DirEntry, error) {
	return os.ReadDir(t.abs(rel))
}

// WalkDir walks the folder rel as filepath.WalkDir does, and fn gets the same absolute paths.
func (t Tree) WalkDir(rel string, fn fs.WalkDirFunc) error {
	return filepath.WalkDir(t.abs(rel), fn)
}

// abs returns the absolute path of rel.
func (t Tree) abs(rel string) string {
	return filepath.Join(t.root, filepath.FromSlash(clean(rel)))
}

// clean returns rel in its clean form, with "" for the root.
func clean(rel string) string {
	rel = path.Clean(filepath.ToSlash(rel))
	if rel == "." || rel == "/" {
		return ""
	}
	return rel
}
