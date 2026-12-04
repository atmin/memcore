package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// draftCase is a parity case of draft in the folder dir under home.
func draftCase(name, dir, want string, args ...string) storeCase {
	return storeCase{name: name, dir: dir, args: append([]string{"draft"}, args...), want: want}
}

func TestDraftOfAScriptIsExecutable(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)

	out, err := run(t, home, "", "draft", "script", "deploy-all", "--description", "Run when you deploy everything.")

	if err != nil || out != "Drafted bin/deploy-all. Fill it with memcore revise bin/deploy-all --reason <text>.\n" {
		t.Fatalf("draft: %v\n%s", err, out)
	}
	h := headT(t, s, "", "script", "deploy-all")
	if !h.Exec || h.Reason != "draft: bin/deploy-all" {
		t.Errorf("the head is %+v, want an executable script", h)
	}
	if got := treeFiles(t, exportT(t))["bin/deploy-all"]; !strings.HasPrefix(got, "-rwxr-xr-x\n#!/bin/sh\n") {
		t.Errorf("the export holds bin/deploy-all as %q", got)
	}
}

func TestDraftRefusesAStoreInConflict(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	pathConflictT(t, s)
	n := versionCount(t, dir)

	out, err := run(t, home, "", "draft", "note", "latency", "--description", "Read when it is slow.")

	if err == nil || !strings.Contains(err.Error(), "the store has 1 conflicts, so draft writes nothing") {
		t.Errorf("draft: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
}

func TestDraftRunsNoGit(t *testing.T) {
	home := newHome(t)
	app := mkdirT(t, filepath.Join(home, "dev", "app"))
	mkdirT(t, filepath.Join(app, ".git"))
	storeEnv(t)
	importT(t, writeTree(t, eachKind))
	tmp := emptyTmp(t)
	marker := markerGit(t)

	for _, c := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"note", "latency", "--description", "Read when it is slow."}, true},
		{[]string{"note", "fire", "--description", "Read when it burns.", "--topic", "payments"}, true},
		{[]string{"plan", "release", "--description", "Read when you release."}, false},
		{[]string{"script", "deploy-all", "--description", "Run when you deploy."}, true},
	} {
		out, err := run(t, app, "", append([]string{"draft"}, c.args...)...)
		if (err == nil) != c.ok {
			t.Errorf("draft %v: %v\n%s", c.args, err, out)
		}
	}
	wantNoGit(t, marker, tmp)
}

func TestDraftRefusesANameOnPath(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	bin := t.TempDir()
	script := func(folder, name string) string {
		writeT(t, folder, name, "#!/bin/sh\n")
		p := filepath.Join(folder, name)
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	script(bin, "mytool")
	// A link into another folder is a command on PATH like any other. A link into the folder files of the store
	// is the own link of memcore.
	elsewhere := script(t.TempDir(), "linked")
	own := script(mkdirT(t, filepath.Join(dir, filesFolder, "bin")), "ours")
	for name, target := range map[string]string{"linked": elsewhere, "ours": own} {
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, name := range []string{"mytool", "linked"} {
		out, err := run(t, home, "", "draft", "script", name, "--description", "Run when you test.")
		if err == nil || !strings.Contains(err.Error(), "on PATH already holds the name "+name) {
			t.Errorf("draft script %s: %v\n%s", name, err, out)
		}
	}
	if got := versionCount(t, dir); got != 0 {
		t.Errorf("the store holds %d versions, want none", got)
	}
	if out, err := run(t, home, "", "draft", "script", "ours", "--description", "Run when you test."); err != nil {
		t.Errorf("draft script ours, whose link points into the folder files: %v\n%s", err, out)
	}
}

func TestDraftCases(t *testing.T) {
	base := caseBase(t)
	for _, c := range []storeCase{
		draftCase("a plan", "dev", "Drafted dev/plans/search.md.", "plan", "search", "--description", "Read when you build the search."),
		draftCase("a note", "dev/app", "Drafted dev/app/notes/latency.md.", "note", "latency", "--description", "Read when the app is slow."),
		draftCase("a note with --topic", "dev/app", "Drafted dev/app/notes/incidents/fire.md.", "note", "fire", "--description", "Read when the data center burns.", "--topic", "incidents"),
		draftCase("a note with --at", "dev/app", "Drafted notes/travel.md.", "note", "travel", "--description", "Read when you travel.", "--at", "~"),
		draftCase("a topic", "dev", "Drafted dev/memories/tools/README.md.", "topic", "memories/tools", "--description", "Read when you pick a tool."),
		draftCase("a nested topic", "dev/app", "Drafted dev/app/notes/incidents/minor/README.md.", "topic", "notes/incidents/minor", "--description", "Read when an incident is minor."),
		draftCase("a skill", "dev", "Drafted dev/skills/review/SKILL.md.", "skill", "review", "--description", "Use when you review."),
		draftCase("a file of a skill", "dev/app", "Drafted dev/app/skills/deploy/checklist.md.", "skill", "deploy/checklist.md"),
		draftCase("an executable file of a skill", "dev/app", "Drafted dev/app/skills/deploy/run.sh.", "skill", "deploy/run.sh", "--exec"),
		draftCase("a helper", "dev", "Drafted dev/bin/util.sh.", "helper", "util.sh"),
		draftCase("a helper with --exec", "dev", "Drafted dev/bin/tool.sh.", "helper", "tool.sh", "--exec"),
		draftCase("a script", "dev/app", "Drafted dev/app/bin/deploy-all.", "script", "deploy-all", "--description", "Run when you deploy everything."),
		draftCase("a taken script name", "dev/app", "the script name start-stack is taken by dev/bin/start-stack", "script", "start-stack", "--description", "Run when you start."),
		draftCase("conventions", "dev", "Drafted dev/conventions.md.", "conventions"),
		draftCase("a glossary", "dev/app", "Drafted dev/app/glossary.md.", "glossary"),
		draftCase("a path that exists", "dev/app", "dev/app/plans/checkout.md exists: memcore revise changes it", "plan", "checkout", "--description", "Read when you check out."),
		draftCase("a missing topic", "dev/app", "no topic folder notes/none", "note", "fire", "--description", "Read when it burns.", "--topic", "none"),
		draftCase("a missing skill", "dev/app", "no skill none at ~/dev/app", "skill", "none/run.sh"),
		draftCase("a missing parent topic", "dev/app", "no topic folder notes/none", "topic", "notes/none/minor", "--description", "Read when it is minor."),
		draftCase("no description", "dev", "needs --description", "plan", "search"),
		draftCase("no kind", "dev", "no kind \"poem\"", "poem"),
		draftCase("a secret in the description", "dev", "likely secret", "note", "keys", "--description", "Read when you use "+"AKIA"+"IOSFODNN7EXAMPLE."),
	} {
		t.Run(c.name, func(t *testing.T) {
			runCase(t, base, c)
		})
	}
}
