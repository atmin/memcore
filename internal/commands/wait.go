package commands

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/store"
)

// waitPoll is the pause between two reads of the note. Tests shorten it.
var waitPoll = time.Second

// runWait blocks until a post of a note addresses the participant, then prints each unread post.
// It takes no write lock and makes no commit. Its only write is the file of its mark.
func runWait(env Env, args []string) error {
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
	repo, err := openRepo()
	if err != nil {
		return err
	}
	// The note resolves on the tip of main, as each round reads it. A fold checks out older commits, so the
	// working tree can lack a note that main holds.
	rel, err := cleanPath(pos[0])
	if err != nil {
		return err
	}
	if err := checkNote(rel); err != nil {
		return err
	}
	if _, err := store.Git(repo, "cat-file", "-e", "refs/heads/main:"+rel); err != nil {
		return inputErrf("no document at %s on main: memcore orient lists the documents, and memcore draft note starts a note", pos[0])
	}
	env.event().Paths = []string{rel}
	markFile := filepath.Join(store.StateDir(repo), "waits", *as, filepath.FromSlash(rel))

	deadline := time.Now().Add(time.Duration(*limit) * time.Second)
	for {
		mark, err := readMark(markFile)
		if err != nil {
			return err
		}
		// The tip of main holds only committed posts, and a rebase moves it only at its end.
		text, err := store.Git(repo, "show", "refs/heads/main:"+rel)
		if err != nil {
			text = ""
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

// wakes returns the index of the first unread post, and whether an unread post by another participant
// addresses the participant. The unread posts come after the last post whose heading is the mark. Without
// such a post, they come after the last post of the participant, and without one either, every post is unread.
func wakes(posts []store.Post, as, mark string) (int, bool) {
	first, found := 0, false
	if mark != "" {
		for i := len(posts) - 1; i >= 0; i-- {
			if posts[i].Heading() == mark {
				first, found = i+1, true
				break
			}
		}
	}
	if !found {
		for i := len(posts) - 1; i >= 0; i-- {
			if posts[i].Author == as {
				first = i + 1
				break
			}
		}
	}
	for _, p := range posts[first:] {
		if p.Author != as && slices.Contains(p.To, as) {
			return first, true
		}
	}
	return first, false
}

// readMark returns the heading in the file of a mark, or "" when the file does not exist.
func readMark(file string) (string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the mark of wait: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// writeMark writes the heading of the last printed post to the file of a mark, through a temporary file
// with mode 0600, as writeState does.
func writeMark(file, heading string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("write the mark of wait: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".wait-*")
	if err != nil {
		return fmt.Errorf("write the mark of wait: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("write the mark of wait: %w", err)
	}
	if _, err := tmp.WriteString(heading + "\n"); err != nil {
		tmp.Close()
		return fmt.Errorf("write the mark of wait: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write the mark of wait: %w", err)
	}
	if err := os.Rename(tmp.Name(), file); err != nil {
		return fmt.Errorf("write the mark of wait: %w", err)
	}
	return nil
}
