package commands

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/sqlstore"
)

// nothingToReview is the print of review when nothing waits for the person.
const nothingToReview = "Nothing waits for a review.\n"

// runSQLReview prints what waits for the person in the SQLite store: each head of a kind that waits that is not
// accepted, with its changes against the accepted version of its document, each conflict, each object that the
// last sync refused, and the line about old undelivered versions. It prints one line when nothing waits.
func runSQLReview(env Env, args []string) error {
	if len(args) != 0 {
		return usageErr("usage: memcore review, with " + storeSwitch + "=sqlite")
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
	var blocks []string
	acs, err := s.AcceptedConflicts()
	if err != nil {
		return "", err
	}
	us, err := s.Unaccepted()
	if err != nil {
		return "", err
	}
	for _, h := range us {
		b, err := reviewHead(s, h, acs)
		if err != nil {
			return "", err
		}
		blocks = append(blocks, b)
	}
	cs, err := s.Conflicts()
	if err != nil {
		return "", err
	}
	if cs = append(cs, acs...); len(cs) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "The store has %d conflicts:\n", len(cs))
		for _, c := range cs {
			fmt.Fprintf(&b, "- %s.\n", (&sqlstore.ConflictError{Conflict: c}).Error())
		}
		blocks = append(blocks, b.String())
	}
	refused, err := s.Refused()
	if err != nil {
		return "", err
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
		blocks = append(blocks, b.String())
	}
	line, err := undeliveredNotice(s, dir)
	if err != nil {
		return "", err
	}
	if line != "" {
		blocks = append(blocks, line+"\n")
	}
	if len(blocks) == 0 {
		return nothingToReview, nil
	}
	return strings.Join(blocks, "\n"), nil
}

// reviewHead returns the block of review for the unaccepted head h: a line that names it as history does, a line
// for each change that the changed lines do not show, and the changed lines against the accepted version of its
// document. A forget prints the lines that it removes. A document with no accepted version, with an accepted
// version in a conflict of acs, or with an accepted version whose body is unreadable prints whole. A head whose
// body is unreadable prints no lines.
func reviewHead(s *sqlstore.Store, h sqlstore.Version, acs []sqlstore.Conflict) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s has a version that is not accepted: %s\n", versionPath(h), versionLabel(h))
	as, err := s.AcceptedOf(h.Doc)
	if err != nil {
		return "", err
	}
	var base *sqlstore.Version
	if conflict := conflictOf(h.Doc, acs); len(conflict) > 0 {
		fmt.Fprintf(&b, "Its document is in a conflict of the accepted versions %s, so it prints whole.\n", strings.Join(conflict, ", "))
	} else if len(as) == 0 {
		b.WriteString("Its document has no accepted version.\n")
	} else {
		base = &as[0] // a document with two or more accepted versions is in a conflict of acs
	}
	if base != nil && base.Forgotten {
		fmt.Fprintf(&b, "Its accepted version %s forgets the document, so it prints whole.\n", base.ID)
		base = nil
	}
	var lines []string
	newName := versionPath(h) + "@" + h.ID[:12]
	if h.Forgotten {
		b.WriteString("It forgets the document.\n")
		newName = "/dev/null"
	} else {
		lines, err = versionLines(s, h)
		if what, ok := unreadable(err); ok {
			fmt.Fprintf(&b, "Its body %s.\n", what)
			return b.String(), nil
		} else if err != nil {
			return "", err
		}
	}
	oldName := "/dev/null"
	var old []string
	switch {
	case base == nil:
		if h.Exec && !h.Forgotten {
			b.WriteString("It sets the executable flag.\n")
		}
	default:
		if from := versionPath(*base); from != versionPath(h) && !h.Forgotten {
			fmt.Fprintf(&b, "It moves the document from %s.\n", from)
		}
		if base.Exec != h.Exec && !h.Forgotten {
			b.WriteString(map[bool]string{true: "It sets the executable flag.\n", false: "It clears the executable flag.\n"}[h.Exec])
		}
		a, err := versionLines(s, *base)
		if what, ok := unreadable(err); ok {
			fmt.Fprintf(&b, "Its accepted version %s has a body that %s, so it prints whole.\n", base.ID, what)
		} else if err != nil {
			return "", err
		} else {
			old, oldName = a, versionPath(*base)+"@"+base.ID[:12]
		}
	}
	b.WriteString(unified(oldName, newName, old, lines))
	return b.String(), nil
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
