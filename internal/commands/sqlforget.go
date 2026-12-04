package commands

import (
	"flag"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// runSQLForget forgets a document of the SQLite store, or each file of the folder of a skill, with the reason, as
// runForget does. doc:<id> forgets exactly that one document, also at a path in conflict of paths, and never the
// folder of a skill. It runs no git.
func runSQLForget(env Env, args []string) error {
	flags := flag.NewFlagSet("forget", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	reason := flags.String("reason", "", "why the document goes")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return usageErr(err.Error())
	}
	if len(pos) != 1 || strings.TrimSpace(*reason) == "" {
		return usageErr("usage: memcore forget <path or name> --reason <text>")
	}
	env.event().Reason = *reason
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	doc, err := docIDArg(s, pos[0], "forget")
	if err != nil {
		return err
	}
	w, err := openWorkTree(s, doc)
	if err != nil {
		return err
	}
	defer w.close()
	repo := w.dir
	t, err := store.OpenTree(repo)
	if err != nil {
		return err
	}
	var target string
	var files, docs []string
	var ends func(sqlstore.Conflict) bool
	if doc != "" {
		docs = []string{doc}
		if target, err = w.livePath(doc, "forget"); err != nil {
			return err
		}
		files = []string{target}
		ends = func(c sqlstore.Conflict) bool {
			return c.Type == sqlstore.ConflictOfPaths && slices.ContainsFunc(c.Heads, func(h sqlstore.Version) bool { return h.Doc == doc })
		}
	} else {
		if target, files, err = forgetTarget(t, pos[0]); err != nil {
			return err
		}
		for _, f := range files {
			d, err := w.pathDoc(f, "forget")
			if err != nil {
				return err
			}
			if _, err := w.livePath(d, "forget"); err != nil {
				return err
			}
			if !slices.Contains(docs, d) {
				docs = append(docs, d)
			}
		}
	}
	env.event().Paths, env.event().Docs = []string{target}, docs
	if err := refuseConflicts(s, "forget", ends); err != nil {
		return err
	}
	// A topic index that another document keeps, in a conflict of paths, stays, so its folder needs no check.
	if store.IsTopicIndex(target) && (doc == "" || len(w.removed([]string{target}, doc)) > 0) {
		empty, err := topicEmpty(t, path.Dir(target))
		if err != nil {
			return err
		}
		if !empty {
			return inputErrf("%s holds documents, so forget removed nothing: move or forget them first, and the folder goes with the last one", path.Dir(target))
		}
	}

	before, err := guards.Faults(repo, nil)
	if err != nil {
		return err
	}
	var prune []string
	if target != files[0] {
		prune = []string{target}
	}
	// A path that another document keeps, in a conflict of paths, stays.
	gone := files
	if doc != "" {
		gone = w.removed(files, doc)
	}
	var emptied []string
	if len(gone) > 0 {
		if emptied, err = wouldPrune(t, gone, prune); err != nil {
			return err
		}
	}
	removed := slices.Clone(emptied)
	if len(gone) > 0 {
		removed = append([]string{target}, emptied...)
	}
	after, err := guards.Faults(repo, removed)
	if err != nil {
		return err
	}
	var linked []string
	for _, f := range after {
		if !slices.Contains(before, f) {
			fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
			if !slices.Contains(linked, f.Path) {
				linked = append(linked, f.Path)
			}
		}
	}
	if len(linked) > 0 {
		return inputErrf("%s links to %s, so forget removed nothing: revise %s first", strings.Join(linked, ", "), target, series(linked))
	}

	made, err := applyStore(s, w, storeChange{forgets: files, reason: *reason})
	if err != nil {
		return err
	}
	env.event().Made = versionIDs(made)
	fmt.Fprintf(env.Out, "Forgot %s.\n", target)
	return nil
}
