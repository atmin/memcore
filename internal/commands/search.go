package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/sqlstore"
)

// archiveSearchLimit is the most lines of transcripts that search prints.
const archiveSearchLimit = 20

// searchCut is the most characters of a text that search prints.
const searchCut = 200

// runSearch prints the best lines of the transcripts of the archive that hold every word, best first. With
// --memory, it prints each shown document of the store whose body holds every word instead. An argument with a
// space is a phrase, and no word is an operator.
func runSearch(env Env, args []string) error {
	const usage = "usage: memcore search [--memory] <words>"
	memory := len(args) > 0 && args[0] == "--memory"
	if memory {
		args = args[1:]
	}
	var words []string
	for _, w := range args {
		if strings.TrimSpace(w) != "" {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return usageErr(usage)
	}
	env.event().input(words...) // no line of the use log holds a word of a search
	if memory {
		return searchMemory(env, words)
	}
	return searchTranscripts(env, words)
}

// searchTranscripts prints the best archiveSearchLimit lines of the archive that hold every word. Each result names the
// session, the time, the directory and who spoke, then the text, cut to searchCut characters.
func searchTranscripts(env Env, words []string) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	// The search reads only an archive that a sync made, and creates none.
	if _, err := os.Stat(filepath.Join(dir, archive.File)); errors.Is(err, fs.ErrNotExist) {
		_, err := fmt.Fprintln(env.Out, "The archive of transcripts is empty: a sync of the store fills it with the transcripts.")
		return err
	}
	a, err := archive.Open(dir)
	if err != nil {
		return err
	}
	defer a.Close()
	hits, err := a.Search(words, archiveSearchLimit)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		_, err := fmt.Fprintln(env.Out, "No line of a transcript holds every word.")
		return err
	}
	var w strings.Builder
	for _, h := range hits {
		fmt.Fprintf(&w, "session:%s  %s  %s\n  %s: %s\n", h.Session, h.Time, h.Dir, h.Who, cutText(h.Text))
	}
	_, err = fmt.Fprint(env.Out, w.String())
	return err
}

// searchMemory prints each shown document of the store, of every level, whose body holds every word without regard
// to case: its path, and the first line that matches. It uses no index.
func searchMemory(env Env, words []string) error {
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	hits, err := memoryHits(s, words)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		_, err := fmt.Fprintln(env.Out, "No document holds every word.")
		return err
	}
	var w strings.Builder
	for _, h := range hits {
		fmt.Fprintf(&w, "%s: %s\n", h.path, cutText(h.line))
	}
	_, err = fmt.Fprint(env.Out, w.String())
	return err
}

// memoryHit is a document that holds every word of a search: its path, and the first line that matches.
type memoryHit struct {
	path, line string
}

// memoryHits returns each shown document of the store, of every level, whose body holds every word without regard
// to case, in the order of ShownAt. search --memory and the wiki use it.
func memoryHits(s *sqlstore.Store, words []string) ([]memoryHit, error) {
	shown, err := shownVersions(s)
	if err != nil {
		return nil, err
	}
	lower := make([]string, len(words))
	for i, word := range words {
		lower[i] = strings.ToLower(word)
	}
	var hits []memoryHit
	for _, d := range shown {
		line, ok := matchLine(string(d.body), lower)
		if !ok {
			continue
		}
		hits = append(hits, memoryHit{d.path, line})
	}
	return hits, nil
}

// shownDoc is a shown version of a document, with its path and its body.
type shownDoc struct {
	sqlstore.Version
	path string
	body []byte
}

// shownVersions returns the shown version of each document of every level, in the order of ShownAt, with its path
// and its body. It skips a forgotten version, a purged body, a body that has not arrived, and a path that no tree
// holds, so the page of each document it returns shows the body.
func shownVersions(s *sqlstore.Store) ([]shownDoc, error) {
	heads, err := s.Heads()
	if err != nil {
		return nil, err
	}
	// An accepted version can lie at a level where no head lies, after a move that waits.
	accepted, err := s.Accepted()
	if err != nil {
		return nil, err
	}
	var levels []string
	for _, v := range append(heads, accepted...) {
		if !slices.Contains(levels, v.Level) {
			levels = append(levels, v.Level)
		}
	}
	shown, err := s.ShownAt(levels)
	if err != nil {
		return nil, err
	}
	var out []shownDoc
	for _, v := range shown {
		if v.Forgotten {
			continue
		}
		body, err := s.Body(v.Body)
		if errors.Is(err, sqlstore.ErrPurged) || errors.Is(err, sqlstore.ErrNotFound) {
			continue // a purged body, or one that has not arrived
		}
		if err != nil {
			return nil, err
		}
		p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name)
		if err != nil {
			continue // a path that no tree holds
		}
		out = append(out, shownDoc{v, p, body})
	}
	return out, nil
}

// matchLine reports whether body holds every word of lower, which are in lower case, without regard to case. It
// returns the first line that holds every word, or else the first line that holds one.
func matchLine(body string, lower []string) (string, bool) {
	text := strings.ToLower(body)
	for _, w := range lower {
		if !strings.Contains(text, w) {
			return "", false
		}
	}
	lines := strings.Split(body, "\n")
	first := ""
	for _, line := range lines {
		l := strings.ToLower(line)
		all, any := true, false
		for _, w := range lower {
			has := strings.Contains(l, w)
			all = all && has
			any = any || has
		}
		if all {
			return strings.TrimSpace(line), true
		}
		if any && first == "" {
			first = strings.TrimSpace(line)
		}
	}
	return first, true
}

// cutText returns text on one line, cut to searchCut characters.
func cutText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > searchCut {
		text = string([]rune(text)[:searchCut])
	}
	return text
}
