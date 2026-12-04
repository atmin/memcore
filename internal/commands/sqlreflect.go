package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
	"github.com/atmin/memcore/internal/thinking"
)

// storeAnswersFile holds the answers to the corrections, in the folder of the store. It does not sync.
const storeAnswersFile = "answers.jsonl"

// archiveText returns a transcript of the archive as a trimmed transcript: the header line, and one line of JSON for
// each line. It encodes as archive.EncodeTranscript does, without the two first lines of an object.
func archiveText(h archive.Header, lines []archive.Line) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(h) // a struct of strings always encodes
	for _, l := range lines {
		enc.Encode(l)
	}
	return b.String()
}

// storeReflectUnits returns the transcripts of the archive that a reflect pass judges now, by the oldest start of
// their sessions first. A transcript is due when all of these hold:
//   - Its key is the key of a main session, or of a version beside it.
//   - The use log of the store holds a start of its session.
//   - No record holds its key, or the newest record of its key holds fewer lines.
//   - Its last line has a time, older than settled.
//   - Its header does not hold the source exec.
//
// The unit takes its level from the start of the session. Its directory comes from that start for Claude Code,
// and from the header for Codex.
func storeReflectUnits(a *archive.Archive, events []Event, records []reflectRecord, now time.Time) ([]reflectUnit, error) {
	lasts, err := a.LastLines()
	if err != nil {
		return nil, err
	}
	starts := sessionStarts(events)
	done := map[string]int{} // the lines of the newest record of each key
	for _, r := range records {
		done[r.File] = r.Lines
	}
	var units []reflectUnit
	for _, l := range lasts {
		agent, session, ok := sessionOf(l.Key)
		if !ok {
			continue
		}
		start, ok := starts[agent][session]
		if !ok {
			continue
		}
		if n, judged := done[l.Key]; judged && n >= l.Lines {
			continue
		}
		last, err := time.Parse(time.RFC3339, l.Time)
		if err != nil || now.Sub(last) < settled || l.Source == "exec" {
			continue
		}
		dir := start.Dir
		if agent == "codex" {
			dir = ""
			if l.Dir != "" {
				dir = tilde(l.Dir)
			}
		}
		units = append(units, reflectUnit{Session: session, File: l.Key, Dir: dir, Level: start.Level, Start: eventTime(start)})
	}
	sortUnits(units)
	return units, nil
}

// storeHeadsAt returns the heads of the memories on the path of a level at the time at, in nanoseconds: the newest
// head of each path that is no forget. The level is as the use log holds it, ~ or ~/<level>.
func storeHeadsAt(s *sqlstore.Store, level string, at int64) ([]sqlstore.Version, error) {
	rel := strings.TrimPrefix(strings.TrimPrefix(level, "~"), "/")
	hs, err := s.HeadsAsOf(store.Path(rel), at)
	if err != nil {
		return nil, err
	}
	var out []sqlstore.Version
	seen := map[[3]string]bool{}
	for _, h := range hs { // the newest head of a path comes first
		key := [3]string{h.Level, h.Kind, h.Name}
		// A forget leaves out its document, and never hides another document at the same path.
		if h.Kind != "memory" || h.Forgotten || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, h)
	}
	return out, nil
}

// storeMemories returns the memories on the path of a level at the time at, in nanoseconds, by storeHeadsAt. It
// skips a body that is purged or has not arrived.
func storeMemories(s *sqlstore.Store, level string, at int64) ([]thinking.Memory, error) {
	hs, err := storeHeadsAt(s, level, at)
	if err != nil {
		return nil, err
	}
	return renderMemories(s, hs)
}

// renderMemories returns the memories of the heads hs. It skips a body that is purged or has not arrived.
func renderMemories(s *sqlstore.Store, hs []sqlstore.Version) ([]thinking.Memory, error) {
	var memories []thinking.Memory
	for _, h := range hs {
		b, err := s.Render(h)
		if errors.Is(err, sqlstore.ErrPurged) || errors.Is(err, sqlstore.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			continue
		}
		text := string(b)
		m := thinking.Memory{Path: p, Body: text}
		if fm, body, err := store.ParseFrontmatter(strings.NewReader(text)); err == nil {
			m.Description, m.Body = fm.Values["description"], strings.TrimSpace(body)
		}
		memories = append(memories, m)
	}
	return memories, nil
}

// headGroup holds the corrections that saw the same heads, in their original order. A group of before holds the
// corrections from before memcore saw the session, and goes to no judge.
type headGroup struct {
	before      bool
	heads       []sqlstore.Version
	corrections []thinking.Correction
	indices     []int
	latest      time.Time
}

// nearest returns the memories of the group that the judge gets, as seenGroup.nearest chooses them.
func (g headGroup) nearest(memories []thinking.Memory, events []Event, session string) []thinking.Memory {
	return nearestMemories(g.corrections, memories, readPaths(events, session, g.latest))
}

// firstSeen returns the time of the oldest event of a session in the use log, and false when it holds none.
func firstSeen(events []Event, session string) (time.Time, bool) {
	var first time.Time
	found := false
	for _, e := range events {
		if t := eventTime(e); e.Session == session && (!found || t.Before(first)) {
			first, found = t, true
		}
	}
	return first, found
}

// groupByHeads groups the corrections of a session by the heads of the memories at their own times, in order of
// first occurrence. A correction from before the first event of the session goes to the group of before.
func groupByHeads(s *sqlstore.Store, events []Event, session, level string, corrections []thinking.Correction) ([]headGroup, error) {
	first, seen := firstSeen(events, session)
	positions := map[string]int{}
	var groups []headGroup
	for i, c := range corrections {
		at, err := time.Parse(time.RFC3339, c.Time)
		key, before := "", false
		var heads []sqlstore.Version
		if err != nil || !seen || at.Before(first) {
			before = true
		} else {
			if heads, err = storeHeadsAt(s, level, at.UnixNano()); err != nil {
				return nil, err
			}
			ids := make([]string, len(heads))
			for k, h := range heads {
				ids[k] = h.ID
			}
			slices.Sort(ids)
			key = "heads " + strings.Join(ids, " ")
		}
		pos, ok := positions[key]
		if !ok {
			pos = len(groups)
			positions[key] = pos
			groups = append(groups, headGroup{before: before, heads: heads, latest: at})
		}
		g := &groups[pos]
		g.indices = append(g.indices, i)
		g.corrections = append(g.corrections, c)
		if at.After(g.latest) {
			g.latest = at
		}
	}
	return groups, nil
}
