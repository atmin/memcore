package commands

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
)

// workTreeT opens the work tree of the store s for the document doc, and closes it at the end of the test.
func workTreeT(t *testing.T, s *sqlstore.Store, doc string) *workTree {
	t.Helper()
	w, err := openWorkTree(s, doc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.close)
	return w
}

// treeFiles returns each file under root, by its path with slashes, as its mode and its bytes.
func treeFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for p, b := range treeBytes(t, root) {
		if !strings.HasPrefix(b, "d") {
			out[filepath.ToSlash(p)] = b
		}
	}
	return out
}

// fileText is the entry of filesOf for a file with the mode 0644 and text.
func fileText(text string) string {
	return "-rw-r--r--\n" + text
}

// versionsOf returns the count of the versions of the document doc.
func versionsOf(t *testing.T, s *sqlstore.Store, doc string) int {
	t.Helper()
	vs, err := s.History(doc)
	if err != nil {
		t.Fatal(err)
	}
	return len(vs)
}

// headsOfDoc returns the heads of the document doc in the store.
func headsOfDoc(t *testing.T, s *sqlstore.Store, doc string) []sqlstore.Version {
	t.Helper()
	hs, err := docHeads(s, doc)
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

// parentIDs returns the ids of vs, sorted.
func parentIDs(vs ...sqlstore.Version) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.ID)
	}
	slices.Sort(out)
	return out
}

// applyT applies c with a new work tree, and fails the test on an error.
func applyT(t *testing.T, s *sqlstore.Store, c storeChange) []sqlstore.Version {
	t.Helper()
	w := workTreeT(t, s, "")
	vs, err := applyStore(s, w, c)
	if err != nil {
		t.Fatalf("applyStore: %v", err)
	}
	return vs
}

// memoryBody is a memory without a name and without sessions, as the store keeps it.
func memoryBody(description, text string) string {
	return "---\ndescription: " + description + "\ntype: feedback\n---\n\n" + text + "\n"
}

// topicBody is the stored body of a topic index.
func topicBody(name, description string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n"
}

func TestWorkTreeEqualsTheExport(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openSQL(t, dir)
	w := workTreeT(t, s, "")
	exported, tree := treeFiles(t, exportT(t)), treeFiles(t, w.dir)

	for p, b := range exported {
		if strings.HasSuffix(p, "/README.md") && p != "skills/voice/README.md" {
			if got, want := tree[p], fileText(showT(t, p)); got != want {
				t.Errorf("the tree holds the topic index %s as\n%s\nwant the print of show\n%s", p, got, want)
			}
			continue
		}
		if tree[p] != b {
			t.Errorf("the tree holds %s as\n%q\nwant the export\n%q", p, tree[p], b)
		}
	}
	for p := range tree {
		if _, ok := exported[p]; !ok && filepath.Base(p) != "README.md" {
			t.Errorf("the tree holds %s, which the export does not", p)
		}
	}
	if len(exported) != len(eachKind) {
		t.Errorf("the export holds %d files, want %d", len(exported), len(eachKind))
	}
}

func TestWorkTreeHoldsTheLevelIndexes(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	w := workTreeT(t, openSQL(t, dir), "")
	tree := treeFiles(t, w.dir)
	var indexes []string
	for p := range tree {
		if _, _, _, err := sqlstore.ParsePath(p); errors.Is(err, sqlstore.ErrLevelIndex) {
			indexes = append(indexes, p)
		}
	}
	slices.Sort(indexes)
	if want := []string{"+bin/README.md", "README.md", "dev/README.md", "dev/app/README.md"}; !reflect.DeepEqual(indexes, want) {
		t.Errorf("the tree holds the level indexes %v, want %v", indexes, want)
	}
	for _, p := range indexes {
		if got, want := tree[p], fileText(showT(t, p)); got != want {
			t.Errorf("the tree holds %s as\n%s\nwant the print of show\n%s", p, got, want)
		}
	}
}

func TestWorkTreeHoldsTheIndexesAboveADocument(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, []sqlFile{{"dev/app/memories/fact.md", "dev/app", "memory", "fact", false, "---\nname: fact\ndescription: Read when you need the fact.\n---\n"}}))
	w := workTreeT(t, openSQL(t, dir), "")
	tree := treeFiles(t, w.dir)
	want := []string{"README.md", "dev/README.md", "dev/app/README.md", "dev/app/memories/fact.md"}
	if got := slices.Sorted(maps.Keys(tree)); !reflect.DeepEqual(got, want) {
		t.Errorf("the tree holds %v, want %v", got, want)
	}
	for _, p := range want[:3] {
		if got, want := tree[p], fileText(showT(t, p)); got != want {
			t.Errorf("the tree holds %s as\n%s\nwant the print of show\n%s", p, got, want)
		}
	}
	if !strings.Contains(tree["dev/README.md"], "(app/README.md)") {
		t.Errorf("the index of ~/dev names no level app:\n%s", tree["dev/README.md"])
	}
}

func TestWorkTreeHoldsTheTopicIndexAsShowPrintsIt(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openSQL(t, dir)
	writeSQL(t, s, sqlstore.Change{Level: "dev/app", Kind: "note", Name: "payments/refunds", Body: []byte("---\ndescription: Read when you refund.\n---\n")})
	w := workTreeT(t, s, "")
	const p = "dev/app/notes/payments/README.md"
	got := treeFiles(t, w.dir)[p]
	if want := fileText(showT(t, p)); got != want {
		t.Errorf("the tree holds the topic index as\n%s\nwant the print of show\n%s", got, want)
	}
	if !strings.Contains(got, "(refunds.md)") || !strings.Contains(got, "(spike.md)") {
		t.Errorf("the topic index lists not both notes:\n%s", got)
	}
	if strings.Contains(eachKind[3].body, "refunds") {
		t.Fatal("the stored body of the topic index lists the new note")
	}
}

func TestWorkTreeOfAStoreInConflict(t *testing.T) {
	t.Run("a conflict of paths", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		a := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "fact", Body: []byte("A\n")})
		b := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "note", Name: "fact", Body: []byte("B\n")})
		small, large := a, b
		if b.ID < a.ID {
			small, large = b, a
		}
		body := map[string]string{a.Doc: "A\n", b.Doc: "B\n"}
		for _, tt := range []struct{ doc, want string }{
			{"", body[small.Doc]},
			{small.Doc, body[small.Doc]},
			{large.Doc, body[large.Doc]},
		} {
			w := workTreeT(t, s, tt.doc)
			if got := treeFiles(t, w.dir)["notes/fact.md"]; got != fileText(tt.want) {
				t.Errorf("the tree of the document %q holds notes/fact.md as %q, want %q", tt.doc, got, tt.want)
			}
			if !reflect.DeepEqual(w.live["notes/fact.md"], parentDocs(a, b)) {
				t.Errorf("the tree names the documents %v at notes/fact.md, want both", w.live["notes/fact.md"])
			}
		}
	})
	t.Run("a conflict of heads at two paths", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		v1 := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
		here := writeSQL(t, s, nextSQL(v1, "here\n"))
		there := writeSQL(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "note", Name: "m", Body: []byte("there\n")})
		w := workTreeT(t, s, v1.Doc)
		tree := treeFiles(t, w.dir)
		in, out, want := "notes/n.md", "notes/m.md", "here\n"
		if there.ID < here.ID {
			in, out, want = out, in, "there\n"
		}
		if tree[in] != fileText(want) {
			t.Errorf("the tree holds %s as %q, want the head with the smallest id, %q", in, tree[in], want)
		}
		if _, ok := tree[out]; ok {
			t.Errorf("the tree holds %s, the other head of the document", out)
		}
		if got := len(w.docs[v1.Doc]); got != 2 {
			t.Errorf("the tree knows %d heads of the document, want 2", got)
		}
	})
	t.Run("a conflict of heads at two levels", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		v1 := writeSQL(t, s, sqlstore.Change{Level: "dev/a", Kind: "note", Name: "n", Body: []byte("1\n")})
		writeSQL(t, s, nextSQL(v1, "a\n"))
		writeSQL(t, s, sqlstore.Change{Parents: []string{v1.ID}, Level: "work/b", Kind: "note", Name: "n", Body: []byte("b\n")})
		tree := treeFiles(t, workTreeT(t, s, "").dir)
		for _, p := range []string{"README.md", "dev/README.md", "dev/a/README.md", "work/README.md", "work/b/README.md"} {
			if got, want := tree[p], fileText(showT(t, p)); got != want {
				t.Errorf("the tree holds %s as %q, want the print of show %q", p, got, want)
			}
		}
	})
}

// parentDocs returns the documents of vs, sorted.
func parentDocs(vs ...sqlstore.Version) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Doc)
	}
	slices.Sort(out)
	return out
}

func TestWorkTreeIsRemoved(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openSQL(t, dir)

	w, err := openWorkTree(s, "")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 || filepath.Dir(w.dir) != tmp {
		t.Errorf("the tree %s has the mode %v, want 0700 in %s", w.dir, info.Mode().Perm(), tmp)
	}
	w.close()
	if _, err := os.Stat(w.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the tree exists after close, or the check failed: %v", err)
	}

	// A topic index whose frontmatter does not parse stops the tree after its folder exists.
	writeSQL(t, s, sqlstore.Change{Kind: "topic", Name: "memories/broken", Body: []byte("---\nno key\n---\n")})
	if _, err := openWorkTree(s, ""); err == nil {
		t.Fatal("openWorkTree of a broken topic index returned no error")
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("the temporary folder holds %v after an error, %v; want nothing", entries, err)
	}
}

func TestAWriteRefusesAStoreInConflict(t *testing.T) {
	s := openSQL(t, sqlEnv(t))
	v1 := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
	if err := refuseConflicts(s, "remember", nil); err != nil {
		t.Errorf("a store without a conflict gives %v, want nil", err)
	}
	writeSQL(t, s, nextSQL(v1, "a\n"))
	writeSQL(t, s, nextSQL(v1, "b\n"))
	cs, err := s.Conflicts()
	if err != nil {
		t.Fatal(err)
	}
	err = refuseConflicts(s, "remember", nil)
	want := "the store has 1 conflicts, so remember writes nothing:\n- " + (&sqlstore.ConflictError{Conflict: cs[0]}).Error()
	if err == nil || err.Error() != want {
		t.Errorf("a store in conflict gives %v, want %q", err, want)
	}
	if err := refuseConflicts(s, "revise", func(c sqlstore.Conflict) bool { return c.Doc == v1.Doc }); err != nil {
		t.Errorf("a command that ends the conflict gets %v, want nil", err)
	}
	if err := refuseConflicts(s, "revise", func(c sqlstore.Conflict) bool { return c.Doc == "other" }); err == nil {
		t.Error("a command that ends no conflict of the store goes on")
	}
}

func TestApplyStoreKeepsATopicOfARename(t *testing.T) {
	s := openSQL(t, sqlEnv(t))
	topic := writeSQL(t, s, sqlstore.Change{Kind: "topic", Name: "memories/payments", Body: []byte(topicBody("payments", "Read when you pay."))})
	m := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "payments/refunds", Body: []byte(memoryBody("Read when you refund.", "A refund."))})

	applyT(t, s, storeChange{
		writes: []file{{path: "memories/payments/returns.md", content: []byte("---\nname: returns\n" + strings.TrimPrefix(memoryBody("Read when you refund.", "A refund."), "---\n")), mode: 0o644}},
		moves:  map[string]string{"memories/payments/refunds.md": "memories/payments/returns.md"},
		reason: "a better name",
	})

	if h := headT(t, s, "", "topic", "memories/payments"); h.ID != topic.ID {
		t.Errorf("the topic index has the head %+v, want the unchanged %s", h, topic.ID)
	}
	h := headT(t, s, "", "memory", "payments/returns")
	if h.Doc != m.Doc || !reflect.DeepEqual(h.Parents, []string{m.ID}) || h.Reason != "a better name" {
		t.Errorf("the moved memory has the head %+v, want a child of %s in %s", h, m.ID, m.Doc)
	}
	if _, err := s.Head("", "memory", "payments/refunds"); !errors.Is(err, sqlstore.ErrNotFound) {
		t.Errorf("the old path gives %v, want ErrNotFound", err)
	}
}

func TestApplyStoreRecordsOnlyTheSessions(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openSQL(t, dir)
	h := headT(t, s, "", "memory", "greet")
	n := versionCount(t, dir)
	content := strings.Replace(eachKind[0].body, "  - claude:1\n", "  - claude:1\n  - codex:2\n", 1)
	for _, sessions := range [][]string{{"claude:1", "codex:2"}, {"claude:1"}} {
		_, err := applyStore(s, workTreeT(t, s, ""), storeChange{
			writes:   []file{{path: "memories/greet.md", content: []byte(content), mode: 0o644}},
			reason:   "a new session",
			sessions: map[string][]string{"memories/greet.md": sessions},
		})
		if !errors.Is(err, errNoChange) {
			t.Errorf("the sessions %v give %v, want errNoChange", sessions, err)
		}
		if got := sessionsOf(t, s, h.Doc); !reflect.DeepEqual(got, []string{"claude:1", "codex:2"}) {
			t.Errorf("the sessions are %v, want [claude:1 codex:2]", got)
		}
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
	if got := headT(t, s, "", "memory", "greet"); got.ID != h.ID {
		t.Errorf("the head is %s, want %s", got.ID, h.ID)
	}

	// Beside a file that changes, the sessions join the transaction of the change.
	applyT(t, s, storeChange{
		writes:   []file{{path: "memories/greet.md", content: []byte(content), mode: 0o644}, {path: "glossary.md", content: []byte("# Terms\n"), mode: 0o644}},
		reason:   "a new glossary",
		sessions: map[string][]string{"memories/greet.md": {"claude:3"}},
	})
	if got := sessionsOf(t, s, h.Doc); !reflect.DeepEqual(got, []string{"claude:1", "codex:2", "claude:3"}) {
		t.Errorf("the sessions are %v, want [claude:1 codex:2 claude:3]", got)
	}
	if got := versionCount(t, dir); got != n+1 {
		t.Errorf("the store holds %d versions, want %d", got, n+1)
	}
}

// sessionsOf returns the sessions of the document doc.
func sessionsOf(t *testing.T, s *sqlstore.Store, doc string) []string {
	t.Helper()
	got, err := s.Sessions(doc)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestHelpFlagOfAStoreCommand(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	for _, name := range []string{"orient", "show", "history", "import", "export", "help"} {
		want, err := run(t, home, "", "help", name)
		if err != nil {
			t.Fatalf("help %s: %v\n%s", name, err, want)
		}
		for _, flag := range []string{"--help", "-h"} {
			if got, err := run(t, home, "", name, flag); err != nil || got != want {
				t.Errorf("%s %s prints %q, %v; want the help %q", name, flag, got, err, want)
			}
		}
	}
	if _, err := os.Stat(os.Getenv("MEMCORE_HOME")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the help opened the store, or the check failed: %v", err)
	}
}

func TestInputErrorOfAStoreCommandPointsAtHelp(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	for _, args := range [][]string{{"orient", "x"}, {"show"}, {"history"}, {"import"}, {"export"}, {"import", "a", "b"}, {"show", "../x"}} {
		_, err := run(t, home, "", args...)
		if err == nil || !strings.HasSuffix(err.Error(), "; memcore help "+args[0]+" shows the input") {
			t.Errorf("%s returns %v, want the pointer to the help", strings.Join(args, " "), err)
		}
	}
}

func TestApplyStoreNamesHeadsAtOtherPaths(t *testing.T) {
	for _, p := range []string{"notes/n.md", "notes/m.md"} {
		t.Run(p, func(t *testing.T) {
			s := openSQL(t, sqlEnv(t))
			v1 := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
			here := writeSQL(t, s, nextSQL(v1, "here\n"))
			there := writeSQL(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "note", Name: "m", Body: []byte("there\n")})
			vs := applyT(t, s, storeChange{writes: []file{{path: p, content: []byte("one " + p + "\n"), mode: 0o644}}, reason: "end the conflict"})
			if len(vs) != 1 || vs[0].Doc != v1.Doc {
				t.Fatalf("applyStore wrote %+v, want one version of %s", vs, v1.Doc)
			}
			if !reflect.DeepEqual(vs[0].Parents, parentIDs(here, there)) {
				t.Errorf("the version has the parents %v, want both heads", vs[0].Parents)
			}
			hs := headsOfDoc(t, s, v1.Doc)
			if len(hs) != 1 || hs[0].ID != vs[0].ID {
				t.Errorf("the document has the heads %+v, want only the new version", hs)
			}
		})
	}
}

func TestApplyStoreForgetsAnEmptiedTopic(t *testing.T) {
	setup := func(t *testing.T, full bool) (*sqlstore.Store, []sqlstore.Version) {
		s := openSQL(t, sqlEnv(t))
		outer := writeSQL(t, s, sqlstore.Change{Kind: "topic", Name: "memories/payments", Body: []byte(topicBody("payments", "Read when you pay."))})
		inner := writeSQL(t, s, sqlstore.Change{Kind: "topic", Name: "memories/payments/cards", Body: []byte(topicBody("cards", "Read when you pay by card."))})
		writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "payments/cards/limits", Body: []byte(memoryBody("Read when a card fails.", "A limit."))})
		if full {
			writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "payments/refunds", Body: []byte(memoryBody("Read when you refund.", "A refund."))})
		}
		return s, []sqlstore.Version{outer, inner}
	}
	t.Run("a nested topic", func(t *testing.T) {
		s, topics := setup(t, false)
		vs := applyT(t, s, storeChange{forgets: []string{"memories/payments/cards/limits.md"}, reason: "gone"})
		if len(vs) != 3 {
			t.Errorf("applyStore wrote %d versions, want 3", len(vs))
		}
		for _, topic := range topics {
			hs := headsOfDoc(t, s, topic.Doc)
			if len(hs) != 1 || !hs[0].Forgotten || !reflect.DeepEqual(hs[0].Parents, []string{topic.ID}) {
				t.Errorf("the topic %s has the heads %+v, want one forget", topic.Name, hs)
			}
		}
	})
	t.Run("a path that another document keeps", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		topic := writeSQL(t, s, sqlstore.Change{Kind: "topic", Name: "memories/payments", Body: []byte(topicBody("payments", "Read when you pay."))})
		a := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "payments/refunds", Body: []byte(memoryBody("Read when you refund.", "A refund."))})
		writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "payments/refunds", Body: []byte(memoryBody("Read when you refund.", "Another refund."))})
		vs, err := applyStore(s, workTreeT(t, s, a.Doc), storeChange{forgets: []string{"memories/payments/refunds.md"}, reason: "gone"})
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != 1 || vs[0].Doc != a.Doc || !vs[0].Forgotten {
			t.Errorf("applyStore wrote %+v, want one forget of %s", vs, a.Doc)
		}
		if h := headT(t, s, "", "topic", "memories/payments"); h.ID != topic.ID {
			t.Errorf("the topic has the head %+v, want the unchanged %s", h, topic.ID)
		}
	})
	t.Run("a topic that keeps a document", func(t *testing.T) {
		s, topics := setup(t, true)
		applyT(t, s, storeChange{forgets: []string{"memories/payments/cards/limits.md"}, reason: "gone"})
		if h := headT(t, s, "", "topic", "memories/payments"); h.ID != topics[0].ID {
			t.Errorf("the outer topic has the head %+v, want the unchanged %s", h, topics[0].ID)
		}
		if hs := headsOfDoc(t, s, topics[1].Doc); len(hs) != 1 || !hs[0].Forgotten {
			t.Errorf("the inner topic has the heads %+v, want one forget", hs)
		}
	})
}

func TestApplyStoreNamesTheHeads(t *testing.T) {
	s := openSQL(t, sqlEnv(t))
	v1 := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
	a := writeSQL(t, s, nextSQL(v1, "a\n"))
	b := writeSQL(t, s, nextSQL(v1, "b\n"))
	vs := applyT(t, s, storeChange{writes: []file{{path: "notes/n.md", content: []byte("ab\n"), mode: 0o644}}, reason: "merge"})
	if len(vs) != 1 || !reflect.DeepEqual(vs[0].Parents, parentIDs(a, b)) {
		t.Fatalf("applyStore wrote %+v, want one version with both heads as parents", vs)
	}
	if hs := headsOfDoc(t, s, v1.Doc); len(hs) != 1 {
		t.Errorf("the document has %d heads, want 1", len(hs))
	}
	// A plain write names its one head.
	vs = applyT(t, s, storeChange{writes: []file{{path: "notes/n.md", content: []byte("c\n"), mode: 0o644}}, reason: "again"})
	if len(vs) != 1 || !reflect.DeepEqual(vs[0].Parents, []string{headT(t, s, "", "note", "n").Parents[0]}) {
		t.Errorf("applyStore wrote %+v", vs)
	}
}

func TestApplyStoreLeavesOutAnEqualFile(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openSQL(t, dir)
	const topic = "dev/app/notes/payments/README.md"
	writeSQL(t, s, sqlstore.Change{Level: "dev/app", Kind: "note", Name: "payments/refunds", Body: []byte("---\ndescription: Read when you refund.\n---\n")})
	n := versionCount(t, dir)
	for _, f := range []file{
		{path: "memories/greet.md", content: []byte(eachKind[0].body), mode: 0o644},
		{path: "+bin/bin/stack", content: []byte(eachKind[5].body), mode: 0o755},
		{path: topic, content: []byte(showT(t, topic)), mode: 0o644},
	} {
		if _, err := applyStore(s, workTreeT(t, s, ""), storeChange{writes: []file{f}, reason: "the same"}); !errors.Is(err, errNoChange) {
			t.Errorf("an equal %s gives %v, want errNoChange", f.path, err)
		}
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions, want %d", got, n)
	}
	// The mode is part of the file.
	vs := applyT(t, s, storeChange{writes: []file{{path: "+bin/bin/stack", content: []byte(eachKind[5].body), mode: 0o644}}, reason: "not executable"})
	if len(vs) != 1 || vs[0].Exec {
		t.Errorf("applyStore wrote %+v, want one version that is not executable", vs)
	}
}

func TestApplyStoreMovesADocument(t *testing.T) {
	s := openSQL(t, sqlEnv(t))
	writeSQL(t, s, sqlstore.Change{Kind: "topic", Name: "memories/payments", Body: []byte(topicBody("payments", "Read when you pay."))})
	m := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "payments/refunds", Body: []byte(memoryBody("Read when you refund.", "A refund."))})
	writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "payments/fees", Body: []byte(memoryBody("Read when you charge a fee.", "A fee."))})
	note := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("See [refunds](../memories/payments/refunds.md).\n")})
	topic := headT(t, s, "", "topic", "memories/payments")
	c := storeChange{
		writes: []file{
			{path: "memories/refunds.md", content: []byte(memoryBody("Read when you refund.", "A refund.")), mode: 0o644},
			{path: "memories/payments/README.md", content: []byte(topicBody("payments", "Read when you pay.") + "\n- [fees](fees.md)\n"), mode: 0o644},
			{path: "notes/n.md", content: []byte("See [refunds](../memories/refunds.md).\n"), mode: 0o644},
		},
		moves:  map[string]string{"memories/payments/refunds.md": "memories/refunds.md"},
		reason: "out of the topic",
	}

	vs := applyT(t, s, c)

	if len(vs) != 2 {
		t.Errorf("applyStore wrote %d versions, want the moved memory and the note", len(vs))
	}
	h := headT(t, s, "", "memory", "refunds")
	if h.Doc != m.Doc || !reflect.DeepEqual(h.Parents, []string{m.ID}) {
		t.Errorf("the moved memory has the head %+v, want a child of %s", h, m.ID)
	}
	if n := headT(t, s, "", "note", "n"); n.Doc != note.Doc || !reflect.DeepEqual(n.Parents, []string{note.ID}) {
		t.Errorf("the note has the head %+v, want a child of %s", n, note.ID)
	}
	if got := headT(t, s, "", "topic", "memories/payments"); got.ID != topic.ID {
		t.Errorf("the topic index has the head %s, want the unchanged %s", got.ID, topic.ID)
	}

	// A move refuses to rewrite another document in conflict.
	writeSQL(t, s, nextSQL(headT(t, s, "", "note", "n"), "a\n"))
	writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "note", Name: "n", Body: []byte("b\n")})
	before := versionsOf(t, s, m.Doc)
	_, err := applyStore(s, workTreeT(t, s, ""), storeChange{
		writes: []file{{path: "memories/back.md", content: []byte(memoryBody("Read when you refund.", "A refund.")), mode: 0o644},
			{path: "notes/n.md", content: []byte("See [refunds](../memories/back.md).\n"), mode: 0o644}},
		moves:  map[string]string{"memories/refunds.md": "memories/back.md"},
		reason: "back",
	})
	if err == nil || !strings.Contains(err.Error(), "in conflict") {
		t.Errorf("a move that rewrites a document in conflict gives %v, want a refusal", err)
	}
	if got := versionsOf(t, s, m.Doc); got != before {
		t.Errorf("the refused move wrote a version: %d versions, want %d", got, before)
	}
}

func TestApplyStoreIsOneTransaction(t *testing.T) {
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	n := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
	for _, body := range []string{"a\n", "b\n"} {
		v := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "note", Name: "x", Body: []byte(body)})
		writeSQL(t, s, forgetSQL(v))
	}
	before := versionCount(t, dir)
	_, err := applyStore(s, workTreeT(t, s, ""), storeChange{
		writes: []file{{path: "notes/n.md", content: []byte("2\n"), mode: 0o644}, {path: "notes/x.md", content: []byte("c\n"), mode: 0o644}},
		reason: "two",
	})
	if !errors.Is(err, sqlstore.ErrRefused) {
		t.Errorf("applyStore gives %v, want the refusal of the second write", err)
	}
	if got := versionCount(t, dir); got != before {
		t.Errorf("the store holds %d versions, want %d", got, before)
	}
	if h := headT(t, s, "", "note", "n"); h.ID != n.ID {
		t.Errorf("the note has the head %s, want the unchanged %s", h.ID, n.ID)
	}
}

func TestSwitchOffKeepsTheGitWrites(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	for _, value := range []string{"", "git", "SQLite"} {
		t.Run("MEMCORE_STORE="+value, func(t *testing.T) {
			home, repo, _ := newMemory(t)
			t.Setenv("MEMCORE_STORE", value)
			storeDir := filepath.Join(t.TempDir(), "store")
			t.Setenv("MEMCORE_HOME", storeDir)
			for _, c := range []struct {
				stdin string
				args  []string
				want  string
			}{
				{"", []string{"draft", "note", "spike", "--description", "Read when you measure."}, "Drafted notes/spike.md."},
				{memoryText("fact", "Read when you need the fact.", "A fact."), []string{"remember"}, "Remembered memories/fact.md."},
				{"---\nname: spike\ndescription: Read when you measure.\n---\n\n# Spike\n\nSee [the fact](../memories/fact.md).\n", []string{"revise", "notes/spike.md", "--reason", "a link"}, "Revised notes/spike.md."},
				{"", []string{"move", "fact", "known-fact", "--reason", "a better name"}, "Moved memories/fact.md to memories/known-fact.md."},
				{"", []string{"verify", "notes/spike.md"}, "No faults"},
				{"", []string{"forget", "notes/spike.md", "--reason", "done"}, "Forgot notes/spike.md."},
			} {
				out, err := run(t, home, c.stdin, c.args...)
				if err != nil || !strings.Contains(out, c.want) {
					t.Errorf("%s: %v\n%s\nwant %q", strings.Join(c.args, " "), err, out, c.want)
				}
			}
			if got := gitT(t, repo, "log", "-1", "--format=%B"); !strings.Contains(got, "forget: notes/spike.md") {
				t.Errorf("the last commit is %q, want the forget", got)
			}
			if _, err := os.Stat(storeDir); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the store folder exists, or the check failed: %v", err)
			}
		})
	}
}

func TestWritesLeaveAGitRepoUntouched(t *testing.T) {
	home, repo, _ := newMemory(t)
	// A command of the git store writes the first line of the use log.
	if out, err := run(t, home, "", "orient"); err != nil {
		t.Fatalf("orient with the git store: %v\n%s", err, out)
	}
	useLog := filepath.Join(repo, ".git", "memcore", "log.jsonl")
	if b, err := os.ReadFile(useLog); err != nil || len(b) == 0 {
		t.Fatalf("the use log holds %q, %v; want a line", b, err)
	}
	before := treeBytes(t, repo)
	sqlEnv(t)
	importT(t, repo)
	tmp := emptyTmp(t)
	marker := markerGit(t)

	note := "---\nname: latency\ndescription: \"Read when the app is slow.\"\n---\n\nSee [the keys](../memories/cache-keys.md).\n"
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		{"", []string{"draft", "note", "latency", "--description", "Read when the app is slow."}},
		{memoryText("cache-keys", "Read when you name a cache key.", "A fact."), []string{"remember"}},
		{note, []string{"revise", "notes/latency.md", "--reason", "A link."}},
		{"", []string{"move", "cache-keys", "cache-names", "--reason", "A better name."}},
		{"", []string{"verify", "."}},
		{"", []string{"forget", "notes/latency.md", "--reason", "Done."}},
		{"", []string{"forget", "memories/cache-names.md", "--reason", "Done."}},
	} {
		if out, err := run(t, home, c.stdin, c.args...); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(c.args, " "), err, out)
		}
	}

	wantNoGit(t, marker, tmp)
	if after := treeBytes(t, repo); !maps.Equal(after, before) {
		for p := range maps.Keys(after) {
			if after[p] != before[p] {
				t.Errorf("the command changed %s of the git repo", p)
			}
		}
		for p := range maps.Keys(before) {
			if _, ok := after[p]; !ok {
				t.Errorf("the command removed %s of the git repo", p)
			}
		}
	}
}
