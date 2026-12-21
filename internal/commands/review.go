package commands

import (
	"errors"
	"fmt"
	"github.com/atmin/git-ribbon/textdiff"
	"io"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/sqlstore"
)

// nothingToReview is the print of review when nothing waits for the person.
const nothingToReview = "Nothing waits for a review.\n"

// runReview prints what waits for the person in the SQLite store: each head of a kind that waits that is not
// accepted, with its changes against the accepted version of its document, each conflict, each object that the
// last sync refused, and the line about old undelivered versions. It prints one line when nothing waits.
func runReview(env Env, args []string) error {
	if len(args) != 0 {
		return usageErr("usage: memcore review")
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	text, err := reviewText(s, dir)
	if err != nil {
		return err
	}
	_, err = io.WriteString(env.Out, text)
	return err
}

// reviewText returns the print of review of the store s in the folder dir. A blank line parts its blocks.
func reviewText(s *sqlstore.Store, dir string) (string, error) {
	items, notices, err := reviewParts(s, dir)
	if err != nil {
		return "", err
	}
	var blocks []string
	for _, it := range items {
		blocks = append(blocks, it.text())
	}
	blocks = append(blocks, notices...)
	if len(blocks) == 0 {
		return nothingToReview, nil
	}
	return strings.Join(blocks, "\n"), nil
}

// reviewParts returns the parts of review of the store s in the folder dir: an item for each held head, and the
// text of each other block: the conflicts, the objects that the last sync refused, and the line about old
// undelivered versions. review and the wiki read the same parts.
func reviewParts(s *sqlstore.Store, dir string) ([]reviewItem, []string, error) {
	acs, err := s.AcceptedConflicts()
	if err != nil {
		return nil, nil, err
	}
	us, err := s.Unaccepted()
	if err != nil {
		return nil, nil, err
	}
	var items []reviewItem
	for _, h := range us {
		it, err := reviewHead(s, h, acs)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, it)
	}
	var notices []string
	cs, err := s.Conflicts()
	if err != nil {
		return nil, nil, err
	}
	if cs = append(cs, acs...); len(cs) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "The store has %d conflicts:\n", len(cs))
		for _, c := range cs {
			fmt.Fprintf(&b, "- %s.\n", (&sqlstore.ConflictError{Conflict: c}).Error())
		}
		notices = append(notices, b.String())
	}
	refused, err := s.Refused()
	if err != nil {
		return nil, nil, err
	}
	if len(refused) > 0 {
		var b strings.Builder
		noun := "objects"
		if len(refused) == 1 {
			noun = "object"
		}
		fmt.Fprintf(&b, "The last sync refused %d %s:\n", len(refused), noun)
		for _, o := range refused {
			fmt.Fprintf(&b, "- %s, with the class %s\n", o.Key, o.Class)
		}
		notices = append(notices, b.String())
	}
	line, err := undeliveredNotice(s, dir)
	if err != nil {
		return nil, nil, err
	}
	if line != "" {
		notices = append(notices, line+"\n")
	}
	return items, notices, nil
}

// reviewItem is the part of review for one held head.
type reviewItem struct {
	versionID, previousPath string
	path                    string   // the path of the head in the store, or "" when it has none
	version                 string   // the first 12 characters of the id of the head, for display
	header                  string   // the first line, which names the head as history does
	notes                   []string // a line for each change that the changed lines do not show
	// oldName, newName, old and new are the texts of the changed lines and their names. old is the accepted
	// version, or none.
	oldName, newName string
	old, new         string
	lines            bool // the block prints the changed lines; false when the body of the head is unreadable
}

// text returns the block of review for the item: the first line, the notes, and the changed lines.
func (it reviewItem) text() string {
	var b strings.Builder
	b.WriteString(it.header + "\n")
	for _, n := range it.notes {
		b.WriteString(n + "\n")
	}
	if it.lines {
		b.WriteString(textdiff.Compare(it.old, it.new).Unified(it.oldName, it.newName))
	}
	return b.String()
}

// reviewHead returns the item of review for the unaccepted head h: a line that names it as history does, a note
// for each change that the changed lines do not show, and the texts of the changed lines against the accepted
// version of its document. A forget removes every line. A document with no accepted version, with an accepted
// version in a conflict of acs, or with an accepted version whose body is unreadable changes from no text. A head
// whose body is unreadable has no changed lines.
func reviewHead(s *sqlstore.Store, h sqlstore.Version, acs []sqlstore.Conflict) (reviewItem, error) {
	it := reviewItem{
		version: h.ID[:12], versionID: h.ID,
		header: fmt.Sprintf("%s has a version that is not accepted: %s", versionPath(h), versionLabel(h)),
	}
	if p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name); err == nil {
		it.path = p
	}
	note := func(format string, a ...any) { it.notes = append(it.notes, fmt.Sprintf(format, a...)) }
	as, err := s.AcceptedOf(h.Doc)
	if err != nil {
		return reviewItem{}, err
	}
	var base *sqlstore.Version
	if conflict := conflictOf(h.Doc, acs); len(conflict) > 0 {
		note("Its document is in a conflict of the accepted versions %s, so it prints whole.", strings.Join(conflict, ", "))
	} else if len(as) == 0 {
		note("Its document has no accepted version.")
	} else {
		base = &as[0] // a document with two or more accepted versions is in a conflict of acs
	}
	if base != nil && base.Forgotten {
		note("Its accepted version %s forgets the document, so it prints whole.", base.ID)
		base = nil
	}
	it.newName = versionPath(h) + "@" + h.ID[:12]
	if h.Forgotten {
		note("It forgets the document.")
		it.newName = "/dev/null"
	} else {
		it.new, err = versionText(s, h)
		if what, ok := unreadable(err); ok {
			note("Its body %s.", what)
			return it, nil
		} else if err != nil {
			return reviewItem{}, err
		}
	}
	it.lines = true
	it.oldName = "/dev/null"
	switch {
	case base == nil:
		if h.Exec && !h.Forgotten {
			note("It sets the executable flag.")
		}
	default:
		if from := versionPath(*base); from != versionPath(h) && !h.Forgotten {
			note("It moves the document from %s.", from)
		}
		if base.Exec != h.Exec && !h.Forgotten {
			note("%s", map[bool]string{true: "It sets the executable flag.", false: "It clears the executable flag."}[h.Exec])
		}
		a, err := versionText(s, *base)
		if what, ok := unreadable(err); ok {
			note("Its accepted version %s has a body that %s, so it prints whole.", base.ID, what)
		} else if err != nil {
			return reviewItem{}, err
		} else {
			it.previousPath, _ = sqlstore.PathOf(base.Level, base.Kind, base.Name)
			it.old, it.oldName = a, versionPath(*base)+"@"+base.ID[:12]
		}
	}
	return it, nil
}

// conflictOf returns the ids of the versions of each conflict of acs that holds an accepted version of the
// document doc, or none.
func conflictOf(doc string, acs []sqlstore.Conflict) []string {
	var ids []string
	for _, c := range acs {
		if !slices.ContainsFunc(c.Heads, func(v sqlstore.Version) bool { return v.Doc == doc }) {
			continue
		}
		for _, v := range c.Heads {
			if !slices.Contains(ids, v.ID) {
				ids = append(ids, v.ID)
			}
		}
	}
	return ids
}

// unreadable says why a body cannot be read, and reports whether err is such a reason: a purged body, or a body
// that has not arrived.
func unreadable(err error) (string, bool) {
	switch {
	case errors.Is(err, sqlstore.ErrPurged):
		return "is purged", true
	case errors.Is(err, sqlstore.ErrNotFound):
		return "has not arrived", true
	}
	return "", false
}
