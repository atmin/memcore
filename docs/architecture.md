# Architecture

memcore is one Go executable, built with `CGO_ENABLED=0`. It holds SQLite inside, so it needs no other program. It runs no git.

## Parts

Each part is one package of `internal/`, and `cmd/memcore` holds the entry point.

1. **Commands** (`commands`). The `memcore` command line. Its output, such as the output of `orient`, is plain text that an agent reads. The hidden commands `sync`, `serve` and `hook` live here too.
   The commands choose the versions, names and notes. Git Ribbon’s `textdiff` package counts changed lines and prints unified patches for history, review and settings previews.
2. **Store** (`sqlstore`, `store`). `sqlstore` holds the documents as immutable versions in one SQLite file, `memory.db`, with the rows of every machine. `store` holds the rules of the layout: levels, kinds, the frontmatter of a memory, the lines of an index and the posts of a note. See [Store](store.md) and [Layout](layout.md).
3. **Archive** (`archive`). The transcripts of the agents, trimmed and redacted, in the SQLite file `archive.db`. It holds an FTS5 index of their text, and the state of their sync. See [Transcripts](transcripts.md).
4. **Sync** (`bucket`, `sealed`, `mailbox`). `bucket` makes the five requests on an S3 bucket or a local folder. `sealed` holds the keys and the sealed objects. `mailbox` delivers, fetches and compacts the rows, and delivers and fetches the transcripts. See [Sync](sync.md).
5. **Readers** (`readers`). Adapters for the files of agents. They read the JSONL of Claude Code and the JSONL of Codex, and convert each into one trimmed conversation format. They read a compressed session of Codex with the module `github.com/klauspost/compress`, in pure Go. They also read the auto-memory of Claude Code.
6. **Guards** (`guards`). Redaction, the checks of `verify`, the filter for a likely secret, and the confirmation at your terminal that refuses an agent.
7. **Thinking** (`thinking`). The work that needs judgment: a reflect pass extracts your corrections from a transcript, and judges each one. memcore ships no model. It runs your agent headless for this work, with no tools, no settings and no transcript. Only one file knows the agent, Claude Code, so another agent is one more file. The commands give thinking the text, and thinking imports nothing of them.
8. **Wiki** (`wiki`). The HTTP server that shows the store in a browser, and its page. The server only reads. It imports nothing of the commands, which give it the data. The page embeds three vendored files, marked, DOMPurify and Prism, pinned by SHA-256.

   The wiki serves eleven files from `github.com/atmin/git-ribbon/viewer` unchanged from its own origin.
   Git Ribbon supplies the theme for every page and draws the comparisons, tree, timeline and version list.
   The executable runs no Git command and links no Git library.

   `wiki.js` loads the page. It uses `nav.js` for navigation and `tokens.js` for highlighting.
   In `review.js`, one reader shows all held versions from the same response that supplies the header count.

   History reads metadata in one transaction. `history-model.js` groups selected changes by document id and follows first parents.
   `history-reader.js` reads each requested endpoint separately and checks both ids.
   `history-view.js` gives the inspector its controls and keeps the path in the header fixed to the route.
   The browser entry holds the selection and the inspector’s reading position. It holds no document text.
   Git Ribbon counts changed lines as it reads the comparisons. The wiki disables totals for split groups and Review.
   See [Wiki](wiki.md#the-files-of-the-page).

9. **UI** (`ui`). The icon of memcore, and the opener that sends a link of the wiki to the default browser.

The three direct dependencies are `modernc.org/sqlite` in pure Go, `github.com/klauspost/compress` and `github.com/atmin/git-ribbon`. The standard library does the rest, including the requests to the bucket and the encryption of an object.

Redaction stays local, with patterns and entropy.

Thinking has three costs:
- A reflect pass spends the limits of the plan of your agent, or its tokens.
- Redacted text leaves your machine, for the provider of your agent.
- With several agents, one provider can see the sessions of another.

## Writes

A write command reads the heads of the store once, and writes them with the indexes into a temporary tree. It applies the change to that tree, and runs the checks of [Interface](interface.md) there. Then it stores the new versions in one SQLite transaction. A check that fails stores nothing, and the tree goes away. So the stored state that a write checks never holds a fault that the checks name. Two writes at the same time each check their own tree, so together they can still leave a dead link.

## Concurrency

Several sessions and worktrees can call memcore at the same time. A read takes no lock beyond the locking of SQLite. Each lock below is a file in the folder of the store. A process that finds a lock held skips its work or waits a short time, as noted.
- `sync.lock` holds the bucket work of one sync, and `init` and `join` take it too. A second sync ends at once.
- `archive.lock` holds one archive pass. The transcript work of a sync holds it together with `sync.lock`.
- `post.lock` holds a `post` from before it reads the note to after it writes. So two posts on one machine never read the same head.
- `files.lock` holds the update of the folder `files`. A second writer waits.
- `init.lock` holds `init` and `join`, so two of them never seed one voice skill.
- `reflect.lock` holds a running reflect pass, and keeps a second pass out. A pass writes only its own records, so it takes no other lock.
- `serve.lock` holds the one resident memcore of the store.

A command of the store starts `sync` in a detached process when it ends, and so does a hook other than `hook tool`. It starts none when a sync started or ended less than 30 seconds ago. It starts none for a store with no bucket and no transcripts on the machine. `sync` holds `sync.lock` through a fetch and a delivery, so a command never waits for the network. With a bucket, the purge of a body holds `sync.lock` through a fetch, the local purge, a second fetch and a delivery.

A command that succeeds also starts the resident memcore, the process that serves the wiki. It waits while the mark `serve.stopped` exists, and until 30 seconds after the last start.

## Local state

The folder of the store is `~/.memcore`. `MEMCORE_HOME` names another folder. memcore never writes the folder through git. It holds:
- the store, `memory.db`, and the archive, `archive.db`;
- the use log, `log.jsonl`, with one line per call of memcore and no standard input. No sync sends it;
- the records of the reflect passes, `reflect.jsonl`, and the answers of the corrections, `answers.jsonl`. No sync sends them either;
- the folder `files`, with each accepted skill and script as a file. `~/.local/bin` links each accepted executable script into it;
- the connection to the bucket, `bucket.json`, and the root key, `root.key`;
- the marks and the log of the sync: `sync.started`, `sync.ended` and `sync.log`;
- the record of the import of auto-memory, `automemory.json`;
- the record of what `init` added to the settings of Claude Code, `init.json`, with a copy of each original file;
- the heading of the last post that `wait` printed, one file for each participant and note, as `waits/<participant>/<path of the note>`;
- the files of the resident memcore: `port`, `serve.started`, `serve.stopped` and `serve.error`;
- the locks above.

The tool hooks of Claude Code run after every call of `Bash`, `Read` and `Grep`. So a tool call that reads no file of the folder `files` logs no line.

## Release

- A push to `main` and each pull request run the full checks on GitHub Actions, in the workflow `test`. It only reads the repo.
- A push of a `v*` tag runs the full checks on GitHub Actions. Then it builds memcore with `CGO_ENABLED=0` for each target: macOS and Linux, each on arm64 and amd64.
- Each target gets one static executable, `memcore-<os>-<arch>`. It runs on any system of its kind, with no library and no native window. The wiki opens in the default browser.
- The workflow makes a GitHub Release of the tag with four executables and `SHA256SUMS`. A tag with a `-` makes a prerelease. The install script skips it, unless `MEMCORE_RELEASE_URL` names the download folder of that tag.
- The build sets the version to the tag, with `-ldflags -X`. So `memcore version` names the release.
- A separate job, `publish-homebrew`, runs after the release job, and only for a stable tag. It publishes the Homebrew formula of the release to the tap of memcore.
- The job downloads `SHA256SUMS` from the published release, and renders `Formula/memcore.rb` from it. The formula pins the source URL and the SHA-256 of each download. It covers two operating systems, each on arm64 and amd64.
- The secret `HOMEBREW_TAP_TOKEN` holds a fine-grained token with Contents read and write on the tap alone. Only the tap checkout and its push use it. The job needs no other write access, and its built-in token only reads. To rotate the token, create a new one with the same scope before the old one expires, then replace the secret. The branch rules of the tap must let the token's identity push to the default branch.
- The job pushes a commit of `Formula/memcore.rb` only. It skips a tag that is older than the latest release of GitHub, and it keeps a newer tap. It retries a lost push race three times.
- When checkout or push fails, check the token's expiry, its permissions and the branch rules of the tap. Then rerun only the failed job. When GitHub reports an older release as the latest, the job fails after a short wait. Correct the latest release on GitHub first, then rerun the failed job.
- The site `memco.re` is the folder `site/` with the icon of memcore. A push to `main` that changes it deploys it to GitHub Pages. The site serves the install script at `/install`, and the uninstall script at `/uninstall`.
