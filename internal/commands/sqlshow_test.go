package commands

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// showT runs show with the switch of the SQLite store, and fails the test on an error.
func showT(t *testing.T, arg string) string {
	t.Helper()
	out, err := run(t, t.TempDir(), "", "show", arg)
	if err != nil {
		t.Fatalf("show %s: %v\n%s", arg, err, out)
	}
	return out
}

// writeSQL writes c into the store in dir, and fails the test on an error.
func writeSQL(t *testing.T, s *sqlstore.Store, c sqlstore.Change) sqlstore.Version {
	t.Helper()
	v, err := s.Write(c)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// nextSQL returns the change of a version after parent at the path of parent, with body.
func nextSQL(parent sqlstore.Version, body string) sqlstore.Change {
	return sqlstore.Change{Parents: []string{parent.ID}, Level: parent.Level, Kind: parent.Kind, Name: parent.Name, Body: []byte(body)}
}

// forgetSQL returns the change that forgets the document of v at its path.
func forgetSQL(v sqlstore.Version) sqlstore.Change {
	return sqlstore.Change{Parents: []string{v.ID}, Level: v.Level, Kind: v.Kind, Name: v.Name, Forgotten: true}
}

// gitStoreTree builds a memory repo with the commands of the git store: memories at three levels and in a topic
// folder inside a topic folder, a plan, notes, a script, a helper, a skill, conventions and a glossary. It
// returns the home and the repo. Each memory carries a session: without one, remember writes "sessions: []",
// which the new store prints in its own form, as the plan sqlite-reads names.
func gitStoreTree(t *testing.T) (home, repo string) {
	t.Helper()
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	home, repo, _ = newMemory(t)
	dev := mkdirT(t, filepath.Join(home, "dev"))
	app := mkdirT(t, filepath.Join(dev, "app"))
	gitT(t, app, "init", "-q", "-b", "main")
	cmd := func(dir string, stdin string, args ...string) {
		t.Helper()
		if out, err := run(t, dir, stdin, args...); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	remember(t, home, "person", "Read when you need a fact about the person.")
	remember(t, dev, "small-commits", "Read before you commit: one change per commit.")
	remember(t, app, "tests-before-code", "Read before you write code: the tests come first.")
	cmd(app, "", "draft", "topic", "memories/payments", "--description", "Read when you pay.")
	cmd(app, "", "draft", "topic", "memories/payments/cards", "--description", "Read when you pay by card.")
	cmd(app, memoryText("card-limits", "Read when a card payment fails.", "A limit."), "remember", "--topic", "payments/cards")
	cmd(app, memoryText("refunds", "Read when you refund a payment.", "A refund."), "remember", "--topic", "payments")
	cmd(app, "", "draft", "plan", "checkout", "--description", "Read when you build the checkout.")
	cmd(app, "", "draft", "topic", "notes/incidents", "--description", "Read when you look into an incident.")
	cmd(app, "", "draft", "note", "outage", "--description", "Read when the service is down.", "--topic", "incidents")
	cmd(dev, "", "draft", "note", "slow-search", "--description", "Read when search is slow.")
	cmd(dev, "", "draft", "script", "start-stack", "--description", "Run when you start the stack.")
	cmd(dev, "", "draft", "helper", "lib.sh")
	cmd(app, "", "draft", "skill", "deploy", "--description", "Use when you deploy.")
	cmd(app, "", "draft", "conventions")
	cmd(home, "", "draft", "glossary")
	return home, repo
}

// treeDocuments returns the path of each document and each index of a tree, with the kind of the document, or
// "index" for the index of a level.
func treeDocuments(t *testing.T, repo string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(repo, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		_, kind, _, err := sqlstore.ParsePath(rel)
		switch {
		case errors.Is(err, sqlstore.ErrLevelIndex):
			out[rel] = "index"
		case err == nil:
			out[rel] = kind
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestShowEqualsTheGitStore(t *testing.T) {
	home, repo := gitStoreTree(t)
	docs := treeDocuments(t, repo)
	gitShow := map[string]string{}
	for p, kind := range docs {
		if kind == "skill" {
			continue // the git store shows a skill only after a push, and the plan leaves skills out
		}
		out, err := run(t, home, "", "show", p)
		if err != nil {
			t.Fatalf("show %s with the git store: %v\n%s", p, err, out)
		}
		gitShow[p] = out
	}
	sqlEnv(t)
	importT(t, repo)

	kinds := map[string]int{}
	for p, kind := range docs {
		if kind == "skill" {
			continue
		}
		kinds[kind]++
		if got := showT(t, p); got != gitShow[p] {
			t.Errorf("show %s prints\n%s\nwant the print of the git store\n%s", p, got, gitShow[p])
		}
	}
	for _, kind := range []string{"index", "topic", "memory", "plan", "note", "script", "conventions", "glossary"} {
		if kinds[kind] == 0 {
			t.Errorf("the tree holds no document of the kind %s: %v", kind, kinds)
		}
	}
	if kinds["index"] < 3 || kinds["topic"] < 3 {
		t.Errorf("the tree holds %d level indexes and %d topic indexes, want 3 or more of each", kinds["index"], kinds["topic"])
	}
}

func TestShowOfAVersion(t *testing.T) {
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	v2 := writeSQL(t, s, nextSQL(v1, "---\ndescription: Read when you need the fact.\n---\n\nTwo.\n"))
	gone := writeSQL(t, s, forgetSQL(v2))
	for _, tt := range []struct {
		arg, want string
	}{
		{"memories/fact.md@" + v1.ID, "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
		{"memories/fact.md@" + v1.ID[:6], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
		{"memories/fact.md@" + v2.ID[:7], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nTwo.\n"},
		{"memories/fact.md@" + gone.ID[:6], "The version " + gone.ID + " forgets the document " + v1.Doc + ".\n"},
		{"doc:" + v1.Doc[:6] + "@" + v1.ID[:6], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
	} {
		if got := showT(t, tt.arg); got != tt.want {
			t.Errorf("show %s prints %q, want %q", tt.arg, got, tt.want)
		}
	}
}

// sharedPrefix returns two bodies of versions after parent at its path whose ids start with the same 6
// characters.
func sharedPrefix(t *testing.T, parent sqlstore.Version) (string, string) {
	t.Helper()
	seen := map[string]string{}
	for i := 0; i < 1_000_000; i++ {
		body := strconv.Itoa(i) + "\n"
		id := sqlstore.VersionID(sqlstore.Fields{Doc: parent.Doc, Parents: []string{parent.ID}, Level: parent.Level, Kind: parent.Kind,
			Name: parent.Name, Body: sqlstore.StoredHash(parent.Kind, []byte(body))})
		if other, ok := seen[id[:6]]; ok {
			return other, body
		}
		seen[id[:6]] = body
	}
	t.Fatal("no two versions share the first 6 characters of their ids")
	return "", ""
}

func TestShowRefusesAnUnclearVersion(t *testing.T) {
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	v1 := writeSQL(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
	a, b := sharedPrefix(t, v1)
	va := writeSQL(t, s, nextSQL(v1, a))
	vb := writeSQL(t, s, nextSQL(v1, b))
	if va.ID[:6] != vb.ID[:6] {
		t.Fatalf("the versions %s and %s do not share 6 characters", va.ID, vb.ID)
	}
	for _, tt := range []struct {
		arg  string
		want []string
	}{
		{"notes/n.md@" + va.ID[:6], []string{"fits 2 versions", va.ID, vb.ID}},
		{"notes/n.md@" + strings.Repeat("0", 64), []string{"fits no version", v1.ID, va.ID, vb.ID}},
		{"notes/n.md@abcde", []string{"a reference is a version id or its first 6 characters"}},
	} {
		out, err := run(t, t.TempDir(), "", "show", tt.arg)
		if err == nil {
			t.Errorf("show %s succeeded:\n%s", tt.arg, out)
			continue
		}
		for _, w := range tt.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("show %s returned %q, want it to name %q", tt.arg, err, w)
			}
		}
	}
	n := minRef
	for va.ID[:n] == vb.ID[:n] {
		n++
	}
	if got := showT(t, "notes/n.md@"+va.ID[:n]); !strings.Contains(got, a) {
		t.Errorf("show of the first %d characters of %s prints %q, want its body %q", n, va.ID, got, a)
	}
}

func TestShowOfAPathInConflict(t *testing.T) {
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	live := writeSQL(t, s, nextSQL(v1, "---\ndescription: Read when you need the fact.\n---\n\nTwo.\n"))
	gone := writeSQL(t, s, forgetSQL(v1))

	out, err := run(t, t.TempDir(), "", "show", "memories/fact.md")

	if err != nil {
		t.Fatalf("show of a path in conflict: %v, want exit status 0\n%s", err, out)
	}
	lines := strings.Split(out, "\n")
	if !strings.Contains(lines[0], "memories/fact.md is in conflict") || !strings.Contains(lines[0], "2 heads") {
		t.Errorf("the first line is %q, want the conflict of memories/fact.md with 2 heads", lines[0])
	}
	for _, want := range []string{
		"== " + headLine(live) + "\n---\nname: fact\ndescription: Read when you need the fact.\n---\n\nTwo.\n",
		"== " + headLine(gone) + ": forgotten\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show prints\n%s\nwant it to hold\n%s", out, want)
		}
	}
	for _, v := range []sqlstore.Version{live, gone} {
		if !strings.Contains(out, v.Machine) || !strings.Contains(out, versionTime(v.Time)) {
			t.Errorf("show names neither the machine nor the time of %s:\n%s", v.ID, out)
		}
	}
}

func TestShowFindsADocument(t *testing.T) {
	const body = "---\ndescription: Read when you need the fact.\n---\n\n%s\n"
	text := func(name, s string) string {
		return "---\nname: " + name + "\ndescription: Read when you need the fact.\n---\n\n" + s + "\n"
	}
	t.Run("after a forget", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		gone := writeSQL(t, s, forgetSQL(v1))
		if got := showT(t, "memories/fact.md"); got != forgetText(gone) {
			t.Errorf("show prints %q, want %q", got, forgetText(gone))
		}
		if got := showT(t, "memories/fact.md@"+v1.ID[:6]); got != text("fact", "One.") {
			t.Errorf("show of the first version prints %q", got)
		}
	})
	t.Run("after a second document took the path", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		writeSQL(t, s, forgetSQL(v1))
		other := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "Other.", 1))})
		if got := showT(t, "memories/fact.md"); got != text("fact", "Other.") {
			t.Errorf("show prints %q, want the second document", got)
		}
		if got := showT(t, "doc:"+v1.Doc+"@"+v1.ID[:6]); got != text("fact", "One.") {
			t.Errorf("show of the first document by its id prints %q", got)
		}
		if _, err := run(t, t.TempDir(), "", "show", "memories/fact.md@"+v1.ID[:6]); err == nil || !strings.Contains(err.Error(), other.Doc) {
			t.Errorf("show of a version of the first document at the path of the second returned %v, want no version of %s", err, other.Doc)
		}
	})
	t.Run("a forgotten head at the path and a live head at another path", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		gone := writeSQL(t, s, forgetSQL(v1))
		moved := writeSQL(t, s, sqlstore.Change{Parents: []string{v1.ID}, Level: "dev", Kind: "memory", Name: "moved", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		for _, p := range []string{"memories/fact.md", "dev/memories/moved.md"} {
			got := showT(t, p)
			if !strings.Contains(got, "is in conflict") || !strings.Contains(got, headLine(gone)+": forgotten") || !strings.Contains(got, headLine(moved)+"\n"+text("moved", "One.")) {
				t.Errorf("show %s prints\n%s\nwant both heads of %s", p, got, v1.Doc)
			}
		}
	})
	t.Run("by its id", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		for _, arg := range []string{"doc:" + v1.Doc, "doc:" + v1.Doc[:6]} {
			if got := showT(t, arg); got != text("fact", "One.") {
				t.Errorf("show %s prints %q", arg, got)
			}
		}
		for _, arg := range []string{"doc:" + v1.Doc[:5], "doc:" + strings.Repeat("f", 32), "doc:XYZXYZ"} {
			if out, err := run(t, t.TempDir(), "", "show", arg); err == nil {
				t.Errorf("show %s succeeded:\n%s", arg, out)
			}
		}
	})
	t.Run("a path that a document left by a move", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		writeSQL(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "moved", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		if out, err := run(t, t.TempDir(), "", "show", "memories/fact.md"); err == nil || !strings.Contains(err.Error(), "no document at memories/fact.md") {
			t.Errorf("show of the old path returned %v, want no document\n%s", err, out)
		}
	})
	t.Run("two documents on one path", func(t *testing.T) {
		s := openSQL(t, sqlEnv(t))
		a := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("a\n")})
		b := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte("b\n")})
		if _, err := run(t, t.TempDir(), "", "show", "memories/fact.md"); err == nil || !strings.Contains(err.Error(), a.Doc) || !strings.Contains(err.Error(), b.Doc) {
			t.Errorf("show of a path of two documents returned %v, want both ids", err)
		}
	})
}

func TestShowOfNoDocumentAndOfAFolder(t *testing.T) {
	dir := sqlEnv(t)
	importT(t, writeTree(t, eachKind))
	_ = dir
	for _, tt := range []struct{ arg, want string }{
		{"memories/none.md", "no document at memories/none.md: memcore orient lists the documents"},
		{"dev/app/notes/payments", "dev/app/notes/payments is a folder: memcore show dev/app/notes/payments/README.md prints its index"},
		{"dev", "dev is a folder: memcore show dev/README.md prints its index"},
		{"skills/voice", "skills/voice is a folder: memcore show skills/voice/README.md prints its index"},
		{"none/README.md", "no document at none/README.md"},
		{"notes.txt", "no document at notes.txt"},
		{"../x", "../x is not a path in the memory repo"},
		{".git/HEAD", ".git/HEAD is not a path in the memory repo"},
	} {
		out, err := run(t, t.TempDir(), "", "show", tt.arg)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("show %s returned %v, want %q\n%s", tt.arg, err, tt.want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.db")); err != nil {
		t.Errorf("no store: %v", err)
	}
}

func TestShowOfALevelWithOnlyAHelper(t *testing.T) {
	sqlEnv(t)
	importT(t, writeTree(t, []sqlFile{
		{"dev/x/bin/lib.sh", "dev/x", "script", "lib.sh", false, "f() { :; }\n"},
		{"dev/y/memories/gone.md", "dev/y", "memory", "gone", false, "---\nname: gone\ndescription: Read when you look for a forgotten memory.\n---\n"},
	}))
	s := openSQL(t, os.Getenv("MEMCORE_HOME"))
	h, err := s.Head("dev/y", "memory", "gone")
	if err != nil {
		t.Fatal(err)
	}
	writeSQL(t, s, forgetSQL(h))

	if got, want := showT(t, "dev/x/README.md"), store.Render(store.Index{Level: "dev/x"}); got != want {
		t.Errorf("show of the index of a level with only a helper prints\n%s\nwant\n%s", got, want)
	}
	if out, err := run(t, t.TempDir(), "", "show", "dev/y/README.md"); err == nil || !strings.Contains(err.Error(), "no document at dev/y/README.md") {
		t.Errorf("show of the index of a level with only a forgotten memory returned %v, want no document\n%s", err, out)
	}
}

func TestShowOfAPathThatEndsInHex(t *testing.T) {
	dir := sqlEnv(t)
	files := []sqlFile{
		{"bin/tool@2", "", "script", "tool@2", true, "#!/bin/sh\n# Run when you need tool 2.\n"},
		{"bin/tool@abcdef", "", "script", "tool@abcdef", true, "#!/bin/sh\n# Run when you need tool abcdef.\n"},
		{"bin/tool", "", "script", "tool", true, "#!/bin/sh\n# Run when you need the tool.\n"},
	}
	importT(t, writeTree(t, files))
	for _, f := range files {
		if got := showT(t, f.path); got != f.body {
			t.Errorf("show %s prints %q, want %q", f.path, got, f.body)
		}
	}
	h, err := openSQL(t, dir).Head("", "script", "tool")
	if err != nil {
		t.Fatal(err)
	}
	if got := showT(t, "bin/tool@"+h.ID[:6]); got != files[2].body {
		t.Errorf("show of a version of bin/tool prints %q, want %q", got, files[2].body)
	}
	if out, err := run(t, t.TempDir(), "", "show", "bin/tool@abcde"); err == nil || !strings.Contains(err.Error(), "a reference is a version id") {
		t.Errorf("show of a short reference returned %v, want the rule of a reference\n%s", err, out)
	}
}

// appendTranscript appends a transcript with key and header h, and a line of the person for each text, to the
// archive of the store in dir.
func appendTranscript(t *testing.T, dir, key string, h archive.Header, texts ...string) {
	t.Helper()
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var lines []archive.Line
	for _, text := range texts {
		lines = append(lines, archive.Line{Time: "2026-11-04T10:00:00Z", Who: "you", Text: text})
	}
	if _, err := a.Append(key, h, lines, nil); err != nil {
		t.Fatal(err)
	}
}

func TestShowSessionPrintsATranscript(t *testing.T) {
	dir := sqlEnv(t)
	appendTranscript(t, dir, shopKey, shopHeader, "Plant the tomatoes.", `Say "when".`)
	want := `{"agent":"claude","session":"s1","dir":"/work/shop"}` + "\n" +
		"2026-11-04T10:00:00Z you: Plant the tomatoes.\n" +
		`2026-11-04T10:00:00Z you: Say "when".` + "\n"
	if out := showT(t, "session:s1"); out != want {
		t.Errorf("show session:s1 prints\n%s\nwant\n%s", out, want)
	}
	if out := showT(t, "session:"+shopKey); out != want {
		t.Errorf("show by the key prints\n%s\nwant\n%s", out, want)
	}
}

func TestShowSessionTakesAPrefix(t *testing.T) {
	dir := sqlEnv(t)
	appendTranscript(t, dir, "codex/p/0f3a-77.jsonl", archive.Header{Agent: "codex", Session: "0f3a-77"}, "Review the commit.")
	appendTranscript(t, dir, "codex/p/9b1c-12.jsonl", archive.Header{Agent: "codex", Session: "9b1c-12"}, "Count the files.")
	if out := showT(t, "session:0f3"); !strings.Contains(out, "Review the commit.") || strings.Contains(out, "Count the files.") {
		t.Errorf("show of a prefix prints\n%s\nwant only the session 0f3a-77", out)
	}
}

func TestShowSessionListsSeveralMatches(t *testing.T) {
	dir := sqlEnv(t)
	appendTranscript(t, dir, "codex/p/abc-1.jsonl", archive.Header{Agent: "codex", Session: "abc-1"}, "One.")
	appendTranscript(t, dir, "codex/p/abc-2.jsonl", archive.Header{Agent: "codex", Session: "abc-2"}, "Two.")
	out, err := run(t, t.TempDir(), "", "show", "session:abc")
	if err == nil {
		t.Fatalf("show of a prefix of two sessions succeeded\n%s", out)
	}
	if out != "session:codex/p/abc-1.jsonl\nsession:codex/p/abc-2.jsonl\n" {
		t.Errorf("show prints\n%s\nwant the key of each transcript", out)
	}
	if !strings.Contains(err.Error(), "fits 2 transcripts") {
		t.Errorf("the error is %v, want the count of transcripts", err)
	}
}

func TestShowSessionSelectsEachOfTwoTranscriptsByItsKey(t *testing.T) {
	dir := sqlEnv(t)
	appendTranscript(t, dir, shopKey, shopHeader, "Use small commits.", "Squash.")
	appendTranscript(t, dir, shopKey, shopHeader, "Use small commits.", "Rebase.")
	out, err := run(t, t.TempDir(), "", "show", "session:s1")
	if err == nil {
		t.Fatalf("show of a session with two transcripts succeeded\n%s", out)
	}
	keys := strings.Fields(out)
	if len(keys) != 2 {
		t.Fatalf("show prints %q, want two keys", keys)
	}
	for key, want := range map[string]string{keys[0]: "Squash.", keys[1]: "Rebase."} {
		got := showT(t, key)
		if !strings.Contains(got, want) {
			t.Errorf("show %s prints\n%s\nwant %s", key, got, want)
		}
	}
}

func TestHelpOfShowNamesTheSession(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	for _, args := range [][]string{{"help", "show"}, {"help"}, {"orient"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !strings.Contains(out, "session:<id>") {
			t.Errorf("%v names no form session:<id>:\n%s", args, out)
		}
	}
}

func TestShowSessionOfAnUnknownId(t *testing.T) {
	dir := sqlEnv(t)
	if out, err := run(t, t.TempDir(), "", "show", "session:s1"); err == nil {
		t.Errorf("show of a session without an archive succeeded\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "archive.db")); err == nil {
		t.Error("show made an archive")
	}
	appendTranscript(t, dir, shopKey, shopHeader, "Use small commits.")
	for _, arg := range []string{"session:zz", "session:", "session:claude/p/s1.jsonl"} {
		if out, err := run(t, t.TempDir(), "", "show", arg); err == nil {
			t.Errorf("show %s succeeded\n%s", arg, out)
		}
	}
}

func TestShowOfADocumentIsUnchanged(t *testing.T) {
	dir := sqlEnv(t)
	v := writeDoc(t, dir, "fact", "A fact.\n")
	p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name)
	if err != nil {
		t.Fatal(err)
	}
	if out := showT(t, p); out != "A fact.\n" {
		t.Errorf("show %s prints %q", p, out)
	}
	if out := showT(t, "doc:"+v.Doc); out != "A fact.\n" {
		t.Errorf("show doc:%s prints %q", v.Doc, out)
	}
	appendTranscript(t, dir, shopKey, shopHeader, "Use small commits.")
	if out, err := run(t, t.TempDir(), "", "history", "session:s1"); err == nil {
		t.Errorf("history of a session succeeded\n%s", out)
	}
}

func TestStoreShowLogsItsDocument(t *testing.T) {
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	v1 := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	moved := writeSQL(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "renamed", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	// A second document now holds the old path.
	other := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need another fact.\n---\n\nTwo.\n")})
	skill := writeSQL(t, s, sqlstore.Change{Kind: "skill", Name: "deploy/SKILL.md", Body: []byte("---\nname: deploy\ndescription: Use when you deploy.\n---\n\nDeploy.\n")})
	skillPath, err := sqlstore.PathOf("", "skill", "deploy/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	appendTranscript(t, dir, shopKey, shopHeader, "Plant the tomatoes.")
	for _, tt := range []struct {
		name, arg string
		paths     []string
		docs      []string
	}{
		{"a path", "memories/renamed.md", []string{"memories/renamed.md"}, []string{v1.Doc}},
		{"doc:<id>", "doc:" + v1.Doc, []string{"memories/renamed.md"}, []string{v1.Doc}},
		{"<path>@<version>", "memories/renamed.md@" + moved.ID[:8], []string{"memories/renamed.md"}, []string{v1.Doc}},
		{"doc:<id>@<version>", "doc:" + v1.Doc + "@" + v1.ID[:8], []string{"memories/fact.md"}, []string{v1.Doc}},
		{"a waiting skill", skillPath, []string{skillPath}, []string{skill.Doc}},
		{"an index", "README.md", []string{"README.md"}, nil},
		{"session:<id>", "session:s1", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			showT(t, tt.arg)
			e := lastStoreEvent(t, dir)
			if !slices.Equal(e.Paths, tt.paths) || !slices.Equal(e.Docs, tt.docs) {
				t.Errorf("show %s logs the paths %v and the documents %v, want %v and %v", tt.arg, e.Paths, e.Docs, tt.paths, tt.docs)
			}
		})
	}
	if v1.Doc == other.Doc {
		t.Fatal("the two documents share an id")
	}
}
