package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/thinking"
)

// ReflectEval is the input of the check that compares a local model with the records of the reflect passes.
// scripts/reflect-eval runs it by hand, and no command of memcore calls it.
type ReflectEval struct {
	Endpoint string // the base URL of the local model server, on this machine
	Model    string // the model that the server runs
	Context  int    // the context of the model, in tokens
	Out      string // the folder of results.jsonl
	Sessions int    // the most records that the check reads, in the order of the file; 0 for all
	Stage    string // extract, judge, or "" for both
	Part     int    // the most bytes that one call of extract reads, apart from one longer line, or 0 for the limit of the context
}

// evalLookupIP resolves the name localhost. A test replaces it.
var evalLookupIP = net.LookupIP

// evalReserve is the part of the context, in tokens, that the check keeps for the prompt and the answer.
// evalBytesPerToken is its estimate of the size of a token.
const (
	evalReserve       = 8192
	evalBytesPerToken = 3
)

// The stages of the check that run one part only.
const (
	stageExtract = "extract"
	stageJudge   = "judge"
)

// The outcomes of a record in the extract part, and of a group in the judge part.
const (
	evalOK     = "ok"
	evalFailed = "failed"
	evalOver   = "over the context"
)

// evalResult is one line of results.jsonl: what the check found for one record.
type evalResult struct {
	Session string       `json:"session"`
	File    string       `json:"file"`
	Extract *evalExtract `json:"extract,omitempty"`
	Judge   []evalGroup  `json:"judge,omitempty"`
}

// evalExtract is the extract part of one record. A line is one time of a line of the person. Unmatched holds the
// corrections of the local model whose quote matches no line of the person, which the extract drops.
type evalExtract struct {
	Outcome   string          `json:"outcome"`
	Error     string          `json:"error,omitempty"`
	Found     []evalLine      `json:"found,omitempty"`
	Missed    []evalLine      `json:"missed,omitempty"`
	Extra     []evalLine      `json:"extra,omitempty"`
	Unmatched []evalUnmatched `json:"unmatched,omitempty"`
}

// evalLine is one line of the person, with the corrections that the record and the local model give for it.
type evalLine struct {
	Time     string      `json:"time"`
	Recorded []evalQuote `json:"recorded,omitempty"`
	Local    []evalQuote `json:"local,omitempty"`
}

// evalQuote is one correction of a line.
type evalQuote struct {
	Quote   string `json:"quote"`
	Summary string `json:"summary"`
}

// evalUnmatched is one correction of the local model whose quote matches no line of the person, with the time
// and the quote as the model gave them.
type evalUnmatched struct {
	Time    string `json:"time"`
	Quote   string `json:"quote"`
	Summary string `json:"summary"`
}

// evalGroup is the judge part of the corrections of one record that saw the same heads of the memories.
type evalGroup struct {
	Memories int        `json:"memories"` // the count of the memories chosen for the judge, also when they are over the context
	Outcome  string     `json:"outcome"`
	Error    string     `json:"error,omitempty"`
	Pairs    []evalPair `json:"pairs,omitempty"`
}

// evalPair is the recorded verdict of a correction, and the verdict of the local model.
type evalPair struct {
	Time     string `json:"time"`
	Quote    string `json:"quote"`
	Recorded string `json:"recorded"`
	Local    string `json:"local"`
	Path     string `json:"path,omitempty"`   // the memory of the local verdict
	Reason   string `json:"reason,omitempty"` // the reason of the local model
}

// evalSeen is what the records say about one line of the person. Transcripts of one family share lines, so several
// records can name one line. Only a proven turn joins the lines of two records.
type evalSeen struct {
	records    int  // the records that name the line, as recorded or as found by the local model
	recorded   bool // a record holds a correction of the line
	local      bool // the local model returned the line
	documented bool // an answer names a document for a recorded correction of the line
}

// evalCounts are the totals of the report. The extract part counts each line once, also a line of several records.
type evalCounts struct {
	records, extractFailed, extractOver              int
	seen                                             map[string]*evalSeen // by the proven turn of the line, or else by its record and time
	lines, found, documented, documentedFound, extra int
	shared                                           int // the lines that more than one record names
	unmatched                                        int
	gitRecords                                       int // the records of the git store, which get no judge
	groups, judgeFailed, judgeOver                   int
	judged, same                                     int
	memory, memorySame                               int            // the judged corrections whose recorded verdict names a memory
	recorded                                         map[string]int // the judged corrections by recorded verdict
	pairs                                            map[string]int // the pairs that differ, as "<recorded> as <local>"
	calls                                            int
	took                                             time.Duration
	in, out, inBytes                                 int
}

// RunReflectEval runs the check: it runs extract and judge with a local model over the transcripts that reflect
// passes recorded, compares the results with the records, prints a report to out and writes results.jsonl in e.Out.
// It reads the records, the answers, the use log, the archive and the memories of the store. It writes no record,
// no answer, no event, no version and no line of a transcript. A call that fails, or an input over the context,
// counts in the report and stops nothing.
//
// The judge part judges only the records of a pass on the store. A record of the git store names no state of memory
// that the store holds, so it gets no judge, and the report counts it.
func RunReflectEval(e ReflectEval, out io.Writer) error {
	if err := checkEval(e); err != nil {
		return err
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if ok, err := hasArchive(dir); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("the store in %s holds no archive of transcripts, so the check has nothing to read", dir)
	}
	// The judge reads the memories of the store. sqlstore.Open would make a missing database, so the check stops first.
	if e.Stage != stageExtract {
		if _, err := os.Stat(filepath.Join(dir, storeDB)); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the store in %s holds no %s, so the judge has no memories: give --stage extract", dir, storeDB)
		} else if err != nil {
			return fmt.Errorf("read the store: %w", err)
		}
	}
	// readReflectFile keeps the newest record of each transcript, which read the most lines.
	records, err := readReflectFile(filepath.Join(dir, storeReflectFile))
	if err != nil {
		return err
	}
	answers, err := readAnswersFile(filepath.Join(dir, storeAnswersFile))
	if err != nil {
		return err
	}
	var events []Event
	var s *sqlstore.Store
	if e.Stage != stageExtract {
		if events, _, err = readStoreLog(dir); err != nil {
			return err
		}
		if s, err = openStore(); err != nil {
			return err
		}
		defer s.Close()
	}
	// The file of the results comes after the reads, so a read that fails leaves no file that blocks the next check.
	results, err := createResults(dir, e.Out)
	if err != nil {
		return err
	}
	defer results.Close()
	if e.Sessions > 0 && len(records) > e.Sessions {
		records = records[:e.Sessions]
	}

	c := evalCounts{seen: map[string]*evalSeen{}, recorded: map[string]int{}, pairs: map[string]int{}}
	prev := thinking.Run
	defer func() { thinking.Run = prev }()
	thinking.Run = func(req thinking.Request) (thinking.Reply, error) {
		start := clock()
		reply, err := prev(req)
		c.calls++
		c.took += clock().Sub(start)
		if reply.In > 0 {
			c.in += reply.In
			c.inBytes += len(req.Prompt) + len(req.Input)
		}
		c.out += reply.Out
		return reply, err
	}

	limit := evalLimit(e)
	// The size of a part is never 0 here, since thinking.Extract reads 0 as its own size.
	if e.Part == 0 {
		e.Part = limit
	}
	for _, r := range records {
		res := evalResult{Session: r.Session, File: r.File}
		// A record that the archive no longer matches fails in both parts, with no call of the model. The judge
		// reads no transcript of a record of the git store, so only the extract part reads one for it.
		var transcript string
		var mismatch error
		if e.Stage != stageJudge || r.Lines > 0 {
			transcript, mismatch = evalTranscript(dir, r)
		}
		if e.Stage != stageJudge {
			res.Extract = evalExtractPart(e, transcript, mismatch, r, answers, limit, &c)
		}
		if e.Stage != stageExtract {
			if r.Lines == 0 {
				c.gitRecords++
			} else {
				res.Judge = evalJudgePart(e, s, r, mismatch, events, limit, &c)
			}
		}
		line, err := json.Marshal(res)
		if err != nil {
			return fmt.Errorf("write the result of %s: %w", r.File, err)
		}
		if _, err := results.Write(append(line, '\n')); err != nil {
			return fmt.Errorf("write the results of the check: %w", err)
		}
	}
	if err := results.Close(); err != nil {
		return fmt.Errorf("write the results of the check: %w", err)
	}
	c.records = len(records)
	c.countLines()
	printEval(out, e, c)
	return nil
}

// checkEval refuses an input that the check cannot use. The transcripts stay on the machine, so the host of the
// endpoint must name the machine itself. The name localhost must resolve only to addresses of the machine.
func checkEval(e ReflectEval) error {
	if e.Endpoint == "" || e.Model == "" || e.Out == "" {
		return errors.New("the check needs --endpoint, --model and --out")
	}
	u, err := url.Parse(e.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("--endpoint: %q is no URL with http or https and a host, such as http://127.0.0.1:8080", e.Endpoint)
	}
	switch host := strings.ToLower(u.Hostname()); host {
	case "127.0.0.1", "::1":
	case "localhost":
		ips, err := evalLookupIP(host)
		if err != nil {
			return fmt.Errorf("--endpoint: resolve localhost: %w", err)
		}
		for _, ip := range ips {
			if !ip.IsLoopback() {
				return fmt.Errorf("--endpoint: localhost resolves to %s, which is not on this machine, and the transcripts stay on it: give 127.0.0.1 or ::1", ip)
			}
		}
	default:
		return fmt.Errorf("--endpoint: the host %s is not on this machine, and the transcripts stay on it: give 127.0.0.1, ::1 or localhost", u.Hostname())
	}
	if e.Context <= evalReserve {
		return fmt.Errorf("--context: %d tokens leave no room for an input: give more than %d", e.Context, evalReserve)
	}
	if limit := evalLimit(e); e.Part < 0 || e.Part > limit {
		return fmt.Errorf("--part: %d bytes is no size of a part: give 0 for the limit of the context, or up to its %d bytes", e.Part, limit)
	}
	if e.Sessions < 0 {
		return fmt.Errorf("--sessions: %d is no count of records: give 0 for all, or more", e.Sessions)
	}
	if e.Stage != "" && e.Stage != stageExtract && e.Stage != stageJudge {
		return fmt.Errorf("--stage: %q is no part of the check: give extract or judge, or nothing for both", e.Stage)
	}
	return nil
}

// evalLimit returns the most bytes of one input that fit the context of the model.
func evalLimit(e ReflectEval) int {
	return (e.Context - evalReserve) * evalBytesPerToken
}

// createResults makes the folder dir, and creates results.jsonl in it. It refuses a folder that is the folder of the
// store or inside it, also through a symlink, and checks so before it makes the folder. It replaces no file and
// follows no link, so a second check needs a new folder.
func createResults(storeFolder, dir string) (*os.File, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("--out: %w", err)
	}
	// The deepest folder of the path that exists decides where the rest goes.
	existing := abs
	for {
		if _, err := os.Stat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	if err := outsideStore(storeFolder, existing, dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("--out: make %s: %w", dir, err)
	}
	if err := outsideStore(storeFolder, abs, dir); err != nil {
		return nil, err
	}
	p := filepath.Join(abs, "results.jsonl")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("--out: %s already holds results.jsonl: give a new folder for each check", dir)
	}
	if err != nil {
		return nil, fmt.Errorf("--out: create %s: %w", p, err)
	}
	return f, nil
}

// outsideStore refuses a folder that is the folder of the store or inside it. It resolves both with their symlinks,
// and compares each folder above the path with the folder of the store as files, so a name in another case finds it
// too.
func outsideStore(storeFolder, folder, given string) error {
	resolved, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return fmt.Errorf("--out: resolve %s: %w", given, err)
	}
	resolvedStore, err := filepath.EvalSymlinks(storeFolder)
	if err != nil {
		return fmt.Errorf("resolve the folder of the store: %w", err)
	}
	store, err := os.Stat(resolvedStore)
	if err != nil {
		return fmt.Errorf("read the folder of the store: %w", err)
	}
	for p := resolved; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, store) {
			return fmt.Errorf("--out: %s is in the folder of the store, and the check writes nothing there: give a folder outside it", given)
		}
		if filepath.Dir(p) == p {
			return nil
		}
	}
}

// evalTranscript returns the transcript of a record as its pass read it, as the text that extract reads. It closes
// the archive before it returns, so no call of the model holds it. A record of a pass on the store read its first
// Lines lines. A record of the git store has no count, so it reads the lines up to the time of the record, which is
// near what its pass read: the pass wrote that time after its judge, and the archive holds no blob.
func evalTranscript(dir string, r reflectRecord) (string, error) {
	a, err := archive.Open(dir)
	if err != nil {
		return "", err
	}
	t, lines, ok, err := a.Whole(r.File)
	if cerr := a.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("close the archive of transcripts: %w", cerr)
	}
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("the archive no longer holds the transcript %s", r.File)
	}
	if r.Lines > 0 {
		if r.Lines > len(lines) {
			return "", fmt.Errorf("the record read %d lines of %s, and the archive holds %d", r.Lines, r.File, len(lines))
		}
		return archiveText(t.Header, lines[:r.Lines]), nil
	}
	until, err := time.Parse(time.RFC3339, r.Time)
	if err != nil {
		return "", fmt.Errorf("the record of %s holds no count of lines and no time of its pass, so nothing says what the pass read", r.File)
	}
	return archiveText(t.Header, linesUntil(lines, until)), nil
}

// linesUntil returns the lines with a time at or before until. A line with no time takes the time of the line
// before it, as show session does, and a line before the first timed line stays.
func linesUntil(lines []archive.Line, until time.Time) []archive.Line {
	var kept []archive.Line
	var at time.Time
	timed := false
	for _, l := range lines {
		if t, err := time.Parse(time.RFC3339, l.Time); err == nil {
			at, timed = t, true
		}
		if timed && at.After(until) {
			continue
		}
		kept = append(kept, l)
	}
	return kept
}

// evalExtractPart runs the extract of the local model over the transcript of one record, and compares the lines
// of the person that it finds with those of the record. The result holds the view of this record, and c.seen takes
// each line for the totals, which count a line of several records once. It also counts and keeps each correction whose quote matches
// no line, also those of the parts before a call that fails. mismatch is the error of evalTranscript for the record,
// and such a record fails with no call.
func evalExtractPart(e ReflectEval, transcript string, mismatch error, r reflectRecord, answers map[string]reflectAnswer, limit int, c *evalCounts) *evalExtract {
	x := &evalExtract{Outcome: evalOK}
	if mismatch != nil {
		c.extractFailed++
		x.Outcome, x.Error = evalFailed, mismatch.Error()
		return x
	}
	// The extract gives a line over the size of a part a part of its own. So only a line over the limit of the
	// context is over the context, whatever the size of a part.
	header, rest, _ := strings.Cut(transcript, "\n")
	for _, l := range strings.SplitAfter(rest, "\n") {
		if len(header)+1+len(l) > limit {
			c.extractOver++
			x.Outcome = evalOver
			return x
		}
	}
	found, _, err := thinking.Extract(thinking.ExtractRequest{Transcript: transcript, Model: e.Model, Endpoint: e.Endpoint, PartBytes: e.Part,
		Unmatched: func(u thinking.Correction) {
			c.unmatched++
			x.Unmatched = append(x.Unmatched, evalUnmatched{u.Time, u.Quote, u.Summary})
		}})
	if err != nil {
		c.extractFailed++
		x.Outcome, x.Error = evalFailed, err.Error()
		return x
	}
	// Two records name one line only with a proof, as a pass proves a copied turn: turnSources finds the one turn
	// of each correction, and hashes every event through it. The lines of a time are one line of the totals when
	// every correction of that time, recorded or local, has the same proven turn. Otherwise they stay a line of
	// this record alone: an equal line after other events, or another line of the same time, is no shared line.
	var all []reflectCorrection
	for _, rc := range r.Corrections {
		all = append(all, reflectCorrection{Time: rc.Time, Quote: rc.Quote})
	}
	for _, f := range found {
		all = append(all, reflectCorrection{Time: f.Time, Quote: f.Quote})
	}
	turns := map[string]string{}
	for i, proof := range turnSources(transcript, all) {
		t := all[i].Time
		if prev, ok := turns[t]; !proof.OK || (ok && prev != proof.Prefix) {
			turns[t] = ""
		} else {
			turns[t] = proof.Prefix
		}
	}
	seen := func(t string) *evalSeen {
		id := "turn\x00" + turns[t]
		if turns[t] == "" {
			id = "record\x00" + r.File + "\x00" + t
		}
		if c.seen[id] == nil {
			c.seen[id] = &evalSeen{}
		}
		c.seen[id].records++
		return c.seen[id]
	}
	recorded := map[string][]evalQuote{}
	documented := map[string]bool{}
	for _, rc := range r.Corrections {
		recorded[rc.Time] = append(recorded[rc.Time], evalQuote{rc.Quote, rc.Summary})
		if answers[correctionID(r.Session, rc.Time, rc.Quote)].Path != "" {
			documented[rc.Time] = true
		}
	}
	local := map[string][]evalQuote{}
	for _, f := range found {
		local[f.Time] = append(local[f.Time], evalQuote{f.Quote, f.Summary})
	}
	for _, t := range sortedKeys(recorded) {
		line := evalLine{Time: t, Recorded: recorded[t], Local: local[t]}
		st := seen(t)
		st.recorded = true
		st.documented = st.documented || documented[t]
		if _, ok := local[t]; ok {
			st.local = true
			x.Found = append(x.Found, line)
		} else {
			x.Missed = append(x.Missed, line)
		}
	}
	for _, t := range sortedKeys(local) {
		if _, ok := recorded[t]; !ok {
			seen(t).local = true
			x.Extra = append(x.Extra, evalLine{Time: t, Local: local[t]})
		}
	}
	return x
}

// countLines sets the totals of the extract part from the lines that the records name. It counts each line once: a
// line is recorded when any record holds it, and found when the local model returned it for any record.
func (c *evalCounts) countLines() {
	for _, st := range c.seen {
		if st.records > 1 {
			c.shared++
		}
		switch {
		case st.recorded:
			c.lines++
			if st.local {
				c.found++
			}
			if st.documented {
				c.documented++
				if st.local {
					c.documentedFound++
				}
			}
		case st.local:
			c.extra++
		}
	}
}

// evalJudgePart runs the judge of the local model over the recorded corrections of one record of the store, grouped
// as a pass groups them, and compares each verdict with the recorded one. The judge gets the memories that a pass
// gives it: the heads at the time of the corrections, and of those the nearest and the read ones. A correction from
// before memcore saw its session has no judge. When the heads cannot be read, the record gives one failed group, and
// none of its corrections is scored. The same holds for mismatch, the error of evalTranscript for the record: the
// archive no longer matches what the pass read. Such a record fails also when it holds no correction to judge.
func evalJudgePart(e ReflectEval, s *sqlstore.Store, r reflectRecord, mismatch error, events []Event, limit int, c *evalCounts) []evalGroup {
	if mismatch != nil {
		c.groups++
		c.judgeFailed++
		return []evalGroup{{Outcome: evalFailed, Error: mismatch.Error()}}
	}
	var kept []reflectCorrection
	var corrections []thinking.Correction
	for _, rc := range r.Corrections {
		if rc.Verdict != verdictBefore {
			kept = append(kept, rc)
			corrections = append(corrections, thinking.Correction{Time: rc.Time, Quote: rc.Quote, Summary: rc.Summary})
		}
	}
	if len(corrections) == 0 {
		return nil
	}
	groups, err := groupByHeads(s, events, r.Session, r.Level, corrections)
	if err != nil {
		c.groups++
		c.judgeFailed++
		return []evalGroup{{Outcome: evalFailed, Error: err.Error()}}
	}
	var out []evalGroup
	for _, group := range groups {
		c.groups++
		g := evalGroup{Outcome: evalOK}
		fail := func(cause string) {
			c.judgeFailed++
			g.Outcome, g.Error = evalFailed, cause
			out = append(out, g)
		}
		if group.before {
			// A pass judged these corrections, so the use log held an event of the session before them then.
			fail("the use log holds no event of the session at or before these corrections, so nothing says what memory held then")
			continue
		}
		memories, err := renderMemories(s, group.heads)
		if err != nil {
			fail(err.Error())
			continue
		}
		memories = group.nearest(memories, events, r.Session)
		g.Memories = len(memories)
		if size, err := judgeInputSize(group.corrections, memories); err != nil || size > limit {
			c.judgeOver++
			g.Outcome = evalOver
			out = append(out, g)
			continue
		}
		findings, _, err := thinking.Judge(thinking.JudgeRequest{Corrections: group.corrections, Memories: memories, Model: e.Model, Endpoint: e.Endpoint})
		if err != nil {
			fail(err.Error())
			continue
		}
		for k, v := range verdicts(group.corrections, findings, events, r.Session) {
			was := kept[group.indices[k]]
			c.judged++
			c.recorded[was.Verdict]++
			sameVerdict := was.Verdict == v.Verdict
			if sameVerdict {
				c.same++
			} else {
				c.pairs[was.Verdict+" as "+v.Verdict]++
			}
			switch was.Verdict {
			case verdictRetrieval, verdictApplication, verdictStale:
				c.memory++
				if sameVerdict {
					c.memorySame++
				}
			}
			g.Pairs = append(g.Pairs, evalPair{Time: v.Time, Quote: v.Quote, Recorded: was.Verdict, Local: v.Verdict, Path: v.Path, Reason: v.Reason})
		}
		out = append(out, g)
	}
	return out
}

// judgeInputSize returns the size of the input that the judge gets for corrections and memories, in bytes.
// It writes the JSON as thinking.Judge writes it.
func judgeInputSize(corrections []thinking.Correction, memories []thinking.Memory) (int, error) {
	type item struct {
		Index   int    `json:"index"`
		Quote   string `json:"quote"`
		Summary string `json:"summary"`
	}
	in := struct {
		Corrections []item            `json:"corrections"`
		Memories    []thinking.Memory `json:"memories"`
	}{Memories: memories}
	if in.Memories == nil {
		in.Memories = []thinking.Memory{}
	}
	for i, c := range corrections {
		in.Corrections = append(in.Corrections, item{i, c.Quote, c.Summary})
	}
	data, err := json.Marshal(in)
	if err != nil {
		return 0, fmt.Errorf("write the input of the judge: %w", err)
	}
	return len(data), nil
}

// sortedKeys returns the keys of a map in order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// printEval prints the report of the check. With a stage, it leaves out the lines of the other part, and the
// stage judge leaves out the size of an extract part. The judge part
// prints the share of same verdicts among the corrections whose recorded verdict names a memory, and the score of a
// judge that always gives the most frequent recorded verdict, with equal counts to the first name in alphabetical
// order. A part of no whole prints no percentage, and with no judged correction the report names no verdict.
func printEval(w io.Writer, e ReflectEval, c evalCounts) {
	parts := ""
	if e.Stage != stageJudge {
		parts = fmt.Sprintf(" and extract parts of %d bytes", e.Part)
	}
	fmt.Fprintf(w, "Model %s at %s, with a context of %d tokens%s.\n\n", e.Model, e.Endpoint, e.Context, parts)
	if e.Stage != stageJudge {
		fmt.Fprintf(w, "Extract: %s, %d failed, %d over the context.\n", plural(c.records, "record"), c.extractFailed, c.extractOver)
		fmt.Fprintf(w, "  Recorded lines: %d. Found: %d%s. Missed: %d.\n", c.lines, c.found, percent(c.found, c.lines), c.lines-c.found)
		fmt.Fprintf(w, "  With a document: %d of %d found%s.\n", c.documentedFound, c.documented, percent(c.documentedFound, c.documented))
		fmt.Fprintf(w, "  Extra lines: %d.\n", c.extra)
		fmt.Fprintf(w, "  Quotes that match no line: %d.\n", c.unmatched)
		fmt.Fprintf(w, "  Lines of more than one record, each counted once: %d.\n", c.shared)
	}
	if e.Stage != stageExtract {
		fmt.Fprintf(w, "Judge: %s, %d failed, %d over the context.\n", plural(c.groups, "group"), c.judgeFailed, c.judgeOver)
		fmt.Fprintf(w, "  Records of the git store, with no judge: %d.\n", c.gitRecords)
		fmt.Fprintf(w, "  Corrections judged: %d. Same verdict: %d%s.\n", c.judged, c.same, percent(c.same, c.judged))
		fmt.Fprintf(w, "  With a memory: %d of %d same%s.\n", c.memorySame, c.memory, percent(c.memorySame, c.memory))
		if c.judged > 0 {
			top := ""
			for _, v := range sortedKeys(c.recorded) {
				if c.recorded[v] > c.recorded[top] {
					top = v
				}
			}
			fmt.Fprintf(w, "  The most frequent recorded verdict, %s: %d of %d%s.\n", top, c.recorded[top], c.judged, percent(c.recorded[top], c.judged))
		}
		pairs := sortedKeys(c.pairs)
		sort.SliceStable(pairs, func(i, j int) bool { return c.pairs[pairs[i]] > c.pairs[pairs[j]] })
		for _, p := range pairs {
			fmt.Fprintf(w, "  %s: %d\n", p, c.pairs[p])
		}
	}
	tokens := fmt.Sprintf("Tokens: %d in, %d out", c.in, c.out)
	if c.in > 0 {
		tokens += fmt.Sprintf(", at %.1f bytes for a token", float64(c.inBytes)/float64(c.in))
	}
	fmt.Fprintf(w, "Calls: %d in %s. %s.\n", c.calls, took(c.took), tokens)
}

// percent returns " (n%)" for a part of a whole, with no decimals, and "" for a whole of 0.
func percent(part, whole int) string {
	if whole == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d%%)", int(math.Round(100*float64(part)/float64(whole))))
}

// took prints a duration as hours and minutes, or under an hour as minutes and seconds.
func took(d time.Duration) string {
	if d >= time.Hour {
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return fmt.Sprintf("%dm%02ds", int(d/time.Minute), int(d%time.Minute/time.Second))
}
