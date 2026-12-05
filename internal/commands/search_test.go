package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/sqlstore"
)

// archiveLines appends one transcript of the session s1 with a line of the person for each text to the archive of
// the store in dir.
func archiveLines(t *testing.T, dir string, texts ...string) {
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
	if _, err := a.Append(shopKey, shopHeader, lines, nil); err != nil {
		t.Fatal(err)
	}
}

// searchT runs search with args, and fails the test on an error.
func searchT(t *testing.T, args ...string) string {
	t.Helper()
	out, err := run(t, t.TempDir(), "", append([]string{"search"}, args...)...)
	if err != nil {
		t.Fatalf("search %q: %v\n%s", args, err, out)
	}
	return out
}

func TestSearchPrintsTheLinesWithTheirSession(t *testing.T) {
	dir := storeEnv(t)
	archiveLines(t, dir, "Plant the tomatoes.", "Water the beans.")
	out := searchT(t, "--transcripts", "tomatoes")
	want := "session:s1  2026-11-04T10:00:00Z  /work/shop\n  you: Plant the tomatoes.\n"
	if out != want {
		t.Errorf("search prints\n%s\nwant\n%s", out, want)
	}
	if out := searchT(t, "--transcripts", "plant the"); !strings.Contains(out, "Plant the tomatoes.") {
		t.Errorf("a search of a phrase prints\n%s", out)
	}
	if _, err := run(t, t.TempDir(), "", "search"); err == nil {
		t.Error("search without a word succeeded")
	}
}

func TestSearchPrintsASharedLineOnce(t *testing.T) {
	dir := storeEnv(t)
	archiveLines(t, dir, "Plant the tomatoes.")
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	resumed := strings.TrimSuffix(shopKey, ".jsonl") + "-resumed.jsonl"
	line := archive.Line{Time: "2026-11-04T10:00:00Z", Who: "you", Text: "Plant the tomatoes."}
	if _, err := a.Append(resumed, shopHeader, []archive.Line{line}, nil); err != nil {
		t.Fatal(err)
	}
	a.Close()
	out := searchT(t, "--transcripts", "tomatoes")
	want := "session:s1  2026-11-04T10:00:00Z  /work/shop\n  you: Plant the tomatoes.\n"
	if out != want {
		t.Errorf("search of a line that two transcripts of one session hold prints\n%s\nwant\n%s", out, want)
	}
}

func TestSearchCutsALongText(t *testing.T) {
	dir := storeEnv(t)
	long := "compost " + strings.Repeat("é", 300) + "\nand more"
	archiveLines(t, dir, long)
	out := searchT(t, "--transcripts", "compost")
	_, text, ok := strings.Cut(out, "  you: ")
	text = strings.TrimSuffix(text, "\n")
	if !ok || text != "compost "+strings.Repeat("é", 192) {
		t.Errorf("search prints the text %q, want its first 200 characters on one line", text)
	}
}

func TestSearchPrintsAtMost20Lines(t *testing.T) {
	dir := storeEnv(t)
	var texts []string
	for i := range 25 {
		texts = append(texts, fmt.Sprintf("compost heap number %d", i))
	}
	archiveLines(t, dir, texts...)
	out := searchT(t, "--transcripts", "compost")
	if n := strings.Count(out, "  you: "); n != 20 {
		t.Errorf("search prints %d lines, want 20\n%s", n, out)
	}
}

func TestSearchWithoutAnArchiveSaysSo(t *testing.T) {
	dir := storeEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	out := searchT(t, "--transcripts", "compost")
	if !strings.Contains(out, "archive of transcripts is empty") || strings.Contains(out, "this machine") {
		t.Errorf("search without an archive prints\n%s\nwant the empty archive, and no machine", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "archive.db")); err == nil {
		t.Error("search made an archive")
	}
}

func TestSearchWithNoMatchSaysSo(t *testing.T) {
	dir := storeEnv(t)
	archiveLines(t, dir, "Plant the tomatoes.")
	if out := searchT(t, "--transcripts", "tomatoes", "beans"); out != "No line of a transcript holds every word.\n" {
		t.Errorf("search with no match prints\n%s", out)
	}
}

func TestSearchMemoryFindsADocument(t *testing.T) {
	dir := storeEnv(t)
	v := writeDoc(t, dir, "garden", "# The garden\n\nThe soil wants COMPOST in spring.\nWater daily.\n")
	writeDoc(t, dir, "other", "Nothing here.\n")
	p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name)
	if err != nil {
		t.Fatal(err)
	}
	if out := searchT(t, "--memory", "compost"); out != p+": # The garden The soil wants COMPOST in spring. Water daily.\n" {
		t.Errorf("search --memory prints\n%s\nwant the path %s and the text around the match", out, p)
	}
	if out := searchT(t, "--memory", "wants compost"); !strings.Contains(out, p+": ") {
		t.Errorf("a search of a phrase prints\n%s", out)
	}
}

func TestSearchMemoryNeedsEveryWord(t *testing.T) {
	dir := storeEnv(t)
	v := writeDoc(t, dir, "garden", "The soil wants compost.\nWater daily.\n")
	writeDoc(t, dir, "shed", "The shed holds compost.\n")
	p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name)
	if err != nil {
		t.Fatal(err)
	}
	if out := searchT(t, "--memory", "compost", "water"); out != p+": The soil wants compost. Water daily.\n" {
		t.Errorf("search --memory prints\n%s\nwant only %s, with the text around the match", out, p)
	}
	writeDoc(t, dir, "pond", "The pond is deep.\nWater the compost.\n")
	if out := searchT(t, "--memory", "compost", "water"); !strings.Contains(out, ": The pond is deep. Water the compost.\n") {
		t.Errorf("search --memory prints\n%s\nwant the text of the pond", out)
	}
	if out := searchT(t, "--memory", "compost", "beans"); out != "No document holds every word.\n" {
		t.Errorf("search --memory with no match prints\n%s", out)
	}
}

func TestSearchMemorySkipsAnUnacceptedScript(t *testing.T) {
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "bin", Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\necho compost\n")})
	s.Close()
	if out := searchT(t, "--memory", "compost"); out != "No document holds every word.\n" {
		t.Errorf("search --memory prints\n%s\nwant no script that waits", out)
	}
}

func TestSearchMemoryFindsAnAcceptedScriptAfterAMoveThatWaits(t *testing.T) {
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	v := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev", Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\necho compost\n")})
	acceptVersionsT(t, s, v)
	writeVersionT(t, s, sqlstore.Change{Doc: v.Doc, Parents: []string{v.ID}, Level: "", Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\necho compost\n")})
	s.Close()
	p, err := sqlstore.PathOf("dev", "script", "check")
	if err != nil {
		t.Fatal(err)
	}
	if out := searchT(t, "--memory", "compost"); out != p+": #!/bin/sh echo compost\n" {
		t.Errorf("search --memory prints\n%s\nwant the accepted script at %s", out, p)
	}
}

// searchIn runs search with args in the directory dir, and fails the test on an error.
func searchIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := run(t, dir, "", append([]string{"search"}, args...)...)
	if err != nil {
		t.Fatalf("search %q in %s: %v\n%s", args, dir, err, out)
	}
	return out
}

// printedPaths returns the paths of the lines of search --memory, in their order.
func printedPaths(out string) []string {
	var paths []string
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if p, _, ok := strings.Cut(line, ": "); ok {
			paths = append(paths, p)
		}
	}
	return paths
}

// pathT returns the path of a document at level of the kind memory, and fails the test on an error.
func pathT(t *testing.T, level, name string) string {
	t.Helper()
	p, err := sqlstore.PathOf(level, "memory", name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSearchMemoryPrintsTheBestFirst(t *testing.T) {
	dir := storeEnv(t)
	writeDoc(t, dir, "garden", "The soil wants compost.\n")
	writeDoc(t, dir, "compost", "Turn it weekly.\n")
	writeDoc(t, dir, "shed", "Tools.\n")
	got := printedPaths(searchT(t, "--memory", "compost"))
	want := []string{pathT(t, "", "compost"), pathT(t, "", "garden")}
	if !slices.Equal(got, want) {
		t.Errorf("search --memory prints %q, want %q: the match in the path first", got, want)
	}
}

func TestSearchMemoryPutsTheNearLevelFirst(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	// The document of the level aaa holds the word twice, so it is the better match with no boost.
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "aaa", Kind: "memory", Name: "far", Body: []byte("compost compost heap\n")})
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "work", Kind: "memory", Name: "near", Body: []byte("compost garden heap\n")})
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "filler", Body: []byte("nothing here\n")})
	s.Close()
	far, near := pathT(t, "aaa", "far"), pathT(t, "work", "near")
	work := mkdirT(t, filepath.Join(home, "work", "sub"))
	if got := printedPaths(searchIn(t, work, "--memory", "compost")); !slices.Equal(got, []string{near, far}) {
		t.Errorf("search --memory in ~/work/sub prints %q, want %q", got, []string{near, far})
	}
	if got := printedPaths(searchIn(t, home, "--memory", "compost")); !slices.Equal(got, []string{far, near}) {
		t.Errorf("search --memory in ~ prints %q, want %q", got, []string{far, near})
	}
}

func TestSearchMemoryPrintsAtMost20(t *testing.T) {
	dir := storeEnv(t)
	for i := range 25 {
		writeDoc(t, dir, fmt.Sprintf("heap%d", i), "compost heap\n")
	}
	if n := len(printedPaths(searchT(t, "--memory", "compost"))); n != 20 {
		t.Errorf("search --memory prints %d documents, want 20", n)
	}
}

func TestSearchMemoryFindsAWordOfThePath(t *testing.T) {
	dir := storeEnv(t)
	writeDoc(t, dir, "garden", "The soil wants compost.\n")
	if got := printedPaths(searchT(t, "--memory", "garden")); !slices.Equal(got, []string{pathT(t, "", "garden")}) {
		t.Errorf("search --memory of a word of the path prints %q", got)
	}
}

func TestSearchMemoryWorksOutsideHome(t *testing.T) {
	newHome(t)
	dir := storeEnv(t)
	writeDoc(t, dir, "garden", "The soil wants compost.\n")
	outside := t.TempDir()
	if got := printedPaths(searchIn(t, outside, "--memory", "compost")); !slices.Equal(got, []string{pathT(t, "", "garden")}) {
		t.Errorf("search --memory outside home prints %q", got)
	}
}

func TestSearchPrintsTheDocumentsThenTheTranscripts(t *testing.T) {
	dir := storeEnv(t)
	writeDoc(t, dir, "garden", "Plant the tomatoes in May.\n")
	archiveLines(t, dir, "Plant the tomatoes.")
	want := "Documents:\n" + pathT(t, "", "garden") + ": Plant the tomatoes in May.\n\nTranscripts:\nsession:s1  2026-11-04T10:00:00Z  /work/shop\n  you: Plant the tomatoes.\n"
	if out := searchT(t, "tomatoes"); out != want {
		t.Errorf("search prints\n%s\nwant\n%s", out, want)
	}
	want = "Documents:\nNo document holds every word.\n\nTranscripts:\nNo line of a transcript holds every word.\n"
	if out := searchT(t, "beans"); out != want {
		t.Errorf("search with no match prints\n%s\nwant\n%s", out, want)
	}
}

func TestSearchPrintsTheDocumentsWithoutAnArchive(t *testing.T) {
	dir := storeEnv(t)
	writeDoc(t, dir, "garden", "Plant the tomatoes in May.\n")
	out := searchT(t, "tomatoes")
	if !strings.HasPrefix(out, "Documents:\n"+pathT(t, "", "garden")+": ") || !strings.Contains(out, "\n\nTranscripts:\nThe archive of transcripts is empty") {
		t.Errorf("search without an archive prints\n%s\nwant the document, then the empty archive", out)
	}
}

func TestSearchTranscriptsPrintsOnlyTheTranscripts(t *testing.T) {
	dir := storeEnv(t)
	writeDoc(t, dir, "garden", "Plant the tomatoes in May.\n")
	archiveLines(t, dir, "Plant the tomatoes.")
	want := "session:s1  2026-11-04T10:00:00Z  /work/shop\n  you: Plant the tomatoes.\n"
	if out := searchT(t, "--transcripts", "tomatoes"); out != want {
		t.Errorf("search --transcripts prints\n%s\nwant\n%s", out, want)
	}
	want = pathT(t, "", "garden") + ": Plant the tomatoes in May.\n"
	if out := searchT(t, "--memory", "tomatoes"); out != want {
		t.Errorf("search --memory prints\n%s\nwant\n%s", out, want)
	}
}

func TestSearchRefusesBothFlags(t *testing.T) {
	storeEnv(t)
	for _, args := range [][]string{{"--memory", "--transcripts", "x"}, {"--transcripts", "--memory", "x"}} {
		out, err := run(t, t.TempDir(), "", append([]string{"search"}, args...)...)
		var ie *inputError
		if !errors.As(err, &ie) || !strings.Contains(err.Error(), "usage: memcore search [--memory | --transcripts] <words>") {
			t.Errorf("search %q gives %v\n%s\nwant an input error with the usage", args, err, out)
		}
	}
}

func TestSearchLeavesOutThePresentSession(t *testing.T) {
	dir := storeEnv(t)
	archiveLines(t, dir, "Plant the tomatoes.")
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sub := archive.Header{Agent: "claude", Session: "a1", Parent: "s1", Dir: "/work/shop"}
	other := archive.Header{Agent: "claude", Session: "s2", Dir: "/work/shop"}
	for key, h := range map[string]archive.Header{"claude/p/s1/subagents/agent-a1.jsonl": sub, "claude/p/s2.jsonl": other} {
		line := archive.Line{Time: "2026-11-04T11:00:00Z", Who: "you", Text: "Water the tomatoes of " + h.Session + "."}
		if _, err := a.Append(key, h, []archive.Line{line}, nil); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	want := "session:s2  2026-11-04T11:00:00Z  /work/shop\n  you: Water the tomatoes of s2.\n"
	if out := searchT(t, "--transcripts", "tomatoes"); out != want {
		t.Errorf("search in the session s1 prints\n%s\nwant\n%s", out, want)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	if out := searchT(t, "--transcripts", "tomatoes"); strings.Count(out, "session:") != 3 {
		t.Errorf("search with no session prints\n%s\nwant every line", out)
	}
}

func TestHelpOfSearchNamesNoMachine(t *testing.T) {
	storeEnv(t)
	for _, c := range storeCommands() {
		if c.Name == "search" && (strings.Contains(c.Does, "machine") || strings.Contains(c.More, "machine")) {
			t.Errorf("the entry of search names a machine: %q %q", c.Does, c.More)
		}
	}
	out, err := run(t, t.TempDir(), "", "help", "search")
	if err != nil {
		t.Fatalf("help search: %v\n%s", err, out)
	}
	if !strings.Contains(out, "--transcripts") || !strings.Contains(out, "documents") || strings.Contains(out, "this machine") {
		t.Errorf("help search prints\n%s\nwant the documents and the transcripts, and no machine", out)
	}
}
