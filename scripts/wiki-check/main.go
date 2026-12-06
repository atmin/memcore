// Command wiki-check serves a store with a hostile document in the wiki, for a check by hand in a browser. No test
// of Go runs a browser, so a person checks that the page runs no script of a document, loads no remote image, and
// opens the right page for a relative link, a [[name]] link and a link of the scheme memcore. The person also checks
// a script as text, the menus of the crumbs and the box of Cmd+K.
//
//	go run ./scripts/wiki-check
//
// It writes a fixture into a new store in a temporary folder, and serves it on a free port
// of 127.0.0.1 until Ctrl-C. It prints the address and the checks. It reads and writes nothing of the person's
// store. No test runs this command, and memcore never calls it.
package main

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"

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
`, false},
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

// skillOne and skillTwo are the accepted and the held version of the skill of the check. The held version holds a
// line of HTML, which the review page shows as text.
const (
	skillOne = "---\nname: check\ndescription: \"Use when you check the review page.\"\n---\n\n# Check\n\nRead the page.\nLook at the diff.\n"
	skillTwo = "---\nname: check\ndescription: \"Use when you check the review page.\"\n---\n\n# Check\n\nRead the page twice.\nLook at the diff.\n<script>document.title = \"PWNED by a diff\"</script>\n"
)

// heldRevise writes the skill of the check, accepts its first version, and writes a held second version.
func heldRevise(st *sqlstore.Store) error {
	v1, err := st.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "work", Kind: "skill", Name: "check/SKILL.md", Body: []byte(skillOne)})
	if err != nil {
		return fmt.Errorf("write the skill of the check: %w", err)
	}
	if err := st.Accept([]string{v1.ID}); err != nil {
		return fmt.Errorf("accept the skill of the check: %w", err)
	}
	if _, err := st.Write(sqlstore.Change{Parents: []string{v1.ID}, Level: "work", Kind: "skill", Name: "check/SKILL.md", Body: []byte(skillTwo)}); err != nil {
		return fmt.Errorf("revise the skill of the check: %w", err)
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
	if err := heldRevise(st); err != nil {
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
8. The foot of the page shows memcore:///work/memories/hostile.md. A plain click on it reloads the page in the
   same tab, and a drag of it to the bookmarks bar keeps memcore:///work/memories/hostile.md. A click on the
   bookmark opens the page.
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
18. Every page shows Review (2) in the header. A click on it opens %[1]s/-/review.
19. The review page lists work/bin/run.sh whole, with green lines, and work/skills/check/SKILL.md with a red line
    and green lines. The line <script>document.title = "PWNED by a diff"</script> shows as text, and the title of
    the tab does not start with PWNED. The colours read in the light and the dark scheme of the system.
20. One click on a line memcore accept <version> selects the whole line. The page starts with one line that
    accepts both versions. The page shows no button, apart from the crumbs.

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
