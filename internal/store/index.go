package store

import (
	"bufio"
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

// Lines returns the index lines of a level, read at its folder. A level that does not exist has none.
func Lines(repo, level string) (Index, error) {
	t, err := OpenTree(repo)
	if err != nil {
		return Index{Level: level}, err
	}
	return LinesIn(t, level)
}

// LinesIn returns the index lines of a level, as Lines does, read through the tree t. It lists no path that
// git ignores.
func LinesIn(t Tree, level string) (Index, error) {
	ix := Index{Level: level}
	folder := Folder(level)
	dir := filepath.Join(t.Root(), filepath.FromSlash(folder))
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) || t.Ignored(folder) {
		return ix, nil
	}
	rel := func(p string) string { return path.Join(folder, p) }
	add := func(kind, name, p, text string) {
		ix.Lines = append(ix.Lines, Line{Kind: kind, Name: name, Path: rel(p), Text: text})
	}

	for _, k := range []struct{ kind, folder string }{{KindMemories, "memories"}, {KindPlans, "plans"}, {KindNotes, "notes"}} {
		names, err := entries(t, path.Join(folder, k.folder), false)
		if err != nil {
			return ix, err
		}
		for _, n := range names {
			if !strings.HasSuffix(n, ".md") {
				continue
			}
			p := k.folder + "/" + n
			d, err := description(filepath.Join(dir, p))
			if err != nil {
				return ix, fmt.Errorf("index %s: %w", rel(p), err)
			}
			if d == "" {
				d = NoDescription(rel(p))
			}
			add(k.kind, strings.TrimSuffix(n, ".md"), p, d)
		}
		if k.kind == KindPlans {
			continue
		}
		topics, err := topicLines(t, folder, k.folder)
		if err != nil {
			return ix, err
		}
		for _, l := range topics {
			add(k.kind, l.Name, l.Path, l.Text)
		}
	}

	skills, err := entries(t, path.Join(folder, "skills"), true)
	if err != nil {
		return ix, err
	}
	for _, n := range skills {
		p := "skills/" + n + "/SKILL.md"
		if !t.Exists(rel(p)) {
			continue // a folder without its SKILL.md is no skill, also when git ignores the SKILL.md
		}
		d, err := description(filepath.Join(dir, p))
		if err != nil {
			return ix, fmt.Errorf("index %s: %w", rel(p), err)
		}
		if d == "" {
			d = NoDescription(rel(p))
		}
		add(KindSkills, n, p, d)
	}

	scripts, err := entries(t, path.Join(folder, "bin"), false)
	if err != nil {
		return ix, err
	}
	for _, n := range scripts {
		p := "bin/" + n
		info, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			return ix, fmt.Errorf("index %s: %w", rel(p), err)
		}
		if info.Mode()&0o111 == 0 {
			continue // a helper beside the scripts
		}
		d, err := scriptLine(filepath.Join(dir, p))
		if err != nil {
			return ix, fmt.Errorf("index %s: %w", rel(p), err)
		}
		if d == "" {
			d = NoCommentLine
		}
		add(KindScripts, n, p, d)
	}

	for _, f := range []struct{ kind, file, text string }{
		{KindConventions, "conventions.md", ConventionsText},
		{KindGlossary, "glossary.md", GlossaryText},
	} {
		if t.Exists(rel(f.file)) {
			add(f.kind, strings.TrimSuffix(f.file, ".md"), f.file, f.text)
		}
	}

	children, err := t.ReadDir(folder)
	if err != nil {
		return ix, fmt.Errorf("index %s: %w", level, err)
	}
	for _, c := range children {
		if !c.IsDir() || collides(c.Name()) {
			continue
		}
		child, ok := LevelOf(c.Name())
		if !ok {
			continue // a folder that no level maps to
		}
		if t.onlyIgnored(rel(c.Name())) {
			continue // a folder that holds only ignored files is no level
		}
		add(KindLevels, child, c.Name()+"/README.md", LevelText(path.Join(level, child)))
	}

	SortLines(ix.Lines)
	return ix, nil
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

// topicLines returns one line for each topic folder directly inside the folder sub of prefix: a subfolder with
// a README.md. Each path is relative to prefix, and each text is the description of the README.md. prefix is
// a path in the repo.
func topicLines(t Tree, prefix, sub string) ([]Line, error) {
	names, err := entries(t, path.Join(prefix, sub), true)
	if err != nil {
		return nil, err
	}
	var lines []Line
	for _, n := range names {
		p := path.Join(sub, n, "README.md")
		if !t.Exists(path.Join(prefix, p)) {
			continue // a folder without an index is no topic folder
		}
		d, err := description(filepath.Join(t.Root(), filepath.FromSlash(path.Join(prefix, p))))
		if err != nil {
			return nil, fmt.Errorf("index %s: %w", p, err)
		}
		if d == "" {
			d = NoDescription(path.Join(prefix, p))
		}
		lines = append(lines, Line{Name: n + "/", Path: p, Text: d})
	}
	return lines, nil
}

// TopicIndex returns the lines of a topic folder, named by its path in the repo. Its topic folders come first,
// then its documents, each by name.
func TopicIndex(repo, folder string) (Index, error) {
	t, err := OpenTree(repo)
	if err != nil {
		return Index{}, err
	}
	return TopicIndexIn(t, folder)
}

// TopicIndexIn returns the lines of a topic folder, as TopicIndex does, read through the tree t. It lists no
// path that git ignores.
func TopicIndexIn(t Tree, folder string) (Index, error) {
	level, kind, _, ok := kindOf(folder + "/README.md")
	if !ok || !IsTopicIndex(folder+"/README.md") {
		return Index{}, fmt.Errorf("%s is no topic folder", folder)
	}
	ix := Index{Level: level, Topic: folder}
	dir := filepath.Join(t.Root(), filepath.FromSlash(folder))
	if !t.Exists(path.Join(folder, "README.md")) {
		return ix, fmt.Errorf("%s is no topic folder: it has no README.md", folder)
	}
	rel := func(p string) string { return path.Join(folder, p) }
	topics, err := topicLines(t, folder, ".")
	if err != nil {
		return ix, err
	}
	for _, l := range topics {
		ix.Lines = append(ix.Lines, Line{Kind: KindTopics, Name: l.Name, Path: rel(l.Path), Text: l.Text})
	}
	names, err := entries(t, folder, false)
	if err != nil {
		return ix, err
	}
	for _, n := range names {
		if !strings.HasSuffix(n, ".md") || n == "README.md" {
			continue
		}
		d, err := description(filepath.Join(dir, n))
		if err != nil {
			return ix, fmt.Errorf("index %s: %w", rel(n), err)
		}
		if d == "" {
			d = NoDescription(rel(n))
		}
		ix.Lines = append(ix.Lines, Line{Kind: kind, Name: strings.TrimSuffix(n, ".md"), Path: rel(n), Text: d})
	}
	SortTopicLines(ix.Lines)
	return ix, nil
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

// RenderTopic returns the index of a topic folder as the text of its README.md. It keeps the frontmatter of
// the README.md on disk, in its canonical form, and generates the body.
func RenderTopic(repo string, ix Index) (string, error) {
	have, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(ix.Topic), "README.md"))
	if err != nil {
		return "", fmt.Errorf("read the index of %s: %w", ix.Topic, err)
	}
	return RenderTopicFrom(have, ix)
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

// WriteTopicIndex writes the index of a topic folder, named by its path in the repo, as its README.md.
func WriteTopicIndex(repo, folder string) error {
	t, err := OpenTree(repo)
	if err != nil {
		return err
	}
	return WriteTopicIndexIn(t, folder)
}

// WriteTopicIndexIn writes the index of a topic folder, as WriteTopicIndex does, read through the tree t.
func WriteTopicIndexIn(t Tree, folder string) error {
	ix, err := TopicIndexIn(t, folder)
	if err != nil {
		return err
	}
	text, err := RenderTopic(t.Root(), ix)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(t.Root(), filepath.FromSlash(folder), "README.md"), []byte(text), 0o644); err != nil {
		return fmt.Errorf("write the index of %s: %w", folder, err)
	}
	return nil
}

// Memories returns one line for each memory of a level, inside its topic folders too, sorted by path. It
// lists no memory that git ignores.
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

// Topics returns the topic folders on the path of a document, deepest first. The index of a topic folder
// lies in its own folder.
func Topics(p string) []string {
	_, kind, rest, ok := kindOf(p)
	if !ok || (kind != "memories" && kind != "notes") || len(rest) < 2 {
		return nil
	}
	var topics []string
	for d := path.Dir(p); len(rest) >= 2; d, rest = path.Dir(d), rest[1:] {
		topics = append(topics, d)
	}
	return topics
}

// entries lists the names in a folder of the repo: directories when dirs is true, files otherwise. It lists no
// path that git ignores.
func entries(t Tree, folder string, dirs bool) ([]string, error) {
	list, err := t.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", folder, err)
	}
	var names []string
	for _, e := range list {
		if e.IsDir() == dirs && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names, nil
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

// fileExists reports whether a file exists at the absolute path p.
func fileExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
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

// scriptLine reads the first comment line of a script, after its shebang, or "" when it has none.
func scriptLine(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#!") || line == "" {
			continue
		}
		if text, ok := strings.CutPrefix(line, "#"); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text), nil
		}
		break
	}
	return "", sc.Err()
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

// WriteIndex writes the index of a level as the README.md of its folder.
func WriteIndex(repo, level string) error {
	t, err := OpenTree(repo)
	if err != nil {
		return err
	}
	return WriteIndexIn(t, level)
}

// WriteIndexIn writes the index of a level, as WriteIndex does, read through the tree t.
func WriteIndexIn(t Tree, level string) error {
	if index := path.Join(Folder(level), "README.md"); t.Ignored(index) && fileExists(filepath.Join(t.Root(), filepath.FromSlash(index))) {
		return fmt.Errorf("git ignores the index %s, so memcore writes no index there: the person removes the rule that ignores it", index)
	}
	ix, err := LinesIn(t, level)
	if err != nil {
		return err
	}
	dir := filepath.Join(t.Root(), filepath.FromSlash(Folder(level)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create the level %s: %w", level, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(Render(ix)), 0o644); err != nil {
		return fmt.Errorf("write the index of %q: %w", level, err)
	}
	return nil
}
