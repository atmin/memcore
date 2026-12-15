# Wiki

The wiki shows the documents of the store in the default browser. It lets you read, follow links and search. It also shows what waits for your accept. It writes nothing.

The wiki shows documents only. The transcripts stay at the terminal, with `search` and `show session:<id>`.

## The server

The package `internal/wiki` holds an HTTP server that only reads. It answers GET and HEAD, and every other method gets the status 405.

The server needs no token and no cookie. Any program on the machine can read the wiki over HTTP, as any user of the machine. The store folder has the mode `0700`, so another user of the machine cannot read its files. That user can read the wiki. A machine with several users must treat the wiki as open to all of them.

A document has the address `http://localhost:6362/<path>`, with the path that `show` takes. The address of the root ends in `/`.

The prefix `/-/` holds the pages of memcore itself. Search is at `/-/search`, Review at `/-/review` and History at `/-/history`. History also opens a scope, document or version below `/-/history/`. The store refuses a write to a path that starts with `-/`, so no document has an address under the prefix.

The server gives the page eight answers under the prefix.

- `/-/api/page?path=<path>` gives the text of a document or the lines of a folder. A line of a folder carries `"folder": true`. A page that selects one document carries its full `doc_id`, even when Raw is unavailable. A folder gives its canonical `path`, also when opened as `README.md`. A document can carry `raw`, as [The raw text](#the-raw-text) states.
- `/-/api/search?q=<words>` gives the best 50 documents that hold every word, with the cut of the text that matches. [The search of the documents](interface.md#the-search-of-the-documents) states the rank. With `prefix=1`, the last word also matches as a prefix, so `wik` matches `wiki`.
- `/-/api/paths` gives the path of each document that has a page, of each level and of each topic folder. A folder carries `"folder": true`.
- `/-/api/review` gives what `review` prints. Each held version has its path, its version id of 12 characters, its summary line and its notes. The fields `old` and `new` give the accepted and held texts. The fields `old_name` and `new_name` give their names. The boolean `diff` is false when the held body is unreadable. The server sends no computed diff. The other blocks of `review` come as text.
- `/-/api/history` gives the metadata of the versions that a scope, document or exact path selects.
- `/-/api/history/version?id=<id>` gives the state and available text of one version.
- `/-/raw/<path>` gives the raw text of one version of a document, as [The raw text](#the-raw-text) states.
- `/-/version` gives the version of memcore and the store that it serves.

### The history answers

`/-/api/history` gives `rows` and `can_recurse`. Give exactly one of `scope`, `doc` or `path`. `scope` takes a canonical level or folder path without a trailing slash. The empty value names the root. A level scope has `can_recurse` and accepts `recursive=1`.

`doc` takes a full document id. `path` takes an exact document path and lists versions written there. Earlier occupants keep their own document ids. Each row has full ids, UTC time, action, paths, parent ids, reason and held state. The list reads metadata alone.

`/-/api/history/version?id=<id>` takes a full version id. It gives the version id, document id, path, parent ids and state. The states are `readable`, `forgotten`, `purged`, `missing` and `invalid_utf8`. A readable body gives its whole `text`, including `""` for empty text. An unknown version gives 404. A version whose body has yet to arrive gives state `missing`.

Both history routes answer GET and HEAD. The history answers leave out session fields.

### The raw text

The raw text of a version is its text as `show` prints it, with each `[[name]]` as stored. One version holds the path when the path has one live document with one head. For a skill, a script or a conventions file, that head is its accepted version.

`/-/api/page` gives `raw` beside `text` when one version holds the path and its raw text is valid UTF-8. One read of the version gives both texts. An empty script gives `"raw": ""`. A raw text that is not valid UTF-8 gives `text` alone. In every other case, the answer has no `raw`:
- A skill, a script or a conventions file gives the text that `show` prints, with its notes.
- A memory or a note with two heads gives each head, after the cause of the conflict.
- Two live documents at one path give 404 for a kind that takes effect at its write. Kinds that wait show the conflict and its versions.

`/-/raw/<path>` reads the document at the time of the request. Each part of the path is escaped, as in the address of a page. The answer always has the type `text/plain; charset=utf-8`, whatever the extension of the path. It carries every header of an answer of the server, `nosniff` included. HEAD gives the headers with no body. A body that is not valid UTF-8 passes as its bytes.

| The state at the path | The answer |
| --- | --- |
| One version holds it | 200, with the raw text |
| A conflict of heads, of paths or of accepts, or two live documents | 409, with the cause |
| A held change, or a version that waits for its first accept | 409, with the cause and `memcore review` |
| A body that is purged or has not arrived | 409, with the cause and `memcore show` |
| A folder, a level, a topic, a missing path or a completed forget | 404 |
| An address with an empty part, `.` or `..` | 404, with no redirect |

An accepted forget of an older document leaves a new accepted script at the same path its raw text.

## The page

The page uses the whole width of the window, and its content starts 24 px from the left.

An icon after the crumbs links to the address of the scheme of the page. That address has no query and no fragment.
- A plain click copies the address, and shows a check for 1500 ms.
- A drag gives the address, so a bookmark keeps it.
- When the copy fails, the title of the icon names Copy Link of the menu of the browser.

A document whose path ends in `.md` is Markdown. The page renders it, and turns each `[[name]]` link into a path.

Each link to a page of the wiki holds an address of the scheme `memcore`. That covers the links of the header, of a body, of a folder, of a menu, of the search and of the box of Cmd+K. So a copy or a bookmark of a link names no port. A link of a body keeps its HTTP address when it has a query or a fragment. So does a link to a place in the same page. A click on a link of the scheme opens its HTTP address in the same browser:
- A plain click opens it in the same tab.
- A click with Cmd on macOS, or Ctrl on another system, or with the middle button, opens it in a new tab.
- A click with Shift or Alt goes to the browser as it is. The browser gives the address to the application of `ui --install`, which opens the default browser.

Any other document, such as a script, shows as its plain text in one box. Its `[[name]]` patterns stay as they are.

A level, a kind folder and a topic folder show their index lines. A skill folder, a folder inside a skill and a folder `bin` with only helpers list their files. So every folder of the path of a shown document has a page.

### The views of a document

A document with `raw` gets a bar above it. A document with no `raw` shows its `text` with its notes, and no bar.
- A Markdown document shows the views Rendered and Source. It opens in Rendered, and in Source with `?view=source`.
- Any other document opens in Source, and has no other view.
- Source shows `raw` in numbered lines. CSS draws each number, so a copy of the text holds no number.
- Source highlights Markdown as Markdown. It highlights any other document by the extension of its path, or else by its shebang.
- Rendered highlights each fence of a known language, and leaves any other fence plain. Each fence has a button Copy, which copies its whole code.

The bar holds these controls:
- Wrap, in Source only, breaks each long line, also inside a long token. The number stays beside the first row of its line.
- Raw opens `memcore://app/raw/<path>`.
- Download saves the raw text, with the last part of the path as the name of the file.
- Copy copies the whole raw text.

A change of view and each Copy use the answer that the page loaded. Raw and Download read the document at the time of the click. So they can give 409 after a change of the store.

### The limits

Prism and Side by side require at most 262,144 UTF-8 bytes and 10,000 lines per text. A text counts one line, plus one for each line feed. Source, History's Version view and the fences of Rendered handle larger texts as follows.
- A text over 10,000 lines shows as one plain text node, with no line spans and no numbers.
- A text over the bytes alone shows as plain line spans. Source and Version keep their numbers.
- The fences of one article render at most 10,000 line spans together. A fence past that shows as one plain text node.

Copy, Raw and Download always give the whole text, also over the limits.

Review and History use Unified when either text exceeds either limit. Pairs of changed lines share a budget of 4,096 tokens. When a pair exceeds the remaining budget, that pair and every later pair keep whole-line marks.

### The files of the page

The page embeds three vendored files, pinned by SHA-256: marked, DOMPurify and Prism 1.30.0. memcore fetches no file at run time, so the wiki works offline. Prism comes under the MIT licence, and `internal/wiki/static/README.md` holds that licence whole.

The page loads Prism with `data-manual`, so Prism highlights nothing by itself. The page calls only `Prism.tokenize`, through `tokens.js`.

The page is plain JavaScript with no build step. `wiki.js` imports five ES modules.

- `nav.js` holds the pure functions of the page. They give the paths, the views, the slugs of headings, the rows of a tree and its keys. They also give the fuzzy match and the rows of the box of Cmd+K.
- `diff.js` holds the line and word comparison and the geometry of Side by side. A table of cases in `internal/wiki/js` pins Unified and `review` to the same lines.
- `tokens.js` chooses the language of a text, applies the limits, and splits the tokens of Prism into lines. It builds elements only through the factory that `wiki.js` gives it.
- `history.js` gives the addresses, local dates, row selection and states of the two sides of a diff.
- `history-view.js` reads the lists and individual versions and displays them. It keeps each history view in its browser entry.

`history-view.js` imports two more modules. `timeline.js` gives the date axis, grouped changes, comparison pairs and pin rules. `timeline-view.js` draws the tracks and handles keyboard and pointer input.

`wiki.js` builds the page. `node --test` checks the helpers and the comparison in `wiki.js`, with no npm.

`wiki.js` reaches a highlighter only through `highlightLines` of `tokens.js`. So another highlighter can replace that one function, and keep its tests.

`wiki.js` passes an element factory, the two version names and the two texts to `renderDiff`. Five arguments give the Unified element. A sixth argument of `"split"` gives `{ element, blocks }` for Side by side. Each column gives its lines indices and places an end marker after its last line. Each changed line identifies its block.

`splitLayout` uses each column's height and measurements of the changed ranges and paired lines. Each measurement gives `{ top, bottom }` relative to its column. The shared distance grows by the greater height of each unchanged run, pair or unpaired range. `splitOffsets` maps the visible center on that distance back to both columns and clamps their ends. `bandPath` uses the same offsets to draw each block's band in the gap.

`bandsOf` computes band paths from static measurements. The tests use it to check the paths of additions, removals and replacements.

`mountSplit` measures again when the viewport, columns or gap resize, and when fonts finish loading. On scroll it uses the cached geometry to move the columns and update the existing SVG paths in one animation frame. It accounts for the sticky header and the bounds of the active scroll container. Keyboard jumps use the same shared distance.

During alignment, `mountSplit` checks new selections within one column made without a pointer. If alignment would hide the selection, `splitSelection` gives the destination for one scroll correction. That includes Find when the browser exposes its match as a DOM selection. The native Find bar may highlight matches without exposing them as selections.

Leaving Side by side cancels any pending frame and releases the geometry observer and listeners. Disposing of the comparison also disconnects the width observer and removes the view button listeners. History disposes of a comparison when it replaces the preview or mounts another history entry. Review keeps its comparisons for the life of the page.

A diff library can replace `diff.js` and keep its tests. Such a library is a new dependency. It is vendored, pinned by SHA-256, and served from the origin of the wiki, as DOMPurify is.

## Navigation

The path at the top of each page is a row of crumbs, one for each folder above the page. The name of a document is plain text.
- A click on a crumb opens a menu of its folder. The first row names the folder and opens its page. The lines of the folder follow, in the order of the server.
- Each folder in the menu opens in place, as a tree. Its lines load on its first opening.
- On the page of a folder that holds folders, a last crumb `›` opens a tree of those folders only.
- A click outside the menu closes it.

History beside the crumbs opens the changes to the current level, folder or document. On a history page, the Copy link icon copies the address of the selected version.

In a menu, these keys work:
- Down and Up move the selection.
- Right opens a folder, or moves into an open one. Left closes a folder, or moves to the parent of the row.
- Enter opens the selected row. Escape closes the menu, and gives the focus back to its crumb.

Cmd+K on macOS, and Ctrl+K on other systems, opens a box that goes to a document or a folder. The box shows three groups of rows, in this order:
1. each path of `/-/api/paths` that holds each word of the query, without regard to case;
2. each document whose text matches, from `/-/api/search` with `prefix=1`, with the cut of its text below its path;
3. each path that holds the letters of the query in order, but apart.

A path gives one row, in its first group. The paths of the first and the third group rank by the match of their letters. Of two equal matches, the path that shares more leading folders with the open page comes first. Then the shorter path comes first, and then the order of the alphabet.

The box shows the paths at each key. It asks for the text 150 ms after the last key. It drops an answer that is older than the last key. It shows the best 20 rows, with the matched letters in bold. Enter or a click opens the selected row, and Escape or a click outside closes the box. The page takes no other key, so Cmd+P still prints.

### Headings and lines

Each heading of a rendered document gets the id `user-content-<slug>`, and an anchor `#` that links to `#<slug>`. The anchor shows on a hover of the heading, and on its focus.
- A slug keeps the letters and the decimal digits of the heading in lower case, and its `-` and `_`.
- Each space of the heading becomes `-`. An empty slug becomes `section`.
- A slug that came before in the document gets the first free suffix: `-1`, `-2` and so on.

Each numbered line of Source has the id `L<n>`, and its number links to `#L<n>`. A text over 10,000 lines has no line ids.

The page resolves a fragment itself. It looks up the heading `user-content-<fragment>`, or else the line `<fragment>` of Source, and scrolls to it. It marks a line that it reaches. Each id of the page itself starts with `memcore.`, which no slug can match. So a fragment never reaches the header, and `#review` reaches a heading Review.

The page resolves the fragment after each render, and on each change of the fragment. A click on a link to the fragment that the address already has also reaches its target.

A link of a body to another document keeps its fragment, so it reaches its heading. A reload reaches it too.

### Browser history

A change of document view replaces the current browser entry and drops the fragment. A click on a heading or line works as a browser link. Back and Forward between two entries of one document show the view of their address.

For example, open a document from its folder, choose Source, click a line, and choose Rendered. The click on the line added an entry, and Rendered replaced it. So the first Back shows Source, and the second shows the folder.

List, Timeline, Document and Level switches in History stay in the current browser entry. A reload restores the view, scope, selection, tab, child-level choice, visible rows and scroll. The entry also keeps a pin while you remain in the Document timeline. The Document history link in List opens a separate entry. Back restores the scope list and its state.

### History of changes

Use History beside the crumbs of a level, a folder or a document. It also appears when the page selects one held document and Raw is unavailable. A forgotten or ambiguous path offers a history link for each matching document id. A move keeps the same document id.

List opens first and shows each change under the browser's local day and time. A level with child levels offers Include child levels. The list shows 50 rows at first. Show earlier reveals 50 more. A link to an earlier version reveals its row too.

Choose a row to inspect its Diff or Version. On a narrow screen, the detail opens below that row. The diff uses the first parent. A first version or a forget gives an empty side. When the parent or either body is unavailable, the page names the cause and omits the diff. Version still shows any readable text as source.

Choose Timeline to put the track above the comparison. In Level, the documents share a local date axis. A move out of the scope leaves its previous path on the row. The comparison names the paths of the versions it uses.

Side by side keeps corresponding lines at the center as you scroll a long diff. In List, scroll the detail panel. In Timeline, scroll the page. For the shared bands and keyboard controls, see [The review page](#the-review-page).

Level shows 50 document rows at first. Show earlier adds 50 more. Below 720 CSS px in the timeline, path labels sit above their tracks.

The hollow dot marks the earlier version, and the filled dot marks the selected version. If the earlier version falls outside the scope, its caption gives the path once the wiki reads it. Open a count of overlapping dots to choose by local time and short id. A `!` marks a version whose first parent has a later write time.

Earlier and Later step through changes in time order in Level. Document spaces its changes evenly and places parents before children even when their clocks disagree. Left and Right step in the same order when the timeline has focus. Drag along a track to preview another selection, then release to read its comparison.

Choose Document for the selected document's full timeline. Pin left fixes the earlier side at its current version. While pinned, you can select the versions that descend from it through known parents. Unpin restores the comparison with the first parent. Switching to Level or List clears the pin.

On a direct document or version link, the first switch to Level opens the level of your selected version. Level returns to the same scope on later switches, including a folder where you opened Document. If the current version falls outside that scope, Level restores the last selected change there.

The selected version's address still reaches it after a move. Open it in a new tab to select that version in List.

The addresses use these forms.

- `memcore://app/history/scope/<path>` opens a level or folder. Use `memcore://app/history/scope` for the root.
- `memcore://app/history/doc/<id>` opens a document by its full id.
- `memcore://app/history/version/<id>` opens the document and selects the version with that full id.

## The review page

The review page at `memcore://app/review` shows what `review` prints. A held version is a version of a skill, a script or a conventions file that no accept covers yet. Each held version shows a summary, a link to its document and its notes. When the held body is unavailable, the notes give the cause in place of a comparison. The conflicts, refused objects and undelivered versions follow as text.

A comparison has two buttons, **Side by side** and **Unified**. It opens in Side by side when both texts fit the limits and the comparison is at least 720 CSS px wide. Below that width, the comparison shows Unified and disables Side by side. When the width returns, the comparison restores your last choice.

Side by side names both versions and shows their lines with their original numbers. Long lines wrap. Signs and bands mark added, removed and changed lines. Marks within replacement lines show the words that differ.

Scroll the page to move both columns. In a long comparison, they move at different speeds to keep corresponding text at the center of the visible area. A long addition holds the old insertion point at the center while the new lines pass it. A removal holds the point on the new side. Near the ends, both columns let you reach their first and last lines. When both columns fit in the scroll window, the comparison keeps its natural height.

An addition tapers to its insertion point on the old side. A removal tapers to its former position on the new side. A first version has an empty old column, and a held forget has an empty new column.

Unified matches the diff of `memcore review`, with up to 3 kept lines around each change.

Click the comparison or reach it with Tab to focus it. In Side by side, Down starts at the first changed block and Up starts at the last. Further presses move one block at a time and stop at either end. The page marks the active block's lines and band and centers the block when there is room. Menu keys, text selection and browser shortcuts keep their usual behaviour.

The header of each page links to Review at `memcore://app/review`. It shows `Review (<n>)` when `n` versions are held. One read request gives the header count and all review entries.

The review entries have no forms or inputs. Their only buttons are Side by side and Unified. The buttons use the texts already loaded and send no request.

Below each change, one click selects the whole `memcore accept <version>` command. With two or more held versions, the page also shows a command at the top that names all of them. The wiki is read-only. Only you run `memcore accept`, at a terminal.

Run `go run ./scripts/wiki-check` for the manual browser check. It serves a disposable store and prints the address and checks.

## The port

The port is 6362 on every machine. The server listens on `127.0.0.1` and on `::1`. A machine with no `::1` gets only `127.0.0.1`.

Two settings name another port. The file `port` in the folder of the store holds one number. The variable `MEMCORE_PORT` wins over the file.

The server never takes another port by itself. When another program holds the port, the server writes the cause to the file `serve.error` in the folder of the store. `ui` prints that cause.

## The resident memcore

The resident memcore is one process that serves the wiki at any time. It outlives the browser tabs and the sessions of agents. The hidden command `serve` is that process.

`serve` holds the lock `serve.lock` in the folder of the store, so one resident memcore runs for each store. It writes its process id to `serve.pid`, and it writes nothing to the store.

memcore installs no launch agent and no login item. After a restart of the machine, a link fails until a command of memcore or `ui` starts the resident memcore.

### The start

Each command of the store that succeeds starts `serve` in a detached process. `help`, `sync`, `serve` and `hook tool` start none. The start sends no request to the resident memcore.

The automatic start waits in three cases:
- the folder of the store holds no `memory.db`;
- the mark `serve.stopped` exists;
- the last start is less than 30 seconds old.

A start that fails prints nothing. The next command starts it again.

### The version

A new `serve` asks the running one for its version and its store at `/-/version`. The store is a hash of its folder.

When the version differs, the new `serve` stops the running one and takes its place. When the version is the same, the new `serve` ends at once. A resident memcore of another store never counts as the resident memcore of this store.

### The stop

`ui --stop` stops the resident memcore, and writes the mark `serve.stopped`. While the mark exists, no command starts the resident memcore, and each `serve` ends at once. `ui` removes the mark.

## The scheme memcore

An address of the scheme `memcore` is a second name for a page. It follows the form of `file://`:
- `memcore:///<path>` names a document or a folder. The path is the path that `show` takes. `memcore:///` is the root.
- `memcore://app/<path>` names a page of memcore itself. It maps to the HTTP path `/-/<path>`. `memcore://app` names the start page.
- `memcore://app/raw/<path>` names the raw text of a document. It maps to `/-/raw/<path>`.
- Every other host is an error. The error names the address with three slashes.

`show` prints the document of a link, as `memcore show memcore:///work/shop/notes/example.md`. It takes no page of `app`, no root, no folder, no query and no fragment. For the root, a level or a topic folder, it takes the link of the index, as `memcore:///work/shop/README.md`. The wiki keeps its own queries and fragments, and opens the root and each folder.

A top folder named `app` has the address `memcore:///app`, so no folder collides with the host `app`.

A link of the scheme holds no port. So the setting for another port breaks no such link.

When the page opens a link of the scheme, it keeps the fragment and drops the query. `ui` keeps both. A link of a body with a query or a fragment keeps its HTTP address. The link Download also keeps its HTTP address, because a download needs one.

The scheme serves outside the wiki: in a terminal, in a chat, in a document and in a bookmark. Many renderers remove a link with an unknown scheme. There, use the HTTP address.

## The command ui

Only the person runs `ui`. An agent gets a refusal.

`ui [<address>]` does four things:
1. It removes the mark `serve.stopped`.
2. It starts the resident memcore when none of its version runs. It ignores the wait of 30 seconds.
3. It waits up to 5 seconds for an answer of this store and this version.
4. It opens the address in the default browser.

The address is a path as `show` takes it, a path with a leading slash, or an address of the scheme. These forms open the same page: `ui dev/memcore/plans`, `ui /dev/memcore/plans` and `ui memcore:///dev/memcore/plans`. With no address, `ui` opens the root.

When the resident memcore cannot listen, `ui` prints the cause and the settings that name another port.

### The application

`ui --install` registers the scheme, so a click on a link of the scheme opens the wiki.
- On macOS, it writes `memcore.app` as an AppleScript applet from `osacompile`, and signs it ad hoc. The applet shows no icon in the Dock.
- On Linux, it writes a desktop entry for the type `x-scheme-handler/memcore`, and runs `xdg-mime`.

The launcher of the application runs `ui` with the address of the link. It sets `MEMCORE_HOME` and `MEMCORE_PORT` when the call of `ui --install` has them set. A click on the application with no link opens the root.

`ui --uninstall` removes the application, and the entry of the scheme.

## What stops a web page

A page of another site must never read the wiki. A token does not give that protection, because a browser sends a cookie with a request from another site too. The protection comes from the browser and from five rules of the server:

1. **No CORS header.** The server never sends `Access-Control-Allow-Origin`. A page of another origin can send a GET, but the browser gives it no answer to read.
2. **The `Host` check.** In DNS rebinding, a hostile name resolves to loopback, and the request carries that name in `Host`. The server answers only `localhost`, `127.0.0.1` and `::1` with the port of the wiki.
3. **The `Sec-Fetch-Site` check.** The server answers a request that this header marks as `same-origin` or `none`. It also answers a request with no such header, which a program such as `curl` sends. It refuses `cross-site` and `same-site`, so a page learns nothing, not even whether a document exists. Another local server on another port is `same-site`.
4. **One exception for a link.** A click on a link in another site is a cross-site request. The server answers it only when it is a GET that loads a whole tab: `Sec-Fetch-Mode: navigate` and `Sec-Fetch-Dest: document`. The other page cannot read that tab.
5. **Headers on each answer.** The server sets `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Cross-Origin-Opener-Policy: same-origin` and `Cross-Origin-Resource-Policy: same-origin`. No page loads a document as a script, shows it in a frame, or keeps a handle on its tab.

Each answer also carries `Referrer-Policy: no-referrer` and `Cache-Control: no-store`.

A request with no `Sec-Fetch-Site` header passes rule 3, but rules 1 and 2 still hold for it.

## What a hostile document can do

A document can hold hostile text, because an agent can copy text from a web page into a memory. A script in the origin of the wiki would read every document. Two rules stop it:

- **The page cleans each document.** marked renders the Markdown, and DOMPurify removes scripts and handlers from the result.
- **A strict Content Security Policy.** Every answer carries it. The policy allows scripts, styles, images and connections from the origin of the wiki only. It allows no inline script, no frame, no object, no form action and no base address. So a script that passes the cleaning does not run. No document loads a remote image, and nothing sends data out.

The page also bounds what a document reaches:
- The page sets `innerHTML` once, with the output of DOMPurify. In Rendered, Prism runs after the cleaning.
- Source passes no text through `innerHTML`. Prism gets the raw text, and the page adds the tokens as text.
- Each token of Prism enters the page as text. No script calls `Prism.highlight` or `Prism.highlightElement`.
- Review and History add version names and diff lines as text. History shows earlier Markdown as source text. The SVG paths use finite coordinates from measured line boundaries.
- The raw text is `text/plain` with `nosniff`, so a browser never renders it as HTML or runs it.
- The id of a heading starts with `user-content-`, so a heading never takes an id of the page.
- The limits of 262,144 UTF-8 bytes and 10,000 lines bound Prism and Side by side. One article renders at most 10,000 line spans.

## What stays possible

- A browser extension with access to every site reads each page.
- A local program of your own user reads the wiki over HTTP. It can already read the files of the store folder.
- A local program of another user reads the wiki over HTTP, though it cannot read the private store folder.
- Anyone who can read the local wiki can read earlier text in History, even after a forget. After a purge, a history read gives the version's metadata and reports the purge.
- A fault in a browser can break a rule above.
