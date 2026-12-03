package commands

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// runSQLWait blocks until a post of the head of a note of the SQLite store addresses the participant, then prints
// each unread post, as runWait does. It takes the input of runWait. It opens the store once, and reads the head of
// the note and its body in each round. Its mark is the file waits/<participant>/<path of the note> in the folder of
// the store, and it writes no version. A note in conflict ends the wait with the error of the conflict, and a purged
// body ends it with an error that says so. It starts no sync while it blocks, and runs no git.
func runSQLWait(env Env, args []string) error {
	const usage = "usage: memcore wait <note> --as <participant> [--limit <seconds>]"
	flags := flag.NewFlagSet("wait", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	as := flags.String("as", "", "the participant who waits")
	limit := flags.Int("limit", 100, "the seconds to wait")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return usageErr(err.Error() + ": " + usage)
	}
	if len(pos) != 1 || *as == "" {
		return usageErr(usage)
	}
	if *limit < 1 || *limit > 3600 {
		return inputErrf("--limit is a number of seconds from 1 to 3600, not %d", *limit)
	}
	if err := checkParticipants(*as); err != nil {
		return err
	}
	rel, err := cleanPath(pos[0])
	if err != nil {
		return err
	}
	if err := checkNote(rel); err != nil {
		return err
	}
	env.event().Paths = []string{rel}
	level, kind, name, err := sqlstore.ParsePath(rel)
	if err != nil {
		return noDocument(rel)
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
	if _, err := storeNoteText(s, rel, level, kind, name); errors.Is(err, sqlstore.ErrNotFound) {
		return inputErrf("no document at %s in the store: memcore orient lists the documents, and memcore draft note starts a note", pos[0])
	} else if err != nil {
		return err
	}
	markFile := filepath.Join(dir, "waits", *as, filepath.FromSlash(rel))

	deadline := time.Now().Add(time.Duration(*limit) * time.Second)
	for {
		mark, err := readMark(markFile)
		if err != nil {
			return err
		}
		// A forgotten note holds no post, as a note that main lacks on the git store.
		text, err := storeNoteText(s, rel, level, kind, name)
		if errors.Is(err, sqlstore.ErrNotFound) {
			text, err = "", nil
		}
		if err != nil {
			return err
		}
		posts := store.Posts(text)
		if first, ok := wakes(posts, *as, mark); ok {
			out := strings.Join(strings.Split(text, "\n")[posts[first].Line:], "\n")
			if !strings.HasSuffix(out, "\n") {
				out += "\n"
			}
			if _, err := io.WriteString(env.Out, out); err != nil {
				return fmt.Errorf("print the posts: %w", err)
			}
			return writeMark(markFile, posts[len(posts)-1].Heading())
		}
		if !time.Now().Before(deadline) {
			fmt.Fprintf(env.Out, "No post for %s in %d seconds. Run the command again to keep waiting.\n", *as, *limit)
			return nil
		}
		time.Sleep(waitPoll)
	}
}

// storeNoteText returns the body of the head of the note at rel, the path of level, kind and name. It returns
// sqlstore.ErrNotFound when no live head lies there, the error of a conflict, and an error for a purged body.
func storeNoteText(s *sqlstore.Store, rel, level, kind, name string) (string, error) {
	h, err := s.Head(level, kind, name)
	var conflict *sqlstore.ConflictError
	switch {
	case errors.As(err, &conflict) && conflict.Type == sqlstore.ConflictOfHeads:
		return "", fmt.Errorf("%s is in conflict, so wait ends: %w. memcore revise %s --reason <text> ends it", rel, err, rel)
	case errors.As(err, &conflict):
		return "", fmt.Errorf("%s is in conflict, so wait ends: %w", rel, err) // the error names the move or the forget that ends it
	case err != nil:
		return "", err
	}
	b, err := s.Body(h.Body)
	if errors.Is(err, sqlstore.ErrPurged) {
		return "", inputErrf("the body of %s is purged, so wait ends: memcore revise %s --reason <text> gives it a new body", rel, rel)
	}
	if errors.Is(err, sqlstore.ErrNotFound) {
		return "", fmt.Errorf("the body of %s has not arrived, so wait ends: a sync fetches it", rel) // no missing note
	}
	if err != nil {
		return "", err
	}
	return string(b), nil
}
