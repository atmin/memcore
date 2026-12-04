package commands

import (
	"fmt"
	"os"
	"path/filepath"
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
	out := searchT(t, "tomatoes")
	want := "session:s1  2026-11-04T10:00:00Z  /work/shop\n  you: Plant the tomatoes.\n"
	if out != want {
		t.Errorf("search prints\n%s\nwant\n%s", out, want)
	}
	if out := searchT(t, "plant the"); !strings.Contains(out, "Plant the tomatoes.") {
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
	out := searchT(t, "tomatoes")
	want := "session:s1  2026-11-04T10:00:00Z  /work/shop\n  you: Plant the tomatoes.\n"
	if out != want {
		t.Errorf("search of a line that two transcripts of one session hold prints\n%s\nwant\n%s", out, want)
	}
}

func TestSearchCutsALongText(t *testing.T) {
	dir := storeEnv(t)
	long := "compost " + strings.Repeat("é", 300) + "\nand more"
	archiveLines(t, dir, long)
	out := searchT(t, "compost")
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
	out := searchT(t, "compost")
	if n := strings.Count(out, "  you: "); n != 20 {
		t.Errorf("search prints %d lines, want 20\n%s", n, out)
	}
}

func TestSearchWithoutAnArchiveSaysSo(t *testing.T) {
	dir := storeEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	out := searchT(t, "compost")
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
	if out := searchT(t, "tomatoes", "beans"); out != "No line of a transcript holds every word.\n" {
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
	if out := searchT(t, "--memory", "compost"); out != p+": The soil wants COMPOST in spring.\n" {
		t.Errorf("search --memory prints\n%s\nwant the path %s and the line", out, p)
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
	if out := searchT(t, "--memory", "compost", "water"); out != p+": The soil wants compost.\n" {
		t.Errorf("search --memory prints\n%s\nwant only %s, with the first line that holds a word", out, p)
	}
	writeDoc(t, dir, "pond", "The pond is deep.\nWater the compost.\n")
	if out := searchT(t, "--memory", "compost", "water"); !strings.Contains(out, ": Water the compost.\n") {
		t.Errorf("search --memory prints\n%s\nwant the line that holds every word", out)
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
	if out := searchT(t, "--memory", "compost"); out != p+": echo compost\n" {
		t.Errorf("search --memory prints\n%s\nwant the accepted script at %s", out, p)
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
	if !strings.Contains(out, "transcripts") || strings.Contains(out, "this machine") {
		t.Errorf("help search prints\n%s\nwant the transcripts, and no machine", out)
	}
}
