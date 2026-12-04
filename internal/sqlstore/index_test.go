package sqlstore

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/store"
)

// indexFile is a file of the tree of the index tests: its path, its bytes and its executable flag.
type treeFile struct {
	path, body string
	exec       bool
}

// indexTree holds the cases of criterion 5 of the plan sqlite-reads.
var indexTree = []treeFile{
	{"memories/greet.md", "---\nname: greet\ndescription: Read when you greet.\n---\n\nhello\n", false},
	{"memories/plain.md", "---\nname: plain\ntype: user\n---\n\nNo description.\n", false},
	{"memories/.hidden.md", "---\nname: .hidden\ndescription: Read when you look for a hidden memory.\n---\n", false},
	{"memories/payments-x.md", "---\nname: payments-x\ndescription: Read when you sort a name after a topic folder.\n---\n", false},
	{"memories/payments/README.md", "---\nname: payments\ndescription: Read when you pay.\n---\n\n# memories/payments in ~\n", false},
	{"memories/payments/card.md", "---\nname: card\ndescription: Read when you pay by card.\n---\n", false},
	{"memories/payments/.draft.md", "---\nname: .draft\ndescription: Read when you look for a hidden draft.\n---\n", false},
	{"memories/payments/cash/README.md", "---\nname: cash\n---\n\n# memories/payments/cash in ~\n", false},
	{"memories/payments/cash/coins.md", "---\nname: coins\ndescription: Read when you count coins.\n---\n", false},
	{"memories/payments/.old/README.md", "---\nname: .old\ndescription: Read when you look for a hidden topic folder.\n---\n", false},
	{"memories/loose/fact.md", "---\nname: fact\ndescription: Read when a folder has no index.\n---\n", false},
	{"skills/voice/SKILL.md", "---\nname: voice\ndescription: Read before you write.\n---\n\n# Voice\n", false},
	{"skills/voice/check.sh", "#!/bin/sh\n# Run when you check the voice.\n", true},
	{"skills/check/SKILL.md", "#!/bin/sh\n# Run when you check.\n", false},
	{"skills/.secret/SKILL.md", "---\nname: .secret\ndescription: Read when you look for a hidden skill.\n---\n", false},
	{"bin/check", "#!/bin/sh\n# Run when you check.\n", true},
	{"bin/stack", "#!/bin/sh\nset -eu\n", true},
	{"bin/lib.py", "def f():\n    pass\n", false},
	{"bin/.private", "#!/bin/sh\n# Run when you look for a hidden script.\n", true},
	{"conventions.md", "# Conventions\n", false},
	{"glossary.md", "# Glossary\n", false},
	{"plans/release.md", "---\nname: release\ndescription: Read when you release.\n---\n", false},
	{"plans/later/idea.md", "---\nname: idea\ndescription: Read when a plan sits in a folder.\n---\n", false},
	{"notes/spike.md", "---\nname: spike\ndescription: Read when you measure.\n---\n", false},
	{"notes/incidents/README.md", "---\nname: incidents\ndescription: Read when you look into an incident.\n---\n", false},
	{"notes/incidents/outage.md", "---\nname: outage\ndescription: Read when the service is down.\n---\n", false},
	{"dev/app/memories/tests.md", "---\nname: tests\ndescription: Read before you write code.\n---\n", false},
	{"dev/app/+bin/notes/path.md", "---\nname: path\ndescription: Read when PATH breaks.\n---\n", false},
	{".hidden/memories/x.md", "---\nname: x\ndescription: Read when a level is hidden.\n---\n", false},
	{"+bin/memories/y.md", "---\nname: y\ndescription: Read when a level has an escaped folder.\n---\n", false},
}

// indexLevels are the levels of indexTree: dev holds only a child level.
var indexLevels = []string{"", "dev", "dev/app", "dev/app/bin", ".hidden", "bin"}

// forgottenFiles are the documents that the store forgets after their write. The tree does not hold them.
var forgottenFiles = []treeFile{
	{"memories/gone.md", "---\nname: gone\ndescription: Read when you look for a forgotten memory.\n---\n", false},
	{"notes/closed/README.md", "---\nname: closed\ndescription: Read when you look for a forgotten topic folder.\n---\n", false},
	{"old/memories/z.md", "---\nname: z\ndescription: Read when a level holds only a forgotten document.\n---\n", false},
}

// fillIndexStore writes each file of indexTree into a new store, and each file of forgottenFiles with its forget.
// It accepts each skill, script and conventions file, as an import does.
func fillIndexStore(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	writeFile := func(f treeFile) Version {
		level, kind, name, err := ParsePath(f.path)
		if err != nil {
			t.Fatalf("%s: %v", f.path, err)
		}
		v := write(t, s, Change{Doc: NewDocID(), Level: level, Kind: kind, Name: name, Exec: f.exec, Body: []byte(f.body)})
		if Waits(kind) {
			accept(t, s, v)
		}
		return v
	}
	for _, f := range indexTree {
		writeFile(f)
	}
	for _, f := range forgottenFiles {
		write(t, s, forget(writeFile(f)))
	}
	return s
}

// indexOfLevel holds the index of each level of indexTree, as the index writer of the tree printed it before it left.
var indexOfLevel = map[string]store.Index{
	"":            {Level: "", Topic: "", Lines: []store.Line{{Kind: "memories", Name: "greet", Path: "memories/greet.md", Text: "Read when you greet."}, {Kind: "memories", Name: "payments-x", Path: "memories/payments-x.md", Text: "Read when you sort a name after a topic folder."}, {Kind: "memories", Name: "payments/", Path: "memories/payments/README.md", Text: "Read when you pay."}, {Kind: "memories", Name: "plain", Path: "memories/plain.md", Text: "No description. Run memcore verify memories/plain.md."}, {Kind: "skills", Name: "check", Path: "skills/check/SKILL.md", Text: "No description. Run memcore verify skills/check/SKILL.md."}, {Kind: "skills", Name: "voice", Path: "skills/voice/SKILL.md", Text: "Read before you write."}, {Kind: "scripts", Name: "check", Path: "bin/check", Text: "Run when you check."}, {Kind: "scripts", Name: "stack", Path: "bin/stack", Text: "No comment line says when to run it."}, {Kind: "conventions", Name: "conventions", Path: "conventions.md", Text: "Read before you change anything in this repo."}, {Kind: "glossary", Name: "glossary", Path: "glossary.md", Text: "Read before you name anything at this level."}, {Kind: "plans", Name: "release", Path: "plans/release.md", Text: "Read when you release."}, {Kind: "notes", Name: "incidents/", Path: "notes/incidents/README.md", Text: "Read when you look into an incident."}, {Kind: "notes", Name: "spike", Path: "notes/spike.md", Text: "Read when you measure."}, {Kind: "levels", Name: ".hidden", Path: ".hidden/README.md", Text: "Read when you work under ~/.hidden."}, {Kind: "levels", Name: "bin", Path: "+bin/README.md", Text: "Read when you work under ~/bin."}, {Kind: "levels", Name: "dev", Path: "dev/README.md", Text: "Read when you work under ~/dev."}}},
	"dev":         {Level: "dev", Topic: "", Lines: []store.Line{{Kind: "levels", Name: "app", Path: "dev/app/README.md", Text: "Read when you work under ~/dev/app."}}},
	"dev/app":     {Level: "dev/app", Topic: "", Lines: []store.Line{{Kind: "memories", Name: "tests", Path: "dev/app/memories/tests.md", Text: "Read before you write code."}, {Kind: "levels", Name: "bin", Path: "dev/app/+bin/README.md", Text: "Read when you work under ~/dev/app/bin."}}},
	"dev/app/bin": {Level: "dev/app/bin", Topic: "", Lines: []store.Line{{Kind: "notes", Name: "path", Path: "dev/app/+bin/notes/path.md", Text: "Read when PATH breaks."}}},
	".hidden":     {Level: ".hidden", Topic: "", Lines: []store.Line{{Kind: "memories", Name: "x", Path: ".hidden/memories/x.md", Text: "Read when a level is hidden."}}},
	"bin":         {Level: "bin", Topic: "", Lines: []store.Line{{Kind: "memories", Name: "y", Path: "+bin/memories/y.md", Text: "Read when a level has an escaped folder."}}},
}

// topicOf holds the index of each topic folder of indexTree and its text, as the index writer of the tree printed
// them before it left.
var topicOf = map[string]struct {
	index store.Index
	text  string
}{
	"memories/payments":      {store.Index{Level: "", Topic: "memories/payments", Lines: []store.Line{{Kind: "topics", Name: "cash/", Path: "memories/payments/cash/README.md", Text: "No description. Run memcore verify memories/payments/cash/README.md."}, {Kind: "memories", Name: "card", Path: "memories/payments/card.md", Text: "Read when you pay by card."}}}, "---\nname: payments\ndescription: Read when you pay.\n---\n\n# memories/payments in ~\n\n## Topics\n\n- [cash/](cash/README.md): No description. Run memcore verify memories/payments/cash/README.md.\n\n## Memories\n\n- [card](card.md): Read when you pay by card.\n"},
	"memories/payments/cash": {store.Index{Level: "", Topic: "memories/payments/cash", Lines: []store.Line{{Kind: "memories", Name: "coins", Path: "memories/payments/cash/coins.md", Text: "Read when you count coins."}}}, "---\nname: cash\n---\n\n# memories/payments/cash in ~\n\n## Memories\n\n- [coins](coins.md): Read when you count coins.\n"},
	"notes/incidents":        {store.Index{Level: "", Topic: "notes/incidents", Lines: []store.Line{{Kind: "notes", Name: "outage", Path: "notes/incidents/outage.md", Text: "Read when the service is down."}}}, "---\nname: incidents\ndescription: Read when you look into an incident.\n---\n\n# notes/incidents in ~\n\n## Notes\n\n- [outage](outage.md): Read when the service is down.\n"},
}

func TestIndexOfALevel(t *testing.T) {
	s := fillIndexStore(t)
	for _, level := range indexLevels {
		want := indexOfLevel[level]
		got, err := s.Index(level)
		if err != nil {
			t.Fatalf("Index(%q): %v", level, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Index(%q) =\n%+v\nwant the lines of the tree\n%+v", level, got, want)
		}
		if g, w := store.Render(got), store.Render(want); g != w {
			t.Errorf("the index of %q renders\n%s\nwant\n%s", level, g, w)
		}
	}

	// A few lines, named, so the cases of the tree show.
	ix, err := s.Index("")
	if err != nil {
		t.Fatal(err)
	}
	text := store.Render(ix)
	for _, line := range []string{
		"- [plain](memories/plain.md): No description. Run memcore verify memories/plain.md.\n",
		"- [payments/](memories/payments/README.md): Read when you pay.\n",
		"- [check](skills/check/SKILL.md): No description. Run memcore verify skills/check/SKILL.md.\n",
		"- [check](bin/check): Run when you check.\n",
		"- [stack](bin/stack): No comment line says when to run it.\n",
		"- [.hidden](.hidden/README.md): Read when you work under ~/.hidden.\n",
		"- [bin](+bin/README.md): Read when you work under ~/bin.\n",
		"- [dev](dev/README.md): Read when you work under ~/dev.\n",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("the index of ~ has no line %q:\n%s", line, text)
		}
	}
	for _, absent := range []string{"gone", "closed", "hidden.md", "secret", "private", "lib.py", "voice/check", "idea", "[old]", "card"} {
		if strings.Contains(text, absent) {
			t.Errorf("the index of ~ names %q:\n%s", absent, text)
		}
	}
}

func TestTopicIndex(t *testing.T) {
	s := fillIndexStore(t)
	for _, tt := range []struct {
		level, kind, topic, folder string
	}{
		{"", "memory", "payments", "memories/payments"},
		{"", "memory", "payments/cash", "memories/payments/cash"},
		{"", "note", "incidents", "notes/incidents"},
	} {
		want, wantText := topicOf[tt.folder].index, topicOf[tt.folder].text
		got, err := s.TopicIndex(tt.level, tt.kind, tt.topic)
		if err != nil {
			t.Fatalf("TopicIndex(%q, %q, %q): %v", tt.level, tt.kind, tt.topic, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("TopicIndex of %s =\n%+v\nwant the lines of the tree\n%+v", tt.folder, got, want)
		}
		h, err := s.Head(tt.level, "topic", folderOf(tt.kind)+"/"+tt.topic)
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.Body(h.Body)
		if err != nil {
			t.Fatal(err)
		}
		if gotText, err := store.RenderTopicFrom(b, got); err != nil || gotText != wantText {
			t.Errorf("the topic index of %s renders %q, %v; want\n%s", tt.folder, gotText, err, wantText)
		}
	}
	for _, tt := range []struct{ level, kind, topic string }{
		{"", "note", "closed"},
		{"", "memory", "loose"},
		{"", "memory", "none"},
		{"", "plan", "later"},
	} {
		if ix, err := s.TopicIndex(tt.level, tt.kind, tt.topic); !errors.Is(err, ErrNotFound) && !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("TopicIndex(%q, %q, %q) = %+v, %v; want an error", tt.level, tt.kind, tt.topic, ix, err)
		}
	}
}

func TestIndexOfPurgedBodies(t *testing.T) {
	s := newStore(t)
	for _, c := range []Change{
		first("conventions", "", "# Conventions\n"),
		first("glossary", "", "# Glossary\n"),
		first("memory", "leak", "---\nname: leak\ndescription: Read when you leak.\n---\n"),
		{Kind: "script", Name: "run", Exec: true, Body: []byte("#!/bin/sh\n# Run when you run.\n")},
	} {
		v := write(t, s, c)
		if Waits(v.Kind) {
			accept(t, s, v)
		}
		purge(t, s, v.Body)
	}

	ix, err := s.Index("")

	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"conventions": store.ConventionsText,
		"glossary":    store.GlossaryText,
		"leak":        store.NoDescription("memories/leak.md"),
		"run":         store.NoCommentLine,
	}
	for _, l := range ix.Lines {
		if l.Text != want[l.Name] {
			t.Errorf("the line of %s says %q, want %q", l.Name, l.Text, want[l.Name])
		}
		delete(want, l.Name)
	}
	if len(want) > 0 {
		t.Errorf("the index has no line for %v", want)
	}
}
