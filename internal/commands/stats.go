package commands

import (
	"bufio"
	"cmp"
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

	"github.com/atmin/memcore/internal/sqlstore"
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

// storeReflectFile holds the records of the reflect passes, in the folder of the store. It does not sync.
const storeReflectFile = "reflect.jsonl"

// storeDoc is what stats knows of one document of the store: its kind, its path, and whether it is live.
type storeDoc struct {
	kind string // the kind of its newest head, also for a forgotten document
	path string // the path of its newest head that is no forget, or of its newest head when it is forgotten
	live bool   // it has a head that is no forget
	at   int64  // the write time of the head at path
}

// docIndex holds the documents of the store today, from one read of the heads.
type docIndex struct {
	docs  map[string]*storeDoc        // by the id of the document
	paths map[string]map[string]int64 // the live documents at each path, with the time of their newest head there
}

// storeDocs reads the heads of the store once, and no history.
func storeDocs(s *sqlstore.Store) (docIndex, error) {
	hs, err := s.Heads()
	if err != nil {
		return docIndex{}, err
	}
	idx := docIndex{docs: map[string]*storeDoc{}, paths: map[string]map[string]int64{}}
	newest := map[string]sqlstore.Version{} // the newest head of each document
	for _, h := range hs {
		if n, ok := newest[h.Doc]; !ok || newer(h, n) {
			newest[h.Doc] = h
		}
	}
	for doc, h := range newest {
		p, _ := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		idx.docs[doc] = &storeDoc{kind: h.Kind, path: p, at: h.Time}
	}
	for _, h := range hs {
		if h.Forgotten {
			continue
		}
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			continue
		}
		d := idx.docs[h.Doc]
		if !d.live || h.Time > d.at || (h.Time == d.at && p < d.path) {
			d.live, d.path, d.at = true, p, h.Time
		}
		if idx.paths[p] == nil {
			idx.paths[p] = map[string]int64{}
		}
		if t, ok := idx.paths[p][h.Doc]; !ok || h.Time > t {
			idx.paths[p][h.Doc] = h.Time
		}
	}
	return idx, nil
}

// newer reports whether the version a is newer than b: a later write time, or the smaller id at the same time.
func newer(a, b sqlstore.Version) bool {
	return cmp.Or(cmp.Compare(a.Time, b.Time), cmp.Compare(b.ID, a.ID)) > 0
}

// docKey returns the key of a document, by which stats counts it: doc:<id>, with the whole id.
func docKey(doc string) string {
	return docPrefix + doc
}

// shortDoc returns 8 digits of the id of a document, as a label shows it.
func shortDoc(doc string) string {
	return doc[:min(8, len(doc))]
}

// docOf returns the document of the path p: the live document there. Of two, it is the one with the newer head,
// and with equal times the smaller id.
func (idx docIndex) docOf(p string) (string, bool) {
	best, at := "", int64(0)
	for doc, t := range idx.paths[p] {
		if best == "" || t > at || (t == at && doc < best) {
			best, at = doc, t
		}
	}
	return best, best != ""
}

// label returns the text that a print shows for a key. A live document shows its path, and a forgotten one its
// path with its id. Two live documents at one path each show their id too. Any other text shows itself.
func (idx docIndex) label(key string) string {
	doc, ok := strings.CutPrefix(key, docPrefix)
	d := idx.docs[doc]
	if !ok || d == nil || d.path == "" {
		return key
	}
	switch {
	case !d.live:
		return fmt.Sprintf("%s (forgotten doc:%s)", d.path, shortDoc(doc))
	case len(idx.paths[d.path]) > 1:
		return fmt.Sprintf("%s (doc:%s)", d.path, shortDoc(doc))
	}
	return d.path
}

// isMemory reports whether a key or a path counts as a memory: by the kind of the document of a key, and by
// store.IsMemory for a path with no document.
func (idx docIndex) isMemory(key string) bool {
	if doc, ok := strings.CutPrefix(key, docPrefix); ok {
		if d := idx.docs[doc]; d != nil {
			return d.kind == "memory"
		}
	}
	return store.IsMemory(key)
}

// names returns the keys of the documents of an event. An event with Docs names those documents. Otherwise it
// names the document of each of its paths. A path with no document, and an id that the store lacks, keep the path.
func (idx docIndex) names(e Event) []string {
	var out []string
	if len(e.Docs) > 0 {
		for i, doc := range e.Docs {
			switch {
			case idx.docs[doc] != nil:
				out = append(out, docKey(doc))
			case i < len(e.Paths):
				out = append(out, e.Paths[i])
			}
		}
		return out
	}
	for _, p := range e.Paths {
		if doc, ok := idx.docOf(p); ok {
			out = append(out, docKey(doc))
		} else {
			out = append(out, p)
		}
	}
	return out
}

// writtenDoc returns the document that a write line wrote: the first id of its Docs, or the document of its first
// path. It returns false for a line that wrote nothing: an error, or no version.
func (idx docIndex) writtenDoc(e Event) (string, bool) {
	if e.Outcome != "ok" || len(e.Made) == 0 {
		return "", false
	}
	if len(e.Docs) > 0 {
		return e.Docs[0], true
	}
	if len(e.Paths) > 0 {
		return idx.docOf(e.Paths[0])
	}
	return "", false
}

// versionRE matches an id in an error: a run of 7 to 64 hex digits.
var versionRE = regexp.MustCompile(`\b[0-9a-f]{7,64}\b`)

// countedEvents returns a copy of events for the count of stats. Each path of a read becomes the key of its
// document. Each id in an error that holds a digit becomes <version>.
func countedEvents(events []Event, idx docIndex) []Event {
	out := make([]Event, len(events))
	for i, e := range events {
		if readsOf(e) != nil {
			e.Paths = idx.names(e)
		}
		e.Error = versionRE.ReplaceAllStringFunc(e.Error, func(word string) string {
			if strings.ContainsAny(word, "0123456789") {
				return "<version>"
			}
			return word
		})
		out[i] = e
	}
	return out
}

// noFollow is the follower of the store: a read counts for its document, so no move carries it.
func noFollow([]logLine, time.Time) func(string, int) string {
	return func(p string, _ int) string { return p }
}

// runStats prints what the use log of the store says about the use of memory, per week, newest first. It has
// no review queue, so it prints no line of a review. It writes nothing itself. With a path, it prints the reads
// of each document under that path instead. It runs no git.
func runStats(env Env, args []string) error {
	if len(args) > 1 {
		return usageErr("usage: memcore stats [<path>]")
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	events, broken, err := readStoreLog(dir)
	if err != nil {
		return err
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	idx, err := storeDocs(s)
	if err != nil {
		return err
	}
	counted := countedEvents(events, idx)
	if len(args) == 1 {
		return writeStoreReadsUnder(env, idx, counted, broken, args[0])
	}
	now := clock().UTC()
	var b strings.Builder
	fmt.Fprintf(&b, "memcore stats to %s, in weeks of 7 days, newest first.\n", stamp(now))
	writeBroken(&b, broken)
	if len(events) == 0 && broken == 0 {
		b.WriteString("\nThe use log is empty.\n")
	}
	records, err := readReflectFile(filepath.Join(dir, storeReflectFile))
	if err != nil {
		return err
	}
	weeks := measureWeeks(counted, nil, now, weekRules{follow: noFollow, isMemory: idx.isMemory})
	countNewMemories(weeks, ordered(counted), idx, now)
	starts := map[string]time.Time{}
	for _, byAgent := range sessionStarts(events) {
		for session, e := range byAgent {
			if first, ok := starts[session]; !ok || eventTime(e).Before(first) {
				starts[session] = eventTime(e)
			}
		}
	}
	countMissesFrom(weeks, starts, records, now)
	for k, w := range weeks {
		if !writeWeekStart(&b, w) {
			continue
		}
		writeCapture(&b, w)
		writeNewMemories(&b, w, k)
		writeRest(&b, w, idx.label)
	}
	if len(events) > 0 {
		list := func() ([]string, error) { return storeUnread(s, idx, counted, now) }
		if err := writeUnreadWith(&b, events, now, list); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(env.Out, b.String()); err != nil {
		return fmt.Errorf("write the stats: %w", err)
	}
	return nil
}

// countNewMemories counts the new memories of each week, and the mistakes among them. A new memory is a line of
// remember that wrote. A later revise or forget that wrote its document within 14 days makes it a mistake.
func countNewMemories(weeks []week, lines []logLine, idx docIndex, now time.Time) {
	changes := map[string][]logLine{} // the revise and forget lines that wrote, by document
	for _, l := range lines {
		if l.Command != "revise" && l.Command != "forget" {
			continue
		}
		if doc, ok := idx.writtenDoc(l.Event); ok && !l.at.After(now) {
			changes[doc] = append(changes[doc], l)
		}
	}
	for _, l := range lines {
		d := now.Sub(l.at)
		k := int(d / weekLength)
		if l.Command != "remember" || d < 0 || k >= len(weeks) {
			continue
		}
		doc, ok := idx.writtenDoc(l.Event)
		if !ok {
			continue
		}
		weeks[k].fresh++
		for _, c := range changes[doc] {
			if c.place > l.place && !c.at.After(l.at.Add(mistakeWindow)) {
				weeks[k].freshMistakes++
				break
			}
		}
	}
}

// writeNewMemories writes the line of the new memories of week k, with its mistakes and its precision. A week that
// ended less than 14 days ago may still gain mistakes.
func writeNewMemories(b *strings.Builder, w week, k int) {
	if w.fresh == 0 {
		b.WriteString("  New memories: 0.\n")
		return
	}
	more := ""
	if time.Duration(k)*weekLength < mistakeWindow {
		more = " so far"
	}
	precision := int(math.Round(float64(w.fresh-w.freshMistakes) * 100 / float64(w.fresh)))
	fmt.Fprintf(b, "  New memories: %d, with %s%s. Precision: %d%%.\n", w.fresh, plural(w.freshMistakes, "mistake"), more, precision)
}

// storeUnread returns the labels of the live memories that no read of the 30 days before now names, sorted. A
// memory counts only when its first version is older than 30 days. Every read counts, with a session or without.
func storeUnread(s *sqlstore.Store, idx docIndex, lines []Event, now time.Time) ([]string, error) {
	since := now.Add(-unreadWindow)
	read := map[string]bool{}
	for _, e := range lines {
		if t := eventTime(e); t.After(since) && !t.After(now) {
			for _, k := range readsOf(e) {
				read[k] = true
			}
		}
	}
	var out []string
	for doc, d := range idx.docs {
		if !d.live || d.kind != "memory" || read[docKey(doc)] {
			continue
		}
		vs, err := s.History(doc)
		if err != nil {
			return nil, err
		}
		first, ok := firstTime(vs)
		if ok && time.Unix(0, first).Before(since) {
			out = append(out, idx.label(docKey(doc)))
		}
	}
	slices.Sort(out)
	return out, nil
}

// firstTime returns the time of the first version of a document: the oldest of its versions with no parent. A
// document that a write revived after a forget has more than one such version. A later version can hold an older
// time, from a machine with a slow clock, so the times of versions with parents do not count.
func firstTime(vs []sqlstore.Version) (int64, bool) {
	var first int64
	found := false
	for _, v := range vs {
		if len(v.Parents) == 0 && (!found || v.Time < first) {
			first, found = v.Time, true
		}
	}
	return first, found
}

// writeStoreReadsUnder prints the reads of each live memory, note and plan under a path of the store, in the whole
// use log, by the path of today. A read counts for its document. The path . covers the whole store.
func writeStoreReadsUnder(env Env, idx docIndex, events []Event, broken int, arg string) error {
	under, where, err := readsArg(arg, "the whole store")
	if err != nil {
		return err
	}
	now := clock().UTC()
	reads := map[string]int{}
	for _, e := range events {
		if eventTime(e).After(now) {
			continue
		}
		for _, k := range readsOf(e) {
			reads[k]++
		}
	}
	var docs []ranked
	for doc, d := range idx.docs {
		if !d.live || !slices.Contains([]string{"memory", "note", "plan"}, d.kind) {
			continue
		}
		if under != "" && d.path != under && !strings.HasPrefix(d.path, under+"/") {
			continue
		}
		docs = append(docs, ranked{reads[docKey(doc)], idx.label(docKey(doc))})
	}
	return printReads(env, docs, broken, where)
}
