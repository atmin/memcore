package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// reviewStore turns the SQLite store on in a new home, and returns the home and the open store.
func reviewStore(t *testing.T) (string, *sqlstore.Store) {
	t.Helper()
	home := newHome(t)
	return home, openSQL(t, sqlEnv(t))
}

// acceptSQL accepts the versions vs, and fails the test on an error.
func acceptSQL(t *testing.T, s *sqlstore.Store, vs ...sqlstore.Version) {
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
	return writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "check", Exec: true, Body: []byte(checkOne)})
}

// nextCheck writes the second version of the script check after v.
func nextCheck(t *testing.T, s *sqlstore.Store, v sqlstore.Version) sqlstore.Version {
	t.Helper()
	c := nextSQL(v, checkTwo)
	c.Exec = true
	return writeSQL(t, s, c)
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
	acceptSQL(t, s, v)
	if out := indexPart(t, mustOrient(t, home)); !strings.Contains(out, "- bin/check: Run when you check.") {
		t.Errorf("orient does not list the accepted script:\n%s", out)
	}
}

func TestOrientShowsTheAcceptedVersionOfASkill(t *testing.T) {
	home, s := reviewStore(t)
	v := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "check/SKILL.md", Body: []byte("---\nname: check\ndescription: Read when you check.\n---\n")})
	acceptSQL(t, s, v)
	writeSQL(t, s, nextSQL(v, "---\nname: check\ndescription: Read when you check twice.\n---\n"))

	out := indexPart(t, mustOrient(t, home))

	if !strings.Contains(out, "- skills/check/SKILL.md: Read when you check.\n") || strings.Contains(out, "twice") {
		t.Errorf("orient does not show the accepted version of the skill:\n%s", out)
	}
}

func TestOrientReadsTheAcceptedVoice(t *testing.T) {
	home, s := reviewStore(t)
	const voice = "---\nname: voice\ndescription: Read before you write.\n---\n\n# Voice\n\n## Always\n\n%s\n\n## Talking\n\nTalk plainly.\n"
	v := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "voice/SKILL.md", Body: []byte(strings.Replace(voice, "%s", "The accepted rule.", 1))})
	if out := mustOrient(t, home); !strings.Contains(out, "The store holds no voice skill") {
		t.Errorf("orient reads an unaccepted voice:\n%s", out)
	}
	acceptSQL(t, s, v)
	writeSQL(t, s, nextSQL(v, strings.Replace(voice, "%s", "The unaccepted rule.", 1)))

	out := mustOrient(t, home)

	if !strings.Contains(out, "The accepted rule.") || strings.Contains(out, "The unaccepted rule.") {
		t.Errorf("orient does not read the accepted voice:\n%s", out)
	}
}

func TestOrientListsAnImportedScript(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	importT(t, writeTree(t, []sqlFile{{"bin/check", "", "script", "check", true, checkOne}}))

	if out := indexPart(t, mustOrient(t, home)); !strings.Contains(out, "- bin/check: Run when you check.") {
		t.Errorf("orient does not list the imported script:\n%s", out)
	}
}

func TestShowPrintsTheAcceptedVersionAndTheHead(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptSQL(t, s, v1)
	v2 := nextCheck(t, s, v1)

	if got, want := showT(t, "bin/check"), checkOne+notAcceptedLine("bin/check", v2)+checkTwo; got != want {
		t.Errorf("show prints\n%s\nwant\n%s", got, want)
	}
	acceptSQL(t, s, v2)
	if got := showT(t, "bin/check"); got != checkTwo {
		t.Errorf("show after the accept prints\n%s\nwant\n%s", got, checkTwo)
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
	acceptSQL(t, s, v1)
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
	acceptSQL(t, s, v1)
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
	acceptSQL(t, s, v)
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

	acceptSQL(t, s, us[0])
	if out := indexPart(t, mustOrient(t, home)); strings.Contains(out, "bin/check") {
		t.Errorf("orient lists the script after the accept of its forget:\n%s", out)
	}
}

func TestAWaitingForgetKeepsTheLevelInTheIndex(t *testing.T) {
	_, s := reviewStore(t)
	script := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev/x", Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})
	lib := writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev/y", Kind: "script", Name: "lib.sh", Body: []byte("f() { :; }\n")})
	acceptSQL(t, s, script, lib)
	goneScript := writeSQL(t, s, forgetSQL(script))
	goneLib := writeSQL(t, s, forgetSQL(lib))

	out := showT(t, "dev/README.md")
	for _, child := range []string{"x/", "y/"} {
		if !strings.Contains(out, child) {
			t.Errorf("the index of dev does not list the level %s, whose forget waits:\n%s", child, out)
		}
	}
	if got, want := showT(t, "dev/y/README.md"), store.Render(store.Index{Level: "dev/y"}); got != want {
		t.Errorf("show of the index of a level with only a helper whose forget waits prints\n%s\nwant\n%s", got, want)
	}

	acceptSQL(t, s, goneScript, goneLib)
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
	writeSQL(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte(body)})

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
	acceptSQL(t, s, v1)
	v2 := nextCheck(t, s, v1)

	label := "doc:" + v1.Doc
	if got, want := showT(t, label), checkOne+notAcceptedLine(label, v2)+checkTwo; got != want {
		t.Errorf("show %s prints\n%s\nwant\n%s", label, got, want)
	}
}

func TestShowOfAWaitingMoveShowsTheAcceptedVersion(t *testing.T) {
	_, s := reviewStore(t)
	v1 := writeCheck(t, s)
	acceptSQL(t, s, v1)
	moved := writeSQL(t, s, sqlstore.Change{Parents: []string{v1.ID}, Kind: "script", Name: "run", Exec: true, Body: []byte(checkOne)})

	if got, want := showT(t, "bin/run"), checkOne+notAcceptedLine("bin/run", moved)+checkOne; got != want {
		t.Errorf("show of the destination of a waiting move prints\n%s\nwant\n%s", got, want)
	}
}

func TestShowOfAWaitingHeadWithAnUnavailableBody(t *testing.T) {
	t.Run("purged", func(t *testing.T) {
		_, s := reviewStore(t)
		v1 := writeCheck(t, s)
		acceptSQL(t, s, v1)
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
		acceptSQL(t, s, v1)
		want := checkOne + notAcceptedLine("bin/check", v2) + "The body of the version " + v2.ID + " has not arrived.\n"
		if got := showT(t, "bin/check"); got != want {
			t.Errorf("show prints\n%s\nwant\n%s", got, want)
		}
	})
}
