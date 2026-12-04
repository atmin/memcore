package commands

import (
	"errors"
	"fmt"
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
