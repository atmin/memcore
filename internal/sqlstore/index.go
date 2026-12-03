package sqlstore

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/store"
)

// lineKinds maps a kind of a document to the kind of its line in a level index.
var lineKinds = map[string]string{
	"memory":      store.KindMemories,
	"plan":        store.KindPlans,
	"note":        store.KindNotes,
	"skill":       store.KindSkills,
	"script":      store.KindScripts,
	"conventions": store.KindConventions,
	"glossary":    store.KindGlossary,
}

// Index returns the index of a level from the shown versions of the store, with the lines that store.LinesIn
// gives for a tree:
//   - a memory, a plan and a note whose name holds no slash, with its description;
//   - a topic folder directly in memories/ or notes/, with a slash after its name;
//   - a skill, by the head of its SKILL.md;
//   - a script that is executable;
//   - the conventions and the glossary, with their fixed texts;
//   - a child level: the next part of the name of each level below that holds a shown version that is not
//     forgotten.
//
// The shown version of a skill, a script and a conventions file is its accepted version, and of every other kind
// its head. Every line but a child level needs a shown version that is not forgotten, and none has a name that
// starts with a dot. The lines are in the order of store.Kinds, then by name. Of two shown versions at one path,
// the newest gives the line.
func (s *Store) Index(level string) (store.Index, error) {
	ix, err := s.index(level)
	if err != nil {
		return store.Index{Level: level}, fmt.Errorf("make the index of %s: %w", title(level), err)
	}
	return ix, nil
}

// index is Index without the context of its error.
func (s *Store) index(level string) (store.Index, error) {
	ix := store.Index{Level: level}
	hs, err := s.ShownAt([]string{level})
	if err != nil {
		return ix, err
	}
	seen := map[string]bool{} // the paths that have a line
	for _, h := range hs {
		if h.Forgotten {
			continue
		}
		kind, name, ok := levelLine(h)
		if !ok {
			continue
		}
		p, err := PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			return ix, fmt.Errorf("index the version %s: %w", h.ID, err)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		text, err := s.lineText(h, p)
		if err != nil {
			return ix, err
		}
		ix.Lines = append(ix.Lines, store.Line{Kind: kind, Name: name, Path: p, Text: text})
	}
	children, err := s.childLevels(level)
	if err != nil {
		return ix, err
	}
	for _, child := range children {
		full := path.Join(level, child)
		ix.Lines = append(ix.Lines, store.Line{Kind: store.KindLevels, Name: child, Path: store.Folder(full) + "/" + indexFile, Text: store.LevelText(full)})
	}
	store.SortLines(ix.Lines)
	return ix, nil
}

// levelLine returns the kind and the name of the line of a head in the index of its level, and false when the
// head has no line there.
func levelLine(h Version) (kind, name string, ok bool) {
	switch h.Kind {
	case "memory", "plan", "note":
		name = h.Name
		if strings.Contains(name, "/") {
			return "", "", false
		}
	case "topic":
		folder, topic, _ := strings.Cut(h.Name, "/")
		if strings.Contains(topic, "/") {
			return "", "", false
		}
		kind, name = lineKinds[kindFolders[folder]], topic+"/"
		if strings.HasPrefix(name, ".") {
			return "", "", false
		}
		return kind, name, true
	case "skill":
		skill, file, _ := strings.Cut(h.Name, "/")
		if file != "SKILL.md" {
			return "", "", false
		}
		name = skill
	case "script":
		if !h.Exec {
			return "", "", false // a helper beside the scripts
		}
		name = h.Name
	case "conventions", "glossary":
		return lineKinds[h.Kind], h.Kind, true
	default:
		return "", "", false
	}
	if strings.HasPrefix(name, ".") {
		return "", "", false
	}
	return lineKinds[h.Kind], name, true
}

// lineText returns the text of the line of a head at the path p: its description, or the fallback text of its
// kind. The conventions and the glossary have fixed texts.
func (s *Store) lineText(h Version, p string) (string, error) {
	switch h.Kind {
	case "conventions":
		return store.ConventionsText, nil
	case "glossary":
		return store.GlossaryText, nil
	}
	d, err := s.Description(h.Body, h.Kind)
	if errors.Is(err, ErrPurged) || errors.Is(err, ErrNotFound) {
		d = ""
	} else if err != nil {
		return "", err
	}
	switch {
	case d != "":
		return d, nil
	case h.Kind == "script":
		return store.NoCommentLine, nil
	}
	return store.NoDescription(p), nil
}

// childLevels returns the next part of the name of each level below level that holds a shown version that is not
// forgotten, sorted.
func (s *Store) childLevels(level string) ([]string, error) {
	rows, err := s.db.Query(`SELECT level FROM head WHERE forgotten = 0 AND kind NOT IN (` + waitingList + `)
		UNION SELECT level FROM accepted WHERE forgotten = 0 AND kind IN (` + waitingList + `)`)
	if err != nil {
		return nil, fmt.Errorf("read the levels: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return nil, fmt.Errorf("read the levels: %w", err)
		}
		rest, ok := strings.CutPrefix(l, level+"/")
		if level == "" {
			rest, ok = l, l != ""
		}
		if !ok {
			continue
		}
		child, _, _ := strings.Cut(rest, "/")
		if !slices.Contains(out, child) {
			out = append(out, child)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the levels: %w", err)
	}
	slices.Sort(out)
	return out, nil
}

// TopicIndex returns the index of a topic folder from the heads of the store, with the lines that
// store.TopicIndexIn gives for a tree. kind is memory or note, and topic is the folder below the folder of the
// kind, as payments/cards. The topic folders inside it come first, then its documents, each by name. Every line
// needs a head that is not forgotten, and none has a name that starts with a dot. It returns ErrNotFound when
// the topic folder has no index that is not forgotten.
func (s *Store) TopicIndex(level, kind, topic string) (store.Index, error) {
	ix, err := s.topicIndex(level, kind, topic)
	if err != nil {
		return store.Index{Level: level}, fmt.Errorf("make the index of the topic folder %s in %s: %w", topic, title(level), err)
	}
	return ix, nil
}

// topicIndex is TopicIndex without the context of its error.
func (s *Store) topicIndex(level, kind, topic string) (store.Index, error) {
	if kind != "memory" && kind != "note" {
		return store.Index{}, fmt.Errorf("a %s has no topic folder: %w", kind, ErrNotFound)
	}
	folder := folderOf(kind)
	hs, err := s.HeadsAt([]string{level})
	if err != nil {
		return store.Index{}, err
	}
	own := folder + "/" + topic
	if !slices.ContainsFunc(hs, func(h Version) bool { return !h.Forgotten && h.Kind == "topic" && h.Name == own }) {
		return store.Index{}, fmt.Errorf("it has no index: %w", ErrNotFound)
	}
	indexPath, err := PathOf(level, "topic", own)
	if err != nil {
		return store.Index{}, err
	}
	ix := store.Index{Level: level, Topic: path.Dir(indexPath)}
	seen := map[string]bool{}
	for _, h := range hs {
		var lineKind, name string
		switch {
		case h.Forgotten:
			continue
		case h.Kind == "topic":
			rest, ok := strings.CutPrefix(h.Name, own+"/")
			if !ok || strings.Contains(rest, "/") {
				continue
			}
			lineKind, name = store.KindTopics, rest+"/"
		case h.Kind == kind:
			rest, ok := strings.CutPrefix(h.Name, topic+"/")
			if !ok || strings.Contains(rest, "/") {
				continue
			}
			lineKind, name = lineKinds[kind], rest
		default:
			continue
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		p, err := PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			return ix, fmt.Errorf("index the version %s: %w", h.ID, err)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		text, err := s.lineText(h, p)
		if err != nil {
			return ix, err
		}
		ix.Lines = append(ix.Lines, store.Line{Kind: lineKind, Name: name, Path: p, Text: text})
	}
	store.SortTopicLines(ix.Lines)
	return ix, nil
}

// title writes a level as orient titles it: ~ for the root, ~/<level> otherwise.
func title(level string) string {
	if level == "" {
		return "~"
	}
	return "~/" + level
}
