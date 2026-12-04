package store

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The kinds of index lines.
const (
	KindMemories    = "memories"
	KindSkills      = "skills"
	KindScripts     = "scripts"
	KindConventions = "conventions"
	KindGlossary    = "glossary"
	KindPlans       = "plans"
	KindNotes       = "notes"
	KindLevels      = "levels"
	KindTopics      = "topics" // the topic folders inside a topic folder
)

// Kinds are the kinds of index lines, in the order of a generated index.
var Kinds = []string{KindMemories, KindSkills, KindScripts, KindConventions, KindGlossary, KindPlans, KindNotes, KindLevels}

// Reserved are the names at a level that belong to its documents, so no child level has them.
var Reserved = []string{"memories", "skills", "bin", "plans", "notes", "conventions.md", "glossary.md", "README.md"}

// escape is the prefix of a folder whose directory has a reserved name.
const escape = "+"

// collides reports whether a folder name belongs to the documents of a level or to git.
// It ignores case, because a file system that ignores case serves Bin/ from bin/.
func collides(name string) bool {
	if strings.EqualFold(name, ".git") {
		return true
	}
	for _, r := range Reserved {
		if strings.EqualFold(name, r) {
			return true
		}
	}
	return false
}

// Folder returns the folder of a level in the memory repo. A segment that collides
// with a reserved name, or starts with the escape, gets the escape in front.
func Folder(level string) string {
	if level == "" {
		return ""
	}
	parts := strings.Split(level, "/")
	for i, p := range parts {
		if collides(p) || strings.HasPrefix(p, escape) {
			parts[i] = escape + p
		}
	}
	return strings.Join(parts, "/")
}

// LevelOf returns the level of a folder, and false when Folder returns no such folder.
func LevelOf(folder string) (string, bool) {
	if folder == "" {
		return "", true
	}
	parts := strings.Split(folder, "/")
	for i, p := range parts {
		name, escaped := strings.CutPrefix(p, escape)
		if escaped != (collides(name) || strings.HasPrefix(name, escape)) || name == "" {
			return "", false
		}
		parts[i] = name
	}
	return strings.Join(parts, "/"), true
}

var headings = map[string]string{
	KindMemories:    "Memories",
	KindSkills:      "Skills",
	KindScripts:     "Scripts",
	KindConventions: "Conventions",
	KindGlossary:    "Glossary",
	KindPlans:       "Plans",
	KindNotes:       "Notes",
	KindLevels:      "Levels",
	KindTopics:      "Topics",
}

// Line is one line of an index.
type Line struct {
	Kind string
	Name string // the link text
	Path string // the path of the document, relative to the repo
	Text string // when to read the document
}

// Index holds the lines of one level, in the order of Kinds and then by name. The index of a topic folder
// also names the folder, and lists its topic folders first.
type Index struct {
	Level string
	Topic string // the path of the topic folder in the repo, or "" for the index of a level
	Lines []Line
}

// Of returns the lines of one kind.
func (ix Index) Of(kind string) []Line {
	var lines []Line
	for _, l := range ix.Lines {
		if l.Kind == kind {
			lines = append(lines, l)
		}
	}
	return lines
}

// SortLines orders the lines of the index of a level: by the order of Kinds, then by name.
func SortLines(lines []Line) {
	slices.SortStableFunc(lines, func(a, b Line) int {
		if d := slices.Index(Kinds, a.Kind) - slices.Index(Kinds, b.Kind); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// SortTopicLines orders the lines of the index of a topic folder: its topic folders first, then its documents,
// each by name.
func SortTopicLines(lines []Line) {
	slices.SortStableFunc(lines, func(a, b Line) int {
		if a.Kind != b.Kind {
			if a.Kind == KindTopics {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// RenderTopicFrom returns the index of a topic folder as RenderTopic does, with the frontmatter of have, the
// text of its README.md.
func RenderTopicFrom(have []byte, ix Index) (string, error) {
	var b strings.Builder
	if HasFrontmatter(string(have)) {
		fm, _, err := ParseFrontmatter(strings.NewReader(string(have)))
		if err != nil {
			return "", fmt.Errorf("read the frontmatter of the index of %s: %w", ix.Topic, err)
		}
		b.Write(fm.Bytes())
		b.WriteString("\n")
	}
	title := "~"
	if ix.Level != "" {
		title += "/" + ix.Level
	}
	fmt.Fprintf(&b, "# %s in %s\n", strings.TrimPrefix(ix.Topic, Folder(ix.Level)+"/"), title)
	for _, kind := range append([]string{KindTopics}, Kinds...) {
		lines := ix.Of(kind)
		if len(lines) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n## %s\n\n", headings[kind])
		for _, l := range lines {
			link := strings.TrimPrefix(l.Path, ix.Topic+"/")
			fmt.Fprintf(&b, "- [%s](%s): %s\n", labelEscaper.Replace(l.Name), (&url.URL{Path: link}).EscapedPath(), l.Text)
		}
	}
	return b.String(), nil
}

// Memories returns one line for each memory of a level, inside its topic folders too, sorted by path.
func Memories(repo, level string) ([]Line, error) {
	t, err := OpenTree(repo)
	if err != nil {
		return nil, err
	}
	folder := path.Join(Folder(level), "memories")
	root := filepath.Join(repo, filepath.FromSlash(folder))
	var lines []Line
	err = t.WalkDir(folder, func(f string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return fs.SkipAll
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && f != root {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(repo, f)
		if err != nil {
			return err
		}
		p := filepath.ToSlash(rel)
		if !IsMemory(p) {
			return nil
		}
		text, err := description(f)
		if err != nil {
			return fmt.Errorf("index %s: %w", p, err)
		}
		if text == "" {
			text = NoDescription(p)
		}
		lines = append(lines, Line{Kind: KindMemories, Name: strings.TrimSuffix(path.Base(p), ".md"), Path: p, Text: text})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list the memories of %q: %w", level, err)
	}
	return lines, nil
}

// description reads the description from the frontmatter of a document.
// It returns "" when the document has no frontmatter or no description, so one bad document never stops a read.
func description(file string) (string, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil // a skill folder without its SKILL.md
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	fm, _, err := ParseFrontmatter(f)
	if err != nil {
		return "", nil
	}
	return fm.Values["description"], nil
}

// NoDescription is the text of the index line of a document without a description, at the path p in the repo.
func NoDescription(p string) string {
	return "No description. Run memcore verify " + p + "."
}

// The fixed texts of index lines.
const (
	NoCommentLine   = "No comment line says when to run it."          // a script without a comment line
	ConventionsText = "Read before you change anything in this repo." // the conventions of a level
	GlossaryText    = "Read before you name anything at this level."  // the glossary of a level
)

// LevelText is the text of the index line of the level, in the index of the level above it.
func LevelText(level string) string {
	return "Read when you work under ~/" + level + "."
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`)

// Render returns the index as the text of README.md.
func Render(ix Index) string {
	var b strings.Builder
	b.WriteString("# ~")
	if ix.Level != "" {
		b.WriteString("/" + ix.Level)
	}
	b.WriteString("\n")
	for _, kind := range Kinds {
		lines := ix.Of(kind)
		if len(lines) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n## %s\n\n", headings[kind])
		folder := Folder(ix.Level)
		for _, l := range lines {
			link := strings.TrimPrefix(l.Path, folder+"/")
			if folder == "" {
				link = l.Path
			}
			fmt.Fprintf(&b, "- [%s](%s): %s\n", labelEscaper.Replace(l.Name), (&url.URL{Path: link}).EscapedPath(), l.Text)
		}
	}
	return b.String()
}
