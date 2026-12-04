package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/guards"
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

// runSQLReflect runs reflect on the new store. A pass reads the transcripts of the archive, and the memories of the
// store at the time of each correction. It takes its budget and its model from its flags, and reads no setting.
func runSQLReflect(env Env, args []string) error {
	r, err := parseReflect(args, true)
	if err != nil {
		return err
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	// The store exists after each form of reflect, as after stats, so the use log holds its event.
	s, err := openStore()
	if err != nil {
		return err
	}
	if err := s.Close(); err != nil {
		return fmt.Errorf("close the store: %w", err)
	}
	if r.answer {
		return answerStoreReflect(env, dir, r.ids, r.with, r.reason)
	}
	if r.list {
		return listStoreReflect(env, dir, r.all)
	}
	// A pass spends the limits of the plan of the person, and sends redacted transcripts to the provider.
	if err := guards.Agent(); err != nil {
		return fmt.Errorf("only the person runs a reflect pass, at a terminal: %w", err)
	}
	budget, model := reflectBudget, reflectModel
	if r.budget != "" {
		if budget, err = parseBudget(r.budget, "--budget"); err != nil {
			return err
		}
	}
	if r.model != "" {
		model = r.model
	}
	unlock, ok, err := lockStoreFile(dir, reflectLock)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("a reflect pass already runs: wait until it ends")
	}
	defer unlock()

	events, _, err := readStoreLog(dir)
	if err != nil {
		return err
	}
	records, err := readReflectFile(filepath.Join(dir, storeReflectFile))
	if err != nil {
		return err
	}
	units, err := storeUnitsNow(dir, events, records)
	if err != nil {
		return err
	}
	if len(units) == 0 {
		fmt.Fprintln(env.Out, "No session waits for a reflect pass.")
		return nil
	}
	if s, err = openStore(); err != nil {
		return err
	}
	defer s.Close()
	p := &pass{env: env, events: events, agent: reflectAgent, model: model, budget: budget}
	return p.run(units, r.limit, records, func(u reflectUnit) error { return p.judgeStore(s, dir, u) })
}

// hasArchive reports whether the folder of the store holds an archive. No read of reflect creates one.
func hasArchive(dir string) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, archive.File))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the archive of transcripts: %w", err)
	}
	return true, nil
}

// storeUnitsNow returns the units of storeReflectUnits at the time of clock. Without an archive it returns none.
func storeUnitsNow(dir string, events []Event, records []reflectRecord) ([]reflectUnit, error) {
	if ok, err := hasArchive(dir); err != nil || !ok {
		return nil, err
	}
	a, err := archive.Open(dir)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	return storeReflectUnits(a, events, records, clock())
}

// judgeStore extracts and judges one transcript of the archive, appends its record, and prints its line. It reads
// the transcript whole, and closes the archive before it calls the agent. A transcript that left the archive gives
// no call and no record. On an error it writes no record, so the next pass reads the transcript again.
func (p *pass) judgeStore(s *sqlstore.Store, dir string, u reflectUnit) error {
	a, err := archive.Open(dir)
	if err != nil {
		return err
	}
	t, lines, ok, err := a.Whole(u.File)
	if cerr := a.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("close the archive of transcripts: %w", cerr)
	}
	if err != nil || !ok {
		return err
	}
	found, cost, err := thinking.Extract(thinking.ExtractRequest{Transcript: archiveText(t.Header, lines), Model: p.model})
	p.cost += cost
	unitCost := cost
	if err != nil {
		return err
	}
	// The corrections that saw the same heads go to the judge together, with the memories of those heads.
	groups, err := groupByHeads(s, p.events, u.Session, u.Level, found)
	if err != nil {
		return err
	}
	result := make([]reflectCorrection, len(found))
	for _, g := range groups {
		if g.before {
			// memcore saw the session only after these corrections, so it does not know what memory held then.
			for _, i := range g.indices {
				result[i] = reflectCorrection{Time: found[i].Time, Quote: found[i].Quote, Summary: found[i].Summary, Verdict: verdictBefore}
			}
			continue
		}
		memories, err := renderMemories(s, g.heads)
		if err != nil {
			return err
		}
		memories = g.nearest(memories, p.events, u.Session)
		findings, cost, err := thinking.Judge(thinking.JudgeRequest{Corrections: g.corrections, Memories: memories, Model: p.model})
		p.cost += cost
		unitCost += cost
		if err != nil {
			return err
		}
		for k, v := range verdicts(g.corrections, findings, p.events, u.Session) {
			result[g.indices[k]] = v
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Time < result[j].Time })
	record := reflectRecord{Session: u.Session, File: u.File, Lines: len(lines), Dir: u.Dir, Level: u.Level,
		Start: u.Start.UTC().Format(time.RFC3339), Time: clock().UTC().Format(time.RFC3339),
		Agent: p.agent, Model: p.model, Cost: unitCost, Corrections: result}
	if err := appendReflectFile(filepath.Join(dir, storeReflectFile), record, true); err != nil {
		return err
	}
	p.count(u, record)
	return nil
}

// listStoreReflect prints the corrections of the records of the store, as listReflect does. The path of an
// answer is the path that its document has now. A copied turn comes from the transcripts of the archive, by key.
func listStoreReflect(env Env, dir string, all bool) error {
	records, err := readReflectFile(filepath.Join(dir, storeReflectFile))
	if err != nil {
		return err
	}
	answers := func() (map[string]reflectAnswer, error) {
		return readAnswersFile(filepath.Join(dir, storeAnswersFile))
	}
	var a *archive.Archive
	defer func() {
		if a != nil {
			a.Close()
		}
	}()
	text := func(key string) (string, bool) {
		if a == nil {
			if ok, err := hasArchive(dir); err != nil || !ok {
				return "", false
			}
			if a, err = archive.Open(dir); err != nil {
				return "", false
			}
		}
		t, lines, ok, err := a.Whole(key)
		if err != nil || !ok {
			return "", false // a transcript that left the archive leaves its corrections single
		}
		return archiveText(t.Header, lines), true
	}
	turns := func(corrections []judged, crossSession bool) map[int]*copiedTurn {
		return copiedTurns(corrections, crossSession, func(c judged) string { return c.Record.File }, text)
	}
	return printReflectList(env, all, records, answers, storeFollower, turns)
}

// storeFollower returns the path that the document of an answer has now. An answer with no document, or with a
// forgotten one, keeps its path as recorded.
func storeFollower(map[string]reflectAnswer) (func(reflectAnswer) string, error) {
	s, err := openStore()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	idx, err := storeDocs(s)
	if err != nil {
		return nil, err
	}
	return func(a reflectAnswer) string {
		if d := idx.docs[a.Doc]; a.Doc != "" && d != nil && d.live {
			return d.path
		}
		return a.Path
	}, nil
}

// answerStoreReflect records what happened to corrections, as answerReflect does, in answers.jsonl of the store.
// --with takes a path that exactly one live document holds, and the answer records the id of that document.
func answerStoreReflect(env Env, dir, idList, with, reason string) error {
	reason = strings.Join(strings.Fields(reason), " ")
	if with == "" && reason == "" {
		return inputErrf("an answer needs --with <path>, --reason <text> or both: --with names the document that now holds the rule")
	}
	answer := reflectAnswer{Reason: reason, Answered: clock().UTC().Format(time.RFC3339)}
	if with != "" {
		p := path.Clean(filepath.ToSlash(with))
		first, _, _ := strings.Cut(p, "/")
		if path.IsAbs(p) || first == ".." || p == "." {
			return inputErrf("--with: %s is not a path in the store", with)
		}
		doc, err := liveDocAt(p)
		if err != nil {
			return err
		}
		answer.Path, answer.Doc = p, doc
	}
	records, err := readReflectFile(filepath.Join(dir, storeReflectFile))
	if err != nil {
		return err
	}
	return writeAnswers(env, records, idList, answer, func(answers []reflectAnswer) error {
		return appendAnswersFile(filepath.Join(dir, storeAnswersFile), answers, true)
	})
}

// liveDocAt returns the id of the one live document at the path p of the store. It refuses a path with no live
// document, also when a forgotten document held it, and a path that two live documents hold.
func liveDocAt(p string) (string, error) {
	s, err := openStore()
	if err != nil {
		return "", err
	}
	defer s.Close()
	idx, err := storeDocs(s)
	if err != nil {
		return "", err
	}
	var docs []string
	for doc := range idx.paths[p] {
		docs = append(docs, doc)
	}
	slices.Sort(docs)
	switch len(docs) {
	case 0:
		return "", inputErrf("--with: no document at %s: an answer after forget takes only --reason", p)
	case 1:
		return docs[0], nil
	}
	return "", inputErrf("--with: %d live documents hold %s: %s%s: move one of them to another path first", len(docs), p, docPrefix, strings.Join(docs, ", "+docPrefix))
}

// dropRemovedRecords removes from reflect.jsonl each record whose transcript has a removed root in the archive. It
// writes the kept lines to reflect.jsonl.new with the mode 0600, and renames that file over reflect.jsonl. It keeps
// a line that it cannot read, and writes nothing when no line goes. Without an archive or without reflect.jsonl it
// does nothing, and creates neither. It keeps no state, so a second call changes nothing.
func dropRemovedRecords(dir string) error {
	if ok, err := hasArchive(dir); err != nil || !ok {
		return err
	}
	p := filepath.Join(dir, storeReflectFile)
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the records of reflect: %w", err)
	}
	a, err := archive.Open(dir)
	if err != nil {
		return err
	}
	roots, err := a.Removed()
	a.Close()
	if err != nil {
		return err
	}
	gone := map[string]bool{}
	for _, root := range roots {
		gone[root] = true
	}
	var kept []byte
	dropped := false
	for _, line := range bytes.SplitAfter(b, []byte("\n")) {
		var r struct {
			File string `json:"file"`
		}
		if json.Unmarshal(line, &r) == nil && r.File != "" && gone[archive.Root(r.File)] {
			dropped = true
			continue
		}
		kept = append(kept, line...)
	}
	if !dropped {
		return nil
	}
	return replacePrivate(p, kept)
}

// replacePrivate replaces the file p with b: it writes p.new with the mode 0600, and renames it over p.
func replacePrivate(p string, b []byte) error {
	tmp := p + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(tmp), err)
	}
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(b)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write %s: %w", filepath.Base(p), err)
	}
	return nil
}
