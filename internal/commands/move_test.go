package commands

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
)

// moveCase is a parity case of move of arg to the target to.
func moveCase(name, arg, to, want string) storeCase {
	return storeCase{name: name, args: []string{"move", arg, to, "--reason", "A test."}, want: want}
}

func TestMoveKeepsTheDocument(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	v1 := noteT(t, s, "n", noteText("n", "One."))
	v2 := writeVersionT(t, s, nextChange(v1, noteText("n", "Two.")))

	out, err := run(t, home, "", "move", "notes/n.md", "m", "--reason", "A new name.")

	if err != nil || out != "Moved notes/n.md to notes/m.md.\n" {
		t.Fatalf("move: %v\n%s", err, out)
	}
	h := headT(t, s, "", "note", "m")
	if h.Doc != v1.Doc || !reflect.DeepEqual(h.Parents, []string{v2.ID}) || h.Reason != "A new name." {
		t.Errorf("the head is %+v, want the document %s after %s", h, v1.Doc, v2.ID)
	}
	history, err := run(t, home, "", "history", "notes/m.md")
	if err != nil {
		t.Fatalf("history: %v\n%s", err, history)
	}
	for _, v := range []sqlstore.Version{v1, v2, h} {
		if !strings.Contains(history, v.ID[:12]) {
			t.Errorf("history lists no version %s:\n%s", v.ID, history)
		}
	}
	if _, err := s.Head("", "note", "n"); err == nil {
		t.Errorf("notes/n.md still has a live head")
	}
}

func TestMoveIsOneTransaction(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := noteT(t, s, "n", noteText("n", "One."))
	noteT(t, s, "linker", noteText("linker", "See [n](n.md)."))
	failInsertOf(t, dir, "linker")
	n := versionCount(t, dir)

	out, err := run(t, home, "", "move", "notes/n.md", "m", "--reason", "A new name.")

	if err == nil || !strings.Contains(err.Error(), "refused by the test") {
		t.Fatalf("move: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
	if h := headT(t, s, "", "note", "n"); h.ID != v.ID {
		t.Errorf("notes/n.md has the head %s, want the unchanged %s", h.ID, v.ID)
	}
}

func TestMoveRewritesTheLinks(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	noteT(t, s, "n", noteText("n", "One."))
	linker := noteT(t, s, "linker", noteText("linker", "See [n](n.md)."))

	out, err := run(t, home, "", "move", "notes/n.md", "m", "--reason", "A new name.")

	if err != nil {
		t.Fatalf("move: %v\n%s", err, out)
	}
	h := headT(t, s, "", "note", "linker")
	if h.Doc != linker.Doc || !reflect.DeepEqual(h.Parents, []string{linker.ID}) || h.Reason != "A new name." {
		t.Errorf("the linker has the head %+v", h)
	}
	if got := showT(t, "notes/linker.md"); !strings.Contains(got, "[n](m.md)") {
		t.Errorf("show of the linker prints\n%s", got)
	}
}

func TestMoveByDocumentIDEndsAConflictOfPaths(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	a, b := pathConflictT(t, s)
	// The tree of a plain command holds the head with the smaller id, so the move names the other document.
	held, other := a, b
	if b.ID < a.ID {
		held, other = b, a
	}
	n := versionCount(t, dir)
	if out, err := run(t, home, "", "move", "notes/n.md", "k", "--reason", "A test."); err == nil {
		t.Errorf("move of a path in conflict: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Fatalf("the store holds %d versions, want %d", got, n)
	}

	out, err := run(t, home, "", "move", "doc:"+other.Doc, "k", "--reason", "Apart.")

	if err != nil || out != "Moved notes/n.md to notes/k.md.\n" {
		t.Fatalf("move: %v\n%s", err, out)
	}
	if cs, err := s.Conflicts(); err != nil || len(cs) != 0 {
		t.Errorf("the conflicts are %v, %v; want none", cs, err)
	}
	moved := headT(t, s, "", "note", "k")
	if moved.Doc != other.Doc || !reflect.DeepEqual(moved.Parents, []string{other.ID}) || moved.Body != other.Body {
		t.Errorf("notes/k.md has the head %+v, want the document %s with its own body", moved, other.Doc)
	}
	if h := headT(t, s, "", "note", "n"); h.ID != held.ID {
		t.Errorf("notes/n.md has the head %s, want the unchanged %s", h.ID, held.ID)
	}
}

func TestMoveRefusesToRewriteADocumentInConflict(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	// The document d has heads at two paths, and the note c, in conflict of heads, links to one of them.
	d := noteT(t, s, "x", noteText("x", "One."))
	writeVersionT(t, s, nextChange(d, noteText("x", "A.")))
	apart := nextChange(d, noteText("y", "B."))
	apart.Name = "y"
	writeVersionT(t, s, apart)
	c := noteT(t, s, "c", noteText("c", "See [x](x.md) and [y](y.md)."))
	writeVersionT(t, s, nextChange(c, noteText("c", "See [x](x.md) and [y](y.md). One.")))
	writeVersionT(t, s, nextChange(c, noteText("c", "See [x](x.md) and [y](y.md). Two.")))
	n := versionCount(t, dir)

	out, err := run(t, home, "", "move", "doc:"+d.Doc, "z", "--reason", "A test.")

	if err == nil || !strings.Contains(err.Error(), "notes/c.md, whose document "+c.Doc+" is in conflict, so move wrote nothing") {
		t.Errorf("move: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
}

func TestMoveOfTheLastDocumentOfATopic(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	topic, _ := topicT(t, s)

	out, err := run(t, home, "", "move", "notes/incidents/outage.md", "notes/", "--reason", "Out.")

	if err != nil || out != "Moved notes/incidents/outage.md to notes/outage.md.\n" {
		t.Fatalf("move: %v\n%s", err, out)
	}
	hs := headsOfDoc(t, s, topic.Doc)
	if len(hs) != 1 || !hs[0].Forgotten || !reflect.DeepEqual(hs[0].Parents, []string{topic.ID}) {
		t.Errorf("the topic index has the heads %+v, want one forget", hs)
	}
}

func TestMoveOfARenameInsideATopic(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	topic, _ := topicT(t, s)

	out, err := run(t, home, "", "move", "notes/incidents/outage.md", "downtime", "--reason", "A new name.")

	if err != nil || out != "Moved notes/incidents/outage.md to notes/incidents/downtime.md.\n" {
		t.Fatalf("move: %v\n%s", err, out)
	}
	if h := headT(t, s, "", "topic", "notes/incidents"); h.ID != topic.ID {
		t.Errorf("the topic index has the head %+v, want it unchanged", h)
	}
	if got := showT(t, "notes/incidents/README.md"); !strings.Contains(got, "[downtime](downtime.md)") {
		t.Errorf("show of the topic index prints\n%s", got)
	}
}

func TestMoveRunsNoGit(t *testing.T) {
	home := newHome(t)
	app := mkdirT(t, filepath.Join(home, "dev", "app"))
	mkdirT(t, filepath.Join(app, ".git"))
	dir := storeEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openStoreT(t, dir)
	noteT(t, s, "n", noteText("n", "One."))
	noteT(t, s, "linker", noteText("linker", "See [n](n.md)."))
	tmp := emptyTmp(t)
	marker := markerGit(t)

	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{"notes/n.md", "m", true},
		{"greet", "dev/app/memories/", true},
		{"notes/none.md", "x", false},
	} {
		out, err := run(t, app, "", "move", c.from, c.to, "--reason", "A test.")
		if (err == nil) != c.ok {
			t.Errorf("move %s: %v\n%s", c.from, err, out)
		}
	}
	wantNoGit(t, marker, tmp)
}

// twoPathsT writes a note whose two heads lie at the names a and b, after a first version at a.
func twoPathsT(t *testing.T, s *sqlstore.Store, a, b string) sqlstore.Version {
	t.Helper()
	v := noteT(t, s, a, noteText("n", "One."))
	writeVersionT(t, s, nextChange(v, noteText("n", "A.")))
	apart := nextChange(v, noteText("n", "B."))
	apart.Name = b
	writeVersionT(t, s, apart)
	return v
}

func TestMoveByDocumentIDRelinksEveryPath(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	v := twoPathsT(t, s, "x", "y")
	noteT(t, s, "linker", noteText("linker", "See [x](x.md) and [y](y.md)."))

	out, err := run(t, home, "", "move", "doc:"+v.Doc, "z", "--reason", "One path.")

	if err != nil || out != "Moved notes/x.md to notes/z.md.\n" && out != "Moved notes/y.md to notes/z.md.\n" {
		t.Fatalf("move: %v\n%s", err, out)
	}
	if got := showT(t, "notes/linker.md"); !strings.Contains(got, "See [x](z.md) and [y](z.md).") {
		t.Errorf("show of the linker prints\n%s", got)
	}
	report, err := guards.Verify(workTreeT(t, s, "").dir, "notes")
	if err != nil || len(report.Faults) != 0 {
		t.Errorf("verify finds %v, %v; want no fault", report.Faults, err)
	}
}

func TestMoveByDocumentIDForgetsEveryEmptiedTopic(t *testing.T) {
	home := newHome(t)
	s := openStoreT(t, storeEnv(t))
	var topics []sqlstore.Version
	for _, name := range []string{"first", "second"} {
		topics = append(topics, writeVersionT(t, s, sqlstore.Change{Kind: "topic", Name: "notes/" + name,
			Body: []byte("---\nname: " + name + "\ndescription: Read when you test " + name + ".\n---\n")}))
	}
	v := twoPathsT(t, s, "first/n", "second/n")

	out, err := run(t, home, "", "move", "doc:"+v.Doc, "notes/", "--reason", "Out.")

	if err != nil || out != "Moved notes/first/n.md to notes/n.md.\n" && out != "Moved notes/second/n.md to notes/n.md.\n" {
		t.Fatalf("move: %v\n%s", err, out)
	}
	for _, topic := range topics {
		if hs := headsOfDoc(t, s, topic.Doc); len(hs) != 1 || !hs[0].Forgotten {
			t.Errorf("the topic index %s has the heads %+v, want one forget", topic.Name, hs)
		}
	}
	if hs := headsOfDoc(t, s, v.Doc); len(hs) != 1 || hs[0].Name != "n" {
		t.Errorf("the note has the heads %+v, want one at notes/n.md", hs)
	}
}

func TestMoveCases(t *testing.T) {
	base := caseBase(t)
	app := func(home string) string { return filepath.Join(home, "dev", "app") }
	reference := func(t *testing.T, home, repo string) {
		t.Helper()
		in := memoryText("chargebacks", "Read when a customer disputes a charge.", "See [[refunds]] first.")
		if out, err := run(t, app(home), in, "remember", "--topic", "payments"); err != nil {
			t.Fatalf("remember: %v\n%s", err, out)
		}
	}
	links := func(t *testing.T, home, repo string) {
		t.Helper()
		dev := filepath.Join(home, "dev")
		for _, c := range []struct{ name, text string }{
			{"linker", "See [the search](slow-search.md)."},
			{"slow-search", "An index helps. See [the linker](linker.md) and [the plan](../app/plans/checkout.md)."},
		} {
			if c.name == "linker" {
				if out, err := run(t, dev, "", "draft", "note", "linker", "--description", "Read when you test a link."); err != nil {
					t.Fatalf("draft note: %v\n%s", err, out)
				}
			}
			description := map[string]string{"linker": "Read when you test a link.", "slow-search": "Read when search is slow."}[c.name]
			text := "---\nname: " + c.name + "\ndescription: " + description + "\n---\n\n" + c.text + "\n"
			if out, err := run(t, dev, text, "revise", "dev/notes/"+c.name+".md", "--reason", "Links."); err != nil {
				t.Fatalf("revise: %v\n%s", err, out)
			}
		}
	}
	for _, c := range []storeCase{
		moveCase("a new name", "tests-before-code", "tests-early", "Moved dev/app/memories/tests-before-code.md to dev/app/memories/tests-early.md."),
		moveCase("into a topic folder", "refunds", "dev/app/memories/payments/cards/", "Moved dev/app/memories/payments/refunds.md to dev/app/memories/payments/cards/refunds.md."),
		moveCase("to another level", "small-commits", "memories/", "Moved dev/memories/small-commits.md to memories/small-commits.md."),
		moveCase("the last document of a topic", "card-limits", "dev/app/memories/", "Moved dev/app/memories/payments/cards/card-limits.md to dev/app/memories/card-limits.md."),
		moveCase("a note into a topic", "dev/notes/slow-search.md", "dev/app/notes/incidents/", "Moved dev/notes/slow-search.md to dev/app/notes/incidents/slow-search.md."),
		moveCase("a plan", "dev/app/plans/checkout.md", "cart", "Moved dev/app/plans/checkout.md to dev/app/plans/cart.md."),
		moveCase("a taken name", "tests-before-code", "person", "the name person is taken by memories/person.md"),
		moveCase("a target that exists", "dev/notes/slow-search.md", "dev/app/notes/incidents/outage.md", "a file exists at dev/app/notes/incidents/outage.md"),
		moveCase("a skill", "dev/app/skills/deploy/SKILL.md", "ship", "is no memory, note or plan"),
		moveCase("the same path", "person", "person", "are the same path"),
		moveCase("a missing topic", "person", "memories/none/", "no topic folder memories/none"),
		{name: "a memory with a reference to it", setup: reference, args: []string{"move", "refunds", "refund-policy", "--reason", "A test."},
			want: "Moved dev/app/memories/payments/refunds.md to dev/app/memories/payments/refund-policy.md."},
		{name: "a note with links to it and from it", setup: links, args: []string{"move", "dev/notes/slow-search.md", "notes/", "--reason", "A test."},
			want: "Moved dev/notes/slow-search.md to notes/slow-search.md."},
	} {
		t.Run(c.name, func(t *testing.T) {
			runCase(t, base, c)
		})
	}
}
