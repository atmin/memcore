package commands

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// runSQLShow prints a document of the SQLite store, an index, or an old version of a document. It prints a
// document as export writes it, and an index as the git store writes its file. It prints each head of a
// document in conflict, after a line that names the head.
func runSQLShow(env Env, args []string) error {
	if len(args) != 1 {
		return usageErr("usage: memcore show <path>[@<version>] | doc:<id>[@<version>], with " + storeSwitch + "=sqlite")
	}
	a, err := parseDocArg(args[0])
	if err != nil {
		return err
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	if a, err = resolveArg(s, a); err != nil {
		return err
	}
	if a.path != "" && a.version == "" {
		text, ok, err := showIndex(s, a.path)
		if err != nil {
			return err
		}
		if ok {
			_, err = io.WriteString(env.Out, text)
			return err
		}
	}
	doc, err := findDoc(s, a)
	if err != nil {
		return err
	}
	if a.version != "" {
		v, err := findVersion(s, doc, a.version)
		if err != nil {
			return err
		}
		return printVersion(env.Out, s, v)
	}
	heads, err := docHeads(s, doc)
	if err != nil {
		return err
	}
	if len(heads) == 1 {
		return printVersion(env.Out, s, heads[0])
	}
	where := a.path
	if where == "" {
		where = docPrefix + doc
	}
	fmt.Fprintf(env.Out, "%s is in conflict: its document %s has %d heads. A version that names all of them as parents ends the conflict.\n",
		where, doc, len(heads))
	for _, h := range heads {
		if h.Forgotten {
			fmt.Fprintf(env.Out, "== %s: forgotten\n", headLine(h))
			continue
		}
		b, err := renderDoc(s, h)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "== %s\n", headLine(h))
		if len(b) > 0 && b[len(b)-1] != '\n' {
			b = append(b, '\n') // the line of the next head starts on a line of its own
		}
		if _, err := env.Out.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// printVersion prints one version: the document as a file, or the line of a forget.
func printVersion(w io.Writer, s *sqlstore.Store, v sqlstore.Version) error {
	if v.Forgotten {
		_, err := io.WriteString(w, forgetText(v))
		return err
	}
	b, err := renderDoc(s, v)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// docHeads returns the heads of the document doc, the newest first.
func docHeads(s *sqlstore.Store, doc string) ([]sqlstore.Version, error) {
	vs, err := s.History(doc)
	if err != nil {
		return nil, err
	}
	named := map[string]bool{}
	for _, v := range vs {
		for _, p := range v.Parents {
			named[p] = true
		}
	}
	var out []sqlstore.Version
	for _, v := range vs {
		if !named[v.ID] {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b sqlstore.Version) int { return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// showIndex returns the text of the index at the path p: the index of a level, or the index of a topic folder
// with the frontmatter of its stored head. It returns false for a path that is no index.
func showIndex(s *sqlstore.Store, p string) (string, bool, error) {
	level, kind, name, err := sqlstore.ParsePath(p)
	switch {
	case errors.Is(err, sqlstore.ErrLevelIndex):
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		level, _ := store.LevelOf(dir)
		ix, err := s.Index(level)
		if err != nil {
			return "", false, err
		}
		if level != "" && len(ix.Lines) == 0 {
			live, err := hasLiveHead(s, level)
			if err != nil {
				return "", false, err
			}
			if !live {
				return "", false, noDocument(p) // a level with no document has no index
			}
		}
		return store.Render(ix), true, nil
	case err != nil || kind != "topic":
		return "", false, nil
	}
	folder, topic, _ := strings.Cut(name, "/")
	docKind := "memory"
	if folder == "notes" {
		docKind = "note"
	}
	ix, err := s.TopicIndex(level, docKind, topic)
	if errors.Is(err, sqlstore.ErrNotFound) {
		return "", false, nil // findDoc reports the forgotten or missing index
	}
	if err != nil {
		return "", false, err
	}
	h, err := s.Head(level, kind, name)
	var conflict *sqlstore.ConflictError
	if errors.As(err, &conflict) {
		return "", false, nil // runSQLShow prints the heads in conflict
	}
	if err != nil {
		return "", false, err
	}
	text, err := topicFrom(s, h, ix)
	if err != nil {
		return "", false, err
	}
	return text, true, nil
}

// topicText returns the text of the topic index of the head h, as show prints it: the frontmatter of its
// stored body, and the list that the index of its topic folder gives.
func topicText(s *sqlstore.Store, h sqlstore.Version) (string, error) {
	folder, topic, _ := strings.Cut(h.Name, "/")
	docKind := "memory"
	if folder == "notes" {
		docKind = "note"
	}
	ix, err := s.TopicIndex(h.Level, docKind, topic)
	if err != nil {
		return "", err
	}
	return topicFrom(s, h, ix)
}

// topicFrom returns the text of the topic index of the head h with the lines of ix.
func topicFrom(s *sqlstore.Store, h sqlstore.Version, ix store.Index) (string, error) {
	b, err := s.Body(h.Body)
	if err != nil {
		return "", err
	}
	return store.RenderTopicFrom(b, ix)
}

// hasLiveHead reports whether the level holds a head that is not forgotten, such as a helper, which gives no line
// in its index.
func hasLiveHead(s *sqlstore.Store, level string) (bool, error) {
	hs, err := s.HeadsAt([]string{level})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(hs, func(h sqlstore.Version) bool { return !h.Forgotten }), nil
}
