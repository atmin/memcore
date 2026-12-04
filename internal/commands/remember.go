package commands

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/atmin/memcore/internal/store"
)

// budget is the number of lines that orient prints for a level before remember warns.
const budget = 40

// budgetLines returns the lines of a level that orient prints and the budget counts. There is one line for
// each memory, skill, script, conventions file and glossary.
func budgetLines(ix store.Index) int {
	n := 0
	for _, kind := range []string{store.KindMemories, store.KindSkills, store.KindScripts, store.KindConventions, store.KindGlossary} {
		n += len(ix.Of(kind))
	}
	return n
}

// budgetWarning says that a level has more lines in orient than the budget, or "" when it has not.
func budgetWarning(level string, n int) string {
	if n <= budget {
		return ""
	}
	title := "~"
	if level != "" {
		title += "/" + level
	}
	return fmt.Sprintf("warning: %s has %d lines in orient, over the budget of %d: merge or move memories to fit", title, n, budget)
}

// sizeWarning says that orient in a level prints more than the SessionStart hook shows in full. It returns ""
// when orient does not.
// The budget counts lines, so a level within the budget can still pass hookBytes.
func sizeWarning(level string, o orientText) string {
	text, _, _ := o.full()
	if len(text) <= hookBytes {
		return ""
	}
	return fmt.Sprintf("warning: orient in %s prints %d bytes, over the %d that the SessionStart hook shows in full: merge or move memories to fit",
		title(level), len(text), hookBytes)
}

// findMemory returns the path of the memory with a name anywhere in the repo, or "". An ignored file is no
// memory.
func findMemory(t store.Tree, name string) (string, error) {
	repo := t.Root()
	found := ""
	err := t.WalkDir("", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() == name+".md" {
			rel, err := filepath.Rel(repo, p)
			if err != nil {
				return err
			}
			if !store.IsMemory(filepath.ToSlash(rel)) {
				return nil // a file in a skill, such as an example of a memory
			}
			found = filepath.ToSlash(rel)
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("look up the name %s: %w", name, err)
	}
	return found, nil
}

// nearDuplicates returns the memories on the path whose description holds more than half of the words of description.
func nearDuplicates(repo, level, description string) ([]store.Line, error) {
	want := words(description)
	if len(want) == 0 {
		return nil, nil
	}
	var dups []store.Line
	for _, l := range store.Path(level) {
		memories, err := store.Memories(repo, l)
		if err != nil {
			return nil, err
		}
		for _, line := range memories {
			have := words(line.Text)
			shared := 0
			for w := range want {
				if have[w] {
					shared++
				}
			}
			if 2*shared > len(want) {
				dups = append(dups, line)
			}
		}
	}
	return dups, nil
}

// common holds the words that start most descriptions, so they say nothing about the fact.
var common = map[string]bool{"read": true, "when": true, "before": true, "you": true}

// words returns the case-folded words of three letters or longer, without the common words.
func words(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) >= 3 && !common[w] {
			set[w] = true
		}
	}
	return set
}
