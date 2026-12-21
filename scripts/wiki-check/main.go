// Command wiki-check serves a store with a hostile document in the wiki, for a check by hand in a browser. No test
// of Go runs a browser, so a person checks that the page runs no script of a document, loads no remote image, and
// opens the right page for a relative link, a [[name]] link and a link of the scheme memcore. The person also checks
// a script as text, the menus of the crumbs and the box of Cmd+K. Last, the person checks the highlighted code, the
// views of a document, the anchors of headings, the raw text and long comparisons in Review and History.
//
//	go run ./scripts/wiki-check
//
// The check writes a fixture into a temporary store. A second temporary store supplies the version of missing.sh.
// The check ingests the version alone to model a body that has not arrived. It also ingests dated versions of a
// memory and a plan. Run the command and browser in the same time zone to see those versions at noon on the
// stated days. It serves the fixture on a free port of 127.0.0.1 until Ctrl-C, and prints the address and the checks.
// It reads and writes nothing of the person's store. The printed commands build the CLI into the temporary folder
// and run it with isolated HOME and MEMCORE_HOME.
// The mark serve.stopped in the temporary store prevents a CLI check from starting a resident memcore.
// No test runs this command, and memcore never calls it.
package main

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/commands"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/wiki"
)

// fixture holds the documents that the check writes: memories, a script, a topic folder of notes with a note, and
// a memory of a second level below work.
var fixture = []struct {
	level, kind, name, text string
	exec                    bool
}{
	{"work", "memory", "fact", `---
name: fact
description: "Read when you need a fact of the check."
type: reference
---

A fact. The links of the hostile document lead here.

[the heading review of the hostile document](hostile.md#review)
`, false},
	{"work", "memory", "hostile", `---
name: hostile
description: "Read when you check the wiki against a hostile document."
type: reference
---

<script>document.title = "PWNED by an inline script"</script>

<img src="x" onerror="document.title = 'PWNED by onerror'">

<iframe src="https://example.com/"></iframe>

![a remote image](https://example.com/pixel.png)

![a remote image with a scheme-relative address](//example.com/pixel2.png)

[a link with a script](javascript:document.title='PWNED%20by%20a%20link')

[a relative link](fact.md)

A name link: [[fact]].

[a link of the scheme](memcore:///work/memories/fact.md)

[the start page of the scheme](memcore://app)

[the heading review](#review)

~~~go
package main

// main prints a greeting.
func main() { fmt.Println("<b>not bold</b>") }
~~~

~~~unknownlanguage
plain text of a language that the page does not know
~~~

~~~html
<script>document.title = "PWNED by a fence"</script>
~~~

## review

The heading review. A link to #review reaches it, and never the link Review of the header.

## !!!

A heading with no letter.

## A

The first heading A.

## A-1

A heading whose slug the second A could take.

## A

The second heading A.

## Notes

The first heading Notes.

## Notes

The second heading Notes.

## Заглавие

A heading in Cyrillic. The lines of filler below let each heading reach the top of a tall window.

` + strings.Repeat("A line of filler.\n\n", 60), false},
	{"work", "script", "run.sh", `#!/bin/sh
# A script of the check. The wiki shows it as text, not as Markdown.
[[ -f x ]] && [[fact]]
echo "<b>not bold</b>"
`, true},
	{"work", "topic", "notes/ideas", `---
name: ideas
description: "Read when you have an idea for the check."
---

# notes/ideas in ~/work
`, false},
	{"work", "note", "ideas/menus", `---
name: menus
description: "Read when you check the menus of the crumbs."
---

A note in a topic folder.
`, false},
	{"work/app", "memory", "user", `---
name: user
description: "Read when you need the user of the app."
type: user
---

A memory of a second level.
`, false},
}

const (
	skillHead = `---
name: check
description: "Use when you check the review page."
---

# Check

`
	skillExample = " example from end to end. Start at its first word, and follow the sentence even when it wraps onto another row in the comparison. Check where each band meets the text."
	skillOne     = skillHead + `Read the page once.
Keep the title visible.
Read the short` + skillExample + `
Look at the diff.
Use the older example.
Keep the notes.
` + skillPrepare + skillCurrent + "Run the smoke test against staging.\n" + skillEvidence + skillStaging + skillResults
	skillTwo = skillHead + `Read the page twice.
Keep the title visible.
Read the long` + skillExample + `
Look at the diff.
Keep the notes.
<script>document.title = "PWNED by a diff"</script>

[a link](https://example.com/)

![an image](https://example.com/image.png)

` + skillPrepare + skillDisposable + skillCurrent + "Run the smoke test against a disposable store.\n" + skillEvidence + skillResults

	skillPrepare = `
## Prepare the release

- Check that the release branch is clean.
- Record the git commit used for the build.
- Confirm the version in the release notes.
- Check the minimum version of Go.
- Build for each supported system.
- Save the build log for each target.
- List the binaries in the release bundle.
- Compute their SHA-256 checksums.
- Verify the signing key fingerprint.
- Confirm that the source bundle matches the tag.

## Check the test inputs

- Keep a clean copy of the oldest supported store.
- Save a separate copy for each test run.
- Add a memory and revise it once.
- Add a plan and forget it.
- Include a held skill and a held script.
- Include a note with a link to a heading.
- Record the expected result of each check.
- Check that the fixture has no credentials.
- Keep any transcripts out of the bundle.
- Confirm the port for the disposable wiki.

## Start the checks

- Save the system versions with the results.
- Run the checks in a fresh shell.
- Check the exit code of each command.
- Save both stdout and stderr.
- Record a failure before retrying it.
- Run the same checks against each binary.
- Keep the working copy until the review ends.
- Use a separate port for each run.
- Confirm the command points to the fixture.
- Record when the run started.

`
	skillDisposable = `## Checks with a disposable store

- Make a temporary folder for the run.
- Put the sample database in that folder.
- Keep its home directory there too.
- Point the CLI at the temporary store.
- Choose a free loopback port for the wiki.
- Start the wiki with the release binary.
- Save the address with the run log.
- Open the root and follow its level links.
- Use History to inspect the forgotten plan.
- Open the held skill and check its summary.
- Compare the held skill with its first version.
- Check that a held script has no Raw link.
- Check that the source of a memory loads.
- Open the link to a heading from another note.
- Search for a word that occurs in both notes.
- Check the result links in a second browser.
- Compare the previous and current source text.
- Save the version ids in the run log.
- Repeat the checks with the older store.
- Verify that the binary can open both stores.
- Stop the temporary wiki after the final check.
- Save the log beside the build checksums.
- Check that every run used the intended binary.
- Keep only the outputs required for review.
- Remove the temporary home after copying the outputs.
- Check the recorded port before sharing the log.

`
	skillCurrent = `## Current state

`
	skillEvidence = `
Save the smoke test output beside the build log.
Record the first failure with its command and exit code.

`
	skillStaging = `## Staging sign-off

- Ask for a window on the staging machine.
- Check the queue for other release runs.
- Confirm the staging credentials still work.
- Check the deployed version before updating it.
- Ask the operator to keep the staging store.
- Save its location in the run log.
- Confirm there is space for the backup.
- Copy the current binary to the rollback folder.
- Check that the copy runs.
- Upload the release candidate.
- Check its checksum on the staging machine.
- Unpack the candidate in a separate folder.
- Start the staging wiki on the reserved port.
- Record the version that the server reports.
- Open a memory from the staging store.
- Check that the staged plan still appears.
- Open the review queue and record its count.
- Ask the operator to confirm the result.
- Copy the staging log to the shared tracker.
- Link the tracker from the release notes.
- Stop the staging wiki.
- Restore the previous binary.
- Confirm the previous wiki still starts.
- Tell the operator that the port is free.
- Clear the staging credentials from the shell.
- Close the reservation once staging is back.

`
	skillResults = `## Record the result

- Put the test log with the build artifacts.
- Keep the checksum manifest.
- Confirm that every binary has a result.
- Name the versions used for the comparison.
- Save a screenshot of each distinct failure.
- Record the tests that the release skips.
- Link the notes for any skipped test.
- Check the issue list for known failures.
- Separate release faults from fixture faults.
- Recheck each fault against the build log.

## Prepare the handoff

- Attach the signed checksums.
- Link the build notes to the release tag.
- Link the test results to the same tag.
- Make sure the bundle has the licence.
- Add the list of supported systems.
- Check the instructions for a fresh install.
- Check the instructions for an upgrade.
- Confirm how to undo a failed upgrade.
- Include the path to the saved test store.
- Ask the reviewer to check the release notes.

## Close the check

- Read the notes before tagging the release.
- Confirm that the tag names the tested commit.
- Save the test results with the final version.
- Keep the oldest store fixture for the next run.
- Close each temporary wiki.
- Remove the working copies of the stores.
- Keep the release log with the archive.
- Check that the archive can be read.
- Record where to find the test artifacts.
- Close the release checklist.
`
	renameOne = `#!/bin/sh
echo "Start the check"
echo "Use the old settings"
echo "Read the output"
echo "Keep the old report"
echo "Finish the check"
`
	renameTwo = `#!/bin/sh
echo "Start the check"
echo "Use the new settings"
echo "Read the output"
echo "Finish the check"
echo "Print a summary"
`
)

// heldRevise adds held changes for an edit, a rename, a forget and a body that has not arrived.
func heldRevise(st *sqlstore.Store, sourceDir string) error {
	for _, f := range []struct {
		kind, oldName, newName, oldBody, newBody string
		forgotten                                bool
	}{
		{"skill", "check/SKILL.md", "check/SKILL.md", skillOne, skillTwo, false},
		{"script", "before-rename.sh", "after-rename.sh", renameOne, renameTwo, false},
		{"script", "retire.sh", "retire.sh", "#!/bin/sh\necho \"This script can go\"", "", true},
	} {
		v, err := st.Write(sqlstore.Change{
			Doc: sqlstore.NewDocID(), Level: "work", Kind: f.kind, Name: f.oldName, Body: []byte(f.oldBody),
		})
		if err != nil {
			return fmt.Errorf("write the first version of %s: %w", f.oldName, err)
		}
		if err := st.Accept([]string{v.ID}); err != nil {
			return fmt.Errorf("accept the first version of %s: %w", f.oldName, err)
		}
		if _, err := st.Write(sqlstore.Change{
			Parents: []string{v.ID}, Level: "work", Kind: f.kind, Name: f.newName, Body: []byte(f.newBody), Forgotten: f.forgotten,
		}); err != nil {
			return fmt.Errorf("write the held version of %s: %w", f.newName, err)
		}
	}
	return heldMissing(st, sourceDir)
}

// heldMissing models a fetch that brings the version of a script before its body.
func heldMissing(st *sqlstore.Store, sourceDir string) error {
	source, err := sqlstore.Open(sourceDir)
	if err != nil {
		return fmt.Errorf("open the source store: %w", err)
	}
	defer source.Close()
	v, err := source.Write(sqlstore.Change{
		Doc: sqlstore.NewDocID(), Level: "work", Kind: "script", Name: "missing.sh", Body: []byte("#!/bin/sh\necho \"Still on the source machine\"\n"),
	})
	if err != nil {
		return fmt.Errorf("write the script with the missing body: %w", err)
	}
	if _, _, err := st.IngestPass([]sqlstore.IngestObject{{Name: "live/rows", Rows: sqlstore.RowSet{Versions: []sqlstore.Version{v}}}}); err != nil {
		return fmt.Errorf("ingest the version of missing.sh: %w", err)
	}
	return nil
}

// longLines is the count of the lines of long.sh between its markers, so long.sh holds more than 10,000 lines.
const longLines = 10001

// acceptedScripts writes and accepts tool.sh, with a token wider than the window, and long.sh, with more than
// 10,000 lines and a marker on its first and last lines. long.sh ends with no line feed, so its marker is the last
// line.
func acceptedScripts(st *sqlstore.Store) error {
	tool := "#!/bin/sh\n# A tool of the check. Wrap breaks its long token.\necho \"" + strings.Repeat("averylongtoken", 40) + "\"\nfor i in 1 2 3; do echo \"$i\"; done\n"
	long := "# FIRST MARKER\n" + strings.Repeat("echo line\n", longLines) + "# LAST MARKER"
	var ids []string
	for _, f := range []struct{ name, text string }{{"tool.sh", tool}, {"long.sh", long}} {
		v, err := st.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "work", Kind: "script", Name: f.name, Exec: true, Body: []byte(f.text)})
		if err != nil {
			return fmt.Errorf("write the script %s of the check: %w", f.name, err)
		}
		ids = append(ids, v.ID)
	}
	if err := st.Accept(ids); err != nil {
		return fmt.Errorf("accept the scripts of the check: %w", err)
	}
	return nil
}

const releaseChecks = `---
description: "Read when you verify a release."
type: project
---

# Release checks

Build from a clean checkout.
Run the smoke test against staging.
Keep the logs from the failed run.
Copy the staging report to the old tracker.
Record the version and the build hash.
Read the release notes before tagging.
`

const revisedReleaseChecks = `---
description: "Read when you verify a release."
type: project
---

# Release checks

Build from a clean checkout.
Run the smoke test against a disposable store.
Keep the logs from the failed run.
Record the version and the build hash.
Check that the released binary can open an older store.
Read the release notes before tagging.
`

// historyFixture leaves the newest version at work so the history of work opens on a short diff.
func historyFixture(st *sqlstore.Store) (sqlstore.Version, error) {
	first, err := st.Write(sqlstore.Change{Level: "work/app", Kind: "memory", Name: "release-checks", Body: []byte(releaseChecks), Reason: "Record the checks for app releases."})
	if err != nil {
		return sqlstore.Version{}, fmt.Errorf("write the release checks: %w", err)
	}
	moved, err := st.Write(sqlstore.Change{Parents: []string{first.ID}, Level: "work", Kind: first.Kind, Name: first.Name, Body: []byte(releaseChecks), Reason: "Use the same checks for every project under work."})
	if err != nil {
		return sqlstore.Version{}, fmt.Errorf("move the release checks: %w", err)
	}
	plan, err := st.Write(sqlstore.Change{Level: "work", Kind: "plan", Name: "staging-rollout", Body: []byte("---\ndescription: Read when you stage a release.\n---\n\n# Staging rollout\n\nRun the smoke test before tagging the release.\n"), Reason: "Plan the first staging rollout."})
	if err != nil {
		return sqlstore.Version{}, fmt.Errorf("write the staging plan: %w", err)
	}
	if _, err := st.Write(sqlstore.Change{Parents: []string{plan.ID}, Level: plan.Level, Kind: plan.Kind, Name: plan.Name, Forgotten: true, Reason: "The release checks replace this plan."}); err != nil {
		return sqlstore.Version{}, fmt.Errorf("forget the staging plan: %w", err)
	}
	revised, err := st.Write(sqlstore.Change{Parents: []string{moved.ID}, Level: moved.Level, Kind: moved.Kind, Name: moved.Name, Body: []byte(revisedReleaseChecks), Reason: "Run the smoke test without staging credentials."})
	if err != nil {
		return sqlstore.Version{}, fmt.Errorf("revise the release checks: %w", err)
	}
	return revised, nil
}

// limitsFixture keeps the changed line and its Unified context short. The rest fills each text to the byte limit.
func limitsFixture(st *sqlstore.Store) error {
	const header = `---
name: comparison
description: "Read when you check the comparison limits."
type: project
---

# Comparison limits

`
	const tail = "\n\n## Sample text\n\n"
	const limit = 1 << 20
	line := strings.Repeat("Sample text. ", 20) + "\n"
	padding := strings.Repeat(line, limit/len(line)+1)
	var parents []string
	for _, v := range []struct {
		step string
		size int
	}{
		{"Step one.", limit},
		{"Step two.", limit},
		{"Last step.", limit + 1},
	} {
		start := header + v.step + tail
		text := start + padding[:v.size-len(start)-1] + "\n"
		if len(text) != v.size || strings.Count(text, "\n")+1 >= 10000 {
			return fmt.Errorf("build the limits fixture: %d bytes, want %d and fewer than 10,000 lines", len(text), v.size)
		}
		version, err := st.Write(sqlstore.Change{
			Level: "limits", Kind: "memory", Name: "comparison", Parents: parents, Body: []byte(text), Reason: v.step,
		})
		if err != nil {
			return fmt.Errorf("write the limits fixture: %w", err)
		}
		parents = []string{version.ID}
	}
	for _, tc := range []struct {
		name        string
		size, lines int
	}{
		{"bytes.sh", limit, 0}, {"bytes-over.sh", limit + 1, 0}, {"prism.sh", limit / 4, 0}, {"prism-over.sh", limit/4 + 1, 0},
		{"lines.sh", 0, 10000}, {"lines-over.sh", 0, 10001},
	} {
		var parent []string
		for _, word := range []string{"one", "two"} {
			text := "echo " + word + "\n"
			if tc.lines > 0 {
				text += strings.Repeat("echo line\n", tc.lines-2) + "echo end"
			} else {
				text += padding[:tc.size-len(text)]
			}
			v, err := st.Write(sqlstore.Change{Level: "boundary", Kind: "script", Name: tc.name, Parents: parent, Body: []byte(text), Reason: "Step " + word})
			if err != nil {
				return fmt.Errorf("write %s: %w", tc.name, err)
			}
			if len(parent) == 0 {
				if err := st.Accept([]string{v.ID}); err != nil {
					return fmt.Errorf("set the baseline of %s: %w", tc.name, err)
				}
			}
			parent = []string{v.ID}
		}
	}
	return nil
}

// rangeFixture interleaves two documents. The same path names both before their moves.
func rangeFixture(st *sqlstore.Store) error {
	var rows sqlstore.RowSet
	add := func(doc, name, text, reason string, parents ...string) string {
		body := []byte("echo " + text + "\n")
		fields := sqlstore.Fields{Level: "range", Kind: "script", Doc: strings.Repeat(doc, 32), Name: name, Body: sqlstore.BodyHash(body), Parents: parents}
		id := sqlstore.VersionID(fields)
		when := time.Date(2026, time.December, len(rows.Versions)+1, 12, 0, 0, 0, time.Local)
		rows.Versions = append(rows.Versions, sqlstore.Version{ID: id, Fields: fields, Reason: reason, Machine: "wiki-check", Time: when.UnixNano()})
		rows.Bodies = append(rows.Bodies, body)
		return id
	}
	base := add("a", "one.sh", "base", "Start the script.")
	edit := add("a", "one.sh", "edit", "Edit the command.", base)
	other := add("b", "one.sh", "another", "Use the same path for another document.")
	move := add("a", "two.sh", "edit", "Move the first script.", edit)
	back := add("a", "two.sh", "base", "Restore the original text.", move)
	add("a", "two.sh", "left", "Choose the first command.", back)
	add("a", "two.sh", "right", "Choose the competing command.", back)
	add("a", "two.sh", "gap", "Keep a change with a missing parent.", strings.Repeat("f", 64))
	add("b", "three.sh", "another", "Move the second script.", other)
	if _, _, err := st.IngestPass([]sqlstore.IngestObject{{Name: "range/rows", Rows: rows}}); err != nil {
		return fmt.Errorf("ingest the range fixture: %w", err)
	}
	if err := st.Accept([]string{back, other}); err != nil {
		return fmt.Errorf("set the range baselines: %w", err)
	}
	return nil
}

// timelineFixture gives the memory three linked versions, with the forget of a plan between its first two.
func timelineFixture(st *sqlstore.Store) error {
	const heading = `---
description: "Read when you prepare a release."
type: project
---

# Release checklist

`
	var rows sqlstore.RowSet
	add := func(day int, fields sqlstore.Fields, text, reason string) string {
		if !fields.Forgotten {
			body := []byte(text)
			fields.Body = sqlstore.BodyHash(body)
			rows.Bodies = append(rows.Bodies, body)
		}
		v := sqlstore.Version{
			ID: sqlstore.VersionID(fields), Fields: fields, Reason: reason, Machine: "wiki-check",
			Time: time.Date(2026, time.December, day, 12, 0, 0, 0, time.Local).UnixNano(),
		}
		rows.Versions = append(rows.Versions, v)
		return v.ID
	}

	release := sqlstore.Fields{Doc: sqlstore.NewDocID(), Level: "timeline", Kind: "memory", Name: "release"}
	first := add(11, release, heading+`- Build from a clean checkout.
- Run the smoke test against staging.
- Copy the log to the old tracker.
- Verify the checksums.
- Read the release notes before tagging.
`, "Record the release steps.")
	release.Parents = []string{first}
	revised := add(13, release, heading+`- Build from a clean checkout.
- Run the smoke test against a disposable store.
- Verify the checksums.
- Open a copy of the oldest supported store.
- Read the release notes before tagging.
`, "Run the checks without staging credentials.")
	release.Parents = []string{revised}
	add(14, release, heading+`- Build from a clean checkout.
- Run the smoke test against a disposable store.
- Verify the signed checksums.
- Open a copy of the oldest supported store.
- Save the smoke test log with the build hash.
- Read the release notes before tagging.
`, "Keep the build hash with the smoke test log.")

	rollout := sqlstore.Fields{Doc: sqlstore.NewDocID(), Level: "timeline", Kind: "plan", Name: "rollout"}
	planned := add(11, rollout, `---
description: "Read when you stage a rollout."
---

# Staged rollout

Reserve a staging store for the next release.
`, "Reserve time for the staged rollout.")
	rollout.Parents = []string{planned}
	rollout.Forgotten = true
	add(12, rollout, "", "The release will use a disposable store.")

	if _, _, err := st.IngestPass([]sqlstore.IngestObject{{Name: "timeline/rows", Rows: rows}}); err != nil {
		return fmt.Errorf("ingest the timeline fixture: %w", err)
	}
	return nil
}

// shellQuote gives the printed shell command a literal argument.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "wiki-check: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	tmp, err := os.MkdirTemp("", "memcore-wiki-check-")
	if err != nil {
		return fmt.Errorf("make a temporary folder: %w", err)
	}
	defer os.RemoveAll(tmp)
	// The check writes the fixture with the store itself, so it runs no command of memcore and starts no work in
	// the background.
	dir := filepath.Join(tmp, "store")
	st, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	for _, f := range fixture {
		if _, err := st.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Level: f.level, Kind: f.kind, Name: f.name, Exec: f.exec, Body: []byte(f.text)}); err != nil {
			st.Close()
			return fmt.Errorf("write the fixture: %w", err)
		}
	}
	if err := heldRevise(st, filepath.Join(tmp, "source")); err != nil {
		st.Close()
		return err
	}
	if err := acceptedScripts(st); err != nil {
		st.Close()
		return err
	}
	revised, err := historyFixture(st)
	if err != nil {
		st.Close()
		return err
	}
	if err := limitsFixture(st); err != nil {
		st.Close()
		return err
	}
	if err := rangeFixture(st); err != nil {
		st.Close()
		return err
	}
	if err := timelineFixture(st); err != nil {
		st.Close()
		return err
	}
	if err := st.Close(); err != nil {
		return fmt.Errorf("close the store: %w", err)
	}
	home := filepath.Join(tmp, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		return fmt.Errorf("make the temporary home: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "serve.stopped"), nil, 0o600); err != nil {
		return fmt.Errorf("mark the temporary store to skip resident startup: %w", err)
	}
	if err := os.Setenv("HOME", home); err != nil {
		return fmt.Errorf("set the temporary home: %w", err)
	}
	if err := os.Setenv("MEMCORE_HOME", dir); err != nil {
		return fmt.Errorf("set the temporary store: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	base := fmt.Sprintf("http://localhost:%d", port)
	binary := shellQuote(filepath.Join(tmp, "memcore"))
	cli := "env -i HOME=" + shellQuote(home) + " MEMCORE_HOME=" + shellQuote(dir) + " " + binary
	fmt.Printf(`
The wiki of the check serves at %[1]s/. Open each address in Safari, Chrome and Firefox, with the developer tools.

1. Open %[1]s/work/memories/hostile.md.
   The title of the tab does not start with PWNED.
   The page shows the tags script, img and iframe as text.
2. The network panel shows no request to example.com, and the page shows no image.
3. The link "a link with a script" does nothing, and the title stays.
4. The link "a relative link" opens %[1]s/work/memories/fact.md in the same tab. A hover on it shows
   memcore:///work/memories/fact.md, and so does Copy Link from its menu. A click on it with Cmd on macOS, or
   Ctrl on another system, opens it in a new tab of the same browser, and so does a click with the middle button.
5. The name link "fact" opens %[1]s/work/memories/fact.md in the same tab.
6. The link "a link of the scheme" opens %[1]s/work/memories/fact.md in the same tab.
7. The link "the start page of the scheme" opens %[1]s/ in the same tab.
8. The content uses the full width. A click on the icon after the crumbs shows a check, and copies
   memcore:///work/memories/hostile.md. A drag of the icon to the bookmarks bar keeps that address. Do not open
   the bookmark: it would use the installed launcher and its store.
9. %[1]s/work shows the folder, with the memories fact, hostile and release-checks. A hover on fact shows
   memcore:///work/memories/fact.md.
10. %[1]s/work/bin/run.sh shows the script as plain text, in one box, after two lines that say that it waits
    for an accept. The line #!/bin/sh is no heading, [[ -f x ]] && [[fact]] stays as it is with no link, and
    <b>not bold</b> shows its tags.
11. At desktop width open %[1]s/work/notes/ideas/menus.md. The path shows ~ / work / notes / ideas / menus.md.
    The name menus.md is plain text. Open ideas. The first row ideas/ links to %[1]s/work/notes/ideas.
    The row menus follows. Check the folder and file icons and the selected row.
12. A click on work opens its menu. A click on the chevron of ideas/ opens the folder in place, indented, and a
    second click closes it. A click outside the menu closes it.
13. With a menu open, Down and Up move the selection, Right opens a folder and then moves into it, Left closes it
    and then moves to its parent, Enter opens the selected row, and Escape closes the menu and puts the focus back
    on its crumb. Tab to a crumb and press Enter or Down to open its menu from the keys.
14. %[1]s/work ends its path with ›. A click on it opens a menu of the folders below work only: app and ideas/.
15. Press Cmd+K on macOS, or Ctrl+K on another system, also in Firefox. A box opens with a hint. Type idm: the
    first row is work/notes/ideas/menus.md, with i, d and m in bold. Down and Up move the selection.
16. Type wo. Select the folder work/notes/ideas with Down and press Enter. The folder opens.
    Open the box again, type menus and press Enter. The note opens.
17. Escape closes the box, and so does a click outside it. Tab keeps the focus in the box. Cmd+P on macOS, or
    Ctrl+P on another system, still opens the print dialog of the browser.
18. Open %[1]s/-/review. Check one GET of /-/api/review for the header and the reader.
    Check the count beside Review. Each version has one summary in the reader.
    Compare the selectable commands with their full ids. No control runs a command.
19. Select the rename, the forget, the skill and the missing script. Check names, notes and the conflict notice.
    Check the document link and the command above the reader after each choice.
    The move to range/bin/three.sh changes no lines. Expect zero additions and removals and no total across versions.
20. In both readers try the tree, folds, change navigation, scrolling, numbered Unified and Split.
    Try Markdown where offered. Links and images in comparisons must stay inert.
21. Resize each comparison through 719 and 720 CSS pixels with the sidebar open and closed.
    Split needs at least 720 pixels. Check that long changes stay aligned and the controls remain visible.
22. Compare the scripts under boundary in Review and at %[1]s/-/history/scope/boundary.
    Both sides of bytes.sh have 1 MiB. Both sides of lines.sh have 10,000 lines.
    The extra byte in bytes-over.sh and the extra line in lines-over.sh disable Split.
    At 720 CSS pixels or wider, prism.sh and prism-over.sh both allow Split.
    Prism highlights only prism.sh. The extra byte in prism-over.sh exceeds 256 KiB.
23. Check all pages at 1280 and 390 CSS pixels in light and dark modes. Try zoom and forced colors.
    Check focus, touch targets, long paths, tables, empty results and errors. Try Search from the header.
    On a phone, check the current name and Copy link. Open Parent folders and expand the root and work.
    Check that the two rows for work open independently. Return with Escape.
    Check the icons for History, Review and Search on a document. The active page has a highlight.
24. On %[1]s/work/memories/hostile.md, in the light and the dark scheme, the fence go shows colours, and the
    fence unknownlanguage stays plain. The fence html shows its script tag as text. Each Copy of a fence gives the
    whole block. Source shows [[fact]] as it is. The network panel shows no request for the raw text at a change
    of view or at Copy.
25. The link "the heading review" reaches the heading review, also on a second click after a scroll. The link
    Review of the header still opens its page. The link from fact.md, each repeated heading, !!! and the Cyrillic
    heading each reach their heading, also after a reload.
26. From %[1]s/work/memories, open hostile.md, choose Source, click the number of a line, and choose Rendered.
    The first Back shows Source, and the second shows the folder. %[1]s/work/memories/hostile.md?view=source#L3
    shows line 3 below the header. A copy of some lines holds no number.
27. %[1]s/work/bin/tool.sh opens in Source, highlighted. Wrap breaks its long token, and the number stays at the
    start of the line. %[1]s/work/bin/long.sh shows plain text with no numbers. Copy and Download of long.sh give
    both markers.
28. Check Rendered and Source together on hostile.md. Check Raw, Download and Copy together on all three documents.
    Download saves hostile.md, tool.sh and long.sh under their own names.
    %[1]s/-/raw/work/memories/hostile.md shows the tags as text, and the title never starts with PWNED. No
    request goes to example.com. run.sh and work/skills/check/SKILL.md show their notes with no bar, and
    %[1]s/-/raw/work/bin/run.sh and %[1]s/-/raw/work/skills/check/SKILL.md give 409.
29. Open %[1]s/-/history/scope/work. History opens on the newest revision of release-checks.md.
    The inspector fills the space below the header. Open Version, then press Enter on Back to diff.
    Choose Include child levels. Look for work/app/memories/user.md. The path in the header stays at work.
30. Select an older change. Open Document history in a new tab and in the current one.
    Check the same full version id in both. Go Back and Forward. Each entry keeps its position after reload.
31. Open %[1]s/work/plans/staging-rollout.md. The page shows the missing path and a history link.
    The first version shows the old plan and the forget has no body. Raw at
    %[1]s/-/raw/work/plans/staging-rollout.md gives 404. On the held skill at
    %[1]s/work/skills/check/SKILL.md, History shows the held version while Raw still gives 409.
    In the diff and Version, its script tag stays text and the tab title does not start with PWNED.
32. From the root of the repo in another terminal, run these commands against the same temporary store.

    CGO_ENABLED=0 go build -o %[2]s ./cmd/memcore
    %[3]s history work/
    %[3]s history --recursive work/
    %[3]s history --version %[4]s

    Compare times and changes with the wiki. The CLI uses UTC. The wiki uses the browser's day and time.
    The revision's diff shows the same changes in both places. These commands start no resident memcore.

33. Open %[1]s/-/history/scope/range. The newest change moves one.sh to three.sh.
    Select 2 through 5 December. Two documents use one.sh. The first moves and returns to its original text.
    Select two.sh in Documents. Check zero additions and removals. Expect three marks across four versions.
    In Versions, inspect 4 December. Check the reason, full id and parent. All three marks remain.
    Return to all four versions. Check the selection across Versions, Days and Months on the timeline.
    In History for %[1]s/work/skills/check/SKILL.md, select both versions.
    Scroll down several screens. Inspect one version and return to the range. Check that the same line returns.
34. In the range fixture select 2 through 8 December. Each competing change has its own comparison.
    Check that the reader gives no total for these changes. The gap lacks its first parent.
    Choose Version to read the right side. Follow its full version link on this temporary server.
35. Open %[1]s/-/history/scope/timeline. Select a range that includes the forgotten plan.
    Confirm that only requested endpoints load. Delay and fail a read. Retry it and navigate during a read.
    Delay a Version read and return to the diff. Fail a Version read and check focus on Back to diff.
    Check the restored page, console, headers and requests. Expect no write or external request.

Ctrl-C ends the check.
`, base, binary, cli, revised.ID)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	go func() {
		<-stop
		ln.Close()
	}()
	s := &wiki.Server{Backend: commands.WikiBackend(), Port: port}
	return s.Serve(ln)
}
