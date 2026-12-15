package commands

import (
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

const historyArgs = "<path or name> [<version>] | doc:<id> [<version>] | [--recursive] [--since Nd] <scope> | --version <id>"
const historyUsage = "usage: memcore history " + historyArgs

const historyPrefixLen = 12

// runHistory selects a document, a scope or a version.
func runHistory(env Env, args []string) error {
	if len(args) > 0 && args[0] == "--version" {
		if len(args) != 2 {
			return usageErr(historyUsage)
		}
		return runHistoryVersion(env, args[1])
	}
	var recursive bool
	var age time.Duration
	for len(args) > 0 && (args[0] == "--recursive" || args[0] == "--since") {
		if args[0] == "--recursive" {
			if recursive {
				return usageErr(historyUsage)
			}
			recursive = true
			args = args[1:]
			continue
		}
		if age != 0 || len(args) < 2 {
			return usageErr(historyUsage)
		}
		var err error
		age, err = historyAge(args[1])
		if err != nil {
			return err
		}
		args = args[2:]
	}
	if len(args) < 1 || len(args) > 2 {
		return usageErr(historyUsage)
	}
	if args[0] == "." || strings.HasSuffix(args[0], "/") {
		if len(args) != 1 {
			return usageErr(historyUsage)
		}
		return runScopeHistory(env, args[0], recursive, age)
	}
	if recursive || age != 0 {
		return usageErr(historyUsage)
	}
	return runDocumentHistory(env, args)
}

// runDocumentHistory keeps the document forms, with line counts or a unified diff.
func runDocumentHistory(env Env, args []string) error {
	a, err := parseDocArg(args[0])
	if err != nil {
		return err
	}
	if a.session != "" {
		return inputErrf("%s names a transcript: history takes a document, and show prints a transcript", args[0])
	}
	var second string
	if len(args) == 2 {
		if second, err = parseRef(args[1]); err != nil {
			return err
		}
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
	ref := a.version
	if second != "" {
		if ref != "" {
			return usageErr("history takes one version: " + args[0] + " names one already, so leave out " + args[1])
		}
		ref = second
	}
	doc, err := findDoc(s, a)
	if err != nil {
		return err
	}
	vs, err := s.History(doc)
	if err != nil {
		return err
	}
	byID := make(map[string]sqlstore.Version, len(vs))
	for _, v := range vs {
		byID[v.ID] = v
	}
	if ref != "" {
		v, err := findVersion(s, doc, ref)
		if err != nil {
			return err
		}
		if a.path == "" {
			env.event().Paths = versionPaths(v)
		}
		return printChange(env.Out, s, v, byID)
	}
	if a.path == "" {
		heads, err := docHeads(s, doc)
		if err != nil {
			return err
		}
		env.event().Paths = versionPaths(heads...)
	}
	var out strings.Builder
	for _, v := range vs {
		change, err := describeChange(s, v, byID)
		if err != nil {
			return err
		}
		out.WriteString(historyLine(v, change))
	}
	_, err = io.WriteString(env.Out, out.String())
	return err
}

func runHistoryVersion(env Env, id string) error {
	ref, err := parseRef(id)
	if err != nil {
		return err
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	fit, err := s.VersionsByPrefix(ref)
	if err != nil {
		return err
	}
	switch len(fit) {
	case 0:
		return inputErrf("no version has an id that starts with %s", ref)
	case 1:
	default:
		return inputErrf("the reference %s fits %d versions, %s: give more of the id", ref, len(fit), strings.Join(versionIDs(fit), ", "))
	}
	v := fit[0]
	env.event().Paths = versionPaths(v)
	byID := make(map[string]sqlstore.Version)
	if len(v.Parents) > 0 {
		parents, err := s.VersionsByPrefix(v.Parents[0])
		if err != nil {
			return err
		}
		if len(parents) == 1 && parents[0].Doc == v.Doc {
			byID[parents[0].ID] = parents[0]
		}
	}
	return printChange(env.Out, s, v, byID)
}

// historyAge reads a positive number of 24-hour days without overflowing a duration.
func historyAge(arg string) (time.Duration, error) {
	const day = 24 * time.Hour
	digits, ok := strings.CutSuffix(arg, "d")
	days, err := strconv.ParseUint(digits, 10, 64)
	if !ok || err != nil || days == 0 || days > uint64(math.MaxInt64/day) {
		return 0, inputErrf("--since takes a positive number of days that fits a duration, such as 7d, and got %q", arg)
	}
	return time.Duration(days) * day, nil
}

type historyScope struct {
	level  string
	folder string
}

// parseHistoryScope reads a canonical path without a trailing slash. The empty path names the root.
func parseHistoryScope(p string, recursive bool) (historyScope, error) {
	if p == "" {
		return historyScope{}, nil
	}
	if clean, err := cleanPath(p); err != nil || clean != p {
		return historyScope{}, inputErrf("%q is not a clean path in the store", p)
	}
	if level, ok := store.LevelOf(p); ok {
		return historyScope{level: level}, nil
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if _, ok := wikiKindFolders[part]; !ok {
			continue
		}
		level, ok := store.LevelOf(strings.Join(parts[:i], "/"))
		if !ok || (part == "plans" && i < len(parts)-1) {
			break
		}
		if recursive {
			return historyScope{}, inputErrf("--recursive takes a level, and %q is a folder", p)
		}
		return historyScope{level: level, folder: p}, nil
	}
	return historyScope{}, inputErrf("%q names no level or folder of the store", p)
}

func runScopeHistory(env Env, arg string, recursive bool, age time.Duration) error {
	var since time.Time
	if age != 0 {
		since = clock().Add(-age)
	}
	var scope historyScope
	if arg == "." {
		home, err := home()
		if err != nil {
			return err
		}
		level, err := levelOf(env.Dir, home)
		if err != nil && !errors.Is(err, store.ErrOutsideHome) {
			return err
		}
		scope.level = level
	} else {
		p := strings.TrimSuffix(arg, "/")
		if !strings.HasPrefix(arg, "//") {
			p = strings.TrimPrefix(p, "/")
		}
		var err error
		scope, err = parseHistoryScope(p, recursive)
		if err != nil {
			return err
		}
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	list, collisions, err := s.ScopeHistoryWithCollisions(scope.level, scope.folder, recursive, historyPrefixLen)
	if err != nil {
		return err
	}
	if age != 0 {
		list.Versions = slices.DeleteFunc(list.Versions, func(v sqlstore.Version) bool {
			return time.Unix(0, v.Time).Before(since)
		})
	}
	return printScopeHistory(env.Out, historyRows(list), collisions)
}

// historyRow is one change in the CLI and wiki lists. It carries no body or session.
type historyRow struct {
	VersionID     string    `json:"version_id"`
	DocID         string    `json:"doc_id"`
	Time          time.Time `json:"time"`
	Action        string    `json:"action"`
	Path          string    `json:"path"`
	From          []string  `json:"from,omitempty"`
	Executable    *bool     `json:"executable,omitempty"`
	Parents       []string  `json:"parents"`
	Reason        string    `json:"reason,omitempty"`
	Held          bool      `json:"held"`
	MissingParent bool      `json:"missing_parent,omitempty"`
}

// historyRows describes changes using only version metadata. A missing parent leaves a gap in its row.
func historyRows(list sqlstore.HistoryList) []historyRow {
	rows := make([]historyRow, 0, len(list.Versions))
	for _, v := range list.Versions {
		r := historyRow{
			VersionID: v.ID, DocID: v.Doc, Time: time.Unix(0, v.Time).UTC(), Path: versionPath(v),
			Parents: v.Parents, Reason: v.Reason, Held: list.Held[v.ID],
		}
		if r.Parents == nil {
			r.Parents = []string{}
		}
		r.MissingParent = slices.ContainsFunc(v.Parents, func(id string) bool {
			_, ok := list.Parents[id]
			return !ok
		})
		var parent sqlstore.Version
		if len(v.Parents) > 0 {
			parent = list.Parents[v.Parents[0]]
			if parent.ID != "" && !v.Forgotten && !parent.Forgotten {
				if from := versionPath(parent); from != r.Path {
					r.From = []string{from}
				}
				if parent.Exec != v.Exec {
					r.Executable = &v.Exec
				}
			}
		}
		switch {
		case len(v.Parents) == 0:
			r.Action = "first version"
		case v.Forgotten:
			r.Action = "forget"
		case parent.Forgotten:
			r.Action = "return"
		case len(r.From) > 0:
			r.Action = "move"
		case r.Executable != nil && parent.Body == v.Body:
			r.Action = "mode change"
		case r.MissingParent:
			r.Action = "change"
		default:
			r.Action = "revision"
		}
		rows = append(rows, r)
	}
	return rows
}

func historyPrefix(id string, collisions map[string]bool) string {
	prefix := id[:historyPrefixLen]
	if collisions[prefix] {
		return id
	}
	return prefix
}

func printScopeHistory(w io.Writer, rows []historyRow, collisions sqlstore.HistoryIDCollisions) error {
	var out strings.Builder
	for _, r := range rows {
		id := historyPrefix(r.VersionID, collisions.Versions)
		if r.MissingParent {
			id = r.VersionID
		}
		fmt.Fprintf(&out, "%s %s %s", id, r.Time.Format(time.RFC3339), r.Action)
		if len(r.From) > 0 {
			fmt.Fprintf(&out, " from %q to", r.From[0])
		}
		fmt.Fprintf(&out, " %q", r.Path)
		if r.Executable != nil {
			if *r.Executable {
				out.WriteString(", executable flag set")
			} else {
				out.WriteString(", executable flag cleared")
			}
		}
		if len(r.Parents) > 1 {
			out.WriteString(", merge")
		}
		if r.MissingParent {
			out.WriteString(", missing parent")
		}
		if r.Held {
			out.WriteString(", held")
		}
		fmt.Fprintf(&out, ", doc:%s", historyPrefix(r.DocID, collisions.Documents))
		if len(r.Parents) > 0 {
			parents := r.Parents
			if !r.MissingParent {
				parents = make([]string, len(r.Parents))
				for i, p := range r.Parents {
					parents[i] = historyPrefix(p, collisions.Versions)
				}
			}
			out.WriteString(", parents " + strings.Join(parents, ", "))
		}
		if r.Reason != "" {
			fmt.Fprintf(&out, ", reason %q", r.Reason)
		}
		out.WriteByte('\n')
	}
	_, err := io.WriteString(w, out.String())
	if err != nil {
		return fmt.Errorf("print the scope history: %w", err)
	}
	return nil
}

// historyLine is the line of a version in the print of history: its label, and its change.
func historyLine(v sqlstore.Version, change string) string {
	return versionLabel(v) + ": " + change + "\n"
}

// versionLabel names a version as history and review print it: the first 12 characters of its id, its time, its
// machine, its session when it has one, and its reason when it has one.
func versionLabel(v sqlstore.Version) string {
	line := fmt.Sprintf("%s %s, on the machine %s", v.ID[:12], versionTime(v.Time), v.Machine)
	if v.Session != "" {
		line += ", in the session " + v.Session
	}
	if v.Reason != "" {
		line += ", for the reason " + strconv.Quote(v.Reason)
	}
	return line
}

// firstParent returns the first parent of v, and false for a first version.
func firstParent(v sqlstore.Version, byID map[string]sqlstore.Version) (sqlstore.Version, bool, error) {
	if len(v.Parents) == 0 {
		return sqlstore.Version{}, false, nil
	}
	p, ok := byID[v.Parents[0]]
	if !ok {
		return sqlstore.Version{}, false, fmt.Errorf("read the parent %s of the version %s: %w", v.Parents[0], v.ID, sqlstore.ErrNotFound)
	}
	return p, true, nil
}

// versionLines returns the lines of a version as show prints it, without the sessions of its document. A version
// that forgets has no line.
func versionLines(s *sqlstore.Store, v sqlstore.Version) ([]string, error) {
	if v.Forgotten {
		return nil, nil
	}
	b, err := s.Render(v)
	if err != nil {
		return nil, fmt.Errorf("read the version %s: %w", v.ID, err)
	}
	return splitLines(string(b)), nil
}

// describeChange says what a version changed against its first parent: the first version, a forget, a return, a
// move, a change of the executable flag, and the count of added and removed lines. It names a merge.
func describeChange(s *sqlstore.Store, v sqlstore.Version, byID map[string]sqlstore.Version) (string, error) {
	p, ok, err := firstParent(v, byID)
	if err != nil {
		return "", err
	}
	var parts []string
	switch {
	case !ok:
		parts = append(parts, "the first version")
	case v.Forgotten:
		parts = append(parts, "a forget")
	default:
		if p.Forgotten {
			parts = append(parts, "a return")
		} else if from, to := versionPath(p), versionPath(v); from != to {
			parts = append(parts, "a move from "+from+" to "+to)
		}
		if !p.Forgotten && p.Exec != v.Exec {
			parts = append(parts, map[bool]string{true: "the executable flag set", false: "the executable flag cleared"}[v.Exec])
		}
		lines, err := lineCounts(s, p, v)
		if err != nil {
			return "", err
		}
		if lines != "" {
			parts = append(parts, lines)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "no change of the text")
	}
	if len(v.Parents) > 1 {
		parts = append(parts, fmt.Sprintf("a merge of %d parents", len(v.Parents)))
	}
	return strings.Join(parts, ", "), nil
}

// lineCounts returns the count of the lines that v adds and removes against p, or "" when it changes none. A
// purged body has no lines to count, and the text says so.
func lineCounts(s *sqlstore.Store, p, v sqlstore.Version) (string, error) {
	a, err := versionLines(s, p)
	if errors.Is(err, sqlstore.ErrPurged) {
		return "the lines of a purged body", nil
	}
	if err != nil {
		return "", err
	}
	b, err := versionLines(s, v)
	if errors.Is(err, sqlstore.ErrPurged) {
		return "the lines of a purged body", nil
	}
	if err != nil {
		return "", err
	}
	added, removed := countChanges(lineChanges(a, b))
	if added+removed == 0 {
		return "", nil
	}
	noun := "lines"
	if added == 1 {
		noun = "line"
	}
	return fmt.Sprintf("%d %s added and %d removed", added, noun, removed), nil
}

// versionPath returns the path of a version in a tree, or its level, kind and name when it has no path.
func versionPath(v sqlstore.Version) string {
	p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name)
	if err != nil {
		return fmt.Sprintf("the %s %q at the level %q", v.Kind, v.Name, v.Level)
	}
	return p
}

// printChange prints the changed lines of v against its first parent in the unified format. A first version
// changes from /dev/null, and a version that forgets changes to /dev/null.
func printChange(w io.Writer, s *sqlstore.Store, v sqlstore.Version, byID map[string]sqlstore.Version) error {
	p, ok, err := firstParent(v, byID)
	if err != nil {
		return err
	}
	oldName, newName := "/dev/null", versionPath(v)+"@"+v.ID[:12]
	var a []string
	if ok {
		oldName = versionPath(p) + "@" + p.ID[:12]
		if a, err = versionLines(s, p); err != nil {
			return err
		}
	}
	if v.Forgotten {
		newName = "/dev/null"
	}
	b, err := versionLines(s, v)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, unified(oldName, newName, a, b))
	return err
}
