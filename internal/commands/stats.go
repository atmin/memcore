package commands

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/store"
)

// clock returns the time of the call. Tests replace it.
var clock = time.Now

const (
	weekLength = 7 * 24 * time.Hour // stats counts in weeks of 7 days that end at the time of the call
	weekCount  = 4                  // stats prints weeks 0 to 3
	topReads   = 5                  // stats lists the five most-read memories
	topErrors  = 5                  // stats lists the five largest groups of failed calls
	// mistakeWindow is the time after a push that counts for mistakes. A revise or a forget of a memory in
	// this time makes the memory a mistake.
	mistakeWindow = 14 * 24 * time.Hour
	unreadWindow  = 30 * 24 * time.Hour // stats lists the memories with no logged read in 30 days
	unreadList    = 20                  // and names 20 of them at most
)

// queueSubjects start the subjects of the commits that agents add to the review queue.
var queueSubjects = []string{"remember:", "revise:", "forget:", "draft:", "move:", "post:"}

// fixupSubject starts the subject of a fixup, which push folds into the commit that it names.
const fixupSubject = "fixup! "

// fact is what git holds about a logged commit: its subject, and the paths that it changes.
type fact struct {
	subject string
	changes []fileStatus
}

// fileStatus is a path that a commit changes, with its status letter from git diff-tree. Examples of the
// letter are A, M and D.
type fileStatus struct{ status, path string }

// review counts the commits of the review queue in a week, and the memories that its pushes accepted.
type review struct {
	created, createdFixups int // the commits that agents add to the review queue, with the fixups among them
	pushed                 int
	byAgent                int // the pushed commits of the push lines that an agent ran
	dropped, droppedFixups int
	accepted               int // the pairs of a push and a memory that one of its commits adds or modifies
	mistakes               int // the accepted memories that a revise or a forget changed within 14 days
	missing                int // the logged commits of the week that git lacks
}

// tally counts the committed lines of remember, draft, revise and forget for one kind of document.
type tally struct{ remembered, drafted, revised, forgotten int }

// ranked is a number with what it counts: a path, or a group of failed calls.
type ranked struct {
	n    int
	text string
}

// cost is what orient printed for the header or a level, at its last print in a week.
type cost struct {
	name  string
	words int
	lines int // the lines that the budget counts, or -1 when the print holds none
}

// week holds the numbers of 7 days of the use log.
type week struct {
	end              time.Time // the week holds the times after end minus 7 days, up to end
	lines            int       // the lines of the use log in the week
	memories, others tally     // capture
	review           review
	sessions         int
	reads            int      // the reads with a session
	around           int      // the reads with a session that hook tool logged
	top              []ranked // the most-read memories, most first, ties by path
	printed          int      // the words of the prints of orient with a session
	prints           int      // the prints of orient with a session
	printers         int      // the sessions with a print of orient
	costs            []cost   // the header, then each level by its title
	failed           int
	errors           []ranked      // the largest groups of failed calls, largest first, ties by text
	moreErrors       int           // the groups after them
	fresh            int           // the new memories of the store: the lines of remember that wrote a memory
	freshMistakes    int           // the new memories that a revise or a forget changed within 14 days
	marks            [3]int        // the count of each mark, in the order of marks
	misses           verdictCounts // the verdicts of the reflect passes on the corrections of the week
	judged           int           // the sessions that started in the week, with a record of a reflect pass
	started          int           // the sessions with a logged start in the week
}

// writeBroken names the count of the lines of the use log that do not parse, when there are any.
func writeBroken(b *strings.Builder, broken int) {
	switch broken {
	case 0:
	case 1:
		b.WriteString("1 line of the use log does not parse, so stats leaves it out.\n")
	default:
		fmt.Fprintf(b, "%d lines of the use log do not parse, so stats leaves them out.\n", broken)
	}
}

// readsArg returns the path under which stats counts the reads, "" for the whole tree, and the text that names it.
func readsArg(arg, whole string) (under, where string, err error) {
	if path.Clean(filepath.ToSlash(arg)) == "." {
		return "", whole, nil
	}
	p, err := cleanPath(arg)
	if err != nil {
		return "", "", err
	}
	return p, p, nil
}

// printReads prints the reads of the documents docs under where, with the most reads first and ties by text.
func printReads(env Env, docs []ranked, broken int, where string) error {
	if len(docs) == 0 {
		return inputErrf("no memory, note or plan is under %s: memcore orient lists the documents", where)
	}
	slices.SortFunc(docs, func(a, b ranked) int {
		if a.n != b.n {
			return b.n - a.n
		}
		return strings.Compare(a.text, b.text)
	})
	var b strings.Builder
	fmt.Fprintf(&b, "Reads of the memories, notes and plans under %s, in the whole use log, by the path each one has now:\n", where)
	writeBroken(&b, broken)
	for _, d := range docs {
		fmt.Fprintf(&b, "%4d %s\n", d.n, d.text)
	}
	if _, err := io.WriteString(env.Out, b.String()); err != nil {
		return fmt.Errorf("write the reads: %w", err)
	}
	return nil
}

// readLogFile reads the use log in the file p, and counts the broken lines. A missing file holds no event.
func readLogFile(p string) ([]Event, int, error) {
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read the use log: %w", err)
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var events []Event
	broken := 0
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 { // only the end of the file reads nothing
			var e Event
			if json.Unmarshal(line, &e) != nil {
				broken++
			} else if _, terr := time.Parse(time.RFC3339, e.Time); terr != nil {
				broken++
			} else {
				events = append(events, e)
			}
		}
		if errors.Is(err, io.EOF) {
			return events, broken, nil
		}
		if err != nil {
			return nil, 0, fmt.Errorf("read the use log: %w", err)
		}
	}
}

// shaRE matches a full commit id, in SHA-1 or SHA-256.
var shaRE = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// weekRules are the rules of the loop of the weeks that differ between the two stores.
type weekRules struct {
	follow   func(lines []logLine, now time.Time) func(p string, place int) string // the path that a read counts under
	isMemory func(p string) bool                                                   // whether a read counts as a read of a memory
}

// gitRules are the rules of the weeks of the git store: a read follows the moves of its path.
var gitRules = weekRules{follow: follower, isMemory: store.IsMemory}

// measureWeeks computes the weeks of measure with the rules of a store.
func measureWeeks(events []Event, facts map[string]fact, now time.Time, rules weekRules) []week {
	start, ok := logStart(events)
	if !ok {
		return nil
	}
	var weeks []week
	for k := range weekCount {
		end := now.Add(-time.Duration(k) * weekLength)
		if end.Before(start) {
			break
		}
		weeks = append(weeks, week{end: end})
	}
	// The order of time decides the last print of orient, and what follows a push. Parallel calls append out of
	// that order. The log keeps whole seconds, so lines of one second keep the order of the file.
	lines := ordered(events)
	follow := rules.follow(lines, now)
	// A revise or a forget of a memory after its push makes a mistake, even in a later week.
	changed := map[string][]logLine{}
	in := make([][]logLine, len(weeks))
	for i := range lines {
		l := lines[i]
		d := now.Sub(l.at)
		if d < 0 {
			continue // a line after the call counts nowhere
		}
		if (l.Command == "revise" || l.Command == "forget") && len(l.Made) > 0 && len(l.Paths) > 0 {
			changed[l.Paths[0]] = append(changed[l.Paths[0]], l)
		}
		if k := int(d / weekLength); k < len(weeks) {
			in[k] = append(in[k], l)
		}
	}
	for k := range weeks {
		weeks[k].add(in[k], facts, changed, follow, rules.isMemory)
	}
	return weeks
}

// ordered returns the lines of the log in the order of time, each with its place in that order. Lines with the
// same time keep the order of events.
func ordered(events []Event) []logLine {
	lines := make([]logLine, len(events))
	for i, e := range events {
		lines[i] = logLine{Event: e, at: eventTime(e), index: i}
	}
	sort.SliceStable(lines, func(a, b int) bool { return lines[a].at.Before(lines[b].at) })
	for i := range lines {
		lines[i].place = i
	}
	return lines
}

// movesIn returns the committed moves of the log up to now, in the order of time.
func movesIn(lines []logLine, now time.Time) []logLine {
	var moves []logLine
	for _, l := range lines {
		if l.Command == "move" && l.Outcome == "ok" && len(l.Made) > 0 && len(l.Paths) == 2 && !l.at.After(now) {
			moves = append(moves, l)
		}
	}
	return moves
}

// rename carries a read of the path from to the path to, when the read lies between two places of the log.
type rename struct {
	from, to      string
	after, before int
}

// follower returns the path that a document read at a place of the log has now. Each later move of its path
// carries the read along. A dropped move undoes itself: the reads of its new path, between the move and the
// drop, go back to the old path.
func follower(lines []logLine, now time.Time) func(p string, place int) string {
	dropped := map[string]int{}
	for _, l := range lines {
		if l.Command == "drop" && l.Outcome == "ok" && !l.at.After(now) {
			for _, sha := range l.Dropped {
				dropped[sha] = l.place
			}
		}
	}
	var renames []rename
	for _, m := range movesIn(lines, now) {
		if d, ok := dropped[m.Made[0]]; ok {
			renames = append(renames, rename{from: m.Paths[1], to: m.Paths[0], after: m.place, before: d})
		} else {
			renames = append(renames, rename{from: m.Paths[0], to: m.Paths[1], after: -1, before: m.place})
		}
	}
	slices.SortStableFunc(renames, func(a, b rename) int { return a.before - b.before })
	return func(p string, place int) string {
		for _, r := range renames {
			if place > r.after && place < r.before && p == r.from {
				p = r.to
			}
		}
		return p
	}
}

// logLine is a line of the use log with its time, and its place in the order of time.
type logLine struct {
	Event
	at    time.Time
	place int
	index int // the index of the line in the events that ordered got
}

// add counts the lines of a week, oldest first. changed holds the committed revise and forget lines of each
// path. It covers the whole log up to the call. isMemory tells whether a read counts as a read of a memory.
func (w *week) add(lines []logLine, facts map[string]fact, changed map[string][]logLine, follow func(string, int) string, isMemory func(string) bool) {
	lacked := map[string]bool{}
	lookup := func(sha string) (fact, bool) {
		f, ok := facts[sha]
		if !ok && !lacked[sha] {
			lacked[sha] = true
			w.review.missing++
		}
		return f, ok
	}
	sessions, printers := map[string]bool{}, map[string]bool{}
	reads, groups := map[string]int{}, map[string]int{}
	last := map[string]cost{}
	for _, l := range lines {
		e := l.Event
		w.lines++
		for _, list := range [][]string{e.Made, e.Pushed, e.Dropped} {
			for _, sha := range list {
				lookup(sha) // a logged commit that git lacks counts as missing, though no number needs it
			}
		}
		if e.Session != "" {
			sessions[e.Session] = true
		}
		if len(e.Made) > 0 && len(e.Paths) > 0 {
			t := &w.others
			if store.IsMemory(e.Paths[0]) {
				t = &w.memories
			}
			switch e.Command {
			case "remember":
				t.remembered++
			case "draft":
				t.drafted++
			case "revise":
				t.revised++
			case "forget":
				t.forgotten++
			}
		}
		if slices.Contains([]string{"remember", "revise", "forget", "draft", "move", "post"}, e.Command) {
			for _, sha := range e.Made {
				w.review.created++
				if f, ok := lookup(sha); ok && strings.HasPrefix(f.subject, fixupSubject) {
					w.review.createdFixups++
				}
			}
		}
		switch {
		case e.Command == "push":
			w.review.push(l, lookup, changed)
		case e.Command == "drop" && e.Outcome == "ok":
			for _, sha := range e.Dropped {
				f, ok := lookup(sha)
				switch {
				case !ok:
				case strings.HasPrefix(f.subject, fixupSubject):
					w.review.dropped++
					w.review.droppedFixups++
				case isQueueSubject(f.subject):
					w.review.dropped++
				}
			}
		}
		if e.Session != "" {
			for _, p := range readsOf(e) {
				w.reads++
				if e.Hook == "tool" {
					w.around++
				}
				if p := follow(p, l.place); isMemory(p) {
					reads[p]++
				}
			}
		}
		if len(e.Words) > 0 {
			if e.Session != "" {
				printers[e.Session] = true
				w.prints++
				for _, n := range e.Words {
					w.printed += n
				}
			}
			for name, n := range e.Words {
				c := cost{name: name, words: n, lines: -1}
				if l, ok := e.Lines[name]; ok {
					c.lines = l
				}
				last[name] = c
			}
		}
		if e.Outcome == "error" {
			w.failed++
			groups[e.Command+": "+normalize(e)]++
		}
		for i, m := range marks {
			if slices.Contains(e.Marks, m) {
				w.marks[i]++
			}
		}
	}
	w.sessions = len(sessions)
	w.printers = len(printers)
	w.top = largest(reads, topReads)
	w.errors = largest(groups, topErrors)
	w.moreErrors = len(groups) - len(w.errors)
	if c, ok := last["header"]; ok {
		w.costs = append(w.costs, c)
	}
	var names []string
	for name := range last {
		if name != "header" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		w.costs = append(w.costs, last[name])
	}
}

// push counts the queue commits of a push line, whatever its outcome, and the memories that it accepted.
// A memory that a committed revise or forget changed within 14 days after the push is an accepted mistake.
func (r *review) push(l logLine, lookup func(string) (fact, bool), changed map[string][]logLine) {
	memories := map[string]bool{}
	for _, sha := range l.Pushed {
		f, ok := lookup(sha)
		if !ok {
			continue
		}
		if isQueueSubject(f.subject) {
			r.pushed++
			if l.By == "agent" {
				r.byAgent++
			}
		}
		for _, c := range f.changes {
			if (c.status == "A" || c.status == "M") && store.IsMemory(c.path) {
				memories[c.path] = true
			}
		}
	}
	for p := range memories {
		r.accepted++
		for _, c := range changed[p] {
			if c.place > l.place && !c.at.After(l.at.Add(mistakeWindow)) {
				r.mistakes++
				break
			}
		}
	}
}

// isQueueSubject reports whether a subject is that of a commit that an agent added to the review queue.
func isQueueSubject(subject string) bool {
	for _, s := range queueSubjects {
		if strings.HasPrefix(subject, s) {
			return true
		}
	}
	return false
}

// eventTime returns the time of a line. readLog keeps only lines with a valid time.
func eventTime(e Event) time.Time {
	t, _ := time.Parse(time.RFC3339, e.Time)
	return t
}

// logStart returns the time of the oldest line, and false when the log has none.
func logStart(events []Event) (time.Time, bool) {
	var start time.Time
	for i, e := range events {
		if t := eventTime(e); i == 0 || t.Before(start) {
			start = t
		}
	}
	return start, len(events) > 0
}

// writeUnreadWith writes what writeUnread writes, with list in place of the list of the git store.
func writeUnreadWith(b *strings.Builder, events []Event, now time.Time, list func() ([]string, error)) error {
	start, _ := logStart(events)
	if start.After(now.Add(-unreadWindow)) {
		fmt.Fprintf(b, "\nMemories with no logged read in 30 days:\n  The use log starts on %s, so this needs 30 days of it.\n",
			start.UTC().Format("2006-01-02"))
	} else {
		paths, err := list()
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "\nMemories with no logged read in 30 days: %d.\n", len(paths))
		for _, p := range paths[:min(len(paths), unreadList)] {
			fmt.Fprintf(b, "  %s\n", p)
		}
		if len(paths) > unreadList {
			fmt.Fprintf(b, "  and %d more\n", len(paths)-unreadList)
		}
	}
	var first time.Time
	for _, e := range events {
		if t := eventTime(e); e.Command == "hook" && e.Hook == "tool" && (first.IsZero() || t.Before(first)) {
			first = t
		}
	}
	if first.IsZero() {
		b.WriteString("The log holds no read around memcore yet.\n")
	} else {
		fmt.Fprintf(b, "The log holds reads around memcore since %s.\n", stamp(first))
	}
	return nil
}

// readsOf returns the reads of a line: the path of a successful show, or the paths that hook tool logged.
func readsOf(e Event) []string {
	switch {
	case e.Command == "show" && e.Outcome == "ok":
		return e.Paths
	case e.Command == "hook" && e.Hook == "tool":
		return e.Paths
	}
	return nil
}

// largest returns the n largest counts, largest first, ties by text, or nil when there are none.
func largest(counts map[string]int, n int) []ranked {
	var all []ranked
	for text, c := range counts {
		all = append(all, ranked{c, text})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].n != all[j].n {
			return all[i].n > all[j].n
		}
		return all[i].text < all[j].text
	})
	if len(all) > n {
		all = all[:n]
	}
	return all
}

var (
	commitRE = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	digitsRE = regexp.MustCompile(`[0-9]+`)
)

// normalize returns the error of a failed line with its variable parts replaced. So calls that failed the
// same way fall in one group. It replaces each path of the line, then each commit, then each run of digits.
func normalize(e Event) string {
	msg := e.Error
	paths := slices.Clone(e.Paths)
	sort.Slice(paths, func(i, j int) bool { return len(paths[i]) > len(paths[j]) })
	for _, p := range paths {
		if p != "" {
			msg = strings.ReplaceAll(msg, p, "<path>")
		}
	}
	msg = commitRE.ReplaceAllStringFunc(msg, func(word string) string {
		if strings.ContainsAny(word, "0123456789") {
			return "<commit>"
		}
		return word
	})
	return digitsRE.ReplaceAllString(msg, "<n>")
}

// writeWeekStart writes the first line of a week, and reports false for a week without a call. Such a week then
// holds only its misses, when it has some.
func writeWeekStart(b *strings.Builder, w week) bool {
	fmt.Fprintf(b, "\nThe 7 days to %s:\n", stamp(w.end))
	if w.lines == 0 {
		b.WriteString("  No call of memcore.\n")
		// A session can go on through a week without a call, and the person can correct it there.
		if w.misses != (verdictCounts{}) {
			writeMisses(b, w)
		}
		return false
	}
	return true
}

// writeCapture writes the line of the capture of a week.
func writeCapture(b *strings.Builder, w week) {
	m, o := w.memories, w.others
	fmt.Fprintf(b, "  Capture of memories: %d remembered, %d revised, %d forgotten. Other documents: %d drafted, %d revised, %d forgotten.\n",
		m.remembered, m.revised, m.forgotten, o.drafted, o.revised, o.forgotten)
}

// writeRest writes the lines of a week after the capture and the review: the use, the context, the friction, the
// marks and the misses. label gives the text of each most-read memory; nil keeps its text.
func writeRest(b *strings.Builder, w week, label func(string) string) {
	fmt.Fprintf(b, "  Use: %s, %s, %.1f per session, %d of them around memcore.\n",
		plural(w.sessions, "session"), plural(w.reads, "read"), w.perSession(), w.around)
	top := w.top
	if label != nil {
		top = make([]ranked, len(w.top))
		for i, r := range w.top {
			top[i] = ranked{r.n, label(r.text)}
		}
	}
	writeCounts(b, top, 0)
	fmt.Fprintf(b, "  Context: orient printed %.1f times per session, %s each, about %s.\n",
		w.printsPerSession(), plural(w.wordsPerPrint(), "word"), plural(tokens(w.wordsPerPrint()), "token"))
	for _, c := range w.costs {
		fmt.Fprintf(b, "    %s: %s, about %s", c.name, plural(c.words, "word"), plural(tokens(c.words), "token"))
		if c.lines >= 0 {
			fmt.Fprintf(b, ", %s of %d", plural(c.lines, "line"), budget)
			if c.lines > budget {
				b.WriteString(", over the budget")
			}
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(b, "  Friction: %s.\n", plural(w.failed, "failed call"))
	writeCounts(b, w.errors, w.moreErrors)
	fmt.Fprintf(b, "  Marks: %d #again, %d #wrong, %d #stale.\n", w.marks[0], w.marks[1], w.marks[2])
	writeMisses(b, w)
}

// writeMisses writes the misses of a week, and the sessions of the week that a reflect pass judged.
func writeMisses(b *strings.Builder, w week) {
	if w.judged == 0 && w.misses == (verdictCounts{}) {
		b.WriteString("  Misses: no judged session. memcore reflect judges them.\n")
		return
	}
	fmt.Fprintf(b, "  Misses: %d capture, %d retrieval, %d application, %d stale, in %s of %d.\n",
		w.misses.capture, w.misses.retrieval, w.misses.application, w.misses.stale, plural(w.judged, "judged session"), w.started)
}

// countMissesFrom fills the misses of each week as countMisses does, with starts, the start of each session.
func countMissesFrom(weeks []week, starts map[string]time.Time, records []reflectRecord, now time.Time) {
	at := func(t time.Time) (int, bool) {
		d := now.Sub(t)
		if d < 0 {
			return 0, false
		}
		k := int(d / weekLength)
		return k, k < len(weeks)
	}
	judged := map[string]bool{}
	for _, r := range records {
		judged[r.Session] = true
	}
	for session, start := range starts {
		if k, ok := at(start); ok {
			weeks[k].started++
			if judged[session] {
				weeks[k].judged++
			}
		}
	}
	for _, c := range reflectCorrections(records) {
		t, err := time.Parse(time.RFC3339, c.Time)
		if err != nil {
			continue
		}
		if k, ok := at(t); ok {
			weeks[k].misses.add(c.Verdict)
		}
	}
}

// perSession returns the reads per session of a week, rounded to one decimal, or 0 without a session.
func (w week) perSession() float64 {
	if w.sessions == 0 {
		return 0
	}
	return math.Round(float64(w.reads)*10/float64(w.sessions)) / 10
}

// printsPerSession returns the prints of orient per session with a print, rounded to one decimal, or 0 without one.
func (w week) printsPerSession() float64 {
	if w.printers == 0 {
		return 0
	}
	return math.Round(float64(w.prints)*10/float64(w.printers)) / 10
}

// wordsPerPrint returns the words of one print of orient with a session, rounded half away from zero. It
// returns 0 when the week has no such print.
func (w week) wordsPerPrint() int {
	if w.prints == 0 {
		return 0
	}
	return int(math.Round(float64(w.printed) / float64(w.prints)))
}

// writeCounts writes one line for each count, with the numbers aligned, then the count of the rest.
func writeCounts(b *strings.Builder, counts []ranked, rest int) {
	width := 0
	for _, c := range counts {
		width = max(width, len(strconv.Itoa(c.n)))
	}
	for _, c := range counts {
		fmt.Fprintf(b, "      %*d  %s\n", width, c.n, c.text)
	}
	if rest > 0 {
		fmt.Fprintf(b, "      and %d more\n", rest)
	}
}

// tokens estimates the tokens of English text from its words: words × 4 ÷ 3, rounded.
func tokens(words int) int {
	return int(math.Round(float64(words) * 4 / 3))
}

// plural writes a count with its noun, which takes an s unless the count is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// stamp writes a time in UTC to the minute, as stats prints it.
func stamp(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}
