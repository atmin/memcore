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
- `/-/api/review` gives the held versions in `waiting` and the other blocks of `review` as text in `notices`. The browser computes the comparisons.
- `/-/api/history` gives the metadata of the versions that a scope, document or exact path selects.
- `/-/api/history/version?id=<id>` gives the state and available text of one version.
- `/-/raw/<path>` gives the raw text of one version of a document, as [The raw text](#the-raw-text) states.
- `/-/version` gives the version of memcore and the store that it serves.

Each held version has a full `version_id`, a 12-character `version` for display, a `path`, a `header` and `notes`.
The path can be empty. When the accepted version supplies the earlier text, `previous_path` gives its path.
The fields `old_name` and `new_name` label the two sides. The fields `old` and `new` hold their texts.
The server checks both texts for valid UTF-8 before encoding them. When `diff` is false, the notes explain why no comparison appears.

### The history answers

`/-/api/history` gives `rows` and `can_recurse`. Give exactly one of `scope`, `doc` or `path`. `scope` takes a canonical level or folder path without a trailing slash. The empty value names the root. A level scope has `can_recurse` and accepts `recursive=1`.

`doc` takes a full document id. `path` takes an exact document path and lists versions written there. Earlier occupants keep their own document ids. Each row has full ids, UTC time, action, paths, parent ids, reason and held state. The server reads the list, known parents and held state in one transaction. It reads no bodies.

A row with an unknown parent carries `missing_parent: true` and lists the unknown ids in `missing_parent_ids`.
A later write time on a known first parent gives `clock_discrepancy: true`.
The server compares nanoseconds even when that parent lies outside the scope.
For a move, `from` gives the first parent’s path. The optional `executable` gives the new flag when it changes.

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

The page uses the whole width of the window. Every page uses the Git Ribbon theme and follows the system colour scheme.
Navigation, search, documents and comparisons share the same type, spacing and focus marks.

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

The bar groups the views on the left and Raw, Download and Copy on the right.
- Wrap, in Source only, breaks each long line, also inside a long token. The number stays beside the first row of its line.
- Raw opens `memcore://app/raw/<path>`.
- Download saves the raw text, with the last part of the path as the name of the file.
- Copy copies the whole raw text.

A change of view and each Copy use the answer that the page loaded. Raw and Download read the document at the time of the click. So they can give 409 after a change of the store.

### The limits

Count one line per text plus one for each line feed. Both limits include the stated number of bytes and lines.

| Feature | UTF-8 bytes per text | Lines per text |
| --- | ---: | ---: |
| Prism | 262,144 (256 KiB) | 10,000 |
| Split | 1,048,576 (1 MiB) | 10,000 |

Review and History measure the width of the comparison after allowing room for the sidebar.
Split needs at least 720 CSS pixels. If either side exceeds a Split limit, the reader offers only numbered Unified.
If either side exceeds a Prism limit, the reader skips syntax colours on both sides.
The reader compares the original texts.

In Split, pairs of changed lines share a budget of 4,096 tokens for word marks.
When a pair exceeds the remaining budget, the viewer marks whole lines for that pair and every later pair.

Source, History's Version view and the fences of Rendered use the Prism limits.

- A text over 10,000 lines shows as one plain text node, with no line spans and no numbers.
- A text over the byte limit alone shows as plain line spans. Source and Version keep their numbers.
- The fences of one article render at most 10,000 line spans together. A fence past that shows as one plain text node.

Copy, Raw and Download always give the whole text, also over the limits.

### The files of the page

The executable embeds the files of the page. The wiki serves them from its own origin and works offline.
The folder `vendor/` holds marked, DOMPurify and Prism 1.30.0.
The [Git Ribbon viewer](https://github.com/atmin/git-ribbon/tree/v0.11.0/viewer) supplies six JavaScript modules and five stylesheets.
The wiki serves all eleven files unchanged under `/-/static/`. The wiki needs no Git installation.
The [file list](../internal/wiki/static/README.md#git-ribbon) gives the names, versions, licences, SHA-256 values and update instructions.

The page loads Prism with `data-manual`. The page and the readers use `Prism.tokenize` for syntax colours.
The page uses plain JavaScript with no build step. `wiki.js` connects the following parts.

- `nav.js` handles paths, views, heading slugs, tree rows, keys and the results of Cmd+K.
- `tokens.js` chooses the language, applies the Prism limits and splits tokens into lines.
- `review.js` gives `mountComparison` from `ribbon-comparison.js` the held versions and shows the active command.
- `history.js` handles addresses, the states of the two texts and the source of a version.
- `history-view.js` connects `mountInspector` from `ribbon-inspector.js` to the page controls and the browser entry.

History uses `history-model.js` to choose endpoints by document and ancestry.
`history-reader.js` supplies the comparisons, details and marks for the active selection.
Git Ribbon draws both readers and handles their scrolling, folding and keyboard controls.

`node --test 'internal/wiki/js/*.test.js'` checks the page without npm.
The test of the two public mounts uses `go list -mod=readonly` to locate the released module.

## Navigation

The header shows the path and Copy link on the left. Review and Search appear on the right.
History joins them on levels, folders, documents with one id and History itself.
On a phone, the icons keep their labels for screen readers. **Parent folders** opens the earlier parts of the path.
The name of a document is plain text on its page. In History, the name links to that path.

- A click on a crumb opens a menu of its folder. The first row names the folder and opens its page. The lines of the folder follow, in the order of the server.
- Each folder in the menu opens in place, as a tree. Its lines load on its first opening.
- On the page of a folder that holds folders, a last crumb `›` opens a tree of those folders only.
- A click outside the menu closes it.

History opens the changes to the level, folder or document in the header.
The path stays in place as you choose changes, even across a move.
In History, Copy link gives the full address of the active comparison’s right version.
Without an active change, the link names the document or scope.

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

The page resolves a fragment itself. It looks up the heading `user-content-<fragment>`, or else the line `<fragment>` of Source, and scrolls to it. It marks a line that it reaches. The page reserves `memcore.` for its own ids. No slug can match that prefix. So a fragment never reaches the header, and `#review` reaches a heading Review.

The page resolves the fragment after each render, and on each change of the fragment. A click on a link to the fragment that the address already has also reaches its target.

A link of a body to another document keeps its fragment, so it reaches its heading. A reload reaches it too.

### Browser history

A change of document view replaces the current browser entry and drops the fragment. A click on a heading or line works as a browser link. Back and Forward between two entries of one document show the view of their address.

For example, open a document from its folder, choose Source, click a line, and choose Rendered. The click on the line added an entry, and Rendered replaced it. So the first Back shows Source, and the second shows the folder.

From a scope, **Document history** opens a separate entry for the active document.
It selects the right version of the active comparison. Opening the link in another tab selects the same version.
Back restores the scope, selection and reading position. Forward returns to the document.

On reload, History checks the saved ids against fresh metadata.
It restores a valid range and any version under inspection. It also keeps the choice to include child levels.
The inspector restores its position when the data and selection still match.
**Version** reopens only for the same right version. The browser entry holds no document text.

### History of changes

Choose History in the header. A held document can have History even when Raw is unavailable.
For a forgotten or ambiguous path, the page offers a history link for each matching document id.

On a fresh visit, History opens on the newest change. A version link selects that exact version.
A level offers **Include child levels**, even if the level itself has no changes.
The inspector fills the space below the header. It shows the full list in reverse server order, with local dates and times.
In a document, parents appear before their children even when their clocks disagree.
Open **Versions** for the reason behind each change.
A single or inspected version shows its full id, path, time and parents.
The details identify missing parents and later times on first parents.

#### Select a range

Use the timeline zoom menu to choose Months, Days or Versions. Select a change on the timeline. Hold Shift and select another to include both changes and everything between them.
**Documents** lists the comparisons. The timeline marks changes to the active document within the range.
In **Versions**, choose a version to inspect it against its own first parent.
The timeline still marks every change to that document in the range.
Choose **All** with the version count to return to the combined comparison and its reading position.

History groups changes by document id. A move keeps the id. Two documents can use the same path.
When the changes form one chain through first parents, History compares the first change’s parent with the last change.
It follows ancestry even when the times suggest a different order.
If changes compete or the chain has a gap, History explains why each change gets its own comparison against its first parent.

For example, A edits a note, B edits a script and C moves the note. C names A as its first parent.
Select A through C. The note compares A’s parent with C, and the script compares B’s parent with B.
If A and C share a first parent instead, the two changes to the note appear separately.
The script keeps its comparison.

The reader requests only the endpoints it needs.
The first version starts from empty text. A forget supplies empty text on its side.
A change can return to the same text after intervening edits.
The reader keeps that comparison and shows zero additions and removals.

If a version or body has yet to arrive, the page says which side is missing.
It also explains a purge, invalid UTF-8 or a reply for another document or version.
A failed list or comparison request offers a retry. Late replies cannot replace a newer selection.
**Version** shows the readable right side as source, even for Markdown or when the other side is missing.
**Back to diff** returns to the comparison. Both readers use the [same comparison controls](#comparison-controls).

#### Follow a document

From a level or folder, choose **Document history** to follow the active document across moves.
The link names the full version id. You can go Back to the range, even after reading changes outside the scope.

A permanent version link still works after a move. It names one version and carries no range.

The addresses use these forms.

- `memcore://app/history/scope/<path>` opens a level or folder. Use `memcore://app/history/scope` for the root.
- `memcore://app/history/doc/<id>` opens a document by its full id.
- `memcore://app/history/version/<id>` opens the document and selects the version with that full id.

## The review page

The header links to `memcore://app/review`. When versions wait, the link shows their count.
One GET supplies the count, all held versions and the notices.
A held version is a head of a skill, script or conventions file that still waits for your accept.

Use the tree to choose a version. The reader keeps versions separate even when they share a path or a short id.
The reader shows the summary and notes of each held version.
When the active version has a path, its link appears beside the command above the reader.
The notes identify moves, conflicts and changes of the executable flag, even when the texts match.
The other conflicts, refused objects and undelivered versions follow as text.

Review compares the accepted text with the held text. A held forget removes the accepted text.
Without a readable baseline, the reader shows the whole readable held text and explains why.
For a removal without a baseline or an unreadable held body, the reader gives the reason alone.
Invalid UTF-8 makes that side unreadable in the wiki.

Click the command to select `memcore accept <version>` for the active version.
When several versions wait, a second command below the reader names all of them.
Both commands use full ids. The wiki runs neither. Only you run `memcore accept`, at a terminal.

### Comparison controls

Review and History each have one reader with its own scroll area.
The reader counts added and removed lines as it loads each comparison. It omits unknown counts.
History shows a total when all counts are known and the comparisons cover separate documents.
Review and split groups omit totals because changes can overlap.

**Split** aligns the texts in two columns. **Unified** shows numbered lines in one column.
Both views let you unfold unchanged lines and move between changes.
For a plain unified patch, use `memcore review` or `memcore history --version <id>` at the terminal.

When the comparison is too narrow or either text exceeds the [limits](#the-limits), the reader disables Split.
In Split, focus the comparison and press Down or Up to move between changes.
Where **Rendered** is available, you can read formatted Markdown. Links and images stay inert.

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
- The readers treat names and source lines as text. Formatted comparisons never activate links, images or HTML. Version shows Markdown as source. The wiki supplies no write callbacks.
- The raw text is `text/plain` with `nosniff`, so a browser never renders it as HTML or runs it.
- The id of a heading starts with `user-content-`, so a heading never takes an id of the page.
- The [limits](#the-limits) bound Prism at 256 KiB and Split at 1 MiB per text. Each allows at most 10,000 lines. One article renders at most 10,000 line spans.

## What stays possible

- A browser extension with access to every site reads each page.
- A local program of your own user reads the wiki over HTTP. It can already read the files of the store folder.
- A local program of another user reads the wiki over HTTP, though it cannot read the private store folder.
- Anyone who can read the local wiki can read earlier text in History, even after a forget. After a purge, a history read gives the version's metadata and reports the purge.
- A fault in a browser can break a rule above.
