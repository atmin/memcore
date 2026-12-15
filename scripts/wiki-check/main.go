// Command wiki-check serves a store with a hostile document in the wiki, for a check by hand in a browser. No test
// of Go runs a browser, so a person checks that the page runs no script of a document, loads no remote image, and
// opens the right page for a relative link, a [[name]] link and a link of the scheme memcore. The person also checks
// a script as text, the menus of the crumbs and the box of Cmd+K. Last, the person checks the highlighted code, the
// views of a document, the anchors of headings, the raw text and both views of Review.
//
//	go run ./scripts/wiki-check
//
// The check writes a fixture into a temporary store. A second temporary store supplies the version of missing.sh.
// The check ingests the version alone to model a body that has not arrived. It serves the fixture on a free port
// of 127.0.0.1 until Ctrl-C, and prints the address and the checks. It reads and writes nothing of the person's
// store. No test runs this command, and memcore never calls it.
package main

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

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
`
	skillTwo = skillHead + `Read the page twice.
Keep the title visible.
Read the long` + skillExample + `
Look at the diff.
Keep the notes.
<script>document.title = "PWNED by a diff"</script>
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
	if err := st.Close(); err != nil {
		return fmt.Errorf("close the store: %w", err)
	}
	os.Setenv("MEMCORE_HOME", dir)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	base := fmt.Sprintf("http://localhost:%d", port)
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
9. %[1]s/work shows the folder, with the memories fact and hostile. A hover on fact shows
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
    Give the comparisons at least 720 CSS px.
    Four comparisons open in Side by side. work/bin/run.sh adds every line, with /dev/null on the left.
    work/bin/retire.sh removes every line, with /dev/null on the right and a note about the forget.
    work/bin/after-rename.sh names before-rename.sh on the left and after-rename.sh on the right.
    work/bin/missing.sh shows the note "Its body has not arrived." It has no comparison or view buttons.
19. In both themes, check the signs, line numbers and bands for added, removed and changed lines.
    Check that the marks in changed lines match the words that differ. A whole addition or removal tapers to its empty side.
    The line <script>document.title = "PWNED by a diff"</script> shows as text. The tab title never starts with PWNED.
20. Resize while the comparison stays at least 720 CSS px wide. The long line in the skill wraps.
    Scroll the page. Both columns move together, and each band meets the same lines as before.
    Below 720 CSS px, the comparisons show Unified and disable Side by side.
    Widen them again. They restore Side by side.
21. Give the skill comparison focus with Tab or a click. Press Down twice, then Up.
    Each key visits a changed block, marks its lines and band, and scrolls the block into view.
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

Ctrl-C ends the check.
`, base)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	go func() {
		<-stop
		ln.Close()
	}()
	s := &wiki.Server{Backend: commands.WikiBackend(), Port: port}
	return s.Serve(ln)
}
