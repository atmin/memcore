package commands

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

// settled is how old the last line of a transcript must be before a reflect pass judges it.
// A younger transcript most likely belongs to a session that still runs.
const settled = time.Hour

// reflectCorrection is one correction of the person, with the verdict of a reflect pass.
type reflectCorrection struct {
	Time    string `json:"time"`              // the time of the line that holds the quote
	Quote   string `json:"quote"`             // the words of the person, as the transcript spells them
	Summary string `json:"summary"`           // the rule that the correction states
	Verdict string `json:"verdict,omitempty"` // capture, retrieval, application, stale or unrelated
	Path    string `json:"path,omitempty"`    // the memory of a retrieval miss, an application miss or a stale memory
	Reason  string `json:"reason,omitempty"`  // one sentence of the judge
}

// reflectRecord is one line of reflect.jsonl: what a reflect pass found in one file of the transcripts branch, or in
// one transcript of the archive of the store.
type reflectRecord struct {
	Session     string              `json:"session"`
	File        string              `json:"file"`            // the path on the transcripts branch, or the key of a transcript of the archive
	Blob        string              `json:"blob,omitempty"`  // the version of the file that the pass read, on the git store
	Lines       int                 `json:"lines,omitempty"` // the count of the lines that the pass read, on the store
	Dir         string              `json:"dir,omitempty"`
	Level       string              `json:"level,omitempty"`
	Start       string              `json:"start"` // the time of the first logged start of the session
	Time        string              `json:"time"`  // the time of the pass
	Agent       string              `json:"agent"`
	Model       string              `json:"model,omitempty"`
	Cost        float64             `json:"cost"` // in dollars at API prices
	Corrections []reflectCorrection `json:"corrections"`
}

// where names the place of the session of a record: its level, else its directory, else "outside home".
// A session outside home has no level, and its directory tells the reader where it ran.
func (r reflectRecord) where() string {
	switch {
	case r.Level != "":
		return r.Level
	case r.Dir != "":
		return tilde(r.Dir)
	}
	return "outside home"
}

// reflectUnit is one file of the transcripts branch that a reflect pass judges.
type reflectUnit struct {
	Session string
	File    string
	Blob    string
	Dir     string
	Level   string
	Start   time.Time
}

// readReflectFile returns the records of the file p as readReflect does.
func readReflectFile(p string) ([]reflectRecord, error) {
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the records of reflect: %w", err)
	}
	defer f.Close()
	var all []reflectRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<28)
	for n := 1; sc.Scan(); n++ {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var r reflectRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("read the records of reflect: line %d: %w", n, err)
		}
		all = append(all, r)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the records of reflect: %w", err)
	}
	newest := map[string]int{}
	for i, r := range all {
		newest[r.File] = i
	}
	var records []reflectRecord
	for i, r := range all {
		if newest[r.File] == i {
			records = append(records, r)
		}
	}
	return records, nil
}

// appendReflectFile appends one record to the file p. With private, the file gets the mode 0600, also when it
// existed with a wider mode. Without it, a file that exists keeps its mode.
func appendReflectFile(p string, r reflectRecord, private bool) error {
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("write a record of reflect: %w", err)
	}
	if err := appendFile(p, append(line, '\n'), private); err != nil {
		return fmt.Errorf("write a record of reflect: %w", err)
	}
	return nil
}

// appendFile appends b to the file p in one write. It creates the file with the mode 0600. With private, it also
// sets that mode on a file that exists.
func appendFile(p string, b []byte, private bool) error {
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if private {
		if err := f.Chmod(0o600); err != nil {
			f.Close()
			return err
		}
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// judged is one correction with the record that holds it.
type judged struct {
	reflectCorrection
	Record reflectRecord
}

// reflectCorrections returns the corrections of the records, in their order. Two corrections of one session with
// the same time and the same quote count once: a version beside a transcript repeats the start of the session.
func reflectCorrections(records []reflectRecord) []judged {
	seen := map[[3]string]bool{}
	var out []judged
	for _, r := range records {
		for _, c := range r.Corrections {
			key := [3]string{r.Session, c.Time, c.Quote}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, judged{c, r})
		}
	}
	return out
}

// id returns the id of the correction.
func (j judged) id() string {
	return correctionID(j.Record.Session, j.Time, j.Quote)
}

// correctionID returns the id of a correction: the SHA-256 of its session, its time and its quote, as 64
// hexadecimal digits. A zero byte joins the three values. The id holds nothing of a pass, so it stays the same
// when a later pass finds the same words.
func correctionID(session, at, quote string) string {
	sum := sha256.Sum256([]byte(session + "\x00" + at + "\x00" + quote))
	return hex.EncodeToString(sum[:])
}

// shortDigits is the least count of digits of an id that a print shows, and that an answer takes.
const shortDigits = 7

// shortIDs returns the short form of each id: its first shortDigits digits, and more while another id of the
// list shares them.
func shortIDs(ids []string) map[string]string {
	out := map[string]string{}
	for _, id := range ids {
		n := min(shortDigits, len(id))
		for ; n < len(id); n++ {
			shared := false
			for _, other := range ids {
				if other != id && strings.HasPrefix(other, id[:n]) {
					shared = true
					break
				}
			}
			if !shared {
				break
			}
		}
		out[id] = id[:n]
	}
	return out
}

// correctionIDs returns the ids of corrections, in their order.
func correctionIDs(corrections []judged) []string {
	ids := make([]string, len(corrections))
	for i, c := range corrections {
		ids[i] = c.id()
	}
	return ids
}

// reflectAnswer is one line of answers.jsonl: what happened to one correction.
type reflectAnswer struct {
	ID       string `json:"id"`               // the whole id of the correction
	Session  string `json:"session"`          // the session of the correction
	Time     string `json:"time"`             // the time of the correction
	Path     string `json:"path,omitempty"`   // the document that now holds the rule
	Reason   string `json:"reason,omitempty"` // why, also for no change and for a removed document
	Answered string `json:"answered"`         // the time of the answer
	Doc      string `json:"doc,omitempty"`    // the id of the document of Path, on the new store
}

// readAnswersFile returns the answers of the file p as readAnswers does.
func readAnswersFile(p string) (map[string]reflectAnswer, error) {
	answers := map[string]reflectAnswer{}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return answers, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the answers of reflect: %w", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<28)
	for n := 1; sc.Scan(); n++ {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var a reflectAnswer
		if err := json.Unmarshal(sc.Bytes(), &a); err != nil {
			return nil, fmt.Errorf("read the answers of reflect: line %d: %w", n, err)
		}
		answers[a.ID] = a
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the answers of reflect: %w", err)
	}
	return answers, nil
}

// appendAnswersFile appends answers to the file p, in one write. private sets the mode as appendReflectFile does.
func appendAnswersFile(p string, answers []reflectAnswer, private bool) error {
	var lines []byte
	for _, a := range answers {
		line, err := json.Marshal(a)
		if err != nil {
			return fmt.Errorf("write an answer of reflect: %w", err)
		}
		lines = append(append(lines, line...), '\n')
	}
	if err := appendFile(p, lines, private); err != nil {
		return fmt.Errorf("write an answer of reflect: %w", err)
	}
	return nil
}

// sessionOf returns the agent and the session of a path on the transcripts branch, and false for any file that is
// no transcript of a main session. Such a transcript is <agent>/<project>/<session id>.jsonl, or a version beside it,
// <agent>/<project>/<session id>.<digits of its blob>.jsonl, where the agent is claude or codex. A session id holds
// no dot. The transcript of a subagent lies deeper, so it gives false.
func sessionOf(p string) (agent, session string, ok bool) {
	parts := strings.Split(p, "/")
	if len(parts) != 3 || (parts[0] != "claude" && parts[0] != "codex") || !strings.HasSuffix(parts[2], ".jsonl") {
		return "", "", false
	}
	id, _, _ := strings.Cut(strings.TrimSuffix(parts[2], ".jsonl"), ".")
	return parts[0], id, id != ""
}

// sortUnits orders units by the oldest start of their sessions first. The files of one session stay together.
func sortUnits(units []reflectUnit) {
	sort.SliceStable(units, func(i, j int) bool {
		if !units[i].Start.Equal(units[j].Start) {
			return units[i].Start.Before(units[j].Start)
		}
		// The files of one session stay together.
		if units[i].Session != units[j].Session {
			return units[i].Session < units[j].Session
		}
		return units[i].File < units[j].File
	})
}

// sessionStarts returns the first logged start of each session, by agent. The start of a session of Claude Code is
// its first session-start hook. A session of Codex has no hook, so its start is its first event with the agent codex.
func sessionStarts(events []Event) map[string]map[string]Event {
	starts := map[string]map[string]Event{"claude": {}, "codex": {}}
	for _, e := range events {
		var agent string
		switch {
		case e.Session == "":
			continue
		case e.Command == "hook" && e.Hook == "session-start":
			agent = "claude"
		case e.Agent == "codex":
			agent = "codex"
		default:
			continue
		}
		if first, ok := starts[agent][e.Session]; !ok || eventTime(e).Before(eventTime(first)) {
			starts[agent][e.Session] = e
		}
	}
	return starts
}

// header is the first line of a trimmed transcript.
type header struct {
	Dir    string `json:"dir"`
	Source string `json:"source"` // exec for a codex exec run
}

// The verdicts of a reflect pass about one correction.
const (
	verdictCapture     = "capture"     // no memory held the fact
	verdictRetrieval   = "retrieval"   // a memory held the fact, and the session did not read it
	verdictApplication = "application" // the session read the memory, and acted against it
	verdictStale       = "stale"       // a memory says otherwise
	verdictUnrelated   = "unrelated"   // the correction concerns no memory
	verdictBefore      = "before"      // memcore saw the session only after the correction, so no pass judges it
)

// verdicts turns the findings of the judge into verdicts, one for each correction. The use log decides between
// a retrieval miss and an application miss: the session read the memory at or before the time of the correction,
// or it did not.
func verdicts(corrections []thinking.Correction, findings []thinking.Finding, events []Event, session string) []reflectCorrection {
	out := make([]reflectCorrection, len(corrections))
	for i, c := range corrections {
		f := findings[i]
		v := reflectCorrection{Time: c.Time, Quote: c.Quote, Summary: c.Summary, Reason: f.Reason}
		switch f.Kind {
		case thinking.None:
			v.Verdict = verdictCapture
		case thinking.Contradicts:
			v.Verdict, v.Path = verdictStale, f.Path
		case thinking.Holds:
			v.Verdict, v.Path = verdictRetrieval, f.Path
			if at, err := time.Parse(time.RFC3339, c.Time); err == nil && readBefore(events, session, f.Path, at) {
				v.Verdict = verdictApplication
			}
		default:
			v.Verdict = verdictUnrelated
		}
		out[i] = v
	}
	return out
}

// readBefore reports whether a session read a document at or before a time.
func readBefore(events []Event, session, p string, at time.Time) bool {
	for _, e := range events {
		if e.Session == session && !eventTime(e).After(at) && slices.Contains(readsOf(e), p) {
			return true
		}
	}
	return false
}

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

// runReflect runs reflect on the new store. A pass reads the transcripts of the archive, and the memories of the
// store at the time of each correction. It takes its budget and its model from its flags, and reads no setting.
func runReflect(env Env, args []string) error {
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
