package commands

import (
	"cmp"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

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

// runSQLStats prints what the use log of the store says about the use of memory, per week, newest first. It has
// no review queue, so it prints no line of a review. It writes nothing itself. With a path, it prints the reads
// of each document under that path instead. It runs no git.
func runSQLStats(env Env, args []string) error {
	if len(args) > 1 {
		return usageErr("usage: memcore stats [<path>], with " + storeSwitch + "=sqlite")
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
