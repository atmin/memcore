package commands

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
)

// reviseCase is a parity case of revise of the document arg with stdin.
func reviseCase(name, arg, stdin, want string) storeCase {
	return storeCase{name: name, stdin: stdin, args: []string{"revise", arg, "--reason", "A test."}, want: want}
}

// noteT writes the first version of the note name at the root, with body.
func noteT(t *testing.T, s *sqlstore.Store, name, body string) sqlstore.Version {
	t.Helper()
	return writeVersionT(t, s, sqlstore.Change{Kind: "note", Name: name, Body: []byte(body)})
}

func TestReviseOfTheSameTextRecordsTheSession(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	if out, err := run(t, home, memoryText("fact", "Read when you need the fact.", "A fact."), "remember"); err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	n := versionCount(t, dir)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s2")

	out, err := run(t, home, memoryText("fact", "Read when you need the fact.", "A fact."), "revise", "fact", "--reason", "The same.")

	if err != nil || out != "Nothing to revise: memories/fact.md already holds this text.\n" {
		t.Errorf("revise: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
	h := headT(t, s, "", "memory", "fact")
	if got := sessionsOf(t, s, h.Doc); !reflect.DeepEqual(got, []string{"claude:s1", "claude:s2"}) {
		t.Errorf("the sessions are %v, want both", got)
	}
}

func TestReviseOfAPlanWithAnotherName(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	writeVersionT(t, s, sqlstore.Change{Kind: "plan", Name: "checkout", Body: []byte(noteText("checkout", "One."))})

	out, err := run(t, home, noteText("payment", "Two."), "revise", "plans/checkout.md", "--reason", "A test.")

	if err != nil || out != "Revised plans/checkout.md.\n" {
		t.Fatalf("revise: %v\n%s", err, out)
	}
	if got, want := showT(t, "plans/checkout.md"), "---\nname: checkout\ndescription: Read when you test payment.\n---\n\nTwo.\n"; got != want {
		t.Errorf("show prints %q, want %q", got, want)
	}
}

func TestReviseEndsAConflictOfHeads(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := noteT(t, s, "n", noteText("n", "One."))
	a := writeVersionT(t, s, nextChange(v, noteText("n", "A.")))
	b := writeVersionT(t, s, nextChange(v, noteText("n", "B.")))

	out, err := run(t, home, noteText("n", "Both."), "revise", "notes/n.md", "--reason", "Merge.")

	if err != nil || out != "Revised notes/n.md.\n" {
		t.Fatalf("revise: %v\n%s", err, out)
	}
	hs := headsOfDoc(t, s, v.Doc)
	if len(hs) != 1 || !reflect.DeepEqual(slices.Sorted(slices.Values(hs[0].Parents)), parentIDs(a, b)) {
		t.Errorf("the heads are %+v, want one head after both", hs)
	}
	if cs, err := s.Conflicts(); err != nil || len(cs) != 0 {
		t.Errorf("the conflicts are %v, %v; want none", cs, err)
	}
}

func TestReviseEndsHeadsAtTwoPaths(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := noteT(t, s, "n", noteText("n", "One."))
	a := writeVersionT(t, s, nextChange(v, noteText("n", "A.")))
	moved := nextChange(v, noteText("n", "B."))
	moved.Name = "m"
	b := writeVersionT(t, s, moved)
	n := versionCount(t, dir)

	for _, arg := range []string{"doc:" + v.Doc, "notes/n.md", "notes/m.md"} {
		out, err := run(t, home, noteText("n", "Both."), "revise", arg, "--reason", "Merge.")
		if err == nil || !strings.Contains(err.Error(), "memcore move doc:"+v.Doc) || !isInput(err) {
			t.Errorf("revise %s of a document with heads at two paths: %v\n%s", arg, err, out)
		}
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}

	out, err := run(t, home, "", "move", "doc:"+v.Doc, "k", "--reason", "One path.")

	if err != nil {
		t.Fatalf("move: %v\n%s", err, out)
	}
	hs := headsOfDoc(t, s, v.Doc)
	if len(hs) != 1 || hs[0].Name != "k" || !reflect.DeepEqual(slices.Sorted(slices.Values(hs[0].Parents)), parentIDs(a, b)) {
		t.Errorf("the heads are %+v, want one head at notes/k.md after both", hs)
	}
	if out, err := run(t, home, noteText("k", "Both."), "revise", "doc:"+v.Doc, "--reason", "Merge."); err != nil {
		t.Errorf("revise after the move: %v\n%s", err, out)
	}
}

func TestReviseByDocumentID(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := noteT(t, s, "n", noteText("n", "One."))

	out, err := run(t, home, noteText("n", "Two."), "revise", "doc:"+v.Doc[:8], "--reason", "By id.")

	if err != nil || out != "Revised notes/n.md.\n" {
		t.Fatalf("revise: %v\n%s", err, out)
	}
	h := headT(t, s, "", "note", "n")
	if h.Doc != v.Doc || !reflect.DeepEqual(h.Parents, []string{v.ID}) || h.Reason != "By id." {
		t.Errorf("the head is %+v, want a child of %s with the reason", h, v.ID)
	}
	n := versionCount(t, dir)
	for _, arg := range []string{"doc:" + v.Doc[:8] + "@" + h.ID[:6], "doc:xyz", "doc:" + strings.Repeat("0", 8)} {
		if out, err := run(t, home, noteText("n", "Three."), "revise", arg, "--reason", "A test."); err == nil || !isInput(err) {
			t.Errorf("revise %s: %v\n%s", arg, err, out)
		}
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
}

func TestReviseRefusesAConflictOfPaths(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	a := noteT(t, s, "n", noteText("n", "A."))
	b := noteT(t, s, "m", noteText("m", "B."))
	moved := nextChange(b, noteText("n", "B."))
	moved.Name = "n"
	writeVersionT(t, s, moved)
	n := versionCount(t, dir)

	out, err := run(t, home, noteText("n", "C."), "revise", "notes/n.md", "--reason", "A test.")

	if err == nil || !isInput(err) || !strings.Contains(err.Error(), "doc:<id>") ||
		!strings.Contains(err.Error(), a.Doc) || !strings.Contains(err.Error(), b.Doc) {
		t.Errorf("revise of a path in conflict: %v\n%s", err, out)
	}
	out, err = run(t, home, noteText("n", "C."), "revise", "doc:"+a.Doc, "--reason", "A test.")
	if err == nil || !strings.Contains(err.Error(), "the store has 1 conflicts, so revise writes nothing") {
		t.Errorf("revise doc:<id> of a document in conflict of paths: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
}

func TestReviseRefusesAStoreInConflict(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := noteT(t, s, "n", noteText("n", "One."))
	writeVersionT(t, s, nextChange(v, noteText("n", "A.")))
	writeVersionT(t, s, nextChange(v, noteText("n", "B.")))
	noteT(t, s, "other", noteText("other", "One."))
	n := versionCount(t, dir)

	out, err := run(t, home, noteText("other", "Two."), "revise", "notes/other.md", "--reason", "A test.")

	if err == nil || !strings.Contains(err.Error(), "the store has 1 conflicts, so revise writes nothing") {
		t.Errorf("revise of another document: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
}

func TestTwoRevisesGiveAConflict(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := noteT(t, s, "n", noteText("n", "One."))
	// The second revise runs whole while the first holds its work tree, so both read the same head.
	opened := 0
	workTreeOpened = func() {
		opened++
		if opened == 1 {
			if out, err := run(t, home, noteText("n", "Second."), "revise", "notes/n.md", "--reason", "Second."); err != nil {
				t.Errorf("the second revise: %v\n%s", err, out)
			}
		}
	}
	t.Cleanup(func() { workTreeOpened = func() {} })

	out, err := run(t, home, noteText("n", "First."), "revise", "notes/n.md", "--reason", "First.")

	if err != nil {
		t.Fatalf("the first revise: %v\n%s", err, out)
	}
	hs := headsOfDoc(t, s, v.Doc)
	if len(hs) != 2 || !reflect.DeepEqual(hs[0].Parents, []string{v.ID}) || !reflect.DeepEqual(hs[1].Parents, []string{v.ID}) {
		t.Fatalf("the heads are %+v, want two children of %s", hs, v.ID)
	}
	shown := showT(t, "notes/n.md")
	if !strings.Contains(shown, "First.") || !strings.Contains(shown, "Second.") {
		t.Errorf("show prints\n%s\nwant both heads", shown)
	}
}

func TestReviseAddsTheSession(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	if out, err := run(t, home, memoryText("fact", "Read when you need the fact.", "A fact."), "remember"); err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	plan := writeVersionT(t, s, sqlstore.Change{Kind: "plan", Name: "p", Body: []byte(noteText("p", "One."))})
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s2")

	for _, c := range []struct{ stdin, arg string }{
		{memoryText("fact", "Read when you need the fact.", "Another fact."), "fact"},
		{strings.Replace(noteText("p", "Two."), "\n---\n\n", "\nsessions:\n  - codex:t1\n---\n\n", 1), "plans/p.md"},
	} {
		if out, err := run(t, home, c.stdin, "revise", c.arg, "--reason", "A test."); err != nil {
			t.Fatalf("revise %s: %v\n%s", c.arg, err, out)
		}
	}
	m := headT(t, s, "", "memory", "fact")
	if got := sessionsOf(t, s, m.Doc); !reflect.DeepEqual(got, []string{"claude:s1", "claude:s2"}) || m.Session != "claude:s2" {
		t.Errorf("the memory has the sessions %v and the version session %q", got, m.Session)
	}
	if got := sessionsOf(t, s, plan.Doc); !reflect.DeepEqual(got, []string{"codex:t1"}) {
		t.Errorf("the plan has the sessions %v, want the list of standard input", got)
	}
	if got := showT(t, "plans/p.md"); !strings.Contains(got, "sessions:\n  - codex:t1\n---\n") {
		t.Errorf("show prints\n%s", got)
	}
}

func TestReviseEndsAConflictOfForgets(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := noteT(t, s, "n", noteText("n", "One."))
	a := writeVersionT(t, s, forgetChange(writeVersionT(t, s, nextChange(v, noteText("n", "A.")))))
	b := writeVersionT(t, s, forgetChange(writeVersionT(t, s, nextChange(v, noteText("n", "B.")))))
	m := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(memoryBody("Read when you need the fact.", "One.")), Sessions: []string{"claude:s0"}})
	ma := writeVersionT(t, s, forgetChange(writeVersionT(t, s, nextChange(m, memoryBody("Read when you need the fact.", "A.")))))
	mb := writeVersionT(t, s, forgetChange(writeVersionT(t, s, nextChange(m, memoryBody("Read when you need the fact.", "B.")))))
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")

	for _, c := range []struct {
		doc, stdin, want string
		forgets          []sqlstore.Version
	}{
		{v.Doc, noteText("n", "Back."), "Revised notes/n.md.\n", []sqlstore.Version{a, b}},
		{m.Doc, memoryText("fact", "Read when you need the fact.", "Back."), "Revised memories/fact.md.\n", []sqlstore.Version{ma, mb}},
	} {
		out, err := run(t, home, c.stdin, "revise", "doc:"+c.doc, "--reason", "Back.")
		if err != nil || out != c.want {
			t.Fatalf("revise: %v\n%s", err, out)
		}
		hs := headsOfDoc(t, s, c.doc)
		if len(hs) != 1 || hs[0].Forgotten || !reflect.DeepEqual(slices.Sorted(slices.Values(hs[0].Parents)), parentIDs(c.forgets...)) {
			t.Errorf("the heads are %+v, want one live head after both forgets", hs)
		}
	}
	if cs, err := s.Conflicts(); err != nil || len(cs) != 0 {
		t.Errorf("the conflicts are %v, %v; want none", cs, err)
	}
	if got := sessionsOf(t, s, m.Doc); !reflect.DeepEqual(got, []string{"claude:s0", "claude:s1"}) {
		t.Errorf("the memory has the sessions %v", got)
	}
}

// noteText returns a note with its frontmatter.
func noteText(name, body string) string {
	return "---\nname: " + name + "\ndescription: \"Read when you test " + name + ".\"\n---\n\n" + body + "\n"
}

func TestReviseCases(t *testing.T) {
	base := caseBase(t)
	note := "---\nname: slow-search\ndescription: Read when search is slow.\n---\n\n# Slow search\n\nAn index helps.\n"
	plan := "---\nname: checkout\ndescription: Read when you build the checkout.\n---\n\n# Checkout\n\nBuild the cart first.\n"
	withSessions := func(text string) string {
		return strings.Replace(text, "\n---\n\n", "\nsessions:\n  - claude:s0\n  - claude:s1\n---\n\n", 1)
	}
	rememberCard := func(t *testing.T, home string) {
		t.Helper()
		out, err := run(t, home+"/dev/app", memoryText("card-fees", "Read when a card fee looks wrong.", "A fee."), "remember", "--topic", "payments/cards")
		if err != nil {
			t.Fatalf("remember: %v\n%s", err, out)
		}
	}
	for _, c := range []storeCase{
		reviseCase("a memory", "dev/app/memories/tests-before-code.md",
			memoryText("tests-before-code", "Read before you write code: the tests come first.", "The tests come first, always."),
			"Revised dev/app/memories/tests-before-code.md."),
		reviseCase("a memory by its name", "person",
			memoryText("person", "Read when you need a fact about the person.", "Another fact."), "Revised memories/person.md."),
		reviseCase("a memory in a topic", "card-limits",
			memoryText("card-limits", "Read when a card payment fails.", "A higher limit."), "Revised dev/app/memories/payments/cards/card-limits.md."),
		reviseCase("a note", "dev/notes/slow-search.md", note, "Revised dev/notes/slow-search.md."),
		reviseCase("a plan", "dev/app/plans/checkout.md", plan, "Revised dev/app/plans/checkout.md."),
		reviseCase("a skill file", "dev/app/skills/deploy/SKILL.md",
			"---\nname: deploy\ndescription: Use when you deploy.\n---\n\n# Deploy\n\nRun the stack first.\n", "Revised dev/app/skills/deploy/SKILL.md."),
		reviseCase("a script that keeps its mode", "dev/bin/start-stack", "#!/bin/sh\necho start\n", "Revised dev/bin/start-stack."),
		reviseCase("a helper", "dev/bin/lib.sh", "# a helper\nhelp() { :; }\n", "Revised dev/bin/lib.sh."),
		reviseCase("conventions", "dev/app/conventions.md", "# Conventions\n\nTest first.\n", "Revised dev/app/conventions.md."),
		reviseCase("a new name in the frontmatter", "dev/app/memories/tests-before-code.md",
			memoryText("tests-later", "Read before you write code: the tests come first.", "A fact."), "a new name is memcore move"),
		reviseCase("a secret", "dev/notes/slow-search.md", strings.Replace(note, "An index helps.", "The key is "+"AKIA"+"IOSFODNN7EXAMPLE.", 1), "likely secret"),
		reviseCase("a fault", "dev/notes/slow-search.md", strings.Replace(note, "An index helps.", "See [the plan](none.md).", 1), "faults, so revise wrote nothing"),
		{name: "the same text", stdinOf: "dev/app/notes/incidents/outage.md", args: []string{"revise", "dev/app/notes/incidents/outage.md", "--reason", "A test."},
			want: "Nothing to revise: dev/app/notes/incidents/outage.md already holds this text."},
		{name: "the same memory", stdinOf: "dev/memories/small-commits.md", args: []string{"revise", "small-commits", "--reason", "A test."},
			want: "Nothing to revise: dev/memories/small-commits.md already holds this text."},
		reviseCase("a plan with a session list", "dev/app/plans/checkout.md", withSessions(plan), "Revised dev/app/plans/checkout.md."),
		reviseCase("a note with a session list", "dev/notes/slow-search.md", withSessions(note), "Revised dev/notes/slow-search.md."),
		{name: "a topic index as show prints it", before: rememberCard, stdinOf: "dev/app/memories/payments/cards/README.md",
			args: []string{"revise", "dev/app/memories/payments/cards/README.md", "--reason", "A test."},
			want: "Nothing to revise: dev/app/memories/payments/cards/README.md already holds this text."},
		{name: "a topic index with a new description", before: rememberCard, stdinOf: "dev/app/memories/payments/cards/README.md",
			replace: []string{"Read when you pay by card.", "Read when you pay with a card."},
			args:    []string{"revise", "dev/app/memories/payments/cards/README.md", "--reason", "A test."},
			want:    "Revised dev/app/memories/payments/cards/README.md."},
		reviseCase("no document", "dev/notes/none.md", note, "none.md"),
		reviseCase("no reason", "dev/notes/slow-search.md", note, "usage: memcore revise"),
	} {
		if c.name == "no reason" {
			c.args = []string{"revise", "dev/notes/slow-search.md"}
		}
		t.Run(c.name, func(t *testing.T) {
			runCase(t, base, c)
		})
	}
}

func TestReviseRunsNoGit(t *testing.T) {
	home := newHome(t)
	app := mkdirT(t, home+"/dev/app")
	mkdirT(t, filepath.Join(app, ".git"))
	storeEnv(t)
	importT(t, writeTree(t, eachKind))
	if out, err := run(t, app, memoryText("fact", "Read when you need the fact.", "A fact."), "remember"); err != nil {
		t.Fatalf("remember: %v\n%s", err, out)
	}
	tmp := emptyTmp(t)
	marker := markerGit(t)

	for _, c := range []struct {
		stdin, arg string
		ok         bool
	}{
		{memoryText("fact", "Read when you need the fact.", "Another fact."), "fact", true},
		{memoryText("fact", "Read when you need the fact.", "Another fact."), "dev/app/memories/fact.md", true},
		{memoryText("fact", "Read when you need the fact.", "See [x](none.md)."), "fact", false},
	} {
		out, err := run(t, app, c.stdin, "revise", c.arg, "--reason", "A test.")
		if (err == nil) != c.ok {
			t.Errorf("revise %s: %v\n%s", c.arg, err, out)
		}
	}
	wantNoGit(t, marker, tmp)
}
