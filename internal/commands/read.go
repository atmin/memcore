package commands

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// openStore opens the SQLite store in its folder: $MEMCORE_HOME, or ~/.memcore.
func openStore() (*sqlstore.Store, error) {
	dir, err := storeDir()
	if err != nil {
		return nil, err
	}
	return sqlstore.Open(dir)
}

// renderDoc returns a version of a document as a file: Render of the version, with the sessions of its document
// put back. export writes it, and show prints it.
func renderDoc(s *sqlstore.Store, v sqlstore.Version) ([]byte, error) {
	b, err := s.Render(v)
	if err != nil {
		return nil, err
	}
	sessions, err := s.Sessions(v.Doc)
	if err != nil {
		return nil, err
	}
	return withSessions(v.Kind, b, sessions), nil
}

// withSessions puts the session list of a memory, a plan or a note last into its frontmatter. A document with
// no session gets no key sessions.
func withSessions(kind string, body []byte, sessions []string) []byte {
	if len(sessions) == 0 || !slices.Contains([]string{"memory", "plan", "note"}, kind) || !store.HasFrontmatter(string(body)) {
		return body
	}
	lines := strings.SplitAfter(string(body), "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \r\n") != "---" {
			continue
		}
		fm := store.Frontmatter{Keys: []string{"sessions"}, Lists: map[string][]string{"sessions": sessions}}
		list := strings.TrimSuffix(strings.TrimPrefix(string(fm.Bytes()), "---\n"), "---\n")
		if strings.HasSuffix(lines[0], "\r\n") {
			list = strings.ReplaceAll(list, "\n", "\r\n")
		}
		return []byte(strings.Join(lines[:i], "") + list + strings.Join(lines[i:], ""))
	}
	return body
}

// docArg is the argument of show and history: a path of a tree, or a document by its id, with an optional
// version reference after @.
type docArg struct {
	arg     string // the argument as given
	path    string // the clean path, or "" for doc:<id>
	doc     string // the id of the document after doc:, or its first characters
	version string // the version reference after @, or ""
	literal string // the whole argument as a clean path, when it ends in @ and hex; resolveArg prefers it
	session string // the id after session:, which names a transcript of the archive, or ""
	refErr  error  // the error of a reference that breaks its rule; resolveArg returns it
}

// docPrefix is the prefix of an argument that names a document by its id.
const docPrefix = "doc:"

// sessionPrefix is the prefix of an argument of show that names a transcript of the archive: by its key, or by a
// prefix of its session.
const sessionPrefix = "session:"

// minRef is the least count of characters of an id that a reference holds.
const minRef = 6

var hexText = regexp.MustCompile(`^[0-9a-f]+$`)

// parseDocArg reads the argument of show or history: <path>[@<version>], doc:<id>[@<version>] or session:<id>.
// A text after the last @ is a version reference only when it is lower-case hex. A path may end in @ and hex
// too, so parseDocArg keeps the whole argument as a path, and resolveArg prefers it when it holds a document.
// session:<id> names a transcript, which only show prints.
func parseDocArg(arg string) (docArg, error) {
	a := docArg{arg: arg}
	if id, ok := strings.CutPrefix(arg, sessionPrefix); ok {
		if id == "" {
			return a, inputErrf("%s names no transcript: session:<id> takes the key of a transcript, or a prefix of its session", arg)
		}
		a.session = id
		return a, nil
	}
	rest := arg
	if i := strings.LastIndex(rest, "@"); i >= 0 && hexText.MatchString(rest[i+1:]) {
		if !strings.HasPrefix(rest, docPrefix) {
			if p, err := cleanPath(rest); err == nil {
				a.literal = p
			}
		}
		a.version, a.refErr = parseRef(rest[i+1:])
		rest = rest[:i]
	}
	if id, ok := strings.CutPrefix(rest, docPrefix); ok {
		if !hexText.MatchString(id) || len(id) < minRef || len(id) > 32 {
			return a, inputErrf("%s names no document: doc:<id> takes a document id, or its first %d characters or more", rest, minRef)
		}
		a.doc = id
		return a, nil
	}
	p, err := cleanPath(rest)
	if err != nil {
		return a, err
	}
	a.path = p
	return a, nil
}

// resolveArg settles an argument that ends in @ and hex. The whole argument is a path when a head lies at that
// path. Otherwise the text after @ is a version reference, and resolveArg returns its error when it has one.
func resolveArg(s *sqlstore.Store, a docArg) (docArg, error) {
	if a.literal != "" {
		held, err := holdsDoc(s, a.literal)
		if err != nil {
			return a, err
		}
		if held {
			return docArg{arg: a.arg, path: a.literal}, nil
		}
	}
	if a.refErr != nil {
		return a, a.refErr
	}
	return a, nil
}

// holdsDoc reports whether a head, live or forgotten, lies at the path p of a document.
func holdsDoc(s *sqlstore.Store, p string) (bool, error) {
	level, kind, name, err := sqlstore.ParsePath(p)
	if err != nil {
		return false, nil
	}
	hs, err := s.HeadsAt([]string{level})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(hs, func(h sqlstore.Version) bool { return h.Kind == kind && h.Name == name }), nil
}

// parseRef checks a version reference: lower-case hex, with 6 to 64 characters.
func parseRef(ref string) (string, error) {
	if !hexText.MatchString(ref) || len(ref) < minRef || len(ref) > 64 {
		return "", inputErrf("the version reference %s holds %d characters: a reference is a version id or its first %d characters or more, in lower-case hex", ref, len(ref), minRef)
	}
	return ref, nil
}

// noDocument is the error of a path that holds no document. A path with no slash may also be the name of a memory,
// so its error names both readings.
func noDocument(p string) error {
	if !strings.Contains(p, "/") {
		return inputErrf("no memory has the name %s, and no document lies at the path %s: memcore orient lists the documents", p, p)
	}
	return inputErrf("no document at %s: memcore orient lists the documents", p)
}

// nameArg settles a path with no slash that is the name of a memory: it sets the path of a to the path of that
// memory, and keeps the version of a. A memory in a topic folder goes by the last part of its name. It takes the
// one document with a live head of the name, and with none, the one document with a forgotten head of the name, as
// findDoc does for a path. Several documents give an error that names each path and id. With no memory of the name,
// it returns a as it is.
func nameArg(s *sqlstore.Store, a docArg) (docArg, error) {
	if a.path == "" || strings.Contains(a.path, "/") {
		return a, nil
	}
	hs, err := s.Heads()
	if err != nil {
		return a, err
	}
	live, forgotten := map[string]sqlstore.Version{}, map[string]sqlstore.Version{}
	for _, h := range hs {
		if h.Kind != "memory" || path.Base(h.Name) != a.path {
			continue
		}
		if h.Forgotten {
			forgotten[h.Doc] = h
		} else {
			live[h.Doc] = h
		}
	}
	group := live
	if len(group) == 0 {
		group = forgotten
	}
	type found struct{ path, doc string }
	var all []found
	for doc, h := range group {
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			return a, fmt.Errorf("place the version %s in a tree: %w", h.ID, err)
		}
		if !slices.ContainsFunc(all, func(f found) bool { return f.doc == doc }) {
			all = append(all, found{p, doc})
		}
	}
	switch len(all) {
	case 0:
		return a, nil
	case 1:
		a.path = all[0].path
		return a, nil
	}
	slices.SortFunc(all, func(x, y found) int { return cmp.Or(strings.Compare(x.path, y.path), strings.Compare(x.doc, y.doc)) })
	named := make([]string, len(all))
	for i, f := range all {
		named[i] = f.path + " (" + docPrefix + f.doc + ")"
	}
	return a, inputErrf("the name %s names %d memories: %s; memcore show %s<id> prints one", a.path, len(all), series(named), docPrefix)
}

// findDoc returns the document that a names, by design item 7 of the plan sqlite-reads:
//   - doc:<id> names the one document whose id starts with the given characters;
//   - a path names the one document with a live head at the path;
//   - with no live head at the path, it names the one document with a forgotten head there.
//
// In every other case with more than one document, it lists their ids.
func findDoc(s *sqlstore.Store, a docArg) (string, error) {
	if a.doc != "" {
		return docByID(s, a.doc)
	}
	level, kind, name, err := sqlstore.ParsePath(a.path)
	if errors.Is(err, sqlstore.ErrLevelIndex) {
		return "", inputErrf("%s is the index of a level, which is no document", a.path)
	}
	if err != nil {
		if folder, ferr := isFolder(s, a.path); ferr != nil {
			return "", ferr
		} else if folder {
			return "", inputErrf("%s is a folder: memcore show %s prints its index", a.path, path.Join(a.path, "README.md"))
		}
		return "", noDocument(a.path)
	}
	live, forgotten, err := docsAtPath(s, level, kind, name)
	if err != nil {
		return "", err
	}
	return docAt(a.path, live, forgotten)
}

// docAt returns the document that the path p names, from the documents with a live and a forgotten head there, as
// docsAtPath gives them: the one live document, or with none, the one forgotten document. Every other case is an
// input error.
func docAt(p string, live, forgotten []string) (string, error) {
	switch {
	case len(live) == 1:
		return live[0], nil
	case len(live) == 0 && len(forgotten) == 1:
		return forgotten[0], nil
	case len(live) == 0 && len(forgotten) == 0:
		return "", noDocument(p)
	}
	docs := slices.Clone(live)
	if len(docs) == 0 {
		docs = slices.Clone(forgotten)
	}
	slices.Sort(docs)
	return "", inputErrf("%d documents hold %s, so the path names none of them: name one as doc:<id>, of %s", len(docs), p, strings.Join(docs, ", "))
}

// docsAtPath returns the ids of the documents with a head at the path of level, kind and name, each once, in the
// order of HeadsAt. live holds each document with a head there that is not a forget, and forgotten each document
// with a forget there. A document with both heads is in both.
func docsAtPath(s *sqlstore.Store, level, kind, name string) (live, forgotten []string, err error) {
	hs, err := s.HeadsAt([]string{level})
	if err != nil {
		return nil, nil, err
	}
	for _, h := range hs {
		if h.Kind != kind || h.Name != name {
			continue
		}
		if h.Forgotten {
			if !slices.Contains(forgotten, h.Doc) {
				forgotten = append(forgotten, h.Doc)
			}
		} else if !slices.Contains(live, h.Doc) {
			live = append(live, h.Doc)
		}
	}
	return live, forgotten, nil
}

// docByID returns the one document whose id starts with prefix.
func docByID(s *sqlstore.Store, prefix string) (string, error) {
	hs, err := s.Heads()
	if err != nil {
		return "", err
	}
	var docs []string
	for _, h := range hs {
		if strings.HasPrefix(h.Doc, prefix) && !slices.Contains(docs, h.Doc) {
			docs = append(docs, h.Doc)
		}
	}
	switch len(docs) {
	case 0:
		return "", inputErrf("no document has an id that starts with %s", prefix)
	case 1:
		return docs[0], nil
	}
	slices.Sort(docs)
	return "", inputErrf("%d documents have an id that starts with %s: %s", len(docs), prefix, strings.Join(docs, ", "))
}

// isFolder reports whether p is a folder of a tree of the store: the path of a document that is not forgotten
// starts with p and a slash.
func isFolder(s *sqlstore.Store, p string) (bool, error) {
	hs, err := s.Heads()
	if err != nil {
		return false, err
	}
	for _, h := range hs {
		if h.Forgotten {
			continue
		}
		hp, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			continue
		}
		if strings.HasPrefix(hp, p+"/") {
			return true, nil
		}
	}
	return false, nil
}

// findVersion returns the one version of the document doc whose id starts with ref. A reference that fits no
// version, or more than one, is an error that lists the versions.
func findVersion(s *sqlstore.Store, doc, ref string) (sqlstore.Version, error) {
	vs, err := s.History(doc)
	if err != nil {
		return sqlstore.Version{}, err
	}
	var fit []sqlstore.Version
	for _, v := range vs {
		if strings.HasPrefix(v.ID, ref) {
			fit = append(fit, v)
		}
	}
	if len(fit) == 1 {
		return fit[0], nil
	}
	list := vs
	what := "no version"
	if len(fit) > 1 {
		list, what = fit, fmt.Sprintf("%d versions", len(fit))
	}
	var lines []string
	for _, v := range list {
		lines = append(lines, "  "+headLine(v))
	}
	return sqlstore.Version{}, inputErrf("the reference %s fits %s of the document %s. The versions:\n%s", ref, what, doc, strings.Join(lines, "\n"))
}

// headLine names a version: its id, its time and its machine.
func headLine(v sqlstore.Version) string {
	return fmt.Sprintf("%s, %s, on the machine %s", v.ID, versionTime(v.Time), v.Machine)
}

// versionTime writes the time of a version, in nanoseconds since the Unix epoch, in UTC to the second.
func versionTime(t int64) string {
	return time.Unix(0, t).UTC().Format(time.RFC3339)
}

// forgetText is the print of a version that forgets its document.
func forgetText(v sqlstore.Version) string {
	return fmt.Sprintf("The version %s forgets the document %s.\n", v.ID, v.Doc)
}
