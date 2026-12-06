package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/wiki"
)

// wikiTree imports a tree with a document of each kind of path of the wiki, and returns the folder of the store.
func wikiTree(t *testing.T) string {
	t.Helper()
	newHome(t)
	dir := storeEnv(t)
	tree := t.TempDir()
	writeT(t, tree, "work/memories/fact.md", memoryText("fact", "Read when you need a fact.", "A fact."))
	writeT(t, tree, "work/plans/build.md", "---\nname: build\ndescription: \"Read when you build.\"\n---\n\n# Build\n\nBuild it.\n")
	writeT(t, tree, "work/notes/ideas/README.md", "---\nname: ideas\ndescription: Read when you have an idea.\n---\n\n# notes/ideas in ~/work\n")
	writeT(t, tree, "work/notes/ideas/wiki.md", "---\nname: wiki\ndescription: \"Read when you think of the wiki.\"\n---\n\n# Wiki\n\nAn idea.\n")
	writeT(t, tree, "memories/root.md", memoryText("root", "Read when you need the root.", "The root."))
	writeT(t, tree, "skills/check/SKILL.md", "---\nname: check\ndescription: \"Use when you check.\"\n---\n\n# Check\n")
	writeT(t, tree, "skills/check/run.py", "print('check')\n")
	writeT(t, tree, "skills/check/scripts/lint.sh", "#!/bin/sh\necho lint\n")
	writeT(t, tree, "tools/bin/helper.sh", "#!/bin/sh\necho help\n[[ -f x ]] && [[fact]]\n")
	importT(t, tree)
	return dir
}

func TestWikiBackend(t *testing.T) {
	wikiTree(t)
	tests := []struct {
		name    string
		path    string
		kind    string
		title   string
		text    string   // a text of the document
		lines   []string // the paths of the lines of the folder
		folders []string // the paths of the lines that are folders
	}{
		{"a document", "work/memories/fact.md", wiki.KindDocument, "", "A fact.", nil, nil},
		{"a document in a topic folder", "work/notes/ideas/wiki.md", wiki.KindDocument, "", "An idea.", nil, nil},
		{"a level", "work", wiki.KindFolder, "~/work", "", []string{"work/memories/fact.md", "work/plans/build.md", "work/notes/ideas"}, []string{"work/notes/ideas"}},
		{"the index of a level", "work/README.md", wiki.KindFolder, "~/work", "", []string{"work/memories/fact.md", "work/plans/build.md", "work/notes/ideas"}, []string{"work/notes/ideas"}},
		{"a kind folder", "work/plans", wiki.KindFolder, "work/plans", "", []string{"work/plans/build.md"}, nil},
		{"a kind folder with a topic folder", "work/notes", wiki.KindFolder, "work/notes", "", []string{"work/notes/ideas"}, []string{"work/notes/ideas"}},
		{"a topic folder", "work/notes/ideas", wiki.KindFolder, "work/notes/ideas", "", []string{"work/notes/ideas/wiki.md"}, nil},
		{"the index of a topic folder", "work/notes/ideas/README.md", wiki.KindFolder, "work/notes/ideas", "", []string{"work/notes/ideas/wiki.md"}, nil},
		{"the root", "", wiki.KindFolder, "~", "", []string{"memories/root.md", "skills/check/SKILL.md", "tools", "work"}, []string{"tools", "work"}},
		{"a level with only a helper", "tools", wiki.KindFolder, "~/tools", "", nil, nil},
		{"a kind folder of the root", "memories", wiki.KindFolder, "memories", "", []string{"memories/root.md"}, nil},
		{"a bin folder with only a helper", "tools/bin", wiki.KindFolder, "tools/bin", "", []string{"tools/bin/helper.sh"}, nil},
		{"a skill folder", "skills/check", wiki.KindFolder, "skills/check", "", []string{"skills/check/SKILL.md", "skills/check/run.py", "skills/check/scripts/lint.sh"}, nil},
		{"a folder inside a skill folder", "skills/check/scripts", wiki.KindFolder, "skills/check/scripts", "", []string{"skills/check/scripts/lint.sh"}, nil},
	}
	b := WikiBackend()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := b.Page(context.Background(), tt.path)
			if err != nil {
				t.Fatal(err)
			}
			if got.Path != tt.path && !(strings.HasSuffix(tt.path, "/README.md") && got.Path == strings.TrimSuffix(tt.path, "/README.md")) {
				t.Errorf("the path is %q, want %q", got.Path, tt.path)
			}
			if got.Kind != tt.kind || got.Title != tt.title {
				t.Errorf("the page is a %s with the title %q, want a %s with %q", got.Kind, got.Title, tt.kind, tt.title)
			}
			if !strings.Contains(got.Text, tt.text) {
				t.Errorf("the text lacks %q:\n%s", tt.text, got.Text)
			}
			var paths []string
			for _, l := range got.Lines {
				paths = append(paths, l.Path)
			}
			for _, want := range tt.lines {
				if !slices.Contains(paths, want) {
					t.Errorf("the lines %v lack %s", paths, want)
				}
			}
			if len(paths) != len(tt.lines) {
				t.Errorf("the lines are %v, want %v", paths, tt.lines)
			}
			for _, l := range got.Lines {
				if want := slices.Contains(tt.folders, l.Path); l.Folder != want {
					t.Errorf("the line %s has folder %v, want %v", l.Path, l.Folder, want)
				}
			}
		})
	}
	for _, p := range []string{"work/memories/missing.md", "missing", "work/plans/missing", "work/skills", "work/skills/missing", "skills/missing", "skills/check/missing", "skills/check/run.py/x", "work/bin", "work/notes/missing", "../work", "/work", "work/", "-/x"} {
		if _, err := b.Page(context.Background(), p); !errors.Is(err, wiki.ErrNotFound) {
			t.Errorf("the path %q gave %v, want wiki.ErrNotFound", p, err)
		}
	}
}

// TestWikiScriptText checks that a document whose path does not end in .md keeps its text: a [[name]] of a script
// is code, not a link.
func TestWikiScriptText(t *testing.T) {
	wikiTree(t)
	got, err := WikiBackend().Page(context.Background(), "tools/bin/helper.sh")
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != wiki.KindDocument || !strings.Contains(got.Text, "echo help\n[[ -f x ]] && [[fact]]\n") {
		t.Errorf("the text of the helper changed:\n%s", got.Text)
	}
	if strings.Contains(got.Text, "](") {
		t.Errorf("the text of the helper holds a link:\n%s", got.Text)
	}
}

func TestWikiForgottenDocument(t *testing.T) {
	wikiTree(t)
	if out, err := run(t, t.TempDir(), "", "forget", "work/memories/fact.md", "--reason", "A test."); err != nil {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	if _, err := WikiBackend().Page(context.Background(), "work/memories/fact.md"); !errors.Is(err, wiki.ErrNotFound) {
		t.Errorf("a forgotten document gave %v, want wiki.ErrNotFound", err)
	}
}

func TestWikiNameLinks(t *testing.T) {
	newHome(t)
	storeEnv(t)
	tree := t.TempDir()
	writeT(t, tree, "memories/fact.md", memoryText("fact", "Read when you need a fact of the root.", "The root fact."))
	writeT(t, tree, "work/memories/fact.md", memoryText("fact", "Read when you need a fact.", "A fact."))
	writeT(t, tree, "work/memories/other.md", memoryText("other", "Read when you need another fact.", "Another fact."))
	writeT(t, tree, "work/app/memories/user.md", memoryText("user", "Read when you need the user.",
		"See [[fact]], [[ other ]] and [[nobody]]. Code `[[fact]]` stays."))
	writeT(t, tree, "home/memories/note.md", memoryText("note", "Read when you need a note.", "See [[fact]] and [[user]] and [[sharp]]."))
	writeT(t, tree, "c#?%/memories/sharp.md", memoryText("sharp", "Read when you need a sharp name.", "A sharp name."))
	importT(t, tree)
	tests := []struct {
		path string
		want []string
	}{
		{"work/app/memories/user.md", []string{"[fact](</work/memories/fact.md>)", "[other](</work/memories/other.md>)", "[[nobody]]", "`[[fact]]`"}},
		{"home/memories/note.md", []string{"[fact](</memories/fact.md>)", "[user](</work/app/memories/user.md>)", "[sharp](</c%23%3F%25/memories/sharp.md>)"}},
	}
	for _, tt := range tests {
		got, err := WikiBackend().Page(context.Background(), tt.path)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tt.want {
			if !strings.Contains(got.Text, want) {
				t.Errorf("the text of %s lacks %q:\n%s", tt.path, want, got.Text)
			}
		}
	}
}

func TestWikiSearch(t *testing.T) {
	dir := wikiTree(t)
	tests := []struct {
		words   []string
		hits    []string
		ordered bool // the order of hits is the order of the search
	}{
		{[]string{"a fact."}, []string{"work/memories/fact.md"}, true},
		{[]string{"WIKI", "an idea."}, []string{"work/notes/ideas/wiki.md"}, true},
		{[]string{"read", "when"}, []string{"memories/root.md", "work/memories/fact.md", "work/plans/build.md", "work/notes/ideas/wiki.md", "work/notes/ideas/README.md"}, false},
		{[]string{"idea"}, []string{"work/notes/ideas/README.md", "work/notes/ideas/wiki.md"}, true},
		{[]string{"nothing"}, nil, true},
	}
	for _, tt := range tests {
		got, err := WikiBackend().Search(context.Background(), tt.words, false)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, h := range got {
			paths = append(paths, h.Path)
			if !slices.ContainsFunc(tt.words, func(w string) bool { return strings.Contains(strings.ToLower(h.Text), strings.ToLower(w)) }) {
				t.Errorf("the hit %s of %q has the text %q, which holds no word", h.Path, tt.words, h.Text)
			}
		}
		want := slices.Clone(tt.hits)
		if !tt.ordered {
			slices.Sort(paths)
			slices.Sort(want)
		}
		if !slices.Equal(paths, want) {
			t.Errorf("the search %q found %v, want %v", tt.words, paths, want)
		}
	}
	for i := range 60 {
		writeDoc(t, dir, fmt.Sprintf("heap%d", i), "compost heap\n")
	}
	got, err := WikiBackend().Search(context.Background(), []string{"compost"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 50 {
		t.Errorf("the search of 60 matches gives %d hits, want 50", len(got))
	}
}

func TestWikiSearchMatchesAPrefix(t *testing.T) {
	wikiTree(t)
	for _, tt := range []struct {
		words  []string
		prefix bool
		hits   []string
	}{
		{[]string{"ide"}, false, nil},
		{[]string{"ide"}, true, []string{"work/notes/ideas/README.md", "work/notes/ideas/wiki.md"}},
		{[]string{"ide", "wiki"}, true, nil},
		{[]string{"wiki", "ide"}, true, []string{"work/notes/ideas/wiki.md"}},
	} {
		got, err := WikiBackend().Search(context.Background(), tt.words, tt.prefix)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, h := range got {
			paths = append(paths, h.Path)
		}
		slices.Sort(paths)
		if !slices.Equal(paths, tt.hits) {
			t.Errorf("the search %q with the prefix %v found %v, want %v", tt.words, tt.prefix, paths, tt.hits)
		}
	}
}

func TestWikiSearchBoostsNoLevel(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	// The document of the level work holds the word twice, so it is the better match with no boost.
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "work", Kind: "memory", Name: "deep", Body: []byte("compost compost heap\n")})
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "top", Body: []byte("compost garden heap\n")})
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "filler", Body: []byte("nothing here\n")})
	s.Close()
	deep, top := "work/memories/deep.md", "memories/top.md"
	got, err := WikiBackend().Search(context.Background(), []string{"compost"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, h := range got {
		paths = append(paths, h.Path)
	}
	if !slices.Equal(paths, []string{deep, top}) {
		t.Errorf("the search of the wiki found %v, want %v: no boost of the root", paths, []string{deep, top})
	}
	// search --memory in home boosts the root, so the same documents come in the other order.
	if got := printedPaths(searchIn(t, home, "--memory", "compost")); !slices.Equal(got, []string{top, deep}) {
		t.Errorf("search --memory in ~ prints %q, want %q", got, []string{top, deep})
	}
}

func TestWikiPaths(t *testing.T) {
	dir := wikiTree(t)
	want := []wiki.Path{
		{Path: "memories/root.md"},
		{Path: "skills/check/SKILL.md"},
		{Path: "skills/check/run.py"},
		{Path: "skills/check/scripts/lint.sh"},
		{Path: "tools", Folder: true},
		{Path: "tools/bin/helper.sh"},
		{Path: "work", Folder: true},
		{Path: "work/memories/fact.md"},
		{Path: "work/notes/ideas", Folder: true},
		{Path: "work/notes/ideas/wiki.md"},
		{Path: "work/plans/build.md"},
	}
	got, err := WikiBackend().Paths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("the paths are\n%v, want\n%v", got, want)
	}
	// A forgotten document and a purged body leave the list, as their pages fail.
	if out, err := run(t, t.TempDir(), "", "forget", "work/memories/fact.md", "--reason", "A test."); err != nil {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	st, err := sqlstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Purge(headOf(t, dir, "work", "plan", "build").Body, time.Now().UnixNano()); err != nil {
		st.Close()
		t.Fatal(err)
	}
	st.Close()
	got, err = WikiBackend().Paths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		if p.Path == "work/memories/fact.md" || p.Path == "work/plans/build.md" {
			t.Errorf("the paths hold %s, which has no page", p.Path)
		}
	}
	for _, p := range []string{"work/memories/fact.md", "work/plans/build.md"} {
		if _, err := WikiBackend().Page(context.Background(), p); err == nil {
			t.Errorf("the page of %s does not fail", p)
		}
	}
}

// TestWikiPathsSkipATwin checks that a path that two documents hold leaves the list, as its page names neither.
func TestWikiPathsSkipATwin(t *testing.T) {
	dir := wikiTree(t)
	st, err := sqlstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "work", Kind: "memory", Name: "fact", Body: []byte(memoryText("fact", "Read when you need a twin.", "A twin."))})
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WikiBackend().Page(context.Background(), "work/memories/fact.md"); !errors.Is(err, wiki.ErrNotFound) {
		t.Fatalf("the page of a path of two documents gave %v, want wiki.ErrNotFound", err)
	}
	got, err := WikiBackend().Paths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		if p.Path == "work/memories/fact.md" {
			t.Errorf("the paths hold work/memories/fact.md, which two documents hold")
		}
	}
	if !slices.Contains(got, wiki.Path{Path: "work", Folder: true}) {
		t.Errorf("the paths lack the level work: %v", got)
	}
}

func TestWikiReview(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)

	got, err := WikiBackend().Review(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := wiki.Review{Waiting: []wiki.Waiting{{
		Path: "bin/check", Version: v2.ID[:12], Header: "bin/check has a version that is not accepted: " + versionLabel(v2),
		OldName: "bin/check@" + v1.ID[:12], NewName: "bin/check@" + v2.ID[:12], Old: checkOne, New: checkTwo, Diff: true,
	}}}
	if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", want) {
		t.Errorf("the review is\n%#v\nwant\n%#v", got, want)
	}

	acceptVersionsT(t, s, v2)
	if got, err := WikiBackend().Review(context.Background()); err != nil || len(got.Waiting) != 0 || len(got.Notices) != 0 {
		t.Errorf("the review after the accept is %#v, %v; want empty lists", got, err)
	}
}

func TestWikiReviewOfAConflict(t *testing.T) {
	_, s := reviewStore(t)
	for _, body := range []string{"One fact.", "Another fact."} {
		writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(memoryText("fact", "Read when you need the fact.", body))})
	}

	got, err := WikiBackend().Review(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Waiting) != 0 || len(got.Notices) != 1 || !strings.HasPrefix(got.Notices[0], "The store has 1 conflicts:\n") {
		t.Errorf("the review of a conflict is %#v, want no held version and one notice", got)
	}
}
