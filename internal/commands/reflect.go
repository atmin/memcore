package commands

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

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
