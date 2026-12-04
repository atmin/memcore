package commands

import (
	"errors"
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

// runSQLRevise replaces a document of the SQLite store with the one on standard input, checks it, and stores it
// with the reason, as runRevise does. The document is a path, the name of a memory, or doc:<id>. The new version
// names every head of the document as a parent. It runs no git.
func runSQLRevise(env Env, args []string) error {
	flags := flag.NewFlagSet("revise", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	reason := flags.String("reason", "", "why the document changes")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return usageErr(err.Error())
	}
	if len(pos) != 1 || strings.TrimSpace(*reason) == "" {
		return usageErr("usage: memcore revise <path or name> --reason <text> < document")
	}
	env.event().Reason = *reason
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	input, err := io.ReadAll(env.In)
	if err != nil {
		return fmt.Errorf("read standard input: %w", err)
	}
	doc, err := docIDArg(s, pos[0], "revise")
	if err != nil {
		return err
	}
	w, err := openWorkTree(s, doc)
	if err != nil {
		return err
	}
	defer w.close()
	repo := w.dir
	rel, doc, err := reviseTarget(w, pos[0], doc)
	if err != nil {
		return err
	}
	env.event().Paths, env.event().Docs = []string{rel}, []string{doc}
	if err := refuseConflicts(s, "revise", endsHeadsOf(doc)); err != nil {
		return err
	}
	full := filepath.Join(repo, filepath.FromSlash(rel))
	// A document whose heads are all forgets has no file in the tree. Its heads give the mode and the sessions.
	gone := w.forgotten(doc)
	var mode os.FileMode = 0o644
	if gone && w.docs[doc][0].Exec {
		mode = 0o755
	}
	if !gone {
		info, err := os.Stat(full)
		if err != nil {
			return fmt.Errorf("read %s: %w", rel, err)
		}
		mode = info.Mode().Perm()
	}

	content := input
	var warnings, sessions []string
	switch {
	case store.IsMemory(rel):
		m, err := store.ParseMemory(strings.NewReader(string(input)))
		if err != nil {
			return err
		}
		env.event().input(m.Name, m.Description, m.Type)
		if want := strings.TrimSuffix(path.Base(rel), ".md"); m.Name != want {
			return inputErrf("the name of %s is %s: a new name is memcore move", rel, want)
		}
		if m.Sessions, err = oldSessions(s, doc, full, gone || w.purged[rel]); err != nil {
			return fmt.Errorf("read the sessions of %s: %w", rel, err)
		}
		if agent, id := agentSession(); id != "" && !slices.Contains(m.Sessions, agent+":"+id) {
			m.Sessions = append(m.Sessions, agent+":"+id)
		}
		content, warnings, sessions = m.Bytes(), m.Warnings(), m.Sessions
	case store.HasFrontmatter(string(input)):
		fm, body, err := store.ParseFrontmatter(strings.NewReader(string(input)))
		if err != nil {
			return err
		}
		content = append(fm.Bytes(), []byte("\n"+body)...)
		if _, kind, _, err := sqlstore.ParsePath(rel); err == nil {
			if sessions, err = fileSessions(kind, content); err != nil {
				return inputErrf("read the sessions of %s: %w", rel, err)
			}
			env.event().input(sessions...) // a failed write of a session quotes it
		}
	}

	if found := guards.Secrets(string(content)); len(found) > 0 {
		for _, f := range found {
			fmt.Fprintf(env.Out, "%s:%d: %s\n", rel, f.Line, f.Message)
		}
		return inputErrf("the document holds a likely secret, so revise wrote nothing: remove the secret, then revise again")
	}
	if strings.HasSuffix(rel, ".md") {
		report, err := guards.VerifyContent(repo, rel, content)
		if err != nil {
			return err
		}
		for _, f := range report.Faults {
			fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
		}
		if len(report.Faults) > 0 {
			return inputErrf("%d faults, so revise wrote nothing", len(report.Faults))
		}
		for _, f := range report.Warnings {
			if !slices.Contains(warnings, f.Message) {
				fmt.Fprintf(env.Out, "%s:%d: warning: %s\n", f.Path, f.Line, f.Message)
			}
		}
	}
	for _, warning := range warnings {
		fmt.Fprintf(env.Out, "warning: %s\n", warning)
	}

	c := storeChange{writes: []file{{path: rel, content: content, mode: mode}}, reason: *reason,
		sessions: map[string][]string{rel: sessions}}
	made, err := applyStore(s, w, c)
	if errors.Is(err, errNoChange) {
		fmt.Fprintf(env.Out, "Nothing to revise: %s already holds this text.\n", rel)
		return nil
	}
	if err != nil {
		return err
	}
	env.event().Made = versionIDs(made)
	fmt.Fprintf(env.Out, "Revised %s.\n", rel)
	return nil
}

// reviseTarget returns the path and the document that revise changes. With doc:<id>, doc is that document, and
// the path is the path of its live heads. Otherwise the rules of the git store resolve arg in the work tree, and
// the document is the one with a live head there. A document whose live heads lie at different paths is refused.
func reviseTarget(w *workTree, arg, doc string) (string, string, error) {
	if doc != "" && w.forgotten(doc) && len(w.docs[doc]) > 1 {
		// Two forgets of one document are a conflict of heads, which a revise ends at their one path.
		rel, err := w.forgottenPath(doc)
		return rel, doc, err
	}
	if doc != "" {
		rel, err := w.livePath(doc, "revise")
		return rel, doc, err
	}
	// A live head that the tree does not hold, of a document with heads at two paths, still names its path.
	rel, err := cleanPath(arg)
	if err != nil || len(w.live[rel]) == 0 {
		t, err := store.OpenTree(w.dir)
		if err != nil {
			return "", "", err
		}
		if rel, err = resolve(t, arg); err != nil {
			return "", "", err
		}
	}
	if doc, err = w.pathDoc(rel, "revise"); err != nil {
		return "", "", err
	}
	if _, err := w.livePath(doc, "revise"); err != nil {
		return "", "", err
	}
	return rel, doc, nil
}

// oldSessions returns the sessions of a memory before a revise: those of its file in the tree, or for a document
// whose heads are all forgets or whose file stands for a purged body, those of the store.
func oldSessions(s *sqlstore.Store, doc, full string, noBody bool) ([]string, error) {
	if noBody {
		return s.Sessions(doc)
	}
	old, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	defer old.Close()
	was, err := store.ParseMemory(old)
	if err != nil {
		return nil, err
	}
	return was.Sessions, nil
}
