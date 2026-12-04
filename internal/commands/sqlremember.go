package commands

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// runSQLRemember places, checks and stores a memory that it reads from standard input, as runRemember does,
// in the SQLite store. The checks run on the work tree. It runs no git.
func runSQLRemember(env Env, args []string) error {
	flags := flag.NewFlagSet("remember", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	isNew := flags.Bool("new", false, "write the memory even when near-duplicates exist")
	at := flags.String("at", "", "place the memory at the level of this directory, on the path to home")
	topic := flags.String("topic", "", "place the memory in this topic folder of the memories folder")
	if err := flags.Parse(args); err != nil {
		return usageErr(err.Error())
	}
	if flags.NArg() != 0 {
		return usageErr("usage: memcore remember [--new] [--at <dir>] [--topic <topic>] < memory.md")
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	if err := refuseConflicts(s, "remember", nil); err != nil {
		return err
	}
	m, err := store.ParseMemory(env.In)
	if err != nil {
		return err
	}
	env.event().input(m.Name, m.Description, m.Type)
	m.Sessions = nil
	if agent, id := agentSession(); id != "" {
		m.Sessions = []string{agent + ":" + id}
	}
	h, err := home()
	if err != nil {
		return err
	}
	level, err := placeAtStore(env.Dir, *at, h)
	if err != nil {
		return err
	}
	working, err := levelOf(env.Dir, h)
	if err != nil {
		return fmt.Errorf("place the memory: %w", err)
	}
	if *topic != "" {
		if err := topicPath(*topic); err != nil {
			return err
		}
	}
	rel := path.Join(store.Folder(level), "memories", *topic, m.Name+".md")

	w, err := openWorkTree(s, "")
	if err != nil {
		return err
	}
	defer w.close()
	repo := w.dir

	if *topic != "" {
		if err := needTopic(repo, level, "memories", *topic); err != nil {
			return err
		}
	}
	t, err := store.OpenTree(repo)
	if err != nil {
		return err
	}
	taken, err := findMemory(t, m.Name)
	if err != nil {
		return err
	}
	if taken != "" {
		return inputErrf("the name %s is taken by %s: choose another name", m.Name, taken)
	}
	// A file system that ignores case serves README.md for readme.md, so the path itself must be free.
	if _, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(rel))); err == nil {
		return inputErrf("a file exists at %s: choose another name", rel)
	}
	if !*isNew {
		// The working directory sees every level on its path. So near-duplicates come from there, even when
		// --at places the memory higher.
		dups, err := nearDuplicates(repo, working, m.Description)
		if err != nil {
			return err
		}
		if len(dups) > 0 {
			fmt.Fprintln(env.Out, "These memories on the path share most words of the description:")
			for _, d := range dups {
				fmt.Fprintf(env.Out, "- %s: %s\n", d.Path, d.Text)
			}
			return usageErr("near-duplicates exist, so remember wrote nothing: if the fact is new, run memcore remember --new")
		}
	}

	content := m.Bytes()
	if found := guards.Secrets(string(content)); len(found) > 0 {
		for _, f := range found {
			fmt.Fprintf(env.Out, "%s:%d: %s\n", rel, f.Line, f.Message)
		}
		return usageErr("the memory holds a likely secret, so remember wrote nothing: remove the secret, then remember again")
	}
	report, err := guards.VerifyContent(repo, rel, content)
	if err != nil {
		return err
	}
	if len(report.Faults) > 0 {
		for _, f := range report.Faults {
			fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
		}
		return inputErrf("%d faults, so remember wrote nothing", len(report.Faults))
	}
	c := storeChange{writes: []file{{path: rel, content: content, mode: 0o644}}, reason: "remember: " + rel,
		sessions: map[string][]string{rel: m.Sessions}}
	made, err := applyStore(s, w, c)
	if err != nil {
		return err
	}
	env.event().Paths, env.event().Made = []string{rel}, versionIDs(made)
	for _, v := range made {
		if p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name); err == nil && p == rel && !slices.Contains(env.event().Docs, v.Doc) {
			env.event().Docs = append(env.event().Docs, v.Doc)
		}
	}

	for _, warning := range m.Warnings() {
		fmt.Fprintf(env.Out, "warning: %s\n", warning)
	}
	for _, f := range report.Warnings {
		if !slices.Contains(m.Warnings(), f.Message) {
			fmt.Fprintf(env.Out, "%s:%d: warning: %s\n", f.Path, f.Line, f.Message)
		}
	}
	ix, err := s.Index(level)
	if err != nil {
		return err
	}
	if warning := budgetWarning(level, budgetLines(ix)); warning != "" {
		fmt.Fprintln(env.Out, warning)
	}
	o, err := sqlOrientation(s, filepath.Join(h, filepath.FromSlash(level)))
	if err != nil {
		return fmt.Errorf("measure the print of orient in %s: %w", title(level), err)
	}
	if warning := sizeWarning(level, o); warning != "" {
		fmt.Fprintln(env.Out, warning)
	}
	fmt.Fprintf(env.Out, "Remembered %s.\n", rel)
	return nil
}

// placeAtStore returns the level of a new document, as placeAt does, with levelOf in place of store.Level, so it
// runs no git.
func placeAtStore(dir, at, home string) (string, error) {
	level, err := levelOf(dir, home)
	if err != nil {
		return "", fmt.Errorf("place the document: %w", err)
	}
	if at == "" {
		return level, nil
	}
	// The target joins without filepath.Join, which would clean a ".." before a symlink resolves.
	target := at
	switch {
	case at == "~":
		target = home
	case strings.HasPrefix(at, "~/"):
		target = home + string(filepath.Separator) + at[2:]
	case !filepath.IsAbs(at):
		target = dir + string(filepath.Separator) + at
	}
	there, err := levelOf(target, home)
	if err != nil {
		return "", inputErrf("place the document at %s: %w", at, err)
	}
	if !slices.Contains(store.Path(level), there) {
		return "", inputErrf("%s is not on the path from %s to ~, so memcore places nothing there", at, title(level))
	}
	return there, nil
}
