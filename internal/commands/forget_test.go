package commands

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
)

// forgetCase is a parity case of forget of arg.
func forgetCase(name, arg, want string) storeCase {
	return storeCase{name: name, args: []string{"forget", arg, "--reason", "A test."}, want: want}
}

func TestVerifyAfterAForgetInATopic(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	writeVersionT(t, s, sqlstore.Change{Kind: "topic", Name: "notes/incidents",
		Body: []byte("---\nname: incidents\ndescription: Read when you look into an incident.\n---\n\n## Notes\n\n- [outage](outage.md): Read when the service is down.\n")})
	noteT(t, s, "incidents/outage", noteText("outage", "Down."))
	noteT(t, s, "other", noteText("other", "Up."))

	out, err := run(t, home, "", "forget", "notes/incidents/outage.md", "--reason", "Done.")

	if err != nil || out != "Forgot notes/incidents/outage.md.\n" {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	ix, err := s.Head("", "topic", "notes/incidents")
	if err == nil {
		t.Errorf("the topic index has the live head %+v, want a forgotten one", ix)
	}
	w := workTreeT(t, s, "")
	report, err := guards.Verify(w.dir, ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Faults) != 0 {
		t.Errorf("verify of the work tree finds %v, want no fault", report.Faults)
	}
	if got := treeFiles(t, exportT(t)); len(got) != 1 {
		t.Errorf("the export holds %v, want only the other note", got)
	}
}

// skillT writes a skill deploy at the root: a SKILL.md that links to its helper, and the helper. It returns
// the first versions of both.
func skillT(t *testing.T, s *sqlstore.Store) (skill, helper sqlstore.Version) {
	t.Helper()
	skill = writeVersionT(t, s, sqlstore.Change{Kind: "skill", Name: "deploy/SKILL.md",
		Body: []byte("---\nname: deploy\ndescription: Use when you deploy.\n---\n\nRun [the helper](helper.sh).\n")})
	helper = writeVersionT(t, s, sqlstore.Change{Kind: "skill", Name: "deploy/helper.sh", Exec: true, Body: []byte("#!/bin/sh\necho deploy\n")})
	return skill, helper
}

// failInsertOf makes the store in dir refuse to insert a version with the name name, with a trigger.
func failInsertOf(t *testing.T, dir, name string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON version WHEN NEW.name = '` + name + `' BEGIN SELECT RAISE(ABORT, 'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
}

func TestForgetOfASkillIsOneTransaction(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	skill, helper := skillT(t, s)

	t.Run("refused", func(t *testing.T) {
		failInsertOf(t, dir, "deploy/helper.sh")
		n := versionCount(t, dir)
		out, err := run(t, home, "", "forget", "skills/deploy", "--reason", "Gone.")
		if err == nil || !strings.Contains(err.Error(), "refused by the test") {
			t.Fatalf("forget: %v\n%s", err, out)
		}
		if got := versionCount(t, dir); got != n {
			t.Errorf("the store holds %d versions, want %d", got, n)
		}
		db, err := sql.Open("sqlite", filepath.Join(dir, "memory.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`DROP TRIGGER refuse`); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("written", func(t *testing.T) {
		out, err := run(t, home, "", "forget", "skills/deploy", "--reason", "Gone.")
		if err != nil || out != "Forgot skills/deploy.\n" {
			t.Fatalf("forget: %v\n%s", err, out)
		}
		for _, v := range []sqlstore.Version{skill, helper} {
			hs := headsOfDoc(t, s, v.Doc)
			if len(hs) != 1 || !hs[0].Forgotten || hs[0].Reason != "Gone." {
				t.Errorf("the heads of %s are %+v, want one forget", v.Name, hs)
			}
		}
	})
}

// pathConflictT writes two notes that both hold notes/n.md, a and b, where b came from notes/m.md.
func pathConflictT(t *testing.T, s *sqlstore.Store) (a, b sqlstore.Version) {
	t.Helper()
	a = noteT(t, s, "n", noteText("n", "A."))
	first := noteT(t, s, "m", noteText("m", "B."))
	moved := nextChange(first, noteText("n", "B."))
	moved.Name = "n"
	return a, writeVersionT(t, s, moved)
}

func TestForgetByDocumentIDKeepsASharedPath(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	noteT(t, s, "linker", noteText("linker", "See [n](n.md)."))
	a, b := pathConflictT(t, s)

	out, err := run(t, home, "", "forget", "doc:"+a.Doc, "--reason", "One of two.")

	if err != nil || out != "Forgot notes/n.md.\n" {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	if hs := headsOfDoc(t, s, a.Doc); len(hs) != 1 || !hs[0].Forgotten {
		t.Errorf("the heads of the forgotten document are %+v", hs)
	}
	if h := headT(t, s, "", "note", "n"); h.ID != b.ID {
		t.Errorf("notes/n.md has the head %s, want the unchanged %s", h.ID, b.ID)
	}
	report, err := guards.Verify(workTreeT(t, s, "").dir, "notes/linker.md")
	if err != nil || len(report.Faults) != 0 {
		t.Errorf("verify of the link finds %v, %v; want no fault", report.Faults, err)
	}
}

func TestForgetByDocumentIDOfASkillFile(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	skill, helper := skillT(t, s)
	n := versionCount(t, dir)

	out, err := run(t, home, "", "forget", "doc:"+helper.Doc, "--reason", "The helper.")

	if err == nil || !strings.Contains(err.Error(), "skills/deploy/SKILL.md links to skills/deploy/helper.sh, so forget removed nothing") {
		t.Errorf("forget of a linked helper: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
	out, err = run(t, home, "", "forget", "doc:"+skill.Doc, "--reason", "The skill file.")
	if err != nil || out != "Forgot skills/deploy/SKILL.md.\n" {
		t.Fatalf("forget of SKILL.md: %v\n%s", err, out)
	}
	if h := headT(t, s, "", "skill", "deploy/helper.sh"); h.ID != helper.ID {
		t.Errorf("the helper has the head %+v, want it unchanged", h)
	}
}

func TestForgetByDocumentIDEndsAConflictOfPaths(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	other := noteT(t, s, "other", noteText("other", "One."))
	a, b := pathConflictT(t, s)
	n := versionCount(t, dir)

	for _, arg := range []string{"notes/other.md", "notes/n.md", "doc:" + other.Doc} {
		out, err := run(t, home, "", "forget", arg, "--reason", "A test.")
		if err == nil || !strings.Contains(err.Error(), "conflict of paths") && !strings.Contains(err.Error(), "name one as doc:<id>") {
			t.Errorf("forget %s in a store in conflict: %v\n%s", arg, err, out)
		}
	}
	if got := versionCount(t, dir); got != n {
		t.Fatalf("the store holds %d versions, want %d", got, n)
	}

	out, err := run(t, home, "", "forget", "doc:"+b.Doc[:8], "--reason", "The second.")

	if err != nil || out != "Forgot notes/n.md.\n" {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	if cs, err := s.Conflicts(); err != nil || len(cs) != 0 {
		t.Errorf("the conflicts are %v, %v; want none", cs, err)
	}
	if got := showT(t, "notes/n.md"); !strings.HasSuffix(got, "\n\nA.\n") {
		t.Errorf("show prints %q, want the body of the other document", got)
	}
	if h := headT(t, s, "", "note", "n"); h.ID != a.ID {
		t.Errorf("notes/n.md has the head %s, want %s", h.ID, a.ID)
	}
}

func TestForgetRunsNoGit(t *testing.T) {
	home := newHome(t)
	app := mkdirT(t, filepath.Join(home, "dev", "app"))
	mkdirT(t, filepath.Join(app, ".git"))
	dir := storeEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openStoreT(t, dir)
	skillT(t, s)
	noteT(t, s, "n", noteText("n", "One."))
	tmp := emptyTmp(t)
	marker := markerGit(t)

	for _, c := range []struct {
		arg string
		ok  bool
	}{
		{"skills/deploy", true},
		{"notes/n.md", true},
		{"notes/none.md", false},
	} {
		out, err := run(t, app, "", "forget", c.arg, "--reason", "A test.")
		if (err == nil) != c.ok {
			t.Errorf("forget %s: %v\n%s", c.arg, err, out)
		}
	}
	wantNoGit(t, marker, tmp)
}

func TestForgetByDocumentIDOfATopicIndexInConflict(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	topic, _ := topicT(t, s)
	other := writeVersionT(t, s, sqlstore.Change{Kind: "topic", Name: "notes/outages",
		Body: []byte("---\nname: outages\ndescription: Read when a service is down.\n---\n")})
	moved := nextChange(other, "---\nname: incidents\ndescription: Read when a service is down.\n---\n")
	moved.Name = "notes/incidents"
	writeVersionT(t, s, moved)

	out, err := run(t, home, "", "forget", "doc:"+other.Doc, "--reason", "One index.")

	if err != nil || out != "Forgot notes/incidents/README.md.\n" {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	if h := headT(t, s, "", "topic", "notes/incidents"); h.ID != topic.ID {
		t.Errorf("the topic index has the head %s, want the unchanged %s", h.ID, topic.ID)
	}
	if hs := headsOfDoc(t, s, other.Doc); len(hs) != 1 || !hs[0].Forgotten {
		t.Errorf("the other index has the heads %+v, want one forget", hs)
	}
}

// topicT writes the topic index of notes/incidents at the root, and the note outage in it.
func topicT(t *testing.T, s *sqlstore.Store) (topic, note sqlstore.Version) {
	t.Helper()
	topic = writeVersionT(t, s, sqlstore.Change{Kind: "topic", Name: "notes/incidents",
		Body: []byte("---\nname: incidents\ndescription: Read when you look into an incident.\n---\n")})
	return topic, noteT(t, s, "incidents/outage", noteText("outage", "Down."))
}

func TestForgetCases(t *testing.T) {
	base := caseBase(t)
	emptyTopic := func(t *testing.T, home, repo string) {
		t.Helper()
		if out, err := run(t, filepath.Join(home, "dev", "app"), "", "draft", "topic", "notes/empty", "--description", "Read when it is empty."); err != nil {
			t.Fatalf("draft topic: %v\n%s", err, out)
		}
	}
	linker := func(t *testing.T, home, repo string) {
		t.Helper()
		dev := filepath.Join(home, "dev")
		if out, err := run(t, dev, "", "draft", "note", "linker", "--description", "Read when you test a link."); err != nil {
			t.Fatalf("draft note: %v\n%s", err, out)
		}
		text := "---\nname: linker\ndescription: Read when you test a link.\n---\n\nSee [the search](slow-search.md).\n"
		if out, err := run(t, dev, text, "revise", "dev/notes/linker.md", "--reason", "A link."); err != nil {
			t.Fatalf("revise: %v\n%s", err, out)
		}
	}
	for _, c := range []storeCase{
		forgetCase("a memory by name", "person", "Forgot memories/person.md."),
		forgetCase("a note by path", "dev/notes/slow-search.md", "Forgot dev/notes/slow-search.md."),
		forgetCase("a skill by its folder", "dev/app/skills/deploy", "Forgot dev/app/skills/deploy."),
		forgetCase("a skill by its SKILL.md", "dev/app/skills/deploy/SKILL.md", "Forgot dev/app/skills/deploy."),
		forgetCase("a script", "dev/bin/start-stack", "Forgot dev/bin/start-stack."),
		forgetCase("a full topic index", "dev/app/memories/payments/README.md", "holds documents, so forget removed nothing"),
		forgetCase("a folder", "dev/app/memories/payments", "is a folder"),
		forgetCase("the last document of a topic", "dev/app/notes/incidents/outage.md", "Forgot dev/app/notes/incidents/outage.md."),
		forgetCase("the last document of a nested topic", "card-limits", "Forgot dev/app/memories/payments/cards/card-limits.md."),
		forgetCase("a memory beside a topic", "refunds", "Forgot dev/app/memories/payments/refunds.md."),
		forgetCase("no document", "dev/notes/none.md", "no document at dev/notes/none.md"),
		forgetCase("the conventions", "dev/app/conventions.md", "Forgot dev/app/conventions.md."),
		{name: "an empty topic index", setup: emptyTopic, args: []string{"forget", "dev/app/notes/empty/README.md", "--reason", "A test."},
			want: "Forgot dev/app/notes/empty/README.md."},
		{name: "a document that another links to", setup: linker, args: []string{"forget", "dev/notes/slow-search.md", "--reason", "A test."},
			want: "dev/notes/linker.md links to dev/notes/slow-search.md, so forget removed nothing"},
		{name: "no reason", args: []string{"forget", "person"}, want: "usage: memcore forget"},
	} {
		t.Run(c.name, func(t *testing.T) {
			runCase(t, base, c)
		})
	}
}
