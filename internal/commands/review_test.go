package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// reviewStore turns the SQLite store on in a new home, and returns the home and the open store.
func reviewStore(t *testing.T) (string, *sqlstore.Store) {
	t.Helper()
	home := newHome(t)
	return home, openStoreT(t, storeEnv(t))
}

// acceptVersionsT accepts the versions vs, and fails the test on an error.
func acceptVersionsT(t *testing.T, s *sqlstore.Store, vs ...sqlstore.Version) {
	t.Helper()
	var ids []string
	for _, v := range vs {
		ids = append(ids, v.ID)
	}
	if err := s.Accept(ids); err != nil {
		t.Fatal(err)
	}
}

// The bodies of the script check of the tests.
const (
	checkOne = "#!/bin/sh\n# Run when you check.\necho one\n"
	checkTwo = "#!/bin/sh\n# Run when you check twice.\necho two\n"
)

// writeCheck writes the first version of the executable script check at the root.
func writeCheck(t *testing.T, s *sqlstore.Store) sqlstore.Version {
	t.Helper()
	return writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "check", Exec: true, Body: []byte(checkOne)})
}

// nextCheck writes the second version of the script check after v.
func nextCheck(t *testing.T, s *sqlstore.Store, v sqlstore.Version) sqlstore.Version {
	t.Helper()
	c := nextChange(v, checkTwo)
	c.Exec = true
	return writeVersionT(t, s, c)
}

// notAcceptedLine is the line of show before a head that is not accepted.
func notAcceptedLine(path string, v sqlstore.Version) string {
	return path + " has a version that is not accepted: " + v.ID + "\n"
}

func TestOrientHidesAnUnacceptedScript(t *testing.T) {
	home, s := reviewStore(t)
	v := writeCheck(t, s)
	if out := indexPart(t, mustOrient(t, home)); strings.Contains(out, "bin/check") {
		t.Errorf("orient lists the unaccepted script:\n%s", out)
	}
	acceptVersionsT(t, s, v)
	if out := indexPart(t, mustOrient(t, home)); !strings.Contains(out, "- bin/check: Run when you check.") {
		t.Errorf("orient does not list the accepted script:\n%s", out)
	}
}

func TestOrientShowsTheAcceptedVersionOfASkill(t *testing.T) {
	home, s := reviewStore(t)
	v := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "check/SKILL.md", Body: []byte("---\nname: check\ndescription: Read when you check.\n---\n")})
	acceptVersionsT(t, s, v)
	writeVersionT(t, s, nextChange(v, "---\nname: check\ndescription: Read when you check twice.\n---\n"))

	out := indexPart(t, mustOrient(t, home))

	if !strings.Contains(out, "- skills/check/SKILL.md: Read when you check.\n") || strings.Contains(out, "twice") {
		t.Errorf("orient does not show the accepted version of the skill:\n%s", out)
	}
}

func TestOrientReadsTheAcceptedVoice(t *testing.T) {
	home, s := reviewStore(t)
	const voice = "---\nname: voice\ndescription: Read before you write.\n---\n\n# Voice\n\n## Always\n\n%s\n\n## Talking\n\nTalk plainly.\n"
	v := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "voice/SKILL.md", Body: []byte(strings.Replace(voice, "%s", "The accepted rule.", 1))})
	if out := mustOrient(t, home); !strings.Contains(out, "The store holds no voice skill") {
		t.Errorf("orient reads an unaccepted voice:\n%s", out)
	}
	acceptVersionsT(t, s, v)
	writeVersionT(t, s, nextChange(v, strings.Replace(voice, "%s", "The unaccepted rule.", 1)))

	out := mustOrient(t, home)

	if !strings.Contains(out, "The accepted rule.") || strings.Contains(out, "The unaccepted rule.") {
		t.Errorf("orient does not read the accepted voice:\n%s", out)
	}
}

func TestOrientListsAnImportedScript(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	importT(t, writeTree(t, []treeFile{{"bin/check", "", "script", "check", true, checkOne}}))

	if out := indexPart(t, mustOrient(t, home)); !strings.Contains(out, "- bin/check: Run when you check.") {
		t.Errorf("orient does not list the imported script:\n%s", out)
	}
}

func TestShowPrintsTheAcceptedVersionAndTheHead(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)

	for _, arg := range addressForms("bin/check") {
		if got, want := showT(t, arg), checkOne+notAcceptedLine("bin/check", v2)+checkTwo; got != want {
			t.Errorf("show %s prints\n%s\nwant\n%s", arg, got, want)
		}
	}
	acceptVersionsT(t, s, v2)
	for _, arg := range addressForms("bin/check") {
		if got := showT(t, arg); got != checkTwo {
			t.Errorf("show %s after the accept prints\n%s\nwant\n%s", arg, got, checkTwo)
		}
	}
}

func TestShowOfAnUnacceptedDocument(t *testing.T) {
	_, s := reviewStore(t)
	v := writeCheck(t, s)

	want := "bin/check has no accepted version.\n" + notAcceptedLine("bin/check", v) + checkOne
	if got := showT(t, "bin/check"); got != want {
		t.Errorf("show prints\n%s\nwant\n%s", got, want)
	}
}

func TestShowOfAVersionIsUnchanged(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)

	for v, want := range map[string]string{v1.ID: checkOne, v2.ID: checkTwo} {
		if got := showT(t, "bin/check@"+v); got != want {
			t.Errorf("show of the version %s prints\n%s\nwant\n%s", v, got, want)
		}
	}
}

func TestAnAgentRevisesItsUnacceptedHead(t *testing.T) {
	home, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)

	if out, err := run(t, home, "#!/bin/sh\n# Run when you check thrice.\n", "revise", "bin/check", "--reason", "Three."); err != nil {
		t.Fatalf("revise of the unaccepted head: %v\n%s", err, out)
	}

	h, err := s.Head("", "script", "check")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Parents) != 1 || h.Parents[0] != v2.ID {
		t.Errorf("the revise wrote %+v, want a version after the unaccepted head %s", h, v2.ID)
	}
	if got, err := s.Shown("", "script", "check"); err != nil || got.ID != v1.ID {
		t.Errorf("the shown version is %s, %v; want the accepted %s", got.ID, err, v1.ID)
	}
}

func TestAForgottenScriptStaysUntilItsAccept(t *testing.T) {
	home, s := reviewStore(t)
	v := writeCheck(t, s)
	acceptVersionsT(t, s, v)
	if out, err := run(t, home, "", "forget", "bin/check", "--reason", "Gone."); err != nil {
		t.Fatalf("forget: %v\n%s", err, out)
	}
	gone, err := s.Head("", "script", "check")
	if !errors.Is(err, sqlstore.ErrNotFound) {
		t.Fatalf("the head after the forget is %+v, %v; want a forget", gone, err)
	}
	us, err := s.Unaccepted()
	if err != nil || len(us) != 1 || !us[0].Forgotten {
		t.Fatalf("Unaccepted returned %+v, %v; want the forget", us, err)
	}

	if out := indexPart(t, mustOrient(t, home)); !strings.Contains(out, "- bin/check: Run when you check.") {
		t.Errorf("orient does not list the script whose forget waits:\n%s", out)
	}
	if got, want := showT(t, "bin/check"), checkOne+notAcceptedLine("bin/check", us[0])+forgetText(us[0]); got != want {
		t.Errorf("show prints\n%s\nwant\n%s", got, want)
	}

	acceptVersionsT(t, s, us[0])
	if out := indexPart(t, mustOrient(t, home)); strings.Contains(out, "bin/check") {
		t.Errorf("orient lists the script after the accept of its forget:\n%s", out)
	}
}

func TestAWaitingForgetKeepsTheLevelInTheIndex(t *testing.T) {
	_, s := reviewStore(t)
	script := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev/x", Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})
	lib := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev/y", Kind: "script", Name: "lib.sh", Body: []byte("f() { :; }\n")})
	acceptVersionsT(t, s, script, lib)
	goneScript := writeVersionT(t, s, forgetChange(script))
	goneLib := writeVersionT(t, s, forgetChange(lib))

	out := showT(t, "dev/README.md")
	for _, child := range []string{"x/", "y/"} {
		if !strings.Contains(out, child) {
			t.Errorf("the index of dev does not list the level %s, whose forget waits:\n%s", child, out)
		}
	}
	if got, want := showT(t, "dev/y/README.md"), store.Render(store.Index{Level: "dev/y"}); got != want {
		t.Errorf("show of the index of a level with only a helper whose forget waits prints\n%s\nwant\n%s", got, want)
	}

	acceptVersionsT(t, s, goneScript, goneLib)
	for _, p := range []string{"dev/README.md", "dev/y/README.md"} {
		if out, err := showErr(t, p); err == nil || !strings.Contains(err.Error(), "no document at "+p) {
			t.Errorf("show %s after the accepted forgets returned %v, want no document\n%s", p, err, out)
		}
	}
}

// showErr runs show of arg, and returns its print and its error.
func showErr(t *testing.T, arg string) (string, error) {
	t.Helper()
	return run(t, t.TempDir(), "", "show", arg)
}

func TestAMemoryNeedsNoAccept(t *testing.T) {
	home, s := reviewStore(t)
	const body = "---\nname: fact\ndescription: Read when you need the fact.\n---\n\nA fact.\n"
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(body)})

	if out := indexPart(t, mustOrient(t, home)); !strings.Contains(out, "- memories/fact.md: Read when you need the fact.") {
		t.Errorf("orient does not list the memory:\n%s", out)
	}
	if got := showT(t, "memories/fact.md"); got != body {
		t.Errorf("show prints\n%s\nwant\n%s", got, body)
	}
	if us, err := s.Unaccepted(); err != nil || len(us) != 0 {
		t.Errorf("Unaccepted returned %+v, %v; want nothing", us, err)
	}
}

func TestShowOfADocumentIDShowsTheAcceptedVersion(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)

	label := "doc:" + v1.Doc
	if got, want := showT(t, label), checkOne+notAcceptedLine(label, v2)+checkTwo; got != want {
		t.Errorf("show %s prints\n%s\nwant\n%s", label, got, want)
	}
}

func TestShowOfAWaitingMoveShowsTheAcceptedVersion(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	moved := writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})

	if got, want := showT(t, "bin/run"), checkOne+notAcceptedLine("bin/run", moved)+checkOne; got != want {
		t.Errorf("show of the destination of a waiting move prints\n%s\nwant\n%s", got, want)
	}
}

func TestShowOfAWaitingHeadWithAnUnavailableBody(t *testing.T) {
	t.Run("purged", func(t *testing.T) {
		_, s := reviewStore(t)
		v1 := writeCheck(t, s)
		acceptVersionsT(t, s, v1)
		v2 := nextCheck(t, s, v1)
		if err := s.Purge(v2.Body, 1); err != nil {
			t.Fatal(err)
		}
		want := checkOne + notAcceptedLine("bin/check", v2) + "The body of the version " + v2.ID + " is purged.\n"
		if got := showT(t, "bin/check"); got != want {
			t.Errorf("show prints\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("not arrived", func(t *testing.T) {
		source, err := sqlstore.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		v1 := writeCheck(t, source)
		v2 := nextCheck(t, source, v1)
		_, s := reviewStore(t)
		// An incomplete fetch can bring a version before the object with its body.
		rows := sqlstore.RowSet{Versions: []sqlstore.Version{v1, v2}, Bodies: [][]byte{[]byte(checkOne)}}
		if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "live/rows", Rows: rows}}); err != nil {
			t.Fatal(err)
		}
		acceptVersionsT(t, s, v1)
		want := checkOne + notAcceptedLine("bin/check", v2) + "The body of the version " + v2.ID + " has not arrived.\n"
		if got := showT(t, "bin/check"); got != want {
			t.Errorf("show prints\n%s\nwant\n%s", got, want)
		}
	})
}

// reviewT runs review, and fails the test on an error.
func reviewT(t *testing.T) string {
	t.Helper()
	out, err := run(t, t.TempDir(), "", "review")
	if err != nil {
		t.Fatalf("review: %v\n%s", err, out)
	}
	return out
}

// acceptT runs accept with refs, and fails the test on an error.
func acceptT(t *testing.T, refs ...string) string {
	t.Helper()
	out, err := run(t, t.TempDir(), "", append([]string{"accept"}, refs...)...)
	if err != nil {
		t.Fatalf("accept %v: %v\n%s", refs, err, out)
	}
	return out
}

// waitLine is the first line that review prints for the head v at the path p, without its time and machine.
func waitLine(p string, v sqlstore.Version) string {
	return p + " has a version that is not accepted: " + v.ID[:12] + " "
}

// wantIn checks that out holds each of parts.
func wantIn(t *testing.T, what, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("%s does not print %q:\n%s", what, p, out)
		}
	}
}

// unaccepted returns the ids of the unaccepted heads of s.
func unaccepted(t *testing.T, s *sqlstore.Store) []string {
	t.Helper()
	us, err := s.Unaccepted()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, u := range us {
		ids = append(ids, u.ID)
	}
	return ids
}

// nothingWaits is the print of review when nothing waits for the person.
const nothingWaits = "Nothing waits for a review.\n"

func TestReviewListsAnUnacceptedHead(t *testing.T) {
	_, s := reviewStore(t)
	v := writeCheck(t, s)
	wantIn(t, "review", reviewT(t), waitLine("bin/check", v))
	acceptVersionsT(t, s, v)
	if out := reviewT(t); out != nothingWaits {
		t.Errorf("review after the accept prints\n%s\nwant\n%s", out, nothingWaits)
	}
}

func TestReviewPrintsTheChangedLines(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)

	out := reviewT(t)

	wantIn(t, "review", out, waitLine("bin/check", v2), "--- bin/check@"+v1.ID[:12]+"\n", "+++ bin/check@"+v2.ID[:12]+"\n",
		"-# Run when you check.\n", "+# Run when you check twice.\n", "-echo one\n", "+echo two\n")
	if strings.Contains(out, "+#!/bin/sh") || strings.Contains(out, "executable") {
		t.Errorf("review prints an unchanged line or flag:\n%s", out)
	}
}

func TestReviewPrintsANewDocumentWhole(t *testing.T) {
	_, s := reviewStore(t)
	v := writeCheck(t, s)

	wantIn(t, "review", reviewT(t), waitLine("bin/check", v), "Its document has no accepted version.\n", "It sets the executable flag.\n",
		"--- /dev/null\n", "+++ bin/check@"+v.ID[:12]+"\n", "+#!/bin/sh\n", "+# Run when you check.\n", "+echo one\n")
}

func TestReviewListsEachConflict(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	a := writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\n# Run when you check.\necho a\n")})
	b := writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\n# Run when you check.\necho b\n")})
	acceptVersionsT(t, s, a, b)
	for _, body := range []string{"echo one\n", "echo two\n"} {
		r := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "run", Exec: true, Body: []byte("#!/bin/sh\n# Run when you run.\n" + body)})
		acceptVersionsT(t, s, r)
	}
	for _, body := range []string{"One fact.", "Another fact."} {
		writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(memoryText("fact", "Read when you need the fact.", body))})
	}

	out := reviewT(t)

	wantIn(t, "review", out, "The store has 5 conflicts:\n",
		"- a conflict of heads: the document "+v1.Doc,
		"- a conflict of paths: 2 documents hold the memory fact in ~,",
		"- a conflict of paths: 2 documents hold the script run in ~,",
		"- a conflict of accepted versions: the document "+v1.Doc+" has 2 accepted versions",
		"- a conflict of accepted versions: 2 documents hold the script run in ~,")
	if strings.Contains(out, "is not accepted") {
		t.Errorf("review lists a head, though every head of a kind that waits is accepted:\n%s", out)
	}
}

func TestReviewListsAHeadWithAPurgedBody(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)
	if err := s.Purge(v2.Body, 1); err != nil {
		t.Fatal(err)
	}

	wantIn(t, "review", reviewT(t), waitLine("bin/check", v2), "Its body is purged.\n")
}

func TestReviewListsAHeadWhoseBodyHasNotArrived(t *testing.T) {
	source, err := sqlstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	v1 := writeCheck(t, source)
	v2 := nextCheck(t, source, v1)
	_, s := reviewStore(t)
	rows := sqlstore.RowSet{Versions: []sqlstore.Version{v1, v2}, Bodies: [][]byte{[]byte(checkOne)}}
	if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "live/rows", Rows: rows}}); err != nil {
		t.Fatal(err)
	}
	acceptVersionsT(t, s, v1)

	wantIn(t, "review", reviewT(t), waitLine("bin/check", v2), "Its body has not arrived.\n")
}

func TestReviewGoesOnAfterAPurgedAcceptedBody(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)
	if err := s.Purge(v1.Body, 1); err != nil {
		t.Fatal(err)
	}
	other := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "other", Exec: true, Body: []byte("#!/bin/sh\n# Run when you need another.\n")})

	wantIn(t, "review", reviewT(t), waitLine("bin/check", v2), "Its accepted version "+v1.ID+" has a body that is purged, so it prints whole.\n",
		"--- /dev/null\n", "+echo two\n", waitLine("bin/other", other))
}

func TestReviewPrintsAChangeOfTheExecutableFlag(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := writeVersionT(t, s, nextChange(v1, checkOne))

	out := reviewT(t)

	wantIn(t, "review", out, waitLine("bin/check", v2), "It clears the executable flag.\n")
	if strings.Contains(out, "---") {
		t.Errorf("review prints changed lines for an unchanged text:\n%s", out)
	}
}

func TestReviewPrintsAWaitingForget(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	gone := writeVersionT(t, s, forgetChange(v1))

	wantIn(t, "review", reviewT(t), waitLine("bin/check", gone), "It forgets the document.\n",
		"--- bin/check@"+v1.ID[:12]+"\n", "+++ /dev/null\n", "-#!/bin/sh\n", "-echo one\n")
}

func TestReviewPrintsAHeadOfAnAcceptedConflictWhole(t *testing.T) {
	_, s := reviewStore(t)
	a, b := acceptedConflict(t, s)
	afterA := writeVersionT(t, s, sqlstore.Change{Parents: []string{a.ID}, Kind: "script", Name: "check", Exec: true, Body: []byte(checkTwo)})
	var runs []sqlstore.Version
	for _, body := range []string{"echo one\n", "echo two\n"} {
		r := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "run", Exec: true, Body: []byte("#!/bin/sh\n# Run when you run.\n" + body)})
		acceptVersionsT(t, s, r)
		runs = append(runs, r)
	}
	afterRun := writeVersionT(t, s, sqlstore.Change{Parents: []string{runs[0].ID}, Kind: "script", Name: "run", Exec: true, Body: []byte("#!/bin/sh\n# Run when you run.\necho three\n")})

	out := reviewT(t)

	for _, tt := range []struct {
		head     sqlstore.Version
		p        string
		accepted []sqlstore.Version
	}{{afterA, "bin/check", []sqlstore.Version{a, b}}, {afterRun, "bin/run", runs}} {
		block := out[strings.Index(out, waitLine(tt.p, tt.head)):]
		block = block[:strings.Index(block, "\n\n")+1]
		wantIn(t, "the block of "+tt.p, block, "--- /dev/null\n", "+#!/bin/sh\n")
		for _, v := range tt.accepted {
			wantIn(t, "the line of the conflict of "+tt.p, block, v.ID)
		}
		if strings.Contains(block, "--- "+tt.p+"@") {
			t.Errorf("review prints %s against an accepted version in conflict:\n%s", tt.p, block)
		}
	}
}

func TestReviewPrintsTheUndeliveredLine(t *testing.T) {
	newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	old := time.Now().Add(-2 * time.Hour)
	ageVersions(t, dir, old)

	want := fmt.Sprintf("1 version is undelivered since %s: see sync.log in %s.\n", old.Local().Format(undeliveredTime), dir)
	if out := reviewT(t); out != want {
		t.Errorf("review prints\n%s\nwant\n%s", out, want)
	}
}

func TestReviewWithNothingToReview(t *testing.T) {
	_, s := reviewStore(t)
	if out := reviewT(t); out != nothingWaits {
		t.Errorf("review of an empty store prints\n%s\nwant\n%s", out, nothingWaits)
	}
	writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(memoryText("fact", "Read when you need the fact.", "A fact."))})
	if out := reviewT(t); out != nothingWaits {
		t.Errorf("review of a store with a memory prints\n%s\nwant\n%s", out, nothingWaits)
	}
}

func TestAcceptShowsTheVersion(t *testing.T) {
	home, s := reviewStore(t)
	v := writeCheck(t, s)

	out := acceptT(t, v.ID[:12])

	if want := "Accepted bin/check@" + v.ID[:12] + ".\n"; out != want {
		t.Errorf("accept prints\n%s\nwant\n%s", out, want)
	}
	if got := showT(t, "bin/check"); got != checkOne {
		t.Errorf("show after the accept prints\n%s\nwant\n%s", got, checkOne)
	}
	wantIn(t, "orient", indexPart(t, mustOrient(t, home)), "- bin/check: Run when you check.")
}

func TestAcceptTakesSeveralVersions(t *testing.T) {
	_, s := reviewStore(t)
	v := writeCheck(t, s)
	skill := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "check/SKILL.md", Body: []byte("---\nname: check\ndescription: Read when you check.\n---\n")})

	acceptT(t, v.ID, skill.ID[:8])

	if ids := unaccepted(t, s); len(ids) != 0 {
		t.Errorf("the heads %v wait after the accept of both", ids)
	}
}

func TestAcceptOfAMixedBatchAcceptsNothing(t *testing.T) {
	_, s := reviewStore(t)
	v := writeCheck(t, s)
	fact := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(memoryText("fact", "Read when you need the fact.", "A fact."))})

	out, err := run(t, t.TempDir(), "", "accept", v.ID, fact.ID)

	if err == nil || !strings.Contains(err.Error(), "needs no accept") {
		t.Errorf("accept of a script and a memory returned %v, want a refusal of the memory\n%s", err, out)
	}
	if ids := unaccepted(t, s); len(ids) != 1 || ids[0] != v.ID {
		t.Errorf("the waiting heads are %v, want the script %s", ids, v.ID)
	}
}

func TestAcceptRefusesAnAgent(t *testing.T) {
	dir := storeEnv(t)
	t.Setenv("CLAUDECODE", "1")

	out, err := run(t, t.TempDir(), "", "accept", "123456")

	if !errors.Is(err, guards.ErrNoPerson) {
		t.Errorf("an agent's accept returned %v, want ErrNoPerson\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an agent's accept opened the store, or its check failed: %v", err)
	}
}

func TestAcceptRefusesAnUnknownVersion(t *testing.T) {
	_, s := reviewStore(t)
	v := writeCheck(t, s)

	out, err := run(t, t.TempDir(), "", "accept", v.ID, "abcdef123456")

	if err == nil || !strings.Contains(err.Error(), "no version has an id that starts with abcdef123456") {
		t.Errorf("accept of an unknown version returned %v\n%s", err, out)
	}
	if ids := unaccepted(t, s); len(ids) != 1 {
		t.Errorf("the waiting heads are %v, want the script of the refused batch", ids)
	}
	if out, err := run(t, t.TempDir(), "", "accept", "not-hex"); err == nil {
		t.Errorf("accept of a reference that is no hex returned no error\n%s", out)
	}
	if out, err := run(t, t.TempDir(), "", "accept"); err == nil {
		t.Errorf("accept with no version returned no error\n%s", out)
	}
}

func TestAWriteAfterTheReviewStaysUnaccepted(t *testing.T) {
	home, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)
	wantIn(t, "review", reviewT(t), waitLine("bin/check", v2))
	const thrice = "#!/bin/sh\n# Run when you check thrice.\necho three\n"
	if out, err := run(t, home, thrice, "revise", "bin/check", "--reason", "Three."); err != nil {
		t.Fatalf("revise: %v\n%s", err, out)
	}

	acceptT(t, v2.ID[:12])

	ids := unaccepted(t, s)
	if len(ids) != 1 || ids[0] == v2.ID {
		t.Fatalf("the waiting heads are %v, want the version of the revise", ids)
	}
	v3 := sqlstore.Version{ID: ids[0]}
	if got, want := showT(t, "bin/check"), checkTwo+notAcceptedLine("bin/check", v3)+thrice; got != want {
		t.Errorf("show prints\n%s\nwant\n%s", got, want)
	}
}

// acceptedConflict writes the script check with two accepted versions that have no order between them.
func acceptedConflict(t *testing.T, s *sqlstore.Store) (a, b sqlstore.Version) {
	t.Helper()
	v1 := writeCheck(t, s)
	a = writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\n# Run when you check.\necho a\n")})
	b = writeVersionT(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\n# Run when you check.\necho b\n")})
	acceptVersionsT(t, s, a, b)
	return a, b
}

// acceptedConflicts returns the conflicts of accepted versions of s.
func acceptedConflicts(t *testing.T, s *sqlstore.Store) []sqlstore.Conflict {
	t.Helper()
	cs, err := s.AcceptedConflicts()
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func TestAcceptEndsAConflictOfAcceptedVersions(t *testing.T) {
	_, s := reviewStore(t)
	a, b := acceptedConflict(t, s)
	if cs := acceptedConflicts(t, s); len(cs) != 1 {
		t.Fatalf("the accepted conflicts are %+v, want one", cs)
	}
	const merged = "#!/bin/sh\n# Run when you check.\necho a b\n"
	m := writeVersionT(t, s, sqlstore.Change{Parents: []string{a.ID, b.ID}, Kind: "script", Name: "check", Exec: true, Body: []byte(merged)})

	acceptT(t, m.ID[:12])

	if cs := acceptedConflicts(t, s); len(cs) != 0 {
		t.Errorf("the accepted conflicts after the accept of the merge are %+v, want none", cs)
	}
	if out := reviewT(t); out != nothingWaits {
		t.Errorf("review prints\n%s\nwant\n%s", out, nothingWaits)
	}
	if got := showT(t, "bin/check"); got != merged {
		t.Errorf("show prints\n%s\nwant\n%s", got, merged)
	}
}

func TestReviseAfterAMergeOfAnAcceptedConflict(t *testing.T) {
	home, s := reviewStore(t)
	a, b := acceptedConflict(t, s)
	m := writeVersionT(t, s, sqlstore.Change{Parents: []string{a.ID, b.ID}, Kind: "script", Name: "check", Exec: true, Body: []byte("#!/bin/sh\n# Run when you check.\necho a b\n")})
	const revised = "#!/bin/sh\n# Run when you check.\necho a and b\n"

	if out, err := run(t, home, revised, "revise", "bin/check", "--reason", "Both."); err != nil {
		t.Fatalf("revise of the one head of an accepted conflict: %v\n%s", err, out)
	}

	h, err := s.Head("", "script", "check")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Parents) != 1 || h.Parents[0] != m.ID {
		t.Fatalf("the revise wrote %+v, want a version after the merge %s", h, m.ID)
	}
	if cs := acceptedConflicts(t, s); len(cs) != 1 {
		t.Errorf("the accepted conflicts before the accept are %+v, want one", cs)
	}
	acceptT(t, h.ID[:12])
	if cs := acceptedConflicts(t, s); len(cs) != 0 {
		t.Errorf("the accepted conflicts after the accept are %+v, want none", cs)
	}
	if got := showT(t, "bin/check"); got != revised {
		t.Errorf("show prints\n%s\nwant\n%s", got, revised)
	}
}

// refusedStore connects a new store to a bucket folder that holds a malformed object, and returns the folder of
// the store, the bucket and the key of the object.
func refusedStore(t *testing.T) (string, *bucket.Folder, string) {
	t.Helper()
	newHome(t)
	dir := storeEnv(t)
	k := syncKey(1, 0x21)
	folder, b := syncFolder(t, k)
	connectT(t, dir, folder)
	return dir, b, putMalformed(t, b, k, "not-a-hash")
}

// refusedLine is the line of review for the refused object key of the class rows.
func refusedLine(key string) string {
	return "- " + key + ", with the class rows\n"
}

func TestReviewListsARefusedObject(t *testing.T) {
	dir, _, bad := refusedStore(t)
	syncT(t, dir)

	if got, want := reviewT(t), "The last sync refused 1 object:\n"+refusedLine(bad); got != want {
		t.Errorf("review prints\n%s\nwant\n%s", got, want)
	}
}

func TestASyncThatRefusesNothingClearsTheList(t *testing.T) {
	dir, b, bad := refusedStore(t)
	syncT(t, dir)
	wantIn(t, "review", reviewT(t), refusedLine(bad))
	if err := b.Delete(t.Context(), bad); err != nil {
		t.Fatal(err)
	}

	syncT(t, dir)

	if out := reviewT(t); out != nothingWaits {
		t.Errorf("review after a sync that refused nothing prints\n%s\nwant\n%s", out, nothingWaits)
	}
}

func TestAFetchThatDidNotEndKeepsTheList(t *testing.T) {
	dir, b, bad := refusedStore(t)
	syncT(t, dir)
	withBucket(t, &hookedBucket{Bucket: b, list: func(string) error { return errors.New("the bucket is down") }})

	if out, err := runSyncT(t, dir); err == nil {
		t.Fatalf("a sync whose fetch failed returned no error\n%s", out)
	}

	wantIn(t, "review", reviewT(t), refusedLine(bad))
}

func TestReviewListsAnObjectThatACompactionRefused(t *testing.T) {
	newHome(t)
	dir := storeEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	deliverMany(t, b, 1)
	syncT(t, dir)
	live := listKeys(t, b, "live/")
	if len(live) != 1 {
		t.Fatalf("the bucket holds the live objects %v, want one", live)
	}
	// The fetch read the object, so only the compaction reads its new bytes.
	if err := b.Put(t.Context(), live[0], []byte("not an object")); err != nil {
		t.Fatal(err)
	}
	deliverMany(t, b, 64)

	syncT(t, dir)

	if lines := syncLogLines(t, dir); !strings.Contains(lines[len(lines)-1], "; refused "+live[0]) {
		t.Fatalf("the compaction refused nothing: sync.log holds %q", lines)
	}
	wantIn(t, "review", reviewT(t), "The last sync refused 1 object:\n", "- "+live[0]+", with the class ")
}

// machine is a store of a test with two or more machines: the folder of its store and its home.
type machine struct{ dir, home string }

// use makes the commands that follow run on m: its store and its home, with ~/.local/bin.
func (m machine) use(t *testing.T) {
	t.Helper()
	t.Setenv("MEMCORE_HOME", m.dir)
	t.Setenv("HOME", m.home)
}

// sync runs one sync of m.
func (m machine) sync(t *testing.T) {
	t.Helper()
	m.use(t)
	syncT(t, m.dir)
}

// open opens the store of m for the test to read and write.
func (m machine) open(t *testing.T) *sqlstore.Store {
	t.Helper()
	return openStoreT(t, m.dir)
}

// twoMachines returns two machines whose stores share one bucket folder, the path of the folder and the bucket.
func twoMachines(t *testing.T) (machine, machine, string, *bucket.Folder) {
	t.Helper()
	storeEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	var ms []machine
	for _, name := range []string{"a", "b"} {
		m := machine{dir: filepath.Join(t.TempDir(), name), home: t.TempDir()}
		connectT(t, m.dir, folder)
		ms = append(ms, m)
	}
	return ms[0], ms[1], folder, b
}

func TestAnUnacceptedVersionReachesTheOtherMachine(t *testing.T) {
	a, b, _, _ := twoMachines(t)
	v := writeCheck(t, a.open(t))

	a.sync(t)
	b.sync(t)

	if ids := unaccepted(t, b.open(t)); len(ids) != 1 || ids[0] != v.ID {
		t.Errorf("the second machine waits for %v, want the version %s", ids, v.ID)
	}
	b.use(t)
	wantIn(t, "review on the second machine", reviewT(t), waitLine("bin/check", v))
}

func TestAnAcceptReachesTheOtherMachine(t *testing.T) {
	a, b, _, _ := twoMachines(t)
	v := writeCheck(t, a.open(t))
	a.sync(t)
	b.sync(t)
	b.use(t)
	acceptT(t, v.ID[:12])

	b.sync(t)
	a.sync(t)

	if got, err := a.open(t).Shown("", "script", "check"); err != nil || got.ID != v.ID {
		t.Errorf("the first machine shows %s, %v; want the version %s", got.ID, err, v.ID)
	}
	wantFile(t, a.dir, "bin/check", checkOne, 0o755)
	wantLink(t, a.home, a.dir, "check", "bin/check")
}

func TestAFetchedScriptHasNoLinkBeforeItsAccept(t *testing.T) {
	a, b, _, _ := twoMachines(t)
	writeCheck(t, a.open(t))
	a.sync(t)

	b.sync(t)

	for _, m := range []machine{a, b} {
		wantNoFile(t, m.dir, "bin/check")
		wantNoLink(t, m.home, "check")
	}
}

// acceptRow returns the machine and the time of the accept row of the version id in the store of m.
func acceptRow(t *testing.T, m machine, id string) (string, int64) {
	t.Helper()
	var machine string
	var at int64
	if err := purgeDB(t, m.dir).QueryRow(`SELECT machine, time FROM accept WHERE version = ?`, id).Scan(&machine, &at); err != nil {
		t.Fatalf("read the accept of %s in %s: %v", id, m.dir, err)
	}
	return machine, at
}

func TestTwoMachinesAcceptOneVersion(t *testing.T) {
	a, b, _, _ := twoMachines(t)
	v := writeCheck(t, a.open(t))
	a.sync(t)
	b.sync(t)
	acceptVersionsT(t, a.open(t), v)
	acceptVersionsT(t, b.open(t), v)
	am, at := acceptRow(t, a, v.ID)
	bm, bt := acceptRow(t, b, v.ID)
	if am == bm {
		t.Fatalf("both machines accepted as %s", am)
	}

	a.sync(t)
	b.sync(t)
	a.sync(t)

	wantMachine, wantTime := am, at
	if bt < at || bt == at && bm < am {
		wantMachine, wantTime = bm, bt
	}
	for _, m := range []machine{a, b} {
		if gm, gt := acceptRow(t, m, v.ID); gm != wantMachine || gt != wantTime {
			t.Errorf("the store %s holds the accept of %s at %d, want the smaller one of %s at %d", m.dir, gm, gt, wantMachine, wantTime)
		}
		wantFile(t, m.dir, "bin/check", checkOne, 0o755)
	}
}

func TestAnAcceptReachesAMachineThatJoinsAfterACompaction(t *testing.T) {
	a, _, folder, bk := twoMachines(t)
	s := a.open(t)
	v := writeCheck(t, s)
	acceptVersionsT(t, s, v)
	a.sync(t)
	// More than 64 live objects: the next sync compacts them.
	deliverMany(t, bk, 65)
	a.sync(t)
	if live, archive := listKeys(t, bk, "live/"), listKeys(t, bk, "archive/"); len(live) != 0 || len(archive) == 0 {
		t.Fatalf("after the compaction, live/ holds %d objects and archive/ %d, want none and some", len(live), len(archive))
	}
	c := machine{dir: filepath.Join(t.TempDir(), "c"), home: t.TempDir()}
	c.use(t)

	joinT(t, c.dir, syncRoot.Text()+"\n", folder)

	if got, err := c.open(t).Shown("", "script", "check"); err != nil || got.ID != v.ID {
		t.Errorf("the joined machine shows %s, %v; want the version %s", got.ID, err, v.ID)
	}
	wantFile(t, c.dir, "bin/check", checkOne, 0o755)
	wantLink(t, c.home, c.dir, "check", "bin/check")
}

// TestReviewPrintsExactly checks the whole print of review, byte for byte: the order of the blocks, the blank lines
// between them, the notes of a block, a block with no changed lines, and the changed lines.
func TestReviewPrintsExactly(t *testing.T) {
	t.Run("move and flag", func(t *testing.T) {
		_, s := reviewStore(t)
		v := writeCheck(t, s)
		acceptVersionsT(t, s, v)
		next := writeVersionT(t, s, sqlstore.Change{Parents: []string{v.ID}, Kind: "script", Name: "run", Body: []byte(checkOne)})
		want := "bin/run has a version that is not accepted: " + versionLabel(next) + "\nIt moves the document from bin/check.\nIt clears the executable flag.\n"
		if got := reviewT(t); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)
	other := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "other", Exec: true, Body: []byte("#!/bin/sh\necho other")})
	gone := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "gone", Exec: true, Body: []byte("#!/bin/sh\necho gone\n")})
	if err := s.Purge(gone.Body, 1); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"One fact.", "Another fact."} {
		writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(memoryText("fact", "Read when you need the fact.", body))})
	}
	conflict, err := s.Conflicts()
	if err != nil || len(conflict) != 1 {
		t.Fatalf("the store has the conflicts %v, %v; want one", conflict, err)
	}

	want := "bin/check has a version that is not accepted: " + versionLabel(v2) + "\n" +
		"--- bin/check@" + v1.ID[:12] + "\n" +
		"+++ bin/check@" + v2.ID[:12] + "\n" +
		"@@ -1,3 +1,3 @@\n" +
		" #!/bin/sh\n" +
		"-# Run when you check.\n" +
		"-echo one\n" +
		"+# Run when you check twice.\n" +
		"+echo two\n" +
		"\n" +
		"bin/gone has a version that is not accepted: " + versionLabel(gone) + "\n" +
		"Its document has no accepted version.\n" +
		"Its body is purged.\n" +
		"\n" +
		"bin/other has a version that is not accepted: " + versionLabel(other) + "\n" +
		"Its document has no accepted version.\n" +
		"It sets the executable flag.\n" +
		"--- /dev/null\n" +
		"+++ bin/other@" + other.ID[:12] + "\n" +
		"@@ -0,0 +1,2 @@\n" +
		"+#!/bin/sh\n" +
		"+echo other\n" +
		"\\ No newline at end of file\n" +
		"\n" +
		"The store has 1 conflicts:\n" +
		"- " + (&sqlstore.ConflictError{Conflict: conflict[0]}).Error() + ".\n"
	if got := reviewT(t); got != want {
		t.Errorf("review prints\n%s\nwant\n%s", got, want)
	}
}

// TestReviewPartsMatchTheText checks the fields of each item of reviewParts, and that the print of review joins the
// text of the parts.
func TestReviewPartsMatchTheText(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	v2 := nextCheck(t, s, v1)
	other := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "other", Exec: true, Body: []byte("#!/bin/sh\necho other\n")})
	dir, err := storeDir()
	if err != nil {
		t.Fatal(err)
	}

	items, notices, err := reviewParts(s, dir)
	if err != nil {
		t.Fatal(err)
	}

	want := []reviewItem{
		{path: "bin/check", version: v2.ID[:12], versionID: v2.ID, previousPath: "bin/check", header: "bin/check has a version that is not accepted: " + versionLabel(v2),
			oldName: "bin/check@" + v1.ID[:12], newName: "bin/check@" + v2.ID[:12], old: checkOne, new: checkTwo, lines: true},
		{path: "bin/other", version: other.ID[:12], versionID: other.ID, header: "bin/other has a version that is not accepted: " + versionLabel(other),
			notes:   []string{"Its document has no accepted version.", "It sets the executable flag."},
			oldName: "/dev/null", newName: "bin/other@" + other.ID[:12], new: "#!/bin/sh\necho other\n", lines: true},
	}
	if fmt.Sprintf("%#v", items) != fmt.Sprintf("%#v", want) {
		t.Errorf("reviewParts gives the items\n%#v\nwant\n%#v", items, want)
	}
	if len(notices) != 0 {
		t.Errorf("reviewParts gives the notices %q, want none", notices)
	}
	text, err := reviewText(s, dir)
	if err != nil {
		t.Fatal(err)
	}
	if joined := items[0].text() + "\n" + items[1].text(); text != joined {
		t.Errorf("review prints\n%s\nbut its parts join to\n%s", text, joined)
	}
}

// moveCheck writes a version after v that moves the script check to bin/run.
func moveCheck(t *testing.T, s *sqlstore.Store, v sqlstore.Version) sqlstore.Version {
	t.Helper()
	return writeVersionT(t, s, sqlstore.Change{Parents: []string{v.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})
}

// writeOtherCheck writes the first version of a second document at bin/check.
func writeOtherCheck(t *testing.T, s *sqlstore.Store) sqlstore.Version {
	t.Helper()
	return writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "check", Exec: true, Body: []byte(checkTwo)})
}

// idsOf returns the ids of vs, in their order.
func idsOf(vs ...sqlstore.Version) []string {
	var ids []string
	for _, v := range vs {
		ids = append(ids, v.ID)
	}
	return ids
}

// byDoc returns vs ordered by their document ids.
func byDoc(vs ...sqlstore.Version) []sqlstore.Version {
	return slices.SortedFunc(slices.Values(vs), func(a, b sqlstore.Version) int { return strings.Compare(a.Doc, b.Doc) })
}

func TestWaitingAt(t *testing.T) {
	type want struct {
		docs     []string
		accepted []string // the ids of the accepted versions, in the order of the print
		conflict sqlstore.ConflictType
		held     []string // the ids of the held heads, in the order of the print
	}
	tests := []struct {
		name  string
		path  string
		setup func(t *testing.T, s *sqlstore.Store) want
	}{
		{"a missing path", "bin/none", func(t *testing.T, s *sqlstore.Store) want {
			acceptVersionsT(t, s, writeCheck(t, s))
			return want{}
		}},
		{"two live documents", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a, b := writeCheck(t, s), writeOtherCheck(t, s)
			acceptVersionsT(t, s, a, b)
			return want{docs: []string{a.Doc, b.Doc}, accepted: idsOf(byDoc(a, b)...), conflict: sqlstore.ConflictOfAcceptedPaths}
		}},
		{"a live replacement", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			acceptVersionsT(t, s, writeVersionT(t, s, forgetChange(a)))
			b := writeOtherCheck(t, s)
			return want{docs: []string{a.Doc, b.Doc}, held: idsOf(b)}
		}},
		{"a forgotten document", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			gone := writeVersionT(t, s, forgetChange(a))
			acceptVersionsT(t, s, gone)
			return want{docs: []string{a.Doc}, accepted: idsOf(gone)}
		}},
		{"the old end of a held move", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			moved := moveCheck(t, s, a)
			return want{docs: []string{a.Doc}, accepted: idsOf(a), held: idsOf(moved)}
		}},
		{"the new end of a held move", "bin/run", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			moved := moveCheck(t, s, a)
			return want{docs: []string{a.Doc}, accepted: idsOf(a), held: idsOf(moved)}
		}},
		{"a first write", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			return want{docs: []string{a.Doc}, held: idsOf(a)}
		}},
		{"a held revise", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			b := nextCheck(t, s, a)
			return want{docs: []string{a.Doc}, accepted: idsOf(a), held: idsOf(b)}
		}},
		{"two held heads", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			b := nextCheck(t, s, a)
			c := writeVersionT(t, s, nextChange(a, "#!/bin/sh\n# Run when you check.\necho three\n"))
			return want{docs: []string{a.Doc}, accepted: idsOf(a), held: idsOf(c, b)}
		}},
		{"two held first writes", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a, b := writeCheck(t, s), writeOtherCheck(t, s)
			return want{docs: []string{a.Doc, b.Doc}, held: idsOf(byDoc(a, b)...)}
		}},
		{"conflicting accepts", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a, b := acceptedConflict(t, s)
			return want{docs: []string{a.Doc}, accepted: idsOf(b, a), conflict: sqlstore.ConflictOfAcceptedVersions}
		}},
		{"a held forget with a replacement", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			gone := writeVersionT(t, s, forgetChange(a))
			b := writeOtherCheck(t, s)
			acceptVersionsT(t, s, b)
			return want{docs: []string{a.Doc, b.Doc}, accepted: idsOf(byDoc(a, b)...), conflict: sqlstore.ConflictOfAcceptedPaths, held: idsOf(gone)}
		}},
		{"an accepted forget with a replacement", "bin/check", func(t *testing.T, s *sqlstore.Store) want {
			a := writeCheck(t, s)
			acceptVersionsT(t, s, a)
			gone := writeVersionT(t, s, forgetChange(a))
			b := writeOtherCheck(t, s)
			acceptVersionsT(t, s, b, gone)
			return want{docs: []string{a.Doc, b.Doc}, accepted: idsOf(b)}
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
			got, err := waitingAt(s, level, kind, name)
			if err != nil {
				t.Fatal(err)
			}
			if want := sortedIDs(w.docs...); !slices.Equal(got.docs, want) {
				t.Errorf("the documents are %v, want %v", got.docs, want)
			}
			if ids := idsOf(got.accepted...); !slices.Equal(ids, w.accepted) {
				t.Errorf("the accepted versions are %v, want %v", ids, w.accepted)
			}
			var conflict sqlstore.ConflictType
			if got.conflict != nil {
				conflict = got.conflict.Type
			}
			if conflict != w.conflict {
				t.Errorf("the conflict is %q, want %q", conflict, w.conflict)
			}
			if ids := idsOf(got.held...); !slices.Equal(ids, w.held) {
				t.Errorf("the held heads are %v, want %v", ids, w.held)
			}
			for _, doc := range got.docs {
				heads, err := docHeads(s, doc)
				if err != nil {
					t.Fatal(err)
				}
				if ids := idsOf(got.heads[doc]...); !slices.Equal(ids, idsOf(heads...)) {
					t.Errorf("the heads of %s are %v, want %v", doc, ids, idsOf(heads...))
				}
			}
		})
	}
}
