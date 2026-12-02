package commands

import (
	"path/filepath"
	"strings"
	"testing"
)

// verifyCase is a parity case of verify of arg, from the folder of the memory repo, where the git store reads arg
// as a path in the repo.
func verifyCase(name, arg, want string) parityCase {
	return parityCase{name: name, dir: "memory", args: []string{"verify", arg}, want: want}
}

func TestVerifyEqualsTheGitStore(t *testing.T) {
	base := parityBase(t)
	// faults writes a note with a dead link, and a glossary entry whose forbidden word the note uses.
	faults := func(t *testing.T, home, repo string) {
		t.Helper()
		glossary := "# Glossary of ~\n\n- **level**: a folder of memory. Not: tier.\n"
		if out, err := run(t, home, glossary, "revise", "glossary.md", "--reason", "A test."); err != nil {
			t.Fatalf("revise: %v\n%s", err, out)
		}
		if out, err := run(t, filepath.Join(home, "dev"), "", "draft", "note", "broken", "--description", "Read when a link breaks."); err != nil {
			t.Fatalf("draft: %v\n%s", err, out)
		}
		// The checks of revise refuse both faults, so the test writes them by hand.
		writeT(t, repo, "dev/notes/broken.md", "---\nname: broken\ndescription: Read when a link breaks.\n---\n\nSee [the plan](none.md).\n")
		writeT(t, repo, "dev/notes/slow-search.md", "---\nname: slow-search\ndescription: Read when search is slow.\n---\n\nEach tier is slow.\n")
		gitT(t, repo, "add", "-A")
		gitT(t, repo, "commit", "-q", "-m", "test: two faults")
	}
	for _, c := range []parityCase{
		verifyCase("a clean document", "dev/app/memories/tests-before-code.md", "No faults, 0 warnings."),
		verifyCase("a clean level folder", "dev/app", "No faults, "),
		verifyCase("a kind folder", "dev/app/notes", "No faults, "),
		verifyCase("a topic folder", "dev/app/memories/payments", "No faults, "),
		verifyCase("a skill", "dev/app/skills/deploy/SKILL.md", "No faults, "),
		verifyCase("the whole repo", ".", "No faults, "),
		verifyCase("the whole repo with a slash", "./", "No faults, "),
		{name: "a dead link", dir: "memory", setup: faults, args: []string{"verify", "dev/notes/broken.md"}, want: `dev/notes/broken.md:6: fault: dead link to "none.md"`},
		{name: "a forbidden word of a glossary", dir: "memory", setup: faults, args: []string{"verify", "dev/notes/slow-search.md"}, want: `forbidden word "tier": glossary.md forbids it`},
		{name: "a level folder with faults", dir: "memory", setup: faults, args: []string{"verify", "dev"}, want: "2 faults"},
		{name: "a kind folder with faults", dir: "memory", setup: faults, args: []string{"verify", "dev/notes"}, want: "2 faults"},
		{name: "no argument", dir: "memory", args: []string{"verify"}, want: "usage: memcore verify <path>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			parity(t, base, c)
		})
	}
}

func TestVerifyRefusesAPathOnDisk(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	noteSQL(t, s, "n", noteText("n", "One."))
	writeT(t, home, "work/notes/disk.md", noteText("disk", "See [x](none.md)."))
	work := filepath.Join(home, "work")

	for _, arg := range []string{filepath.Join(work, "notes", "disk.md"), "notes/disk.md", "work/notes/disk.md", "../n.md", "notes/none.md", "notes/n.md/child"} {
		out, err := run(t, work, "", "verify", arg)
		if err == nil || !isInput(err) {
			t.Errorf("verify %s: %v\n%s", arg, err, out)
		}
	}
	for _, c := range []struct{ arg, want string }{
		{"notes/n.md", "No faults, 0 warnings.\n"},
		{"notes", "No faults, 0 warnings.\n"},
		{".", "No faults, 0 warnings.\n"},
		{"./", "No faults, 0 warnings.\n"},
		{"notes/", "No faults, 0 warnings.\n"},
	} {
		if out, err := run(t, work, "", "verify", c.arg); err != nil || out != c.want {
			t.Errorf("verify %s: %v\n%s", c.arg, err, out)
		}
	}
}

func TestVerifyRunsNoGit(t *testing.T) {
	home := newHome(t)
	app := mkdirT(t, filepath.Join(home, "dev", "app"))
	gitT(t, app, "init", "-q", "-b", "main")
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openSQL(t, dir)
	noteSQL(t, s, "broken", noteText("broken", "See [x](none.md)."))
	tmp := emptyTmp(t)
	marker := markerGit(t)

	for _, c := range []struct {
		arg  string
		want string
	}{
		{"dev/app", "No faults"},
		{"notes/broken.md", "fault: dead link"},
		{"notes/none.md", "no path of the store"},
	} {
		out, err := run(t, app, "", "verify", c.arg)
		if all := out + errText(err); !strings.Contains(all, c.want) {
			t.Errorf("verify %s: %v\n%s", c.arg, err, out)
		}
	}
	wantNoGit(t, marker, tmp)
}
