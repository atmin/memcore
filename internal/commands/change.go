package commands

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/store"
)

// file is one file that a change writes: its path in the repo, its content and its mode.
type file struct {
	path    string
	content []byte
	mode    fs.FileMode
}

// change is one write of the memory repo: the files to write or remove, and the message of its commit.
type change struct {
	writes  []file
	removes []string // files, relative to the repo
	prune   []string // folders that the removal empties, which go with every empty folder inside them
	message string   // the subject, then a blank line and the body
}

// docLevel returns the level of a document by its path in the repo. The level is the folders before its
// kind folder. For a conventions file, a glossary or an index, the level is the folders before the file.
func docLevel(p string) (string, bool) {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		last := i == len(parts)-1
		kind := !last && slices.Contains([]string{"memories", "skills", "bin", "plans", "notes"}, part)
		if kind || (last && slices.Contains([]string{"conventions.md", "glossary.md", "README.md"}, part)) {
			return store.LevelOf(strings.Join(parts[:i], "/"))
		}
	}
	return "", false
}

// errNoChange means that a change would leave every file as it is, so apply made no commit.
var errNoChange = errors.New("the change leaves every file as it is")

// docKind returns the kind folder of a document by its path: memories, skills, bin, plans or notes.
// It returns "" for a conventions file, a glossary or an index. A file inside a skill is of kind skills.
func docKind(p string) string {
	parts := strings.Split(p, "/")
	for _, part := range parts[:len(parts)-1] {
		if slices.Contains([]string{"memories", "skills", "bin", "plans", "notes"}, part) {
			return part
		}
	}
	return ""
}
