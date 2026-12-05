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
	"github.com/atmin/memcore/internal/store"
)

// archiveSearchLimit is the most lines of transcripts that search prints.
const archiveSearchLimit = 20

// searchCut is the most characters of a text that search prints.
const searchCut = 200

// runSearch prints the best documents of the store that hold every word, under the line Documents:, and then the
// best lines of the transcripts of the archive that hold every word, under the line Transcripts:. With --memory, it
// prints only the documents, and with --transcripts, only the lines of the transcripts, each with no such line. An
// argument with a space is a phrase, and no word is an operator.
func runSearch(env Env, args []string) error {
	const usage = "usage: memcore search [--memory | --transcripts] <words>"
	memory, transcripts := false, false
	for len(args) > 0 && (args[0] == "--memory" || args[0] == "--transcripts") {
		if args[0] == "--memory" {
			memory = true
		} else {
			transcripts = true
		}
		args = args[1:]
	}
	if memory && transcripts {
		return usageErr(usage)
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
	switch {
	case memory:
		return searchMemory(env, words)
	case transcripts:
		return searchTranscripts(env, words)
	}
	if _, err := fmt.Fprintln(env.Out, "Documents:"); err != nil {
		return err
	}
	if err := searchMemory(env, words); err != nil {
		return err
	}
	if _, err := fmt.Fprint(env.Out, "\nTranscripts:\n"); err != nil {
		return err
	}
	return searchTranscripts(env, words)
}

// searchTranscripts prints the best archiveSearchLimit lines of the archive that hold every word. Each result names the
// session, the time, the directory and who spoke, then the text, cut to searchCut characters. It leaves out the lines
// of the session that runs it, and of its subagents.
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
	agent, session := agentSession()
	hits, err := a.Search(words, archiveSearchLimit, archive.Header{Agent: agent, Session: session})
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

// memorySearchLimit is the most documents that search --memory prints.
const memorySearchLimit = 20

// wikiSearchLimit is the most documents that the search of the wiki gives.
const wikiSearchLimit = 50

// searchMemory prints the best memorySearchLimit shown documents of the store, of every level, that hold every word:
// the path of each, and the cut of its text that matches. A document at a level on the path of the working
// directory ranks higher. Outside home, no level does. The event of the use log holds the ids of the printed
// documents, in the printed order.
func searchMemory(env Env, words []string) error {
	h, err := home()
	if err != nil {
		return err
	}
	opts := memorySearch{limit: memorySearchLimit}
	level, err := levelOf(env.Dir, h)
	switch {
	case err == nil:
		opts.local, opts.near = true, level
	case !errors.Is(err, store.ErrOutsideHome):
		return err
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	hits, err := memoryHits(s, words, opts)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		_, err := fmt.Fprintln(env.Out, "No document holds every word.")
		return err
	}
	var w strings.Builder
	found := make([]string, len(hits))
	for i, h := range hits {
		fmt.Fprintf(&w, "%s: %s\n", h.path, cutText(h.line))
		found[i] = h.doc
	}
	env.event().Found = found
	_, err = fmt.Fprint(env.Out, w.String())
	return err
}

// memorySearch holds the options of memoryHits. With prefix, the last word also matches as a prefix. With local, a
// document at a level on the path of the level near ranks higher: the root, near itself, or a level above near. near
// counts only with local, because the empty near names the root. limit is the most hits.
type memorySearch struct {
	prefix, local bool
	near          string
	limit         int
}

// memoryHit is a document that holds every word of a search: the id of the document, its path, and the cut of its
// text that matches.
type memoryHit struct {
	doc, path, line string
}

// memoryHits returns the shown documents of the store, of every level, that hold every word, the best first, as
// sqlstore.Rank ranks them by the path, the description and the body. search --memory and the wiki use it.
func memoryHits(s *sqlstore.Store, words []string, opts memorySearch) ([]memoryHit, error) {
	shown, err := shownVersions(s)
	if err != nil {
		return nil, err
	}
	var nearLevels []string
	if opts.local {
		nearLevels = store.Path(opts.near)
	}
	docs := make([]sqlstore.RankDoc, len(shown))
	for i, d := range shown {
		docs[i] = rankDoc(d, slices.Contains(nearLevels, d.Level))
	}
	ranked, err := sqlstore.Rank(docs, words, opts.prefix, opts.limit)
	if err != nil {
		return nil, err
	}
	hits := make([]memoryHit, len(ranked))
	for i, r := range ranked {
		d := shown[r.Index]
		hits[i] = memoryHit{d.Doc, d.path, r.Text}
	}
	return hits, nil
}

// rankDoc returns the document of d that sqlstore.Rank reads: its path, the description of its frontmatter, and the
// body after the frontmatter. A body with no frontmatter, or one that does not parse, has no description, and Rank
// reads it whole.
func rankDoc(d shownDoc, near bool) sqlstore.RankDoc {
	text := string(d.body)
	doc := sqlstore.RankDoc{Path: d.path, Body: text, Near: near}
	if !store.HasFrontmatter(text) {
		return doc
	}
	if fm, body, err := store.ParseFrontmatter(strings.NewReader(text)); err == nil {
		doc.Description, doc.Body = fm.Values["description"], body
	}
	return doc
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

// cutText returns text on one line, cut to searchCut characters.
func cutText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > searchCut {
		text = string([]rune(text)[:searchCut])
	}
	return text
}
