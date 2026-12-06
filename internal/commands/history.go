package commands

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/atmin/memcore/internal/sqlstore"
)

// runHistory lists the versions of a document of the SQLite store, the newest first, with what each changed
// against its first parent. With a version, it prints the changed lines of that version in the unified format.
func runHistory(env Env, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return usageErr("usage: memcore history <path or name> [<version>] | doc:<id> [<version>]")
	}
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
