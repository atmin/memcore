package sqlstore

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/store"
)

// ErrLevelIndex means that a path is the index of a level. memcore generates it, so it is no document.
var ErrLevelIndex = errors.New("the index of a level is no document")

// kindFolders maps each folder of a kind in a level to its kind.
var kindFolders = map[string]string{
	"memories": "memory",
	"plans":    "plan",
	"notes":    "note",
	"skills":   "skill",
	"bin":      "script",
}

// kindFiles maps each file of a kind in a level to its kind, which takes no name.
var kindFiles = map[string]string{
	"conventions.md": "conventions",
	"glossary.md":    "glossary",
}

// indexFile is the name of the index of a level or a topic folder.
const indexFile = "README.md"

// ParsePath returns the level, the kind and the name of the document at path p in a tree, by the layout of
// docs/layout.md:
//   - <level>/memories/<name>.md, plans/ and notes/: a memory, a plan and a note, whose name is the path below
//     the folder of the kind without .md;
//   - README.md inside a topic folder of memories/ or notes/: a topic, whose name is the folder of the kind and
//     the topic, such as memories/payments;
//   - <level>/skills/<skill>/<file>: a skill, whose name is the path below skills/;
//   - <level>/bin/<file>: a script, whose name is the file name;
//   - <level>/conventions.md and <level>/glossary.md: the conventions and the glossary, with an empty name.
//
// It returns ErrLevelIndex for the index of a level, and an error for every other path.
func ParsePath(p string) (level, kind, name string, err error) {
	if p == "" || path.Clean(p) != p || strings.HasPrefix(p, "/") || slices.Contains(strings.Split(p, "/"), "..") {
		return "", "", "", fmt.Errorf("the path %q is not a clean path in a tree", p)
	}
	parts := strings.Split(p, "/")
	for i, part := range parts[:len(parts)-1] {
		kind, ok := kindFolders[part]
		if !ok {
			continue
		}
		level, ok := store.LevelOf(strings.Join(parts[:i], "/"))
		if !ok {
			break
		}
		kind, name, err := nameIn(kind, part, parts[i+1:])
		if err != nil {
			return "", "", "", fmt.Errorf("the path %s: %w", p, err)
		}
		return level, kind, name, nil
	}
	file := parts[len(parts)-1]
	if level, ok := store.LevelOf(strings.Join(parts[:len(parts)-1], "/")); ok {
		if kind, ok := kindFiles[file]; ok {
			return level, kind, "", nil
		}
		if file == indexFile {
			return "", "", "", fmt.Errorf("the path %s: %w", p, ErrLevelIndex)
		}
	}
	return "", "", "", fmt.Errorf("the path %s fits no rule of a document", p)
}

// nameIn returns the kind and the name of a document in the folder of a kind, from the parts of its path
// below that folder. The index of a topic folder of memories/ or notes/ is a topic.
func nameIn(kind, folder string, rest []string) (string, string, error) {
	file := rest[len(rest)-1]
	switch kind {
	case "memory", "plan", "note":
		if file == indexFile && kind != "plan" {
			if len(rest) < 2 {
				return "", "", fmt.Errorf("a %s directly in %s/ is no index of a topic folder", indexFile, folder)
			}
			return "topic", folder + "/" + strings.Join(rest[:len(rest)-1], "/"), nil
		}
		base, ok := strings.CutSuffix(file, ".md")
		if !ok {
			return "", "", fmt.Errorf("a %s is a .md file", kind)
		}
		if base == "" {
			return "", "", fmt.Errorf("a %s needs a name", kind)
		}
		return kind, strings.Join(append(slices.Clone(rest[:len(rest)-1]), base), "/"), nil
	case "skill":
		if len(rest) < 2 {
			return "", "", fmt.Errorf("a file of a skill sits in the folder of its skill, as skills/<skill>/%s", file)
		}
	case "script":
		if len(rest) != 1 {
			return "", "", fmt.Errorf("a script sits directly in bin/")
		}
	}
	return kind, strings.Join(rest, "/"), nil
}

// PathOf returns the path in a tree of the document with level, kind and name. It is the inverse of ParsePath,
// and it refuses a row that ParsePath cannot give back, such as an empty name or a name of the conventions.
func PathOf(level, kind, name string) (string, error) {
	folder := store.Folder(level)
	if back, ok := store.LevelOf(folder); !ok || back != level {
		return "", fmt.Errorf("the level %q has no folder in a tree", level)
	}
	var rel string
	switch kind {
	case "memory", "plan", "note":
		rel = folderOf(kind) + "/" + name + ".md"
	case "skill", "script":
		rel = folderOf(kind) + "/" + name
	case "topic":
		rel = name + "/" + indexFile
	case "conventions", "glossary":
		if name != "" {
			return "", fmt.Errorf("the %s has no name, not %q", kind, name)
		}
		rel = kind + ".md"
	default:
		return "", fmt.Errorf("the kind %q is not one of %s", kind, strings.Join(Kinds, ", "))
	}
	p := rel
	if folder != "" {
		p = folder + "/" + rel
	}
	l, k, n, err := ParsePath(p)
	if err != nil || l != level || k != kind || n != name {
		return "", fmt.Errorf("the %s %q in the level %q has no path that maps back to it", kind, name, level)
	}
	return p, nil
}

// folderOf returns the folder of a kind that has one.
func folderOf(kind string) string {
	for folder, k := range kindFolders {
		if k == kind {
			return folder
		}
	}
	return ""
}
