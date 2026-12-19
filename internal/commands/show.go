package commands

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
	"github.com/atmin/memcore/internal/wiki"
)

// runShow prints a document of the SQLite store, an index, or an old version of a document. It prints a
// document as export writes it, and an index as the git store writes its file. It prints each head of a
// document in conflict, after a line that names the head. For a skill, a script and a conventions file, by a path
// or by doc:<id>, it prints the accepted version, and then each head that is not accepted, after a line that says
// so.
//
// With more than one argument, it reads the options of a transcript, which need a session:<id>: --from and --to
// keep the lines of a range of time, and --who keeps the lines of the speakers it names. With one argument, it
// reads no option, so a path may start with a hyphen.
func runShow(env Env, args []string) error {
	var r lineRange
	var who speakers
	switch {
	case len(args) == 0:
		return usageErr(showUsage)
	case len(args) > 1:
		var o showOptions
		var err error
		if args, o, err = parseShowOptions(args); err != nil {
			return err
		}
		if o.given() && !strings.HasPrefix(args[0], sessionPrefix) {
			return usageErr("the options of show need a session:<id>: " + showUsage)
		}
		if r, err = o.lineRange(); err != nil {
			return err
		}
		if err := checkSpeakers(o.who); err != nil {
			return err
		}
		who = o.who
	}
	a, err := parseShowArg(args[0])
	if err != nil {
		return err
	}
	if a.session != "" {
		return showSession(env, a.session, r, who)
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	if a, err = resolveArg(s, a); err != nil {
		return err
	}
	if a, err = nameArg(s, a); err != nil {
		return err
	}
	if a.path != "" {
		env.event().Paths = []string{a.path}
	}
	if a.path != "" && a.version == "" {
		text, ok, err := showIndex(s, a.path)
		if err != nil {
			return err
		}
		if ok {
			_, err = io.WriteString(env.Out, text)
			return err
		}
		if level, kind, name, err := sqlstore.ParsePath(a.path); err == nil && sqlstore.Waits(kind) {
			docs, done, err := showWaitingAt(env.Out, s, a.path, level, kind, name)
			if done {
				env.event().Docs = docs
			}
			if err != nil || done {
				return err
			}
		}
	}
	doc, err := findDoc(s, a)
	if err != nil {
		return err
	}
	env.event().Docs = []string{doc}
	if a.version != "" {
		v, err := findVersion(s, doc, a.version)
		if err != nil {
			return err
		}
		if a.path == "" {
			env.event().Paths = versionPaths(v)
		}
		return printVersion(env.Out, s, v)
	}
	heads, err := docHeads(s, doc)
	if err != nil {
		return err
	}
	where := a.path
	if where == "" {
		env.event().Paths = versionPaths(heads...)
		where = docPrefix + doc
		if slices.ContainsFunc(heads, func(h sqlstore.Version) bool { return sqlstore.Waits(h.Kind) }) {
			st, err := waitingFor(s, []string{doc}, nil, nil)
			if err != nil {
				return err
			}
			if done, err := writeWaiting(env.Out, s, where, st); err != nil || done {
				return err
			}
		}
	}
	if len(heads) == 1 {
		return printVersion(env.Out, s, heads[0])
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "%s is in conflict: its document %s has %d heads. A version that names all of them as parents ends the conflict.\n",
		where, doc, len(heads))
	if err := writeHeads(&out, s, heads); err != nil {
		return err
	}
	_, err = env.Out.Write(out.Bytes())
	return err
}

const showUsage = "usage: memcore show <path or name>[@<version>] | doc:<id>[@<version>] | session:<id> [--from <time>] [--to <time>] [--who <name>]"

// showOptions are the options of show, as given: each value of each option, in order.
type showOptions struct {
	from, to bound
	who      speakers
}

// whoNames are the speakers of a line of a transcript, as docs/transcripts.md § The format names them.
var whoNames = []string{"you", "agent", "call", "rejected", "parent"}

// speakers is a flag that may repeat, and collects each name of a speaker.
type speakers []string

func (p *speakers) String() string { return strings.Join(*p, ", ") }

func (p *speakers) Set(name string) error {
	*p = append(*p, name)
	return nil
}

// checkSpeakers refuses a name that whoNames does not hold, and an empty name.
func checkSpeakers(names speakers) error {
	for _, name := range names {
		if !slices.Contains(whoNames, name) {
			return inputErrf("--who %q names no speaker: a speaker is you, agent, call, rejected or parent", name)
		}
	}
	return nil
}

// bound collects each value of an option of a range, which may repeat. Each value must be a time, and the last
// one counts.
type bound []string

func (b *bound) String() string { return strings.Join(*b, " ") }

func (b *bound) Set(value string) error {
	*b = append(*b, value)
	return nil
}

// parseShowOptions reads the options of show before or after its one argument, and returns that argument and the
// options.
func parseShowOptions(args []string) ([]string, showOptions, error) {
	var o showOptions
	flags := flag.NewFlagSet("show", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Var(&o.from, "from", "the first time of the range")
	flags.Var(&o.to, "to", "the last time of the range")
	flags.Var(&o.who, "who", "a speaker whose lines show keeps")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return nil, showOptions{}, usageErr(err.Error() + ": " + showUsage)
	}
	if len(pos) != 1 {
		return nil, showOptions{}, usageErr(showUsage)
	}
	return pos, o, nil
}

// given reports whether an option was given.
func (o showOptions) given() bool { return len(o.from) > 0 || len(o.to) > 0 || len(o.who) > 0 }

// lineRange returns the range of the options. Each value of a bound must be a time, also an empty one, and a
// --from later than the last instant of the --to is an error.
func (o showOptions) lineRange() (lineRange, error) {
	var r lineRange
	var errs []error
	for _, v := range o.from {
		t, _, err := parseBound("--from", v)
		r.from, r.hasFrom, errs = t, true, append(errs, err)
	}
	for _, v := range o.to {
		t, second, err := parseBound("--to", v)
		r.to, r.toSecond, r.hasTo, errs = t, second, true, append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return lineRange{}, err
	}
	if r.hasFrom && r.hasTo && !r.holdsTo(r.from) {
		return lineRange{}, inputErrf("--from %s is later than --to %s: --from takes the first time of the range, and --to the last",
			o.from[len(o.from)-1], o.to[len(o.to)-1])
	}
	return r, nil
}

// boundForm is the form of a bound of a range: a date, the letter T, a time in whole seconds with an optional
// fraction after a dot, and Z or an offset of at most 23:59. time.Parse checks the range of each other value.
var boundForm = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(?:Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])$`)

// parseBound reads the value of the option name as a bound of a range. It reports whether the value holds whole
// seconds, with no fraction.
func parseBound(name, value string) (time.Time, bool, error) {
	m := boundForm.FindStringSubmatch(value)
	var t time.Time
	err := errors.New("no time")
	if m != nil {
		t, err = time.Parse(time.RFC3339, value)
	}
	if err != nil {
		return time.Time{}, false, inputErrf("%s %q is no time: give a time as history prints it, as 2026-12-17T19:37:43Z, or with a fraction and an offset, as 2026-12-17T21:37:43.250+02:00", name, value)
	}
	return t, m[1] == "", nil
}

// lineRange is the range of time of show session:<id>. It holds each line at or after from, and at or before to.
// A to in whole seconds holds its whole second: it ends at the next whole second, which it leaves out.
type lineRange struct {
	from, to       time.Time
	hasFrom, hasTo bool
	toSecond       bool
}

// given reports whether an option of the range was given.
func (r lineRange) given() bool { return r.hasFrom || r.hasTo }

// holds reports whether the instant t is inside the range.
func (r lineRange) holds(t time.Time) bool {
	return !(r.hasFrom && t.Before(r.from)) && r.holdsTo(t)
}

// holdsTo reports whether the instant t is at or before the last instant of to.
func (r lineRange) holdsTo(t time.Time) bool {
	switch {
	case !r.hasTo:
		return true
	case r.toSecond:
		return t.Before(r.to.Add(time.Second))
	}
	return !t.After(r.to)
}

// parseShowArg reads the argument of show as parseDocArg does, and also takes two more forms of a path: a path
// with a leading slash, and a link of the scheme memcore. Both start at the root of the store. A link takes the
// form memcore:///<path>, with no host, no query and no fragment, and its path is decoded once. An argument that
// starts with memcore: is always a link. doc:<id> and session:<id> stay as they are, and a path of the new forms
// that starts like one of them is an error.
func parseShowArg(arg string) (docArg, error) {
	if strings.HasPrefix(arg, docPrefix) || strings.HasPrefix(arg, sessionPrefix) {
		return parseDocArg(arg)
	}
	var p string
	switch {
	case len(arg) >= len(wiki.Scheme)+1 && strings.EqualFold(arg[:len(wiki.Scheme)+1], wiki.Scheme+":"):
		var err error
		if p, err = linkPath(arg); err != nil {
			return docArg{arg: arg}, err
		}
	case strings.HasPrefix(arg, "/"):
		p = arg
	default:
		return parseDocArg(arg)
	}
	p = strings.TrimLeft(p, "/")
	switch {
	case p == "":
		return docArg{arg: arg}, inputErrf("%s names the root of the store, which is no document: memcore show README.md prints the index of the root", arg)
	case strings.HasPrefix(p, docPrefix) || strings.HasPrefix(p, sessionPrefix):
		return docArg{arg: arg}, inputErrf("%s names the store path %s: an id goes without a leading slash and without the scheme, as doc:<id> or session:<id>", arg, p)
	}
	return parseDocArg(p)
}

// linkPath returns the path of the link of the scheme memcore in arg, decoded once and with its leading slashes.
// It refuses a link with no three slashes, a host, a query, a fragment or a broken escape.
func linkPath(arg string) (string, error) {
	rest := arg[len(wiki.Scheme)+1:]
	if !strings.HasPrefix(rest, "///") {
		if host, ok := strings.CutPrefix(rest, "//"); ok && host != "" {
			if end := strings.IndexAny(host, "/?#"); end >= 0 {
				host = host[:end]
			}
			if host != "" {
				return "", inputErrf("%s names the host %s, and show takes no host: a document goes with three slashes, as %s:///%s",
					arg, host, wiki.Scheme, rest[len("//"):])
			}
		}
		return "", inputErrf("%s is no link to a document: a document goes with three slashes, as %s:///%s", arg, wiki.Scheme, strings.TrimLeft(rest, "/"))
	}
	raw := rest[len("///"):]
	if strings.ContainsAny(raw, "?#") {
		return "", inputErrf("%s holds a query or a fragment, which show does not take: remove the query or the fragment, or encode a literal ? as %%3F and # as %%23", arg)
	}
	p, err := url.PathUnescape(raw)
	if err != nil {
		return "", inputErrf("%s holds a broken escape: %w; write each escape as %% and two hex digits, and a literal %% as %%25", arg, err)
	}
	return p, nil
}

// writeHeads writes each of heads after a line that names it, and a forget as that line alone.
func writeHeads(out *bytes.Buffer, s *sqlstore.Store, heads []sqlstore.Version) error {
	for _, h := range heads {
		if h.Forgotten {
			fmt.Fprintf(out, "== %s: forgotten\n", headLine(h))
			continue
		}
		b, err := renderDoc(s, h)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "== %s\n", headLine(h))
		out.Write(b)
		endLine(out) // the line of the next head starts on a line of its own
	}
	return nil
}

// endLine ends the text of out with a line feed, unless it is empty or ends with one.
func endLine(out *bytes.Buffer) {
	if b := out.Bytes(); len(b) > 0 && b[len(b)-1] != '\n' {
		out.WriteByte('\n')
	}
}

// waiting is the decision of show for the documents of a kind that waits at one path or of one id: which
// versions it shows as accepted, and which heads wait for an accept.
type waiting struct {
	docs       []string                      // the documents, sorted
	live       []string                      // the documents with a live head at the path, for a read by path
	forgotten  []string                      // the documents with a forget at the path, for a read by path
	accepted   []sqlstore.Version            // the accepted versions that show prints first
	conflict   *sqlstore.ConflictError       // the conflict of the accepted versions, or nil
	acceptedOf map[string][]sqlstore.Version // the accepted versions of each document at any path, the newest first
	heads      map[string][]sqlstore.Version // the heads of each document, the newest first
	held       []sqlstore.Version            // each head that is outside the accepted versions of its document
}

// showWaitingAt prints the documents of a kind that waits at the path p, the path of level, kind and name, by
// waitingAt and writeWaiting. It returns the ids of those documents.
func showWaitingAt(w io.Writer, s *sqlstore.Store, p, level, kind, name string) ([]string, bool, error) {
	st, err := waitingAt(s, level, kind, name)
	if err != nil {
		return nil, false, err
	}
	done, err := writeWaiting(w, s, p, st)
	return st.docs, done, err
}

// waitingAt decides for the documents of a kind that waits at the path of level, kind and name, by waitingFor: the
// documents of the accepted versions at the path, and of each head at the path.
func waitingAt(s *sqlstore.Store, level, kind, name string) (waiting, error) {
	shown, err := s.Shown(level, kind, name)
	var accepted []sqlstore.Version
	var conflict *sqlstore.ConflictError
	switch {
	case err == nil:
		accepted = []sqlstore.Version{shown}
	case errors.As(err, &conflict):
		accepted = conflict.Heads
	case !errors.Is(err, sqlstore.ErrNotFound):
		return waiting{}, err
	}
	var docs []string
	for _, v := range accepted {
		if !slices.Contains(docs, v.Doc) {
			docs = append(docs, v.Doc)
		}
	}
	live, forgotten, err := docsAtPath(s, level, kind, name)
	if err != nil {
		return waiting{}, err
	}
	for _, doc := range append(slices.Clone(live), forgotten...) {
		if !slices.Contains(docs, doc) {
			docs = append(docs, doc)
		}
	}
	st, err := waitingFor(s, docs, accepted, conflict)
	st.live, st.forgotten = live, forgotten
	return st, err
}

// waitingFor decides for the documents docs of a kind that waits, with the accepted versions and the conflict of a
// path. With no accepted version given and one document, it takes the accepted versions of that document at any
// path, so a waiting move shows the accepted version at its old path. Each head of a document that is outside the
// accepted versions of that document is held: a revise, a move and a forget too.
func waitingFor(s *sqlstore.Store, docs []string, accepted []sqlstore.Version, conflict *sqlstore.ConflictError) (waiting, error) {
	slices.Sort(docs)
	if len(accepted) == 0 && len(docs) == 1 {
		as, err := s.AcceptedOf(docs[0])
		if err != nil {
			return waiting{}, err
		}
		accepted = as
		if len(as) > 1 {
			conflict = &sqlstore.ConflictError{Conflict: sqlstore.Conflict{Type: sqlstore.ConflictOfAcceptedVersions, Doc: docs[0], Heads: as}}
		}
	}
	st := waiting{docs: docs, accepted: accepted, conflict: conflict, acceptedOf: map[string][]sqlstore.Version{}, heads: map[string][]sqlstore.Version{}}
	for _, doc := range docs {
		as, err := s.AcceptedOf(doc)
		if err != nil {
			return waiting{}, err
		}
		heads, err := docHeads(s, doc)
		if err != nil {
			return waiting{}, err
		}
		st.acceptedOf[doc] = as
		st.heads[doc] = heads
		for _, h := range heads {
			if !slices.ContainsFunc(as, func(a sqlstore.Version) bool { return a.ID == h.ID }) {
				st.held = append(st.held, h)
			}
		}
	}
	return st, nil
}

// writeWaiting prints the decision st under the label p: the accepted versions, and then each held head, after the
// line "<p> has a version that is not accepted: <id>". A label with no accepted version first gets a line that says
// so, and accepted versions in conflict print as the heads of a document in conflict do. A body that is purged or
// has not arrived prints as a line that says so. It reports false, and prints nothing, when no accepted version is
// shown and no head waits: show then prints the heads as for any other kind.
func writeWaiting(w io.Writer, s *sqlstore.Store, p string, st waiting) (bool, error) {
	if len(st.accepted) == 0 && len(st.held) == 0 {
		return false, nil
	}
	var out bytes.Buffer
	switch {
	case st.conflict != nil:
		fmt.Fprintf(&out, "%s is in conflict: %s.\n", p, st.conflict.Error())
		if err := writeHeads(&out, s, st.accepted); err != nil {
			return false, err
		}
	case len(st.accepted) == 1:
		if err := writeAvailable(&out, s, st.accepted[0]); err != nil {
			return false, err
		}
	default:
		fmt.Fprintf(&out, "%s has no accepted version.\n", p)
	}
	for _, h := range st.held {
		endLine(&out)
		fmt.Fprintf(&out, "%s has a version that is not accepted: %s\n", p, h.ID)
		if err := writeAvailable(&out, s, h); err != nil {
			return false, err
		}
	}
	_, err := w.Write(out.Bytes())
	return true, err
}

// writeAvailable writes the version v as printVersion prints it. A body that is purged or has not arrived writes
// one line that says so, so the versions after it still print.
func writeAvailable(out *bytes.Buffer, s *sqlstore.Store, v sqlstore.Version) error {
	err := printVersion(out, s, v)
	if note, ok := bodyNote(v, err); ok {
		out.WriteString(note)
		return nil
	}
	return err
}

// bodyNote returns the line of show for the version v whose print failed with err: a line that says that its body
// is purged or has not arrived. It reports false for every other error.
func bodyNote(v sqlstore.Version, err error) (string, bool) {
	switch {
	case errors.Is(err, sqlstore.ErrPurged):
		return fmt.Sprintf("The body of the version %s is purged.\n", v.ID), true
	case errors.Is(err, sqlstore.ErrNotFound):
		return fmt.Sprintf("The body of the version %s has not arrived.\n", v.ID), true
	}
	return "", false
}

// printVersion prints one version: the document as a file, or the line of a forget.
func printVersion(w io.Writer, s *sqlstore.Store, v sqlstore.Version) error {
	if v.Forgotten {
		_, err := io.WriteString(w, forgetText(v))
		return err
	}
	b, err := renderDoc(s, v)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// docHeads returns the heads of the document doc, the newest first.
func docHeads(s *sqlstore.Store, doc string) ([]sqlstore.Version, error) {
	vs, err := s.History(doc)
	if err != nil {
		return nil, err
	}
	named := map[string]bool{}
	for _, v := range vs {
		for _, p := range v.Parents {
			named[p] = true
		}
	}
	var out []sqlstore.Version
	for _, v := range vs {
		if !named[v.ID] {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b sqlstore.Version) int { return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// showIndex returns the text of the index at the path p: the index of a level, or the index of a topic folder
// with the frontmatter of its stored head. It returns false for a path that is no index.
func showIndex(s *sqlstore.Store, p string) (string, bool, error) {
	level, kind, name, err := sqlstore.ParsePath(p)
	switch {
	case errors.Is(err, sqlstore.ErrLevelIndex):
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		level, _ := store.LevelOf(dir)
		ix, err := s.Index(level)
		if err != nil {
			return "", false, err
		}
		if level != "" && len(ix.Lines) == 0 {
			live, err := hasLiveHead(s, level)
			if err != nil {
				return "", false, err
			}
			if !live {
				return "", false, noDocument(p) // a level with no document has no index
			}
		}
		return store.Render(ix), true, nil
	case err != nil || kind != "topic":
		return "", false, nil
	}
	folder, topic, _ := strings.Cut(name, "/")
	docKind := "memory"
	if folder == "notes" {
		docKind = "note"
	}
	ix, err := s.TopicIndex(level, docKind, topic)
	if errors.Is(err, sqlstore.ErrNotFound) {
		return "", false, nil // findDoc reports the forgotten or missing index
	}
	if err != nil {
		return "", false, err
	}
	h, err := s.Head(level, kind, name)
	var conflict *sqlstore.ConflictError
	if errors.As(err, &conflict) {
		return "", false, nil // runShow prints the heads in conflict
	}
	if err != nil {
		return "", false, err
	}
	text, err := topicFrom(s, h, ix)
	if err != nil {
		return "", false, err
	}
	return text, true, nil
}

// topicText returns the text of the topic index of the head h, as show prints it: the frontmatter of its
// stored body, and the list that the index of its topic folder gives.
func topicText(s *sqlstore.Store, h sqlstore.Version) (string, error) {
	folder, topic, _ := strings.Cut(h.Name, "/")
	docKind := "memory"
	if folder == "notes" {
		docKind = "note"
	}
	ix, err := s.TopicIndex(h.Level, docKind, topic)
	if err != nil {
		return "", err
	}
	return topicFrom(s, h, ix)
}

// topicFrom returns the text of the topic index of the head h with the lines of ix.
func topicFrom(s *sqlstore.Store, h sqlstore.Version, ix store.Index) (string, error) {
	b, err := s.Body(h.Body)
	if err != nil {
		return "", err
	}
	return store.RenderTopicFrom(b, ix)
}

// hasLiveHead reports whether the level holds a shown version that is not forgotten, such as a helper, which gives
// no line in its index.
func hasLiveHead(s *sqlstore.Store, level string) (bool, error) {
	hs, err := s.ShownAt([]string{level})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(hs, func(h sqlstore.Version) bool { return !h.Forgotten }), nil
}

// showSession prints the transcript of the archive that id selects: its header as one line, then each line as its
// time, who spoke and its text. id is the key of a transcript, or a prefix of a session. An id that fits several
// transcripts prints their keys, and an error. With a range, it prints only the lines inside the range. A line
// with no valid time counts at the time of the line before it, and a first line with no valid time is outside
// every range. With names of speakers, it prints only their lines. It finds the time of each line before it leaves
// out the lines of other speakers, so a line keeps the time of a line that it leaves out.
func showSession(env Env, id string, r lineRange, who speakers) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	// show reads only an archive that a sync made, and creates none.
	if _, err := os.Stat(filepath.Join(dir, archive.File)); errors.Is(err, fs.ErrNotExist) {
		return inputErrf("%s%s names no transcript: the archive of transcripts is empty", sessionPrefix, id)
	}
	a, err := archive.Open(dir)
	if err != nil {
		return err
	}
	defer a.Close()
	ts, err := a.Transcripts(id)
	if err != nil {
		return err
	}
	switch len(ts) {
	case 0:
		return inputErrf("%s%s names no transcript: session:<id> takes the key of a transcript, or a prefix of its session", sessionPrefix, id)
	case 1:
	default:
		var w strings.Builder
		for _, t := range ts {
			fmt.Fprintf(&w, "%s%s\n", sessionPrefix, t.Key)
		}
		if _, err := io.WriteString(env.Out, w.String()); err != nil {
			return fmt.Errorf("print the keys of the transcripts: %w", err)
		}
		return inputErrf("%s%s fits %d transcripts: show one by its key, as printed above", sessionPrefix, id, len(ts))
	}
	lines, err := a.Lines(ts[0].ID)
	if err != nil {
		return err
	}
	var w bytes.Buffer
	enc := json.NewEncoder(&w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ts[0].Header); err != nil {
		return fmt.Errorf("print the header of the transcript: %w", err)
	}
	var at time.Time // the time of the line, or of the line before it
	timed := false
	for _, l := range lines {
		if t, err := time.Parse(time.RFC3339, l.Time); err == nil {
			at, timed = t, true
		}
		if r.given() && (!timed || !r.holds(at)) {
			continue
		}
		if len(who) > 0 && !slices.Contains(who, l.Who) {
			continue
		}
		fmt.Fprintf(&w, "%s %s: %s\n", l.Time, l.Who, l.Text)
	}
	if _, err := env.Out.Write(w.Bytes()); err != nil {
		return fmt.Errorf("print the transcript: %w", err)
	}
	return nil
}
