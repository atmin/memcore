# Wiki

The wiki shows the documents of the store in the default browser. It lets you read, follow links and search. It also shows what waits for your accept. It writes nothing.

The wiki shows documents only. The transcripts stay at the terminal, with `search` and `show session:<id>`.

## The server

The package `internal/wiki` holds an HTTP server that only reads. It answers GET and HEAD, and every other method gets the status 405.

The server needs no token and no cookie. Any program on the machine can read the wiki over HTTP, as any user of the machine. The store folder has the mode `0700`, so another user of the machine cannot read its files. That user can read the wiki. A machine with several users must treat the wiki as open to all of them.

A document has the address `http://localhost:6362/<path>`, with the path that `show` takes. The address of the root ends in `/`.

The prefix `/-/` holds the pages of memcore itself: the search at `/-/search`, and the review at `/-/review`. The store refuses a write to a path that starts with `-/`, so no document has an address under the prefix.

The server gives the page five answers under the prefix:
- `/-/api/page?path=<path>` gives the content of a path: the text of a document, or the lines of a folder. A line of a folder carries `"folder": true`.
- `/-/api/search?q=<words>` gives the best 50 documents that hold every word, with the cut of the text that matches. [The search of the documents](interface.md#the-search-of-the-documents) states the rank. With `prefix=1`, the last word also matches as a prefix, so `wik` matches `wiki`.
- `/-/api/paths` gives the path of each document that has a page, of each level and of each topic folder. A folder carries `"folder": true`.
- `/-/api/review` gives what `review` prints. Each held version comes with its path, its version id of 12 characters, its first line and its notes. It also comes with two texts, the accepted one and the held one, and no diff. Each other block of `review` comes as its text.
- `/-/version` gives the version of memcore and the store that it serves.

## The page

A document whose path ends in `.md` is Markdown. The page renders it, and turns each `[[name]]` link into a path.

Each link to a page of the wiki holds an address of the scheme `memcore`. That covers the links of the header, of a body, of a folder, of a menu, of the search and of the box of Cmd+K. So a copy or a bookmark of a link names no port. A link of a body with a query, or to a place in the same page, keeps its HTTP address. A click on a link of the scheme opens its HTTP address in the same browser:
- A plain click opens it in the same tab.
- A click with Cmd on macOS, or Ctrl on another system, or with the middle button, opens it in a new tab.
- A click with Shift or Alt goes to the browser as it is. The browser gives the address to the application of `ui --install`, which opens the default browser.

Any other document, such as a script, shows as its plain text in one box. Its `[[name]]` patterns stay as they are.

A level, a kind folder and a topic folder show their index lines. A skill folder, a folder inside a skill and a folder `bin` with only helpers list their files. So every folder of the path of a shown document has a page.

The page embeds two vendored files, pinned by SHA-256: marked and DOMPurify. memcore fetches no file at run time, so the wiki works offline.

The page is plain JavaScript with no build step. `nav.js` is an ES module with the pure functions of the page. They give the paths, the rows of a tree and its keys. They also give the fuzzy match and the rows of the box of Cmd+K. `diff.js` is an ES module with the diff of the review page. It ports the diff of `review`, and a table of cases in `internal/wiki/js` pins the two to the same lines. `node --test` checks both modules with the tests in `internal/wiki/js`, with no npm. `wiki.js` imports them, and builds the page.

`wiki.js` reaches the diff only through `renderDiff` of `diff.js`. So a diff library can replace that one module, and keep its tests. Such a library is a new dependency. It is vendored, pinned by SHA-256, and served from the origin of the wiki, as DOMPurify is.

## Navigation

The path at the top of each page is a row of crumbs, one for each folder above the page. The name of a document is plain text.
- A click on a crumb opens a menu of its folder. The first row names the folder and opens its page. The lines of the folder follow, in the order of the server.
- Each folder in the menu opens in place, as a tree. Its lines load on its first opening.
- On the page of a folder that holds folders, a last crumb `›` opens a tree of those folders only.
- A click outside the menu closes it.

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

## The review page

The review page at `memcore://app/review` shows what `review` prints. A held version is a version of a skill, a script or a conventions file that no accept covers yet.
- Each held version shows its first line, a link to its document, and its notes.
- Its diff against the accepted version follows, in the unified format with 3 kept lines. `diff.js` computes it in the page from the two texts.
- Each line of the diff is text, with a colour for an added line, a removed line and a hunk line. No line of a held version enters the page as HTML.
- Below the diff, a line `memcore accept <version>` waits to be copied. One click selects the whole line. With two or more held versions, the page also starts with one line that accepts all of them.
- The conflicts, the objects that the last sync refused, and the undelivered versions follow as text.

The review shows no button and no form, and the page sends no request that writes. The crumbs of the header keep their buttons, which only open menus. Only you run `accept`, at a terminal.

The header of each page links to the review page. It shows `Review (<n>)` when `n` versions are held.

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
- Every other host is an error. The error names the address with three slashes.

`show` prints the document of a link, as `memcore show memcore:///work/shop/notes/example.md`. It takes no page of `app`, no root, no folder, no query and no fragment. For the root, a level or a topic folder, it takes the link of the index, as `memcore:///work/shop/README.md`. The wiki keeps its own queries and fragments, and opens the root and each folder.

A top folder named `app` has the address `memcore:///app`, so no folder collides with the host `app`.

A link of the scheme holds no port. So the setting for another port breaks no such link.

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

## What stays possible

- A browser extension with access to every site reads each page.
- A local program of your own user reads the wiki over HTTP. It can already read the files of the store folder.
- A local program of another user reads the wiki over HTTP, though it cannot read the private store folder.
- A fault in a browser can break a rule above.
