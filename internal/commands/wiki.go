package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
	"github.com/atmin/memcore/internal/wiki"
)

// wikiBackend gives the wiki the content of the SQLite store. It opens the store for each request, so the
// resident memcore holds no lock between requests.
type wikiBackend struct{}

// WikiBackend returns the backend of the wiki over the SQLite store in its folder: $MEMCORE_HOME, or ~/.memcore.
func WikiBackend() wiki.Backend {
	return wikiBackend{}
}

// wikiKindFolders maps each folder of a kind in a level to the kind of its lines in the index of the level.
var wikiKindFolders = map[string]string{
	"memories": store.KindMemories,
	"plans":    store.KindPlans,
	"notes":    store.KindNotes,
	"skills":   store.KindSkills,
	"bin":      store.KindScripts,
}

// Page returns the content at the path p of the store. It answers four kinds of path:
//   - a document gives its text, as show prints it; in a document that ends in .md, each [[name]] turns into a
//     link to its path;
//   - a level, or its README.md, gives the lines of its index;
//   - a kind folder, such as dev/memcore/plans, gives the lines of that kind from the index of its level;
//   - a topic folder, or its README.md, gives the lines of its index.
//
// Every other path gives wiki.ErrNotFound.
func (wikiBackend) Page(_ context.Context, p string) (wiki.Page, error) {
	s, err := openStore()
	if err != nil {
		return wiki.Page{}, err
	}
	defer s.Close()
	return wikiPage(s, p)
}

// wikiPage is Page on the open store s.
func wikiPage(s *sqlstore.Store, p string) (wiki.Page, error) {
	if p == "" {
		return levelPage(s, "", "")
	}
	if path.Clean(p) != p || strings.HasPrefix(p, "/") || slices.Contains(strings.Split(p, "/"), "..") {
		return wiki.Page{}, notFound(p)
	}
	level, kind, name, err := sqlstore.ParsePath(p)
	switch {
	case errors.Is(err, sqlstore.ErrLevelIndex):
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		l, _ := store.LevelOf(dir)
		return levelPage(s, dir, l)
	case err != nil:
		return folderPage(s, p)
	case kind == "topic":
		folder, topic, _ := strings.Cut(name, "/")
		return topicPage(s, path.Dir(p), level, folder, topic)
	}
	page, err := docPage(s, p, level)
	if errors.Is(err, wiki.ErrNotFound) && (kind == "skill" || kind == "script") {
		// A folder inside a skill or below bin has the path of a document of its kind.
		return folderPage(s, p)
	}
	return page, err
}

// notFound is the error of a path that holds nothing for the wiki.
func notFound(p string) error {
	return fmt.Errorf("no document and no folder at %s: %w", p, wiki.ErrNotFound)
}

// docPage returns the text that show gives for the path p. Kinds that wait show the accepted and held versions,
// including any conflict. A forgotten document or an ambiguous path of a kind that takes effect at its write
// gives wiki.ErrNotFound. A page that selects one document carries its DocID. A page of one readable version
// also carries Raw when its text is valid UTF-8.
func docPage(s *sqlstore.Store, p, level string) (wiki.Page, error) {
	d, err := readWikiDocument(s, p)
	if err != nil {
		return wiki.Page{}, err
	}
	v, err := d.one()
	switch {
	case err == nil:
		return onePage(s, p, level, v, d.waiting != nil)
	case !errors.Is(err, wiki.ErrNoRaw) && !errors.Is(err, wiki.ErrNotFound):
		return wiki.Page{}, err
	}
	var out bytes.Buffer
	if d.waiting != nil {
		done, err := writeWaiting(&out, s, p, *d.waiting)
		if err != nil {
			return wiki.Page{}, err
		}
		if done {
			var doc string
			if len(d.waiting.docs) == 1 {
				doc = d.waiting.docs[0]
			}
			return docText(s, p, level, doc, out.String())
		}
	}
	doc, err := docAt(p, d.live, d.forgotten)
	if isInput(err) {
		return wiki.Page{}, fmt.Errorf("%v: %w", err, wiki.ErrNotFound)
	}
	if err != nil {
		return wiki.Page{}, err
	}
	heads := d.heads[doc]
	switch {
	case len(heads) == 1 && heads[0].Forgotten:
		return wiki.Page{}, notFound(p)
	case len(heads) == 1:
		if err := printVersion(&out, s, heads[0]); err != nil {
			return wiki.Page{}, err
		}
	default:
		fmt.Fprintf(&out, "%s is in conflict: its document %s has %d heads. A version that names all of them as parents ends the conflict.\n",
			p, doc, len(heads))
		if err := writeHeads(&out, s, heads); err != nil {
			return wiki.Page{}, err
		}
	}
	return docText(s, p, level, doc, out.String())
}

// onePage returns the page of the one version v at the path p of the level. It renders v once, for Text and for
// Raw. For a kind that waits, a body that is purged or has not arrived gives the line of show, and no Raw.
func onePage(s *sqlstore.Store, p, level string, v sqlstore.Version, waits bool) (wiki.Page, error) {
	b, err := renderDoc(s, v)
	if err != nil {
		if note, ok := bodyNote(v, err); ok && waits {
			return docText(s, p, level, v.Doc, note)
		}
		return wiki.Page{}, err
	}
	text := string(b)
	page, err := docText(s, p, level, v.Doc, text)
	if err != nil {
		return wiki.Page{}, err
	}
	if utf8.ValidString(text) {
		page.Raw = &text
	}
	return page, nil
}

// wikiDocument is the selection of the document at a path of the wiki, made once for each request. The page
// prints it, and Raw gives its one version.
type wikiDocument struct {
	path              string
	level, kind, name string
	live, forgotten   []string                      // the documents with a head at the path, as docsAtPath gives them
	waiting           *waiting                      // the decision of show for a kind that waits; nil for another kind
	heads             map[string][]sqlstore.Version // the heads of each document of the selection, the newest first
}

// readWikiDocument selects the documents at the path p. A path that names no document, such as the root, an
// unclean path, a folder, the index of a level or a topic, gives wiki.ErrNotFound.
func readWikiDocument(s *sqlstore.Store, p string) (wikiDocument, error) {
	level, kind, name, err := sqlstore.ParsePath(p)
	if err != nil || kind == "topic" {
		return wikiDocument{}, notFound(p)
	}
	d := wikiDocument{path: p, level: level, kind: kind, name: name, heads: map[string][]sqlstore.Version{}}
	if sqlstore.Waits(kind) {
		st, err := waitingAt(s, level, kind, name)
		if err != nil {
			return wikiDocument{}, err
		}
		d.waiting = &st
		d.live, d.forgotten = st.live, st.forgotten
		for doc, hs := range st.heads {
			d.heads[doc] = hs
		}
	} else if d.live, d.forgotten, err = docsAtPath(s, level, kind, name); err != nil {
		return wikiDocument{}, err
	}
	for _, doc := range append(slices.Clone(d.live), d.forgotten...) {
		if _, ok := d.heads[doc]; ok {
			continue
		}
		hs, err := docHeads(s, doc)
		if err != nil {
			return wikiDocument{}, err
		}
		d.heads[doc] = hs
	}
	return d, nil
}

// at reports whether the version v lies at the path of the selection.
func (d wikiDocument) at(v sqlstore.Version) bool {
	return v.Level == d.level && v.Kind == d.kind && v.Name == d.name
}

// one returns the one version that the selection gives, by the first row that matches:
//  1. a conflict of accepted versions, two live documents at the path, a document with two heads, or a document
//     with two accepted versions give an error that names the conflict;
//  2. a held head gives an error that names its change;
//  3. a path with no live version gives wiki.ErrNotFound, and so does an accepted forget;
//  4. one live version at the path, accepted for a kind that waits, is the answer.
//
// Each error of rows 1 and 2 wraps wiki.ErrNoRaw.
func (d wikiDocument) one() (sqlstore.Version, error) {
	if d.waiting != nil && d.waiting.conflict != nil {
		return sqlstore.Version{}, fmt.Errorf("%s is in conflict: %s. memcore review lists the conflict (%w)", d.path, d.waiting.conflict.Error(), wiki.ErrNoRaw)
	}
	if len(d.live) > 1 {
		docs := slices.Sorted(slices.Values(d.live))
		return sqlstore.Version{}, fmt.Errorf("%s is in conflict: %d documents hold it, %s. memcore review lists the conflict (%w)", d.path, len(docs), strings.Join(docs, ", "), wiki.ErrNoRaw)
	}
	for _, doc := range slices.Sorted(maps.Keys(d.heads)) {
		if hs := d.heads[doc]; len(hs) > 1 {
			return sqlstore.Version{}, fmt.Errorf("%s is in conflict: its document %s has %d heads. memcore show %s prints them (%w)", d.path, doc, len(hs), d.path, wiki.ErrNoRaw)
		}
	}
	if d.waiting == nil {
		if len(d.live) == 1 {
			if hs := d.heads[d.live[0]]; len(hs) == 1 && d.at(hs[0]) {
				return hs[0], nil
			}
		}
		return sqlstore.Version{}, notFound(d.path)
	}
	for _, doc := range d.waiting.docs {
		if as := d.waiting.acceptedOf[doc]; len(as) > 1 {
			c := sqlstore.ConflictError{Conflict: sqlstore.Conflict{Type: sqlstore.ConflictOfAcceptedVersions, Doc: doc, Heads: as}}
			return sqlstore.Version{}, fmt.Errorf("%s is in conflict: %s. memcore review lists the conflict (%w)", d.path, c.Error(), wiki.ErrNoRaw)
		}
	}
	if len(d.waiting.held) > 0 {
		h := d.waiting.held[0]
		return sqlstore.Version{}, fmt.Errorf("%s has a version that is not accepted: %s, which %s. memcore review shows it (%w)", d.path, h.ID, d.change(h), wiki.ErrNoRaw)
	}
	if as := d.waiting.accepted; len(as) == 1 && !as[0].Forgotten && d.at(as[0]) {
		return as[0], nil
	}
	return sqlstore.Version{}, notFound(d.path)
}

// change names what the held head h does to the document at the path of the selection, a kind that waits.
func (d wikiDocument) change(h sqlstore.Version) string {
	as := d.waiting.acceptedOf[h.Doc]
	switch {
	case h.Forgotten:
		return "forgets it"
	case !d.at(h):
		return "moves it to " + versionPath(h)
	case len(as) == 0 && len(h.Parents) == 0:
		return "is its first version"
	case len(as) == 0:
		return "belongs to a document with no accepted version"
	case !as[0].Forgotten && !d.at(as[0]):
		return "moves it here from " + versionPath(as[0])
	}
	return "changes it"
}

// Raw returns the text of the one version at the path p, as show prints it, with each [[name]] as stored. It
// never reads a folder. A conflict, a held change, and a body that is purged or has not arrived give an error that
// wraps wiki.ErrNoRaw. A path with no live document gives wiki.ErrNotFound.
func (wikiBackend) Raw(_ context.Context, p string) (string, error) {
	s, err := openStore()
	if err != nil {
		return "", err
	}
	defer s.Close()
	d, err := readWikiDocument(s, p)
	if err != nil {
		return "", err
	}
	v, err := d.one()
	if err != nil {
		return "", err
	}
	b, err := renderDoc(s, v)
	if note, ok := bodyNote(v, err); ok {
		return "", fmt.Errorf("%s: %s memcore show %s says so too (%w)", p, strings.TrimSuffix(note, "\n"), p, wiki.ErrNoRaw)
	}
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// docText returns the page of a document with the text. In a document whose path ends in .md, each [[name]] turns
// into a link to its path. Any other document, such as a script, keeps its text as it is.
func docText(s *sqlstore.Store, p, level, doc, text string) (wiki.Page, error) {
	if !strings.HasSuffix(p, ".md") {
		return wiki.Page{Path: p, Kind: wiki.KindDocument, DocID: doc, Text: text}, nil
	}
	names, err := memoryPaths(s)
	if err != nil {
		return wiki.Page{}, err
	}
	text = guards.NameLinks(text, func(name string) (string, bool) {
		target, ok := nearestMemory(names[name], level)
		return wikiHref(target), ok
	})
	return wiki.Page{Path: p, Kind: wiki.KindDocument, DocID: doc, Text: text}, nil
}

// History gives the wiki a metadata list for a scope, one document or an exact historical path.
func (wikiBackend) History(_ context.Context, q wiki.HistoryQuery) (wiki.History, error) {
	s, err := openStore()
	if err != nil {
		return wiki.History{}, err
	}
	defer s.Close()
	var list sqlstore.HistoryList
	var canRecurse bool
	switch {
	case q.Scope != nil:
		scope, parseErr := parseHistoryScope(*q.Scope, q.Recursive)
		if parseErr != nil {
			return wiki.History{}, fmt.Errorf("%v: %w", parseErr, wiki.ErrBadHistoryQuery)
		}
		canRecurse = scope.folder == ""
		list, err = s.ScopeHistory(scope.level, scope.folder, q.Recursive)
	case q.Doc != "":
		list, err = s.DocumentHistory(q.Doc)
		if errors.Is(err, sqlstore.ErrNotFound) {
			return wiki.History{}, fmt.Errorf("%v: %w", err, wiki.ErrNotFound)
		}
	default:
		level, kind, name, parseErr := sqlstore.ParsePath(q.Path)
		if parseErr != nil {
			return wiki.History{}, fmt.Errorf("%v: %w", parseErr, wiki.ErrBadHistoryQuery)
		}
		list, err = s.PathHistory(level, kind, name)
	}
	if err != nil {
		return wiki.History{}, err
	}
	return wiki.History{Rows: historyRows(list), CanRecurse: canRecurse}, nil
}

// HistoryVersion gives the wiki the text of one version, even after its document is forgotten.
func (wikiBackend) HistoryVersion(_ context.Context, id string) (wiki.HistoryVersion, error) {
	s, err := openStore()
	if err != nil {
		return wiki.HistoryVersion{}, err
	}
	defer s.Close()
	v, body, err := s.RenderVersion(id)
	if v.ID == "" {
		if errors.Is(err, sqlstore.ErrNotFound) {
			return wiki.HistoryVersion{}, fmt.Errorf("%v: %w", err, wiki.ErrNotFound)
		}
		return wiki.HistoryVersion{}, err
	}
	detail := wiki.HistoryVersion{VersionID: v.ID, DocID: v.Doc, Path: versionPath(v), Parents: historyParents(v)}
	switch {
	case v.Forgotten:
		detail.State = "forgotten"
	case errors.Is(err, sqlstore.ErrPurged):
		detail.State = "purged"
	case errors.Is(err, sqlstore.ErrNotFound):
		detail.State = "missing"
	case err != nil:
		return wiki.HistoryVersion{}, err
	case !utf8.Valid(body):
		detail.State = "invalid_utf8"
	default:
		detail.State = "readable"
		text := string(body)
		detail.Text = &text
	}
	return detail, nil
}

// namedMemory is the path of a memory, and its level.
type namedMemory struct {
	level, path string
}

// memoryPaths returns the path of each live memory of the store, by its name: the last part of its name, as a
// [[name]] link names it.
func memoryPaths(s *sqlstore.Store) (map[string][]namedMemory, error) {
	hs, err := s.Heads()
	if err != nil {
		return nil, err
	}
	out := map[string][]namedMemory{}
	for _, h := range hs {
		if h.Forgotten || h.Kind != "memory" {
			continue
		}
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			continue
		}
		name := path.Base(h.Name)
		if !slices.Contains(out[name], namedMemory{h.Level, p}) {
			out[name] = append(out[name], namedMemory{h.Level, p})
		}
	}
	return out, nil
}

// nearestMemory returns the path of the memory of candidates that lies nearest to level: in the level itself, or
// in the nearest level above it. Without such a memory, it takes the first path in order.
func nearestMemory(candidates []namedMemory, level string) (string, bool) {
	if len(candidates) == 0 {
		return "", false
	}
	best, depth := "", -1
	for _, c := range candidates {
		if c.level != "" && c.level != level && !strings.HasPrefix(level, c.level+"/") {
			continue
		}
		d := 0
		if c.level != "" {
			d = strings.Count(c.level, "/") + 1
		}
		if d > depth || (d == depth && c.path < best) {
			best, depth = c.path, d
		}
	}
	if depth >= 0 {
		return best, true
	}
	paths := make([]string, 0, len(candidates))
	for _, c := range candidates {
		paths = append(paths, c.path)
	}
	slices.Sort(paths)
	return paths[0], true
}

// levelPage returns the index of the level in the folder dir. A level with no line gives wiki.ErrNotFound, and the
// root gives its index always.
func levelPage(s *sqlstore.Store, dir, level string) (wiki.Page, error) {
	ix, err := s.Index(level)
	if err != nil {
		return wiki.Page{}, err
	}
	if level != "" && len(ix.Lines) == 0 {
		// A level with only a helper, which gives no line, is still a level.
		live, err := hasLiveHead(s, level)
		if err != nil {
			return wiki.Page{}, err
		}
		if !live {
			return wiki.Page{}, notFound(dir)
		}
	}
	return wiki.Page{Path: dir, Kind: wiki.KindFolder, Title: title(level), Lines: wikiLines(ix.Lines)}, nil
}

// topicPage returns the index of the topic folder dir of the level: topic below the folder of a kind, memories or
// notes.
func topicPage(s *sqlstore.Store, dir, level, folder, topic string) (wiki.Page, error) {
	kind := "memory"
	if folder == "notes" {
		kind = "note"
	}
	ix, err := s.TopicIndex(level, kind, topic)
	if errors.Is(err, sqlstore.ErrNotFound) {
		return wiki.Page{}, notFound(dir)
	}
	if err != nil {
		return wiki.Page{}, err
	}
	return wiki.Page{Path: dir, Kind: wiki.KindFolder, Title: dir, Lines: wikiLines(ix.Lines)}, nil
}

// folderPage returns the list of the folder p: a kind folder, a topic folder, a skill folder, a folder inside a
// skill or below bin, or a level. A bin folder whose index gives no line, because it holds only helpers, lists each
// script and helper of its level.
func folderPage(s *sqlstore.Store, p string) (wiki.Page, error) {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		lineKind, ok := wikiKindFolders[part]
		if !ok {
			continue
		}
		level, ok := store.LevelOf(strings.Join(parts[:i], "/"))
		if !ok {
			break
		}
		rest := parts[i+1:]
		if len(rest) == 0 {
			ix, err := s.Index(level)
			if err != nil {
				return wiki.Page{}, err
			}
			var lines []store.Line
			for _, l := range ix.Lines {
				if l.Kind == lineKind {
					lines = append(lines, l)
				}
			}
			if len(lines) > 0 {
				return wiki.Page{Path: p, Kind: wiki.KindFolder, Title: p, Lines: wikiLines(lines)}, nil
			}
			if part == "bin" {
				return filePage(s, p, level, "script", "", store.KindScripts)
			}
			return wiki.Page{}, notFound(p)
		}
		switch {
		case part == "memories" || part == "notes":
			return topicPage(s, p, level, part, strings.Join(rest, "/"))
		case part == "skills":
			return filePage(s, p, level, "skill", strings.Join(rest, "/")+"/", store.KindSkills)
		case part == "bin":
			return filePage(s, p, level, "script", strings.Join(rest, "/")+"/", store.KindScripts)
		}
		return wiki.Page{}, notFound(p)
	}
	level, ok := store.LevelOf(p)
	if !ok {
		return wiki.Page{}, notFound(p)
	}
	return levelPage(s, p, level)
}

// filePage returns the folder p with the lines of fileLines, or wiki.ErrNotFound when it holds no shown document.
func filePage(s *sqlstore.Store, p, level, kind, prefix, lineKind string) (wiki.Page, error) {
	lines, err := fileLines(s, p, level, kind, prefix, lineKind)
	if err != nil {
		return wiki.Page{}, err
	}
	if len(lines) == 0 {
		return wiki.Page{}, notFound(p)
	}
	return wiki.Page{Path: p, Kind: wiki.KindFolder, Title: p, Lines: lines}, nil
}

// wikiLines returns the lines of an index for the wiki. A line of a folder names the folder, not its README.md, and
// carries the mark of a folder.
func wikiLines(lines []store.Line) []wiki.Line {
	out := make([]wiki.Line, 0, len(lines))
	for _, l := range lines {
		p := l.Path
		folder := l.Kind == store.KindLevels || strings.HasSuffix(l.Name, "/")
		if folder {
			p = strings.TrimSuffix(strings.TrimSuffix(p, indexFileName), "/")
		}
		out = append(out, wiki.Line{Kind: l.Kind, Name: l.Name, Path: p, Text: l.Text, Folder: folder})
	}
	return out
}

// fileLines returns a line for each shown document of kind in level whose name starts with prefix, such as each
// file of a skill. A line names the document by its path below the folder p, and has no description.
func fileLines(s *sqlstore.Store, p, level, kind, prefix, lineKind string) ([]wiki.Line, error) {
	shown, err := shownVersions(s)
	if err != nil {
		return nil, err
	}
	var out []wiki.Line
	for _, d := range shown {
		if d.Level != level || d.Kind != kind || !strings.HasPrefix(d.Name, prefix) {
			continue
		}
		out = append(out, wiki.Line{Kind: lineKind, Name: strings.TrimPrefix(d.path, p+"/"), Path: d.path})
	}
	return out, nil
}

// indexFileName is the name of the index of a level or a topic folder.
const indexFileName = "README.md"

// wikiHref returns the HTTP path of the path p of the store, with each part escaped, so a #, a ? or a % in a name
// stays in the path.
func wikiHref(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/" + strings.Join(parts, "/")
}

// Search returns the best wikiSearchLimit shown documents of the store that hold every word, as search --memory ranks
// them, with the cut of the text that matches. No level ranks higher, because the wiki has no working directory.
// With prefix, the last word also matches as a prefix.
func (wikiBackend) Search(_ context.Context, words []string, prefix bool) ([]wiki.Hit, error) {
	s, err := openStore()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	hits, err := memoryHits(s, words, memorySearch{prefix: prefix, limit: wikiSearchLimit})
	if err != nil {
		return nil, err
	}
	out := make([]wiki.Hit, 0, len(hits))
	for _, h := range hits {
		out = append(out, wiki.Hit{Path: h.path, Text: cutText(h.line)})
	}
	return out, nil
}

// Paths returns the path of each shown document of the store, of each level that holds one and each level above
// it, and of each topic folder, sorted and each once. It skips what shownVersions skips, and a path that two
// documents hold, so every document it lists has a page. A topic gives its folder, not its README.md, and the root
// gives no path.
func (wikiBackend) Paths(_ context.Context) ([]wiki.Path, error) {
	s, err := openStore()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	shown, err := shownVersions(s)
	if err != nil {
		return nil, err
	}
	// The page of a path that two documents hold names neither of them.
	docs := map[string]string{}
	twins := map[string]bool{}
	for _, d := range shown {
		if doc, ok := docs[d.path]; ok && doc != d.Doc {
			twins[d.path] = true
		}
		docs[d.path] = d.Doc
	}
	seen := map[string]bool{}
	var out []wiki.Path
	add := func(p string, folder bool) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, wiki.Path{Path: p, Folder: folder})
		}
	}
	for _, d := range shown {
		switch {
		case d.Kind == "topic":
			add(strings.TrimSuffix(d.path, "/"+indexFileName), true)
		case !twins[d.path]:
			add(d.path, false)
		}
		for l := d.Level; l != ""; l = parentLevel(l) {
			add(store.Folder(l), true)
		}
	}
	slices.SortFunc(out, func(a, b wiki.Path) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// parentLevel returns the level above level: "" above a level of one part.
func parentLevel(level string) string {
	if i := strings.LastIndex(level, "/"); i >= 0 {
		return level[:i]
	}
	return ""
}

// Review returns what waits for the accept of the person, from the same parts as the print of review: each held
// version with the two texts of its changed lines, and the text of each other block.
func (wikiBackend) Review(_ context.Context) (wiki.Review, error) {
	dir, err := storeDir()
	if err != nil {
		return wiki.Review{}, err
	}
	s, err := openStore()
	if err != nil {
		return wiki.Review{}, err
	}
	defer s.Close()
	items, notices, err := reviewParts(s, dir)
	if err != nil {
		return wiki.Review{}, err
	}
	out := wiki.Review{Waiting: make([]wiki.Waiting, 0, len(items)), Notices: notices}
	for _, it := range items {
		item := wiki.Waiting{VersionID: it.versionID, PreviousPath: it.previousPath,
			Path: it.path, Version: it.version, Header: it.header, Notes: it.notes,
			OldName: it.oldName, NewName: it.newName, Old: it.old, New: it.new, Diff: it.lines,
		}
		// JSON replaces invalid bytes. Never show those replacements as a change.
		if !utf8.ValidString(item.New) {
			item.Diff = false
			item.Old, item.New, item.PreviousPath = "", "", ""
			item.Notes = append(item.Notes, "The held text is not valid UTF-8.")
		} else if !utf8.ValidString(item.Old) {
			item.Old, item.PreviousPath, item.OldName = "", "", "/dev/null"
			item.Notes = append(item.Notes, "The accepted text is not valid UTF-8.")
			if item.NewName != "/dev/null" {
				item.Notes = append(item.Notes, "Review shows the whole held text.")
			}
		}
		if item.NewName == "/dev/null" && item.OldName == "/dev/null" {
			item.Diff = false
			item.Notes = append(item.Notes, "No readable accepted text is available for this removal.")
		}
		if !item.Diff {
			// A CLI fallback can promise the whole text even for a removal.
			for i, note := range item.Notes {
				if prefix, ok := strings.CutSuffix(note, ", so it prints whole."); ok {
					item.Notes[i] = prefix + "."
				}
			}
		}
		out.Waiting = append(out.Waiting, item)
	}
	return out, nil
}
