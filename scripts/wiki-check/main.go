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
8. The content starts 24 px from the left. A click on the icon after the crumbs shows a check, and copies
   memcore:///work/memories/hostile.md. A drag of the icon to the bookmarks bar keeps that address. Do not open
   the bookmark: it would use the installed launcher and its store.
9. %[1]s/work shows the folder, with the memories fact, hostile and release-checks. A hover on fact shows
   memcore:///work/memories/fact.md.
10. %[1]s/work/bin/run.sh shows the script as plain text, in one box, after two lines that say that it waits
    for an accept. The line #!/bin/sh is no heading, [[ -f x ]] && [[fact]] stays as it is with no link, and
    <b>not bold</b> shows its tags.
11. Open %[1]s/work/notes/ideas/menus.md. The path at the top shows ~ / work / notes / ideas / menus.md, and
    menus.md is plain text. A click on ideas opens a menu under it: its first row ideas/ opens
    %[1]s/work/notes/ideas, and the row menus.md follows.
12. A click on work opens its menu. A click on the chevron of ideas/ opens the folder in place, indented, and a
    second click closes it. A click outside the menu closes it.
13. With a menu open, Down and Up move the selection, Right opens a folder and then moves into it, Left closes it
    and then moves to its parent, Enter opens the selected row, and Escape closes the menu and puts the focus back
    on its crumb. Tab to a crumb and press Enter or Down to open its menu from the keys.
14. %[1]s/work ends its path with ›. A click on it opens a menu of the folders below work only: app and ideas/.
15. Press Cmd+K on macOS, or Ctrl+K on another system, also in Firefox. A box opens with a hint. Type idm: the
    first row is work/notes/ideas/menus.md, with i, d and m in bold. Down and Up move the selection.
16. In the box, type wo, select work/notes/ideas/ with Down, and press Enter: the folder opens. Open the box again,
    type menus, and press Enter: the note opens.
17. Escape closes the box, and so does a click outside it. Tab keeps the focus in the box. Cmd+P on macOS, or
    Ctrl+P on another system, still opens the print dialog of the browser.
18. Every page shows Review (5) in the header. Click it and check that it opens %[1]s/-/review.
    Check that the wiki loads viewer.js and viewer.css once each from its own origin.
    Expect no diff.js and no Content Security Policy errors. Give the comparisons at least 720 CSS px.
    Four comparisons open in Side by side. work/bin/run.sh adds every line, with /dev/null on the left.
    work/bin/retire.sh removes every line, with /dev/null on the right and a note about the forget.
    work/bin/after-rename.sh names before-rename.sh on the left and after-rename.sh on the right.
    work/bin/missing.sh shows the note "Its body has not arrived." It has no comparison or view buttons.
19. In both themes, check the signs, line numbers and bands for added, removed and changed lines.
    Check that the marks in changed lines match the words that differ. A whole addition or removal tapers to its empty side.
    The line <script>document.title = "PWNED by a diff"</script> shows as text. The tab title never starts with PWNED.
20. Resize while the comparison stays at least 720 CSS px wide. The long line in the skill wraps.
    Scroll the page. The columns move at different speeds through long changes, and the bands stay attached.
    Below 720 CSS px, the comparisons show Unified and disable Side by side.
    Widen them again. They restore Side by side.
21. Give the skill comparison focus with Tab or a click. Press Down twice, then Up.
    Each key visits a changed block, marks its lines and band, and centers it where there is room.
    Repeat in the renamed script. Its keys leave the skill's active block alone.
    Try the keys with a text selection, and with a menu open. Try Cmd+P or Ctrl+P.
22. Choose Unified in the skill. It shows the unified diff with hunk lines. The other comparisons keep Side by side.
    Narrow and widen the comparison again. The skill keeps Unified until you choose Side by side.
    The network panel shows one request to /-/api/review. A change of view sends no request.
23. One click on a line memcore accept <version> selects the whole line. The line at the top names all five versions.
    Check that the individual and combined commands stay the same in both views. The page has no control that runs accept.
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
28. Raw, Download and Copy work for hostile.md, tool.sh and long.sh, and Download saves each under its name.
    %[1]s/-/raw/work/memories/hostile.md shows the tags as text, and the title never starts with PWNED. No
    request goes to example.com. run.sh and work/skills/check/SKILL.md show their notes with no bar, and
    %[1]s/-/raw/work/bin/run.sh and %[1]s/-/raw/work/skills/check/SKILL.md give 409.
29. Open %[1]s/-/history/scope/work. The newest change revises release-checks.md.
    At 720 CSS px or wider in the comparison, Diff opens in Side by side. It replaces a smoke test line,
    removes the old tracker line and adds a check on an older store. Version shows the whole revised text.
30. Include child levels. The list also shows work/app/memories/user.md. Choose the move of release-checks.md.
    The detail shows both paths and says the text stayed the same. Open Document history and choose its first version.
    Copy memcore://app/history/version/<id> from the header. Open %[1]s/-/history/version/<id> in a new tab of
    the check. This keeps the check on the temporary wiki. The link still shows the version at
    work/app/memories/release-checks.md. Back in the first tab restores the scope, its checkbox,
    selected row and scroll. Repeat in a narrow window. Detail appears below the selected row.
31. Open %[1]s/work/plans/staging-rollout.md. The page shows the missing path and a history link.
    The first version shows the old plan and the forget has no body. Raw at
    %[1]s/-/raw/work/plans/staging-rollout.md gives 404. On the held skill at
    %[1]s/work/skills/check/SKILL.md, History shows the held version while Raw still gives 409.
    In both Diff and Version, its script tag stays text and the tab title does not start with PWNED.
32. From the root of the repo in another terminal, run these commands against the same temporary store.

    CGO_ENABLED=0 go build -o %[2]s ./cmd/memcore
    %[3]s history work/
    %[3]s history --recursive work/
    %[3]s history --version %[4]s

    Compare times and changes with the wiki. The CLI uses UTC. The wiki uses the browser's day and time.
    The revision's diff shows the same changes in both places. These commands start no resident memcore.

33. Open %[1]s/-/history/scope/timeline in a browser with the same time zone as this command.
    List opens first and shows five changes at local noon from 11 to 14 December 2026. Choose Timeline.
    Level shows two document rows sharing a date axis. On release.md, choose 13 December. Its left endpoint
    and diff come from the memory's 11 December version.
    Check that the diff changes the smoke test, removes the old tracker and adds a check on the oldest store.
    Choose Earlier. The 12 December forget compares with the 11 December version of rollout.md.
    Choose Later. The 13 December change compares with the 11 December version of release.md again.
34. Choose Document, choose Pin left, then choose Later. The 14 December version compares with 11 December.
    Reload and check that the pin and the same two versions remain. Unpin to compare with 13 December.
    Choose Earlier to step back. Check the reasons and paths above the diff.
    Choose Version, reload and check the same selection and tab. Copy link gives the selected version's address.
35. Choose Level again. The same change is selected on the shared axis. Choose List, open Document history
    from a change and check that Back restores the list and selection. Repeat with Include child levels in work.
36. In Timeline, Tab to the track and press Left and Right. They step one change at a time. Drag across several
    dots. The endpoints preview the selection, and a release reads the comparison once. On a touch screen, start
    a drag and interrupt it with a scroll. The former selection remains.
37. Open %[1]s/-/history/scope/work, choose Timeline and find the count on release-checks.md. Open it and choose
    a change by local time and short id. Change the window width and check that the groups redraw while the
    selection stays. Below 720 CSS px in the timeline, the path labels stack above the tracks.
38. Repeat in the light and dark schemes. Check that the dates, selected and earlier endpoints, focus, reason
    and changed lines stay legible. Narrow the comparison to switch to Unified, then widen it again.
39. In Review, find the Side by side comparison of work/skills/check/SKILL.md. Scroll down through the
    addition above ## Current state. The old insertion point stays at the center as the new lines pass it.
    When the heading reaches the center, the two copies meet there. Check the smaller change below it.
    Continue through the removal of ## Staging sign-off. The new side holds the point where it was removed.
    Scroll back up through both changes. The same lines meet in reverse, and each band stays attached.
40. Focus the skill comparison and use Down and Up to visit its changed blocks. Each one centers when
    there is room. Check that the first and last lines remain reachable on both sides.
    Drag to select and copy several lines. The copied text keeps the words and omits the line numbers.
    From the top of the comparison, use the browser's Find to reach "Keep the checksum manifest."
    A match exposed as selected text in one column stays visible after alignment. The Find bar may only
    highlight the match. In that case, try window.find("Keep the checksum manifest.") in the browser console
    where available. Scroll away from the selected match and check that the view stays where you leave it.
41. Open %[1]s/work/skills/check/SKILL.md and choose History. Select its held version and use Diff in List.
    Give the comparison at least 720 CSS px. Repeat checks 39 and 40 while scrolling the detail panel.
    Choose Timeline and repeat them while scrolling the page.
42. In each of the three views, resize the comparison while it stays at least 720 CSS px wide.
    Check that the wrapped lines and the bands still meet. Check both the light and dark schemes.
    Switch to Unified and back to Side by side twice. Repeat a keyboard jump after switching back.
    Narrow below 720 CSS px, then widen it again. The last choice of split or unified view returns.

43. Open %[1]s/-/history/scope/limits in List. The first two versions each hold 1,048,576 UTF-8 bytes.
    Select “Step two.” It opens in Side by side at a comparison width of 720 CSS px or more.
    Select “Last step.” Its 1,048,577 bytes force Unified and disable Side by side.
    In Version, both keep line numbers without Prism colours. Prism stops at 262,144 bytes.
44. Select the second version in Diff with non-overlay scrollbars. Resize slowly across the width limit.
    The short patch at 719 CSS px and the long split at 720 CSS px each settle without repeated switches.
    In a narrow window, open %[1]s/work/skills/check/SKILL.md. Choose History and select the held version.
    Widen List until the comparison reaches 720 CSS px. Repeat checks 39 and 40 while scrolling the detail panel.
45. Focus a short Review comparison. Scroll until its first change sits behind the header.
    Press Down. The change appears below the header.
    Repeat in List at %[1]s/-/history/scope/work with the move to work/bin/after-rename.sh.
    Keep the window wide and shorten it to about 205 CSS px. Scroll to the bottom of the list and the detail panel.
46. In List at %[1]s/-/history/scope/timeline, select 13 December and open Document history.
    Select several versions quickly and finish on 13 December. Only the comparison with 11 December remains.
    Choose Timeline, Pin left, Later and Unpin. The comparison now uses 13 and 14 December.
    Choose Version. No comparison remains. Back restores the scope list and the comparison of 11 and 13 December.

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
