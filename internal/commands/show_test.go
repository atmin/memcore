package commands

import (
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

// writeVersionT writes c into the store in dir, and fails the test on an error.
func writeVersionT(t *testing.T, s *sqlstore.Store, c sqlstore.Change) sqlstore.Version {
	t.Helper()
	v, err := s.Write(c)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// nextChange returns the change of a version after parent at the path of parent, with body.
func nextChange(parent sqlstore.Version, body string) sqlstore.Change {
	return sqlstore.Change{Parents: []string{parent.ID}, Level: parent.Level, Kind: parent.Kind, Name: parent.Name, Body: []byte(body)}
}

// forgetChange returns the change that forgets the document of v at its path.
func forgetChange(v sqlstore.Version) sqlstore.Change {
	return sqlstore.Change{Parents: []string{v.ID}, Level: v.Level, Kind: v.Kind, Name: v.Name, Forgotten: true}
}

func TestShowOfAVersion(t *testing.T) {
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	v2 := writeVersionT(t, s, nextChange(v1, "---\ndescription: Read when you need the fact.\n---\n\nTwo.\n"))
	gone := writeVersionT(t, s, forgetChange(v2))
	for _, tt := range []struct {
		arg, want string
	}{
		{"memories/fact.md@" + v1.ID, "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
		{"memories/fact.md@" + v1.ID[:6], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
		{"memories/fact.md@" + v2.ID[:7], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nTwo.\n"},
		{"memories/fact.md@" + gone.ID[:6], "The version " + gone.ID + " forgets the document " + v1.Doc + ".\n"},
		{"doc:" + v1.Doc[:6] + "@" + v1.ID[:6], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
		{"/memories/fact.md@" + v1.ID[:6], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
		{"memcore:///memories/fact.md@" + v2.ID[:7], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nTwo.\n"},
		{"memcore:///memories/fact.md%40" + v1.ID[:6], "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nOne.\n"},
		{"memcore:///memories/fact.md@" + gone.ID[:6], "The version " + gone.ID + " forgets the document " + v1.Doc + ".\n"},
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
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v1 := writeVersionT(t, s, sqlstore.Change{Kind: "note", Name: "n", Body: []byte("1\n")})
	a, b := sharedPrefix(t, v1)
	va := writeVersionT(t, s, nextChange(v1, a))
	vb := writeVersionT(t, s, nextChange(v1, b))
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
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	live := writeVersionT(t, s, nextChange(v1, "---\ndescription: Read when you need the fact.\n---\n\nTwo.\n"))
	gone := writeVersionT(t, s, forgetChange(v1))

	for _, arg := range addressForms("memories/fact.md") {
		out, err := run(t, t.TempDir(), "", "show", arg)

		if err != nil {
			t.Fatalf("show %s of a path in conflict: %v, want exit status 0\n%s", arg, err, out)
		}
		lines := strings.Split(out, "\n")
		if !strings.HasPrefix(lines[0], "memories/fact.md is in conflict") || !strings.Contains(lines[0], "2 heads") {
			t.Errorf("show %s: the first line is %q, want the conflict of memories/fact.md with 2 heads", arg, lines[0])
		}
		for _, want := range []string{
			"== " + headLine(live) + "\n---\nname: fact\ndescription: Read when you need the fact.\n---\n\nTwo.\n",
			"== " + headLine(gone) + ": forgotten\n",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("show %s prints\n%s\nwant it to hold\n%s", arg, out, want)
			}
		}
		for _, v := range []sqlstore.Version{live, gone} {
			if !strings.Contains(out, v.Machine) || !strings.Contains(out, versionTime(v.Time)) {
				t.Errorf("show %s names neither the machine nor the time of %s:\n%s", arg, v.ID, out)
			}
		}
	}
}

func TestShowFindsADocument(t *testing.T) {
	const body = "---\ndescription: Read when you need the fact.\n---\n\n%s\n"
	text := func(name, s string) string {
		return "---\nname: " + name + "\ndescription: Read when you need the fact.\n---\n\n" + s + "\n"
	}
	t.Run("after a forget", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		gone := writeVersionT(t, s, forgetChange(v1))
		if got := showT(t, "memories/fact.md"); got != forgetText(gone) {
			t.Errorf("show prints %q, want %q", got, forgetText(gone))
		}
		if got := showT(t, "memories/fact.md@"+v1.ID[:6]); got != text("fact", "One.") {
			t.Errorf("show of the first version prints %q", got)
		}
	})
	t.Run("after a second document took the path", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		writeVersionT(t, s, forgetChange(v1))
		other := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "Other.", 1))})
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
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		gone := writeVersionT(t, s, forgetChange(v1))
		moved := writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Level: "dev", Kind: "memory", Name: "moved", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		for _, p := range []string{"memories/fact.md", "dev/memories/moved.md"} {
			got := showT(t, p)
			if !strings.Contains(got, "is in conflict") || !strings.Contains(got, headLine(gone)+": forgotten") || !strings.Contains(got, headLine(moved)+"\n"+text("moved", "One.")) {
				t.Errorf("show %s prints\n%s\nwant both heads of %s", p, got, v1.Doc)
			}
		}
	})
	t.Run("by its id", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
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
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "moved", Body: []byte(strings.Replace(body, "%s", "One.", 1))})
		if out, err := run(t, t.TempDir(), "", "show", "memories/fact.md"); err == nil || !strings.Contains(err.Error(), "no document at memories/fact.md") {
			t.Errorf("show of the old path returned %v, want no document\n%s", err, out)
		}
	})
	t.Run("two documents on one path", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		a := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("a\n")})
		b := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte("b\n")})
		if _, err := run(t, t.TempDir(), "", "show", "memories/fact.md"); err == nil || !strings.Contains(err.Error(), a.Doc) || !strings.Contains(err.Error(), b.Doc) {
			t.Errorf("show of a path of two documents returned %v, want both ids", err)
		}
	})
}

func TestShowOfNoDocumentAndOfAFolder(t *testing.T) {
	dir := storeEnv(t)
	importT(t, writeTree(t, eachKind))
	_ = dir
	for _, tt := range []struct{ arg, want string }{
		{"memories/none.md", "no document at memories/none.md: memcore orient lists the documents"},
		{"dev/app/notes/payments", "dev/app/notes/payments is a folder: memcore show dev/app/notes/payments/README.md prints its index"},
		{"dev", "dev is a folder: memcore show dev/README.md prints its index"},
		{"skills/voice", "skills/voice is a folder: memcore show skills/voice/README.md prints its index"},
		{"none/README.md", "no document at none/README.md"},
		{"notes.txt", "no memory has the name notes.txt, and no document lies at the path notes.txt"},
		{"../x", "../x is not a path in the store"},
		{".git/HEAD", ".git/HEAD is not a path in the store"},
		{"/memories/none.md", "no document at memories/none.md: memcore orient lists the documents"},
		{"memcore:///memories/none.md", "no document at memories/none.md: memcore orient lists the documents"},
		{"/dev/app/notes/payments", "dev/app/notes/payments is a folder: memcore show dev/app/notes/payments/README.md prints its index"},
		{"memcore:///dev/app/notes/payments", "dev/app/notes/payments is a folder: memcore show dev/app/notes/payments/README.md prints its index"},
		{"/dev", "dev is a folder: memcore show dev/README.md prints its index"},
		{"memcore:///skills/voice", "skills/voice is a folder: memcore show skills/voice/README.md prints its index"},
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
	storeEnv(t)
	importT(t, writeTree(t, []treeFile{
		{"dev/x/bin/lib.sh", "dev/x", "script", "lib.sh", false, "f() { :; }\n"},
		{"dev/y/memories/gone.md", "dev/y", "memory", "gone", false, "---\nname: gone\ndescription: Read when you look for a forgotten memory.\n---\n"},
	}))
	s := openStoreT(t, os.Getenv("MEMCORE_HOME"))
	h, err := s.Head("dev/y", "memory", "gone")
	if err != nil {
		t.Fatal(err)
	}
	writeVersionT(t, s, forgetChange(h))

	if got, want := showT(t, "dev/x/README.md"), store.Render(store.Index{Level: "dev/x"}); got != want {
		t.Errorf("show of the index of a level with only a helper prints\n%s\nwant\n%s", got, want)
	}
	if out, err := run(t, t.TempDir(), "", "show", "dev/y/README.md"); err == nil || !strings.Contains(err.Error(), "no document at dev/y/README.md") {
		t.Errorf("show of the index of a level with only a forgotten memory returned %v, want no document\n%s", err, out)
	}
}

func TestShowOfAPathThatEndsInHex(t *testing.T) {
	dir := storeEnv(t)
	files := []treeFile{
		{"bin/tool@2", "", "script", "tool@2", true, "#!/bin/sh\n# Run when you need tool 2.\n"},
		{"bin/tool@abcdef", "", "script", "tool@abcdef", true, "#!/bin/sh\n# Run when you need tool abcdef.\n"},
		{"bin/tool", "", "script", "tool", true, "#!/bin/sh\n# Run when you need the tool.\n"},
		{"bin/tool@next", "", "script", "tool@next", true, "#!/bin/sh\n# Run when you need the next tool.\n"},
	}
	importT(t, writeTree(t, files))
	for _, f := range files {
		for _, arg := range addressForms(f.path) {
			if got := showT(t, arg); got != f.body {
				t.Errorf("show %s prints %q, want %q", arg, got, f.body)
			}
		}
	}
	h, err := openStoreT(t, dir).Head("", "script", "tool")
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range append(addressForms("bin/tool@"+h.ID[:6]), "memcore:///bin/tool%40"+h.ID[:6]) {
		if got := showT(t, arg); got != files[2].body {
			t.Errorf("show %s of a version of bin/tool prints %q, want %q", arg, got, files[2].body)
		}
	}
	for arg, want := range map[string]string{
		"memcore:///bin/tool%40abcdef": files[1].body,
		"memcore:///bin/tool%40next":   files[3].body,
	} {
		if got := showT(t, arg); got != want {
			t.Errorf("show %s prints %q, want the literal script %q", arg, got, want)
		}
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
	dir := storeEnv(t)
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
	dir := storeEnv(t)
	appendTranscript(t, dir, "codex/p/0f3a-77.jsonl", archive.Header{Agent: "codex", Session: "0f3a-77"}, "Review the commit.")
	appendTranscript(t, dir, "codex/p/9b1c-12.jsonl", archive.Header{Agent: "codex", Session: "9b1c-12"}, "Count the files.")
	if out := showT(t, "session:0f3"); !strings.Contains(out, "Review the commit.") || strings.Contains(out, "Count the files.") {
		t.Errorf("show of a prefix prints\n%s\nwant only the session 0f3a-77", out)
	}
}

func TestShowSessionListsSeveralMatches(t *testing.T) {
	dir := storeEnv(t)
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
	for _, opts := range [][]string{{"--from", "2026-11-05T00:00:00Z"}, {"--who", "agent"}} {
		out, err := run(t, t.TempDir(), "", append([]string{"show", "session:abc"}, opts...)...)
		if err == nil || !strings.Contains(err.Error(), "fits 2 transcripts") {
			t.Errorf("show session:abc %v returned %v, want the count of transcripts", opts, err)
		}
		if out != "session:codex/p/abc-1.jsonl\nsession:codex/p/abc-2.jsonl\n" {
			t.Errorf("show session:abc %v prints\n%s\nwant the key of each transcript", opts, out)
		}
	}
}

func TestShowSessionSelectsEachOfTwoTranscriptsByItsKey(t *testing.T) {
	dir := storeEnv(t)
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
	storeEnv(t)
	for _, args := range [][]string{{"help", "show"}, {"help"}, {"orient"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if form := "session:<id> [--from <time>] [--to <time>] [--who <name>]"; !strings.Contains(out, form) {
			t.Errorf("%v names no form %s:\n%s", args, form, out)
		}
		if names := "you, agent, call, rejected or parent"; args[0] == "help" && len(args) == 2 && !strings.Contains(out, names) {
			t.Errorf("%v names no speakers %s:\n%s", args, names, out)
		}
	}
}

func TestShowSessionOfAnUnknownId(t *testing.T) {
	dir := storeEnv(t)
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
	dir := storeEnv(t)
	v := writeDoc(t, dir, "fact", "A fact.\n")
	p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name)
	if err != nil {
		t.Fatal(err)
	}
	if out := showT(t, p); out != "A fact.\n" {
		t.Errorf("show %s prints %q", p, out)
	}
	if out, err := run(t, t.TempDir(), "", "history", p); err != nil {
		t.Errorf("history %s: %v\n%s", p, err, out)
	}
	for _, arg := range []string{"/" + p, "memcore:///" + p} {
		if out, err := run(t, t.TempDir(), "", "history", arg); err == nil {
			t.Errorf("history %s succeeded, want only show to take the new forms\n%s", arg, out)
		}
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
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v1 := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	moved := writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "memory", Name: "renamed", Body: []byte("---\ndescription: Read when you need the fact.\n---\n\nOne.\n")})
	// A second document now holds the old path.
	other := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "fact", Body: []byte("---\ndescription: Read when you need another fact.\n---\n\nTwo.\n")})
	skill := writeVersionT(t, s, sqlstore.Change{Kind: "skill", Name: "deploy/SKILL.md", Body: []byte("---\nname: deploy\ndescription: Use when you deploy.\n---\n\nDeploy.\n")})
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

// addressForms returns the three forms of the store path p that show takes: the path, the path with a leading
// slash, and the link of the scheme memcore.
func addressForms(p string) []string {
	return []string{p, "/" + p, "memcore:///" + p}
}

func TestShowAcceptsAddressForms(t *testing.T) {
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := writeVersionT(t, s, sqlstore.Change{Level: "dev/memcore", Kind: "note", Name: "ideas/recall", Body: []byte("Recall the plan.\n")})
	writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "other", Body: []byte("Another fact.\n")})
	const p = "dev/memcore/notes/ideas/recall.md"
	for _, tt := range []struct {
		name, path, want string
		docs             []string
	}{
		{"a document", p, "Recall the plan.\n", []string{v.Doc}},
		{"the root index", "README.md", showT(t, "README.md"), nil},
		{"the index of a level", "dev/memcore/README.md", showT(t, "dev/memcore/README.md"), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, arg := range addressForms(tt.path) {
				if got := showT(t, arg); got != tt.want {
					t.Errorf("show %s prints %q, want %q", arg, got, tt.want)
				}
				e := lastStoreEvent(t, dir)
				if !slices.Equal(e.Paths, []string{tt.path}) || !slices.Equal(e.Docs, tt.docs) {
					t.Errorf("show %s logs the paths %v and the documents %v, want %v and %v", arg, e.Paths, e.Docs, tt.path, tt.docs)
				}
			}
		})
	}
	for _, arg := range []string{"MEMCORE:///" + p, "Memcore:///" + p, "//" + p, "memcore:////" + p} {
		if got := showT(t, arg); got != "Recall the plan.\n" {
			t.Errorf("show %s prints %q, want the note", arg, got)
		}
	}
}

func TestShowAddressEscapes(t *testing.T) {
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	for _, level := range []string{"dev/a b%c?#", "dev/café", "dev/a%20b", "dev/a b", "dev/app", `dev/a\b`, "memcore:notes"} {
		writeVersionT(t, s, sqlstore.Change{Level: level, Kind: "note", Name: "x", Body: []byte("The note of " + level + ".\n")})
	}
	for _, tt := range []struct{ uri, path string }{
		{"dev/a%20b%25c%3F%23/notes/x.md", "dev/a b%c?#/notes/x.md"},
		{"dev/caf%C3%A9/notes/x.md", "dev/café/notes/x.md"},
		{"dev/a%2520b/notes/x.md", "dev/a%20b/notes/x.md"},
		{"dev%2Fapp/notes/x.md", "dev/app/notes/x.md"},
		{"dev/a%5Cb/notes/x.md", `dev/a\b/notes/x.md`},
	} {
		want := "The note of " + strings.TrimSuffix(tt.path, "/notes/x.md") + ".\n"
		for _, arg := range []string{"memcore:///" + tt.uri, "MEMCORE:///" + tt.uri, "memcore:////" + tt.uri, tt.path, "/" + tt.path, "//" + tt.path} {
			if got := showT(t, arg); got != want {
				t.Errorf("show %s prints %q, want %q", arg, got, want)
			}
			if e := lastStoreEvent(t, dir); !slices.Equal(e.Paths, []string{tt.path}) {
				t.Errorf("show %s logs the paths %v, want %s", arg, e.Paths, tt.path)
			}
		}
	}
	const reserved = "memcore:notes/notes/x.md"
	if got := showT(t, "/"+reserved); got != "The note of memcore:notes.\n" {
		t.Errorf("show /%s prints %q, want the note of the level memcore:notes", reserved, got)
	}
	if out, err := run(t, t.TempDir(), "", "show", reserved); err == nil || !strings.Contains(err.Error(), "memcore:///notes/notes/x.md") {
		t.Errorf("show %s returned %v, want the error of an opaque address\n%s", reserved, err, out)
	}
}

func TestShowRejectsInvalidAddresses(t *testing.T) {
	dir := storeEnv(t)
	v := writeDoc(t, dir, "fact", "A fact.\n")
	appendTranscript(t, dir, shopKey, shopHeader, "Use small commits.")
	const repair = "a document goes with three slashes"
	const extras = "remove the query or the fragment, or encode a literal ? as %3F and # as %23"
	const root = "memcore show README.md prints the index of the root"
	const id = "an id goes without a leading slash and without the scheme"
	for _, tt := range []struct{ arg, want string }{
		{"memcore://dev/memcore/notes/x.md", repair + ", as memcore:///dev/memcore/notes/x.md"},
		{"memcore://app/plans", "memcore://app/plans names the host app"},
		{"memcore://user:pass@/notes/x.md", "names the host user:pass@"},
		{"memcore://:6362/notes/x.md", "names the host :6362"},
		{"memcore://localhost/notes/x.md", "names the host localhost"},
		{"memcore:/notes/x.md", repair + ", as memcore:///notes/x.md"},
		{"memcore:notes/x.md", repair + ", as memcore:///notes/x.md"},
		{"memcore:", repair + ", as memcore:///"},
		{"memcore://", repair + ", as memcore:///"},
		{"memcore:///notes/%zz.md", "memcore:///notes/%zz.md holds a broken escape"},
		{"memcore:///notes/%zz.md", "write each escape as % and two hex digits, and a literal % as %25"},
		{"memcore:///notes/x.md%", "holds a broken escape"},
		{"memcore:///memories/fact.md?a=1", extras},
		{"memcore:///memories/fact.md#top", extras},
		{"memcore:///memories/fact.md?", extras},
		{"memcore:///memories/fact.md#", extras},
		{"memcore:///?x", extras},
		{"/", "/ names the root of the store, which is no document: " + root},
		{"//", root},
		{"memcore:///", root},
		{"memcore:////", root},
		{"/../notes/x.md", "../notes/x.md is not a path in the store"},
		{"/a/../../notes/x.md", "../notes/x.md is not a path in the store"},
		{"memcore:///%2e%2e/notes/x.md", "../notes/x.md is not a path in the store"},
		{"memcore:///..%2Fnotes/x.md", "../notes/x.md is not a path in the store"},
		{"/.git/HEAD", ".git/HEAD is not a path in the store"},
		{"memcore:///.git/HEAD", ".git/HEAD is not a path in the store"},
		{"/session:s1", "/session:s1 names the store path session:s1: " + id},
		{"/doc:" + v.Doc, id},
		{"memcore:///session:s1", id},
		{"memcore:///doc:" + v.Doc, id},
		{"memcore:///doc%3A" + v.Doc, id},
	} {
		out, err := run(t, t.TempDir(), "", "show", tt.arg)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("show %s returned %v, want %q\n%s", tt.arg, err, tt.want, out)
			continue
		}
		if !isInput(err) {
			t.Errorf("show %s returned %v, want an input error", tt.arg, err)
		}
	}
	if out, err := run(t, t.TempDir(), "", "show", ""); err == nil || !isInput(err) {
		t.Errorf("show of an empty argument returned %v, want an input error\n%s", err, out)
	}
}

func TestHelpOfShowNamesAddressForms(t *testing.T) {
	newHome(t)
	storeEnv(t)
	for _, args := range [][]string{{"help", "show"}, {"show", "--help"}} {
		out, err := run(t, t.TempDir(), "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		for _, want := range []string{
			"work/shop/notes/example.md, /work/shop/notes/example.md and memcore:///work/shop/notes/example.md",
			"A leading slash names the root of the store",
			"decodes its escapes once",
			"no host, no query and no fragment",
			"starts with memcore: needs a leading slash",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%v does not say %q:\n%s", args, want, out)
			}
		}
	}
}

func TestShowFindsAMemoryByItsName(t *testing.T) {
	text := func(s string) string { return "---\ndescription: Read when you need the fact.\n---\n\n" + s + "\n" }
	memory := func(level, name, s string) sqlstore.Change {
		return sqlstore.Change{Doc: sqlstore.NewDocID(), Level: level, Kind: "memory", Name: name, Body: []byte(text(s))}
	}
	t.Run("a live memory at each place", func(t *testing.T) {
		dir := storeEnv(t)
		s := openStoreT(t, dir)
		root := writeVersionT(t, s, memory("", "at-root", "Root."))
		deep := writeVersionT(t, s, memory("work/shop", "at-shop", "Shop."))
		topic := writeVersionT(t, s, memory("", "payments/refunds", "Refunds."))
		for _, tt := range []struct {
			name, want, path string
			v                sqlstore.Version
		}{
			{"at-root", "Root.", "memories/at-root.md", root},
			{"at-shop", "Shop.", "work/shop/memories/at-shop.md", deep},
			{"refunds", "Refunds.", "memories/payments/refunds.md", topic},
		} {
			if got := showT(t, tt.name); !strings.Contains(got, tt.want) {
				t.Errorf("show %s prints %q, want the text %q", tt.name, got, tt.want)
			}
			e := lastStoreEvent(t, dir)
			if !slices.Equal(e.Paths, []string{tt.path}) || !slices.Equal(e.Docs, []string{tt.v.Doc}) {
				t.Errorf("show %s logs the paths %v and the documents %v, want %s and %s", tt.name, e.Paths, e.Docs, tt.path, tt.v.Doc)
			}
		}
	})
	t.Run("an old version by its name", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, memory("", "fact", "One."))
		writeVersionT(t, s, nextChange(v1, text("Two.")))
		if got := showT(t, "fact@"+v1.ID[:8]); !strings.Contains(got, "One.") {
			t.Errorf("show of the first version by its name prints %q", got)
		}
	})
	t.Run("a forgotten memory", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		v1 := writeVersionT(t, s, memory("", "fact", "One."))
		gone := writeVersionT(t, s, forgetChange(v1))
		if got := showT(t, "fact"); got != forgetText(gone) {
			t.Errorf("show of a forgotten memory by its name prints %q, want %q", got, forgetText(gone))
		}
	})
	t.Run("a live memory before a forgotten one", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		old := writeVersionT(t, s, memory("dev", "fact", "Old."))
		writeVersionT(t, s, forgetChange(old))
		writeVersionT(t, s, memory("", "fact", "Live."))
		if got := showT(t, "fact"); !strings.Contains(got, "Live.") {
			t.Errorf("show prints %q, want the live memory", got)
		}
	})
	for _, tt := range []struct {
		name   string
		places [][2]string // the level and the name of each memory
		forget bool
	}{
		{"two live memories at two levels", [][2]string{{"", "fact"}, {"dev", "fact"}}, false},
		{"two live memories in two topic folders", [][2]string{{"", "a/fact"}, {"", "b/fact"}}, false},
		{"two forgotten memories", [][2]string{{"", "fact"}, {"dev", "fact"}}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := openStoreT(t, storeEnv(t))
			var want []string
			for _, p := range tt.places {
				v := writeVersionT(t, s, memory(p[0], p[1], "One."))
				if tt.forget {
					writeVersionT(t, s, forgetChange(v))
				}
				at, err := sqlstore.PathOf(p[0], "memory", p[1])
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, at+" (doc:"+v.Doc+")")
			}
			out, err := run(t, t.TempDir(), "", "show", "fact")
			if err == nil || !strings.Contains(err.Error(), "the name fact names 2 memories") || !strings.Contains(err.Error(), "memcore show doc:<id> prints one") {
				t.Fatalf("show fact returned %v, want the error of two memories\n%s", err, out)
			}
			for _, w := range want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("the error %q does not name %s", err, w)
				}
			}
		})
	}
	t.Run("a note with the name", func(t *testing.T) {
		s := openStoreT(t, storeEnv(t))
		writeVersionT(t, s, sqlstore.Change{Kind: "note", Name: "fact", Body: []byte(text("A note."))})
		out, err := run(t, t.TempDir(), "", "show", "fact")
		want := "no memory has the name fact, and no document lies at the path fact: memcore orient lists the documents"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("show fact returned %v, want %q\n%s", err, want, out)
		}
	})
}

func TestHelpOfShowAndHistoryNameAMemory(t *testing.T) {
	newHome(t)
	storeEnv(t)
	for _, args := range [][]string{{"help", "show"}, {"show", "--help"}, {"help", "history"}, {"history", "--help"}, {"show"}, {"history"}} {
		out, err := run(t, t.TempDir(), "", args...)
		text := out
		if err != nil {
			text += err.Error()
		}
		if !strings.Contains(text, "<path or name>") {
			t.Errorf("%v does not say <path or name>:\n%s", args, text)
		}
	}
}

// sortedIDs returns ids sorted, or nil for none, so a test compares sets.
func sortedIDs(ids ...string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// The bodies of the memory fact of the tests.
const (
	factOne = "---\ndescription: Read when you need the fact.\n---\n\nOne.\n"
	factTwo = "---\ndescription: Read when you need the fact.\n---\n\nTwo.\n"
)

// writeFact writes the first version of a new memory fact at the root.
func writeFact(t *testing.T, s *sqlstore.Store, body string) sqlstore.Version {
	t.Helper()
	return writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(body)})
}

func TestDocsAtPath(t *testing.T) {
	type want struct{ live, forgotten []string }
	tests := []struct {
		name  string
		path  string
		setup func(t *testing.T, s *sqlstore.Store) want
	}{
		{"a missing path", "memories/none.md", func(t *testing.T, s *sqlstore.Store) want {
			writeFact(t, s, factOne)
			return want{}
		}},
		{"two live documents", "memories/fact.md", func(t *testing.T, s *sqlstore.Store) want {
			a, b := writeFact(t, s, factOne), writeFact(t, s, factTwo)
			return want{live: []string{a.Doc, b.Doc}}
		}},
		{"a live replacement", "memories/fact.md", func(t *testing.T, s *sqlstore.Store) want {
			a := writeFact(t, s, factOne)
			writeVersionT(t, s, forgetChange(a))
			b := writeFact(t, s, factTwo)
			return want{live: []string{b.Doc}, forgotten: []string{a.Doc}}
		}},
		{"a forgotten document", "memories/fact.md", func(t *testing.T, s *sqlstore.Store) want {
			a := writeFact(t, s, factOne)
			writeVersionT(t, s, forgetChange(a))
			return want{forgotten: []string{a.Doc}}
		}},
		{"the old end of a held move", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			v := writeCheck(t, s)
			acceptVersionsT(t, s, v)
			writeVersionT(t, s, sqlstore.Change{Parents: []string{v.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})
			return want{}
		}},
		{"the new end of a held move", "bin/run", func(t *testing.T, s *sqlstore.Store) want {
			v := writeCheck(t, s)
			acceptVersionsT(t, s, v)
			writeVersionT(t, s, sqlstore.Change{Parents: []string{v.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})
			return want{live: []string{v.Doc}}
		}},
		{"a first write", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			return want{live: []string{writeCheck(t, s).Doc}}
		}},
		{"a held revise", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			v := writeCheck(t, s)
			acceptVersionsT(t, s, v)
			nextCheck(t, s, v)
			return want{live: []string{v.Doc}}
		}},
		{"conflicting accepts", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a, _ := acceptedConflict(t, s)
			return want{live: []string{a.Doc}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, s := reviewStore(t)
			w := tt.setup(t, s)
			level, kind, name, err := sqlstore.ParsePath(tt.path)
			if err != nil {
				t.Fatal(err)
			}
			live, forgotten, err := docsAtPath(s, level, kind, name)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := sortedIDs(live...), sortedIDs(w.live...); !slices.Equal(got, want) {
				t.Errorf("the live documents are %v, want %v", got, want)
			}
			if got, want := sortedIDs(forgotten...), sortedIDs(w.forgotten...); !slices.Equal(got, want) {
				t.Errorf("the forgotten documents are %v, want %v", got, want)
			}
		})
	}
}

// rangeLines are the lines of a transcript for the tests of a range: two lines in one second, and one line on each
// side of that second.
var rangeLines = []archive.Line{
	{Time: "2026-12-17T19:37:42Z", Who: "you", Text: "Before."},
	{Time: "2026-12-17T19:37:43.250Z", Who: "agent", Text: "Early in the second."},
	{Time: "2026-12-17T19:37:43.900Z", Who: "call", Text: "Late in the second."},
	{Time: "2026-12-17T19:37:44Z", Who: "agent", Text: "After."},
}

const shopHeaderLine = `{"agent":"claude","session":"s1","dir":"/work/shop"}` + "\n"

// linesOf returns the header line and the printed lines of rangeLines at the indexes i.
func linesOf(i ...int) string {
	var w strings.Builder
	w.WriteString(shopHeaderLine)
	for _, n := range i {
		l := rangeLines[n]
		w.WriteString(l.Time + " " + l.Who + ": " + l.Text + "\n")
	}
	return w.String()
}

func TestShowSessionPrintsARange(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, rangeLines)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"from", []string{"session:s1", "--from", "2026-12-17T19:37:43Z"}, linesOf(1, 2, 3)},
		{"from with a fraction", []string{"session:s1", "--from", "2026-12-17T19:37:43.500Z"}, linesOf(2, 3)},
		{"to a whole second", []string{"session:s1", "--to", "2026-12-17T19:37:43Z"}, linesOf(0, 1, 2)},
		{"to with a fraction", []string{"session:s1", "--to", "2026-12-17T19:37:43.250Z"}, linesOf(0, 1)},
		{"both", []string{"session:s1", "--from", "2026-12-17T19:37:43Z", "--to", "2026-12-17T19:37:43Z"}, linesOf(1, 2)},
		{"from in the second of to", []string{"session:s1", "--from", "2026-12-17T19:37:43.500Z", "--to", "2026-12-17T19:37:43Z"}, linesOf(2)},
		{"no line", []string{"session:s1", "--from", "2026-12-18T00:00:00Z"}, shopHeaderLine},
		{"no line before", []string{"session:s1", "--to", "2026-12-16T00:00:00Z"}, shopHeaderLine},
		{"an offset", []string{"session:s1", "--from", "2026-12-17T21:37:43+02:00"}, linesOf(1, 2, 3)},
		{"the largest offset", []string{"session:s1", "--to", "2026-12-18T19:36:43+23:59"}, linesOf(0, 1, 2)},
		{"a negative offset", []string{"session:s1", "--to", "2026-12-17T17:37:43.250-02:00"}, linesOf(0, 1)},
		{"options before the address", []string{"--from", "2026-12-17T19:37:43Z", "--to", "2026-12-17T19:37:43Z", "session:s1"}, linesOf(1, 2)},
		{"a repeated bound", []string{"session:s1", "--from", "2026-12-17T19:37:42Z", "--from", "2026-12-17T19:37:43Z"}, linesOf(1, 2, 3)},
		{"options around the address", []string{"--from=2026-12-17T19:37:43Z", "session:s1", "--to=2026-12-17T19:37:43Z"}, linesOf(1, 2)},
	} {
		out, err := run(t, t.TempDir(), "", append([]string{"show"}, c.args...)...)
		if err != nil {
			t.Errorf("%s: show %v: %v\n%s", c.name, c.args, err, out)
			continue
		}
		if out != c.want {
			t.Errorf("%s: show %v prints\n%s\nwant\n%s", c.name, c.args, out, c.want)
		}
	}
}

func TestShowSessionRangeKeepsAMessageWhole(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, []archive.Line{
		{Time: "2026-12-17T10:00:00Z", Who: "you", Text: "First."},
		{Time: "2026-12-17T10:00:05Z", Who: "agent", Text: "One line.\nTwo lines.\n\nFour lines."},
		{Time: "2026-12-17T10:00:09Z", Who: "you", Text: "Last."},
	})
	out, err := run(t, t.TempDir(), "", "show", "session:s1", "--from", "2026-12-17T10:00:05Z", "--to", "2026-12-17T10:00:05Z")
	if err != nil {
		t.Fatalf("show: %v\n%s", err, out)
	}
	if want := shopHeaderLine + "2026-12-17T10:00:05Z agent: One line.\nTwo lines.\n\nFour lines.\n"; out != want {
		t.Errorf("show of a range prints\n%s\nwant\n%s", out, want)
	}
	out, err = run(t, t.TempDir(), "", "show", "session:s1", "--from", "2026-12-17T10:00:06Z")
	if err != nil {
		t.Fatalf("show: %v\n%s", err, out)
	}
	if want := shopHeaderLine + "2026-12-17T10:00:09Z you: Last.\n"; out != want {
		t.Errorf("show of a range after a message of several lines prints\n%s\nwant\n%s", out, want)
	}
}

// untimedLines are the lines of a transcript with a first line that has no time, and a line with a malformed time.
var untimedLines = []archive.Line{
	{Time: "", Who: "you", Text: "No time."},
	{Time: "2026-12-17T10:00:00Z", Who: "you", Text: "A."},
	{Time: "2026-12-17 10:00:03", Who: "agent", Text: "B."},
	{Time: "2026-12-17T10:00:05Z", Who: "you", Text: "C."},
}

func TestShowSessionRangeOfALineWithNoTime(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, untimedLines)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--from", "2026-12-17T10:00:00Z", "--to", "2026-12-17T10:00:00Z"}, "2026-12-17T10:00:00Z you: A.\n2026-12-17 10:00:03 agent: B.\n"},
		{[]string{"--from", "2026-12-17T10:00:01Z"}, "2026-12-17T10:00:05Z you: C.\n"},
		{[]string{"--to", "2026-12-17T10:00:05Z"}, "2026-12-17T10:00:00Z you: A.\n2026-12-17 10:00:03 agent: B.\n2026-12-17T10:00:05Z you: C.\n"},
		{[]string{"--from", "2000-01-01T00:00:00Z"}, "2026-12-17T10:00:00Z you: A.\n2026-12-17 10:00:03 agent: B.\n2026-12-17T10:00:05Z you: C.\n"},
		{[]string{"--to", "2026-12-17T09:00:00Z"}, ""},
	} {
		out, err := run(t, t.TempDir(), "", append([]string{"show", "session:s1"}, c.args...)...)
		if err != nil {
			t.Errorf("show %v: %v\n%s", c.args, err, out)
			continue
		}
		if want := shopHeaderLine + c.want; out != want {
			t.Errorf("show %v prints\n%s\nwant\n%s", c.args, out, want)
		}
	}
}

func TestShowSessionWithNoOptionPrintsEachLine(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, untimedLines)
	want := shopHeaderLine +
		" you: No time.\n" +
		"2026-12-17T10:00:00Z you: A.\n" +
		"2026-12-17 10:00:03 agent: B.\n" +
		"2026-12-17T10:00:05Z you: C.\n"
	if out := showT(t, "session:s1"); out != want {
		t.Errorf("show session:s1 prints\n%q\nwant\n%q", out, want)
	}
}

func TestShowSessionRangeRefusesAWrongBound(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, rangeLines)
	s := openStoreT(t, dir)
	writeFact(t, s, "---\ndescription: Read when you need a fact.\n---\n\nOne.\n")
	s.Close()
	const usage = "usage: memcore show "
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"a comma before the fraction", []string{"session:s1", "--from", "2026-12-17T19:37:43,500Z"}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"an hour of one digit", []string{"session:s1", "--to", "2026-12-17T9:37:43Z"}, []string{"--to", "2026-12-17T19:37:43Z"}},
		{"an hour of 24", []string{"session:s1", "--from", "2026-12-17T24:00:00Z"}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"a month of 13", []string{"session:s1", "--from", "2026-13-17T19:37:43Z"}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"an offset of 24 hours", []string{"session:s1", "--to", "2026-12-17T19:37:43+24:00"}, []string{"--to", "2026-12-17T19:37:43Z"}},
		{"an offset of 60 minutes", []string{"session:s1", "--to", "2026-12-17T19:37:43+00:60"}, []string{"--to", "2026-12-17T19:37:43Z"}},
		{"no zone", []string{"session:s1", "--from", "2026-12-17T19:37:43"}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"a date", []string{"session:s1", "--from", "2026-12-17"}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"a word", []string{"session:s1", "--from", "yesterday"}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"an empty from", []string{"session:s1", "--from="}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"an empty to", []string{"session:s1", "--to="}, []string{"--to", "2026-12-17T19:37:43Z"}},
		{"from after to", []string{"session:s1", "--from", "2026-12-17T19:37:44Z", "--to", "2026-12-17T19:37:43Z"}, []string{"--from", "--to"}},
		{"from after a to with a fraction", []string{"session:s1", "--from", "2026-12-17T19:37:43.600Z", "--to", "2026-12-17T19:37:43.500Z"}, []string{"--from", "--to"}},
		{"from at the end of a whole second", []string{"session:s1", "--from", "2026-12-17T19:37:44Z", "--to", "2026-12-17T19:37:43Z"}, []string{"--from", "--to"}},
		{"an empty from before a valid one", []string{"session:s1", "--from=", "--from", "2026-12-17T19:37:43Z"}, []string{"--from", "2026-12-17T19:37:43Z"}},
		{"a wrong to after a valid one", []string{"session:s1", "--to", "2026-12-17T19:37:43Z", "--to", "noon"}, []string{"--to", "noon"}},
		{"a path", []string{"fact", "--from", "2026-12-17T19:37:43Z"}, []string{usage}},
		{"a path with a wrong bound", []string{"fact", "--from", "yesterday"}, []string{usage}},
		{"a path with to", []string{"--to", "2026-12-17T19:37:43Z", "fact"}, []string{usage}},
		{"a document id", []string{"doc:abc", "--from", "2026-12-17T19:37:43Z"}, []string{usage}},
		{"no address", []string{"--from", "2026-12-17T19:37:43Z"}, []string{usage}},
		{"two addresses", []string{"session:s1", "session:s1", "--from", "2026-12-17T19:37:43Z"}, []string{usage}},
		{"no value", []string{"session:s1", "--from"}, []string{usage}},
		{"an unknown option", []string{"session:s1", "--since", "2d"}, []string{usage}},
	} {
		out, err := run(t, t.TempDir(), "", append([]string{"show"}, c.args...)...)
		if err == nil {
			t.Errorf("%s: show %v succeeded\n%s", c.name, c.args, out)
			continue
		}
		if !isInput(err) {
			t.Errorf("%s: show %v returned %v, want an input error", c.name, c.args, err)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: show %v returned %q, want %q in it", c.name, c.args, err, w)
			}
		}
		if out != "" {
			t.Errorf("%s: show %v printed\n%s\nwant nothing", c.name, c.args, out)
		}
	}
}

func TestShowOfAPathThatStartsWithAHyphen(t *testing.T) {
	storeEnv(t)
	out, err := run(t, t.TempDir(), "", "show", "-work/notes/example.md")
	if err == nil {
		t.Fatalf("show of a missing document succeeded\n%s", out)
	}
	if strings.Contains(err.Error(), "usage:") || !strings.Contains(err.Error(), "-work/notes/example.md") {
		t.Errorf("show -work/notes/example.md returned %q, want the error of a missing document", err)
	}
}

// whoLines are the lines of a transcript with each of the five speakers, and a first line with no time.
var whoLines = []archive.Line{
	{Time: "", Who: "parent", Text: "Untimed first."},
	{Time: "2026-12-17T10:00:00Z", Who: "you", Text: "Fix the test."},
	{Time: "2026-12-17T10:00:01Z", Who: "agent", Text: "I run it."},
	{Time: "2026-12-17T10:00:02Z", Who: "call", Text: "go test ./..."},
	{Time: "2026-12-17T10:00:03Z", Who: "rejected", Text: "rm -r build"},
	{Time: "2026-12-17T10:00:04Z", Who: "agent", Text: "Done."},
}

// whoOf returns the header line and the printed lines of whoLines at the indexes i.
func whoOf(i ...int) string {
	var w strings.Builder
	w.WriteString(shopHeaderLine)
	for _, n := range i {
		l := whoLines[n]
		w.WriteString(l.Time + " " + l.Who + ": " + l.Text + "\n")
	}
	return w.String()
}

func TestShowSessionPrintsTheLinesOfASpeaker(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, whoLines)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"you", []string{"session:s1", "--who", "you"}, whoOf(1)},
		{"agent", []string{"session:s1", "--who", "agent"}, whoOf(2, 5)},
		{"call", []string{"session:s1", "--who", "call"}, whoOf(3)},
		{"rejected", []string{"session:s1", "--who", "rejected"}, whoOf(4)},
		{"parent with no range keeps a line with no time", []string{"session:s1", "--who", "parent"}, whoOf(0)},
		{"two speakers in the order of the transcript", []string{"session:s1", "--who", "agent", "--who", "you"}, whoOf(1, 2, 5)},
		{"two speakers and only one holds a line", []string{"session:s1", "--from", "2026-12-17T10:00:00Z", "--who", "you", "--who", "parent"}, whoOf(1)},
		{"a speaker with no line", []string{"session:s1", "--from", "2026-12-17T10:00:00Z", "--who", "parent"}, shopHeaderLine},
		{"a range", []string{"session:s1", "--from", "2026-12-17T10:00:01Z", "--to", "2026-12-17T10:00:03Z", "--who", "agent", "--who", "call"}, whoOf(2, 3)},
		{"the option before the address", []string{"--who", "call", "session:s1"}, whoOf(3)},
		{"the form with an equals sign", []string{"session:s1", "--who=rejected"}, whoOf(4)},
	} {
		out, err := run(t, t.TempDir(), "", append([]string{"show"}, c.args...)...)
		if err != nil {
			t.Errorf("%s: show %v: %v\n%s", c.name, c.args, err, out)
			continue
		}
		if out != c.want {
			t.Errorf("%s: show %v prints\n%s\nwant\n%s", c.name, c.args, out, c.want)
		}
	}
}

func TestShowSessionWhoKeepsTheTimeOfALeftOutLine(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, []archive.Line{
		{Time: "2026-12-17T09:59:00Z", Who: "agent", Text: "Earlier."},
		{Time: "2026-12-17T10:00:00Z", Who: "call", Text: "go vet ./..."},
		{Time: "", Who: "agent", Text: "It passes."},
		{Time: "2026-12-17T10:00:09Z", Who: "agent", Text: "Later."},
	})
	out, err := run(t, t.TempDir(), "", "show", "session:s1", "--from", "2026-12-17T10:00:00Z", "--to", "2026-12-17T10:00:00Z", "--who", "agent")
	if err != nil {
		t.Fatalf("show: %v\n%s", err, out)
	}
	if want := shopHeaderLine + " agent: It passes.\n"; out != want {
		t.Errorf("show of a range of agent prints\n%q\nwant\n%q", out, want)
	}
}

func TestShowSessionRefusesAWrongSpeaker(t *testing.T) {
	dir := storeEnv(t)
	putTranscript(t, dir, shopKey, shopHeader, whoLines)
	const usage = "usage: memcore show "
	const names = "you, agent, call, rejected or parent"
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"an unknown name", []string{"session:s1", "--who", "person"}, []string{"--who", "person", names}},
		{"a name in capitals", []string{"session:s1", "--who", "Agent"}, []string{"--who", "Agent", names}},
		{"an empty name", []string{"session:s1", "--who="}, []string{"--who", names}},
		{"an unknown name after a valid one", []string{"session:s1", "--who", "you", "--who", "tool"}, []string{"--who", "tool", names}},
		{"a path", []string{"work/notes/example.md", "--who", "agent"}, []string{usage}},
		{"a path with an unknown name", []string{"--who", "person", "work/notes/example.md"}, []string{usage}},
		{"no value", []string{"session:s1", "--who"}, []string{usage}},
	} {
		out, err := run(t, t.TempDir(), "", append([]string{"show"}, c.args...)...)
		if err == nil {
			t.Errorf("%s: show %v succeeded\n%s", c.name, c.args, out)
			continue
		}
		if !isInput(err) {
			t.Errorf("%s: show %v returned %v, want an input error", c.name, c.args, err)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: show %v returned %q, want %q in it", c.name, c.args, err, w)
			}
		}
		if out != "" {
			t.Errorf("%s: show %v printed\n%s\nwant nothing", c.name, c.args, out)
		}
	}
}
