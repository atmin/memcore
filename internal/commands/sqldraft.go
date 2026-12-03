package commands

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/store"
)

// runSQLDraft starts a document of any kind from its template at its level, and stores it, as runDraft does, in
// the SQLite store. The checks run on the work tree. It runs no git.
func runSQLDraft(env Env, args []string) error {
	flags := flag.NewFlagSet("draft", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	description := flags.String("description", "", "the line that the index shows")
	at := flags.String("at", "", "start the document at the level of this directory, on the path to home")
	executable := flags.Bool("exec", false, "make a file inside a skill executable")
	topic := flags.String("topic", "", "start a note in this topic folder of the notes folder")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return usageErr(err.Error())
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("usage: memcore draft <kind> [<name>] [--description <text>] [--at <dir>] [--topic <topic>]")
	}
	kind, name := pos[0], ""
	if len(pos) == 2 {
		name = pos[1]
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	if err := refuseConflicts(s, "draft", nil); err != nil {
		return err
	}
	h, err := home()
	if err != nil {
		return err
	}
	level, err := placeAtStore(env.Dir, *at, h)
	if err != nil {
		return err
	}
	folder := store.Folder(level)
	d, err := template(kind, name, strings.TrimSpace(*description), level, *executable)
	if err != nil {
		return err
	}
	if *topic != "" {
		if kind != "note" {
			return usageErr("--topic places only a note: memcore remember --topic places a memory")
		}
		if err := topicPath(*topic); err != nil {
			return err
		}
		d.path = path.Join("notes", *topic, name+".md")
	}
	rel := path.Join(folder, d.path)

	w, err := openWorkTree(s, "")
	if err != nil {
		return err
	}
	defer w.close()
	repo := w.dir
	if err := noSymlink(repo, rel); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(rel))); err == nil {
		return inputErrf("%s exists: memcore revise changes it", rel)
	}
	if *topic != "" {
		if err := needTopic(repo, level, "notes", *topic); err != nil {
			return err
		}
	}
	if kind == "topic" {
		if parent := path.Dir(name); strings.Contains(parent, "/") {
			kindFolder, sub, _ := strings.Cut(parent, "/")
			if err := needTopic(repo, level, kindFolder, sub); err != nil {
				return err
			}
		}
	}
	t, err := store.OpenTree(repo)
	if err != nil {
		return err
	}
	if d.inSkill != "" {
		if !t.Exists(path.Join(folder, "skills", d.inSkill, "SKILL.md")) {
			return inputErrf("no skill %s at %s: memcore draft skill %s starts it", d.inSkill, title(level), d.inSkill)
		}
	}
	if kind == "script" {
		// The work tree holds no link on PATH, so every name that PATH holds is taken.
		if err := freeScriptName(t, name); err != nil {
			return err
		}
	}
	if found := guards.Secrets(d.content); len(found) > 0 {
		return inputErrf("the draft holds a likely secret, so draft wrote nothing: remove the secret from the description")
	}
	if strings.HasSuffix(rel, ".md") {
		report, err := guards.VerifyContent(repo, rel, []byte(d.content))
		if err != nil {
			return err
		}
		for _, f := range report.Faults {
			fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
		}
		if len(report.Faults) > 0 {
			return inputErrf("%d faults, so draft wrote nothing", len(report.Faults))
		}
	}
	c := storeChange{writes: []file{{path: rel, content: []byte(d.content), mode: d.mode}}, reason: "draft: " + rel}
	made, err := applyStore(s, w, c)
	if err != nil {
		return err
	}
	env.event().Paths, env.event().Made = []string{rel}, versionIDs(made)
	fmt.Fprintf(env.Out, "Drafted %s. Fill it with memcore revise %s --reason <text>.\n", rel, rel)
	return nil
}
