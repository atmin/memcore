package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
			wantPath := tt.path
			if tt.kind == wiki.KindFolder {
				wantPath = strings.TrimSuffix(wantPath, "/README.md")
			}
			if got.Path != wantPath {
				t.Errorf("the path is %q, want %q", got.Path, wantPath)
			}
			if got.Kind != tt.kind || got.Title != tt.title {
				t.Errorf("the page is a %s with the title %q, want a %s with %q", got.Kind, got.Title, tt.kind, tt.title)
			}
			if (got.DocID != "") != (tt.kind == wiki.KindDocument) {
				t.Errorf("the %s at %s has document id %q", tt.kind, tt.path, got.DocID)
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
	dir := wikiTree(t)
	const p = "work/memories/fact.md"
	page, _ := wikiPageJSON(t, p)
	if out, err := run(t, t.TempDir(), "", "forget", p, "--reason", "A test."); err != nil {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	if _, err := WikiBackend().Page(context.Background(), p); !errors.Is(err, wiki.ErrNotFound) {
		t.Errorf("a forgotten document gave %v, want wiki.ErrNotFound", err)
	}
	query := "/-/api/history?path=" + url.QueryEscape(p)
	rows := wikiHistoryList(t, query).Rows
	if len(rows) != 2 || rows[0].DocID != page.DocID || rows[1].DocID != page.DocID || rows[0].Action != "forget" {
		t.Fatalf("the forgotten document has rows %+v for doc %s", rows, page.DocID)
	}
	s := openStoreT(t, dir)
	newer := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "work", Kind: "memory", Name: "fact", Body: []byte(factTwo)})
	if current, _ := wikiPageJSON(t, p); current.DocID != newer.Doc {
		t.Errorf("the page after path reuse has doc %s, want %s", current.DocID, newer.Doc)
	}
	other := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "work", Kind: "memory", Name: "fact", Body: []byte("another fact\n")})
	if w := wikiGet(t, "/-/api/page?path="+p); w.Code != http.StatusNotFound {
		t.Errorf("the path in conflict got %d %s, want 404", w.Code, w.Body)
	}
	rows = wikiHistoryList(t, query).Rows
	if len(rows) != 4 || rows[0].DocID != other.Doc || rows[1].DocID != newer.Doc || rows[2].DocID != page.DocID || rows[3].DocID != page.DocID {
		t.Errorf("the path in conflict has rows %+v, want all three documents", rows)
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
		Path: "bin/check", PreviousPath: "bin/check", VersionID: v2.ID, Version: v2.ID[:12], Header: "bin/check has a version that is not accepted: " + versionLabel(v2),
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

func TestWikiReviewForgetWithoutBaseline(t *testing.T) {
	_, s := reviewStore(t)
	v := writeCheck(t, s)
	acceptVersionsT(t, s, v)
	writeVersionT(t, s, forgetChange(v))
	if err := s.Purge(v.Body, 1); err != nil {
		t.Fatal(err)
	}
	got, err := WikiBackend().Review(context.Background())
	if err != nil || len(got.Waiting) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	w := got.Waiting[0]
	notes := strings.Join(w.Notes, " ")
	if w.Diff || strings.Contains(notes, "prints whole") {
		t.Fatal(notes)
	}
	wantIn(t, "notes", notes, "purged", "removal")
	wantIn(t, "CLI", reviewT(t), "purged, so it prints whole.")
}

func TestWikiReviewInvalidUTF8(t *testing.T) {
	for _, tc := range []struct {
		name, old, next string
		forget, diff    bool
	}{
		{"held", "ok", "\xff", false, false}, {"accepted", "\xff", "ok", false, true},
		{"both", "\xfe", "\xff", false, false}, {"empty", "", "", false, true},
		{"forget", "text", "", true, true}, {"invalid baseline for a forget", "\xff", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s := reviewStore(t)
			v := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "old", Body: []byte(tc.old)})
			acceptVersionsT(t, s, v)
			change := sqlstore.Change{Parents: []string{v.ID}, Kind: "script", Name: "new", Body: []byte(tc.next)}
			if tc.forget {
				change = forgetChange(v)
			}
			held := writeVersionT(t, s, change)
			var got wiki.Review
			if err := json.Unmarshal(wikiGet(t, "/-/api/review").Body.Bytes(), &got); err != nil || len(got.Waiting) != 1 {
				t.Fatalf("%v %v", got, err)
			}
			item := got.Waiting[0]
			if item.VersionID != held.ID || item.Diff != tc.diff || strings.Contains(item.Old+item.New, "\ufffd") {
				t.Fatalf("%+v", item)
			}
			cli := reviewT(t)
			if strings.ContainsAny(tc.old+tc.next, "\ufffd") {
				wantIn(t, "notes", strings.Join(item.Notes, " "), "UTF-8")
				wantIn(t, "CLI", cli, tc.old, tc.next)
				if item.Old != "" || item.PreviousPath != "" || (!tc.diff && item.New != "") || (tc.diff && (item.OldName != "/dev/null" || item.New != tc.next)) {
					t.Errorf("%+v", item)
				}
			} else if item.PreviousPath != "bin/old" || item.Old != tc.old || item.New != tc.next || tc.forget != (item.NewName == "/dev/null") {
				t.Errorf("%+v", item)
			}
		})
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
	a := writeCheck(t, s)
	b := writeOtherCheck(t, s)
	got, err = WikiBackend().Review(context.Background())
	if err != nil || len(got.Waiting) != 2 || got.Waiting[0].Path != got.Waiting[1].Path || !slices.Equal(sortedIDs(got.Waiting[0].VersionID, got.Waiting[1].VersionID), sortedIDs(a.ID, b.ID)) {
		t.Errorf("held conflict: %+v, %v", got, err)
	}
}

// wikiGet sends a GET of target to the wiki of the real backend, and returns the recorded answer.
func wikiGet(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "http://localhost:6362"+target, nil)
	r.Host = "localhost:6362"
	w := httptest.NewRecorder()
	(&wiki.Server{Backend: WikiBackend(), Port: 6362}).Handler().ServeHTTP(w, r)
	return w
}

func wikiHistoryList(t *testing.T, target string) wiki.History {
	t.Helper()
	w := wikiGet(t, target)
	var got wiki.History
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
		t.Fatalf("GET %s gave %d %s, decode error %v", target, w.Code, w.Body, err)
	}
	return got
}

func TestWikiHistory(t *testing.T) {
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	const original = "work/memories/old.md"
	const moved = "elsewhere/memories/new.md"
	now := time.Date(2001, 12, 14, 17, 0, 0, 0, time.UTC)
	first := newDoc(t, dir, original, now)
	move := putVersion(t, dir, first.Doc, &first, moved, statsBody, now.Add(-time.Hour))
	forgot := writeVersionT(t, s, forgetChange(move))
	child := newDoc(t, dir, "work/child/memories/child.md", now)
	const hostile = "<script>alert(1)</script>\n"
	large := strings.Repeat(hostile, 12000)
	held := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "unaccepted", Body: []byte(large), Session: "private-session"})
	empty := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "empty"})
	invalid := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "invalid", Body: []byte{0xff}})
	missing := sqlstore.Version{Fields: sqlstore.Fields{Doc: sqlstore.NewDocID(), Kind: "note", Name: "missing", Body: sqlstore.BodyHash([]byte("absent\n"))}}
	missing.ID = sqlstore.VersionID(missing.Fields)
	gap := writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "gap-source", Body: []byte("known text\n")})
	gap.Doc = sqlstore.NewDocID()
	gap.Name = "gap"
	gap.Parents = []string{strings.Repeat("d", 64)}
	gap.ID = sqlstore.VersionID(gap.Fields)
	if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "live/history", Rows: sqlstore.RowSet{Versions: []sqlstore.Version{missing, gap}}}}); err != nil {
		t.Fatal(err)
	}
	const readableChildText = "the child's text\n"
	readableChild := writeVersionT(t, s, nextChange(missing, readableChildText))
	if page, _ := wikiPageJSON(t, "bin/unaccepted"); page.DocID != held.Doc || page.Raw != nil {
		t.Errorf("the held script has page %+v, want its id and no Raw", page)
	}
	if w := wikiGet(t, "/-/raw/bin/unaccepted"); w.Code != http.StatusConflict {
		t.Errorf("Raw gave %d for the held script, want 409", w.Code)
	}
	conflict := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "unaccepted", Body: []byte("another script\n")})
	if page, body := wikiPageJSON(t, "bin/unaccepted"); page.DocID != "" || page.Raw != nil || strings.Contains(body, `"doc_id":`) || strings.Contains(body, `"raw":`) {
		t.Error("the page for the held scripts in conflict identifies one document or offers Raw")
	} else {
		wantIn(t, "the held scripts in conflict", page.Text, "has no accepted version", notAcceptedLine("bin/unaccepted", held), notAcceptedLine("bin/unaccepted", conflict))
	}
	if rows := wikiHistoryList(t, "/-/api/history?path=bin%2Funaccepted").Rows; len(rows) != 2 || rows[0].DocID != conflict.Doc || rows[1].DocID != held.Doc {
		t.Errorf("the held scripts in conflict have rows %+v, want both document ids", rows)
	}
	if page, _ := wikiPageJSON(t, "work/README.md"); page.Path != "work" || page.DocID != "" {
		t.Errorf("the level index has page %+v, want the canonical path and no id", page)
	}

	for _, tt := range []struct {
		query      string
		canRecurse bool
		want       []string
	}{
		{"scope=work", true, []string{first.ID, move.ID}},
		{"scope=elsewhere", true, []string{forgot.ID, move.ID}},
		{"scope=work&recursive=1", true, append(sortedIDs(first.ID, child.ID), move.ID)},
		{"scope=work%2Fmemories", false, []string{first.ID, move.ID}},
		{"path=" + url.QueryEscape(original), false, []string{first.ID}},
		{"path=" + url.QueryEscape(moved), false, []string{forgot.ID, move.ID}},
		{"doc=" + first.Doc, false, []string{forgot.ID, move.ID, first.ID}},
		{"doc=" + held.Doc, false, []string{held.ID}},
		{"doc=" + gap.Doc, false, []string{gap.ID}},
		{"scope=empty", true, nil},
		{"path=memories%2Fabsent.md", false, nil},
	} {
		got := wikiHistoryList(t, "/-/api/history?"+tt.query)
		var ids []string
		for _, row := range got.Rows {
			ids = append(ids, row.VersionID)
			if row.VersionID == move.ID && !slices.Equal(row.From, []string{original}) {
				t.Errorf("%s has move sources %v, want %s", tt.query, row.From, original)
			}
			if row.VersionID == move.ID && !row.ClockDiscrepancy {
				t.Errorf("missing discrepancy for %s", tt.query)
			}
			if row.VersionID == gap.ID && !slices.Equal(row.MissingParentIDs, gap.Parents) {
				t.Errorf("wrong missing parents for %s", tt.query)
			}
			if row.Held != (row.VersionID == held.ID || row.VersionID == gap.ID) || row.MissingParent != (row.VersionID == gap.ID) {
				t.Errorf("%s has incorrect held or missing-parent state for %+v", tt.query, row)
			}
		}
		if got.CanRecurse != tt.canRecurse || !slices.Equal(ids, tt.want) {
			t.Errorf("%s has can_recurse %v and ids %v, want %v and %v", tt.query, got.CanRecurse, ids, tt.canRecurse, tt.want)
		}
	}
	for _, query := range []string{"scope=work%2Fmemories&recursive=1", "scope=work%2Fplans%2Fnested", "path=work%2FREADME.md"} {
		if w := wikiGet(t, "/-/api/history?"+query); w.Code != http.StatusBadRequest {
			t.Errorf("%s gave %d %s, want 400", query, w.Code, w.Body)
		}
	}
	list := wikiGet(t, "/-/api/history?scope=")
	if strings.Contains(list.Body.String(), `"text":`) || strings.Contains(list.Body.String(), "private-session") {
		t.Error("the metadata list includes body or session text")
	}

	checkVersion := func(v sqlstore.Version, state string, text *string) {
		t.Helper()
		w := wikiGet(t, "/-/api/history/version?id="+v.ID)
		var got wiki.HistoryVersion
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
			t.Fatalf("the version %s got %d %s, decode error %v", v.ID, w.Code, w.Body, err)
		}
		if got.VersionID != v.ID || got.DocID != v.Doc || got.Path != versionPath(v) || got.State != state || !slices.Equal(got.Parents, v.Parents) || (text == nil) != (got.Text == nil) || (text != nil && *text != *got.Text) {
			t.Errorf("the version %s has state %s and metadata for %s, want state %s, metadata for %s and matching text", v.ID, got.State, got.DocID, state, v.Doc)
		}
		if strings.Contains(w.Body.String(), "private-session") || strings.Contains(w.Body.String(), "<script>") || !strings.Contains(w.Body.String(), `"parents":[`) {
			t.Errorf("the version %s exposed session text, unescaped markup or a null parent list", v.ID)
		}
	}
	oldText, err := s.Render(first)
	if err != nil {
		t.Fatal(err)
	}
	checkVersion(first, "readable", new(string(oldText)))
	checkVersion(forgot, "forgotten", nil)
	checkVersion(held, "readable", &large)
	checkVersion(empty, "readable", new(""))
	checkVersion(invalid, "invalid_utf8", nil)
	checkVersion(missing, "missing", nil)
	checkVersion(readableChild, "readable", new(readableChildText))
	if !slices.Equal(readableChild.Parents, []string{missing.ID}) {
		t.Fatalf("the readable child has parents %v, want the version %s with no body", readableChild.Parents, missing.ID)
	}
	checkVersion(gap, "readable", new("known text\n"))
	if w := wikiGet(t, "/-/api/history/version?id="+gap.Parents[0]); w.Code != http.StatusNotFound {
		t.Errorf("the absent parent gave %d %s, want 404", w.Code, w.Body)
	}
	if err := s.Purge(first.Body, now.UnixNano()); err != nil {
		t.Fatal(err)
	}
	checkVersion(first, "purged", nil)
	if rows := wikiHistoryList(t, "/-/api/history?doc="+first.Doc).Rows; len(rows) != 3 {
		t.Errorf("the document has %d metadata rows after purge, want all three", len(rows))
	}
	acceptVersionsT(t, s, held, conflict)
	if page, body := wikiPageJSON(t, "bin/unaccepted"); page.DocID != "" || page.Raw != nil || strings.Contains(body, `"doc_id":`) || strings.Contains(body, `"raw":`) {
		t.Error("the page for the accepted scripts in conflict identifies one document or offers Raw")
	} else {
		wantIn(t, "the accepted scripts in conflict", page.Text, "a conflict of accepted versions", held.Doc, conflict.Doc)
	}
}

// TestWikiRaw checks each row of the table of the raw text: a conflict and a held change give wiki.ErrNoRaw with
// their cause, a path with no live document gives wiki.ErrNotFound, and one version gives the print of show.
func TestWikiRaw(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		setup func(t *testing.T, s *sqlstore.Store)
		err   error  // nil for the text of show
		cause string // a part of the error
	}{
		{"a missing script", "bin/none", func(t *testing.T, s *sqlstore.Store) { acceptVersionsT(t, s, writeCheck(t, s)) }, wiki.ErrNotFound, "bin/none"},
		{"a missing memory", "memories/none.md", func(t *testing.T, s *sqlstore.Store) { writeFact(t, s, factOne) }, wiki.ErrNotFound, "memories/none.md"},
		{"a forgotten memory", "memories/fact.md", func(t *testing.T, s *sqlstore.Store) {
			writeVersionT(t, s, forgetChange(writeFact(t, s, factOne)))
		}, wiki.ErrNotFound, "memories/fact.md"},
		{"an accepted forget", "bin/check", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			acceptVersionsT(t, s, writeVersionT(t, s, forgetChange(a)))
		}, wiki.ErrNotFound, "bin/check"},
		{"the old end of a held move", "bin/check", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			moveCheck(t, s, a)
		}, wiki.ErrNoRaw, "which moves it to bin/run"},
		{"the new end of a held move", "bin/run", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			moveCheck(t, s, a)
		}, wiki.ErrNoRaw, "which moves it here from bin/check"},
		{"a held forget", "bin/check", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			writeVersionT(t, s, forgetChange(a))
		}, wiki.ErrNoRaw, "which forgets it"},
		{"a held forget with a replacement", "bin/check", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			writeVersionT(t, s, forgetChange(a))
			acceptVersionsT(t, s, writeOtherCheck(t, s))
		}, wiki.ErrNoRaw, "a conflict of accepted versions"},
		{"an accepted forget with a replacement", "bin/check", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			gone := writeVersionT(t, s, forgetChange(a))
			acceptVersionsT(t, s, writeOtherCheck(t, s), gone)
		}, nil, ""},
		{"a held revise", "bin/check", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			nextCheck(t, s, a)
		}, wiki.ErrNoRaw, "which changes it"},
		{"a first script", "bin/check", func(t *testing.T, s *sqlstore.Store) { writeCheck(t, s) }, wiki.ErrNoRaw, "which is its first version"},
		{"a revise before the first accept", "bin/check", func(t *testing.T, s *sqlstore.Store) { nextCheck(t, s, writeCheck(t, s)) }, wiki.ErrNoRaw, "which belongs to a document with no accepted version"},
		{"a held move to a name with no path", "bin/check", func(t *testing.T, s *sqlstore.Store) {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			writeVersionT(t, s, sqlstore.Change{Parents: []string{a.ID}, Kind: "script", Name: "a/b", Exec: true, Body: []byte(checkOne)})
		}, wiki.ErrNoRaw, `which moves it to the script "a/b"`},
		{"a held merge of conflicting accepts onto an accepted forget", "bin/run", func(t *testing.T, s *sqlstore.Store) {
			other := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "run", Exec: true, Body: []byte(checkTwo)})
			acceptVersionsT(t, s, other)
			acceptVersionsT(t, s, writeVersionT(t, s, forgetChange(other)))
			a, b := acceptedConflict(t, s)
			writeVersionT(t, s, sqlstore.Change{Parents: []string{a.ID, b.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})
		}, wiki.ErrNoRaw, "a conflict of accepted versions"},
		{"a conflict of heads", "memories/fact.md", func(t *testing.T, s *sqlstore.Store) {
			a := writeFact(t, s, factOne)
			writeVersionT(t, s, nextChange(a, factTwo))
			writeVersionT(t, s, forgetChange(a))
		}, wiki.ErrNoRaw, "has 2 heads"},
		{"a conflict of paths", "memories/fact.md", func(t *testing.T, s *sqlstore.Store) {
			writeFact(t, s, factOne)
			writeFact(t, s, factTwo)
		}, wiki.ErrNoRaw, "2 documents hold it"},
		{"a conflict of accepts", "bin/check", func(t *testing.T, s *sqlstore.Store) { acceptedConflict(t, s) }, wiki.ErrNoRaw, "a conflict of accepted versions"},
		{"an accepted script", "bin/check", func(t *testing.T, s *sqlstore.Store) { acceptVersionsT(t, s, writeCheck(t, s)) }, nil, ""},
		{"a memory", "memories/fact.md", func(t *testing.T, s *sqlstore.Store) { writeFact(t, s, factOne) }, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, s := reviewStore(t)
			tt.setup(t, s)
			// The page of every state answers, or gives 404.
			if _, err := WikiBackend().Page(context.Background(), tt.path); err != nil && !errors.Is(err, wiki.ErrNotFound) {
				t.Errorf("the page failed: %v", err)
			}
			got, err := WikiBackend().Raw(context.Background(), tt.path)
			if tt.err == nil {
				if err != nil {
					t.Fatal(err)
				}
				if want := showT(t, tt.path); got != want {
					t.Errorf("the raw text is\n%s\nwant the print of show\n%s", got, want)
				}
				return
			}
			if !errors.Is(err, tt.err) || !strings.Contains(err.Error(), tt.cause) || !strings.Contains(err.Error(), tt.path) {
				t.Errorf("the raw text gave %q, %v; want %v with %q and the path", got, err, tt.err, tt.cause)
			}
			if errors.Is(tt.err, wiki.ErrNoRaw) && !strings.Contains(err.Error(), "memcore review") && !strings.Contains(err.Error(), "memcore show") {
				t.Errorf("the error %q names neither memcore review nor memcore show", err)
			}
		})
	}
}

// TestWikiRawPaths checks that a path that names no document gives wiki.ErrNotFound, and that the raw text of a
// script keeps each [[name]].
func TestWikiRawPaths(t *testing.T) {
	wikiTree(t)
	b := WikiBackend()
	for _, p := range []string{"", "work", "work/README.md", "README.md", "work/notes/ideas", "work/notes/ideas/README.md", "skills/check", "skills/check/scripts", "skills/check/run.py/x", "work/memories/missing.md", "../work", "/work", "work/", "work//memories/fact.md", "work/./memories/fact.md", "-/x"} {
		if got, err := b.Raw(context.Background(), p); !errors.Is(err, wiki.ErrNotFound) {
			t.Errorf("the raw text of %q gave %q, %v; want wiki.ErrNotFound", p, got, err)
		}
	}
	for _, p := range []string{"skills/check/scripts/lint.sh", "tools/bin/helper.sh", "work/memories/fact.md"} {
		got, err := b.Raw(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		if want := showT(t, p); got != want {
			t.Errorf("the raw text of %s is\n%s\nwant the print of show\n%s", p, got, want)
		}
	}
	if got, _ := b.Raw(context.Background(), "tools/bin/helper.sh"); !strings.Contains(got, "[[ -f x ]] && [[fact]]") {
		t.Errorf("the raw text of the helper changed its [[name]]:\n%s", got)
	}
}

// TestWikiRawOfAnUnavailableBody checks the answers of the raw route with the real backend: a body that is purged
// or has not arrived and two memories at one path give 409, and a missing path gives 404.
func TestWikiRawOfAnUnavailableBody(t *testing.T) {
	t.Run("purged", func(t *testing.T) {
		_, s := reviewStore(t)
		v := writeFact(t, s, factOne)
		if err := s.Purge(v.Body, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := WikiBackend().Raw(context.Background(), "memories/fact.md"); !errors.Is(err, wiki.ErrNoRaw) || !strings.Contains(err.Error(), "The body of the version "+v.ID+" is purged.") {
			t.Errorf("the raw text of a purged body gave %v, want wiki.ErrNoRaw with the line of show", err)
		}
		if w := wikiGet(t, "/-/raw/memories/fact.md"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "is purged") {
			t.Errorf("the raw route of a purged body got %d %s, want 409", w.Code, w.Body)
		}
	})
	t.Run("not arrived", func(t *testing.T) {
		source, err := sqlstore.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		v := writeFact(t, source, factOne)
		_, s := reviewStore(t)
		// An incomplete fetch can bring a version before the object with its body.
		if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "live/rows", Rows: sqlstore.RowSet{Versions: []sqlstore.Version{v}}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := WikiBackend().Raw(context.Background(), "memories/fact.md"); !errors.Is(err, wiki.ErrNoRaw) || !strings.Contains(err.Error(), "The body of the version "+v.ID+" has not arrived.") {
			t.Errorf("the raw text of a body that has not arrived gave %v, want wiki.ErrNoRaw with the line of show", err)
		}
		if w := wikiGet(t, "/-/raw/memories/fact.md"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "has not arrived") {
			t.Errorf("the raw route of a body that has not arrived got %d %s, want 409", w.Code, w.Body)
		}
	})
	t.Run("two memories and a missing path", func(t *testing.T) {
		_, s := reviewStore(t)
		writeFact(t, s, factOne)
		writeFact(t, s, factTwo)
		if w := wikiGet(t, "/-/raw/memories/fact.md"); w.Code != http.StatusConflict {
			t.Errorf("the raw route of two memories at one path got %d %s, want 409", w.Code, w.Body)
		}
		if w := wikiGet(t, "/-/raw/memories/none.md"); w.Code != http.StatusNotFound {
			t.Errorf("the raw route of a missing path got %d %s, want 404", w.Code, w.Body)
		}
	})
}

// wikiPageJSON returns the answer of /-/api/page for p with the real backend, as its decoded page and its body.
func wikiPageJSON(t *testing.T, p string) (wiki.Page, string) {
	t.Helper()
	w := wikiGet(t, "/-/api/page?path="+p)
	if w.Code != http.StatusOK {
		t.Fatalf("the page of %s got %d %s", p, w.Code, w.Body)
	}
	var page wiki.Page
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page, w.Body.String()
}

// TestWikiPageRaw checks that a page of one version carries its text twice, as Text and as Raw, and that only Text
// turns [[name]] into links. A page of a held change, of a folder, and of a text that is no valid UTF-8 carries no
// Raw.
func TestWikiPageRaw(t *testing.T) {
	_, s := reviewStore(t)
	writeFact(t, s, factOne)
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "user", Body: []byte(memoryText("user", "Read when you need the user.", "See [[fact]]."))})
	check := writeCheck(t, s)
	empty := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "empty", Exec: true})
	broken := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "broken", Exec: true, Body: []byte("echo \xff\n")})
	acceptVersionsT(t, s, check, empty, broken)

	page, _ := wikiPageJSON(t, "memories/user.md")
	if page.Raw == nil || *page.Raw != showT(t, "memories/user.md") || !strings.Contains(*page.Raw, "See [[fact]].") {
		t.Errorf("the raw text of the memory is %v, want the print of show with [[fact]]", page.Raw)
	}
	if !strings.Contains(page.Text, "See [fact](</memories/fact.md>).") {
		t.Errorf("the text of the memory has no link:\n%s", page.Text)
	}
	page, _ = wikiPageJSON(t, "bin/check")
	if page.Raw == nil || *page.Raw != checkOne || page.Text != checkOne {
		t.Errorf("the script gave the text %q and the raw text %v, want %q twice", page.Text, page.Raw, checkOne)
	}
	if _, body := wikiPageJSON(t, "bin/empty"); !strings.Contains(body, `"text":""`) || !strings.Contains(body, `"raw":""`) {
		t.Errorf("the empty script gave %s, want an empty text and an empty raw text", body)
	}
	if page, body := wikiPageJSON(t, "bin"); page.Kind != wiki.KindFolder || strings.Contains(body, `"raw"`) {
		t.Errorf("the folder gave %s, want a folder with no raw text", body)
	}
	if _, body := wikiPageJSON(t, "bin/broken"); strings.Contains(body, `"raw"`) {
		t.Errorf("the script with no valid UTF-8 gave %s, want no raw text", body)
	}
	if w := wikiGet(t, "/-/raw/bin/broken"); w.Code != http.StatusOK || w.Body.String() != "echo \xff\n" {
		t.Errorf("the raw route of the script with no valid UTF-8 got %d %q, want its bytes", w.Code, w.Body)
	}

	next := nextCheck(t, s, check)
	page, body := wikiPageJSON(t, "bin/check")
	if strings.Contains(body, `"raw"`) || !strings.Contains(page.Text, notAcceptedLine("bin/check", next)) {
		t.Errorf("the page of a held revise gave %s, want the text of show and no raw text", body)
	}
	acceptVersionsT(t, s, next)
	if page, _ := wikiPageJSON(t, "bin/check"); page.Raw == nil || *page.Raw != checkTwo || page.Text != checkTwo {
		t.Errorf("the page after the accept gave the text %q and the raw text %v, want %q twice", page.Text, page.Raw, checkTwo)
	}
}
