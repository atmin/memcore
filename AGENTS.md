# memcore: conventions for agents

Read [README.md](README.md) first. It indexes the design docs and the skills.

## Work

- Plan a change with the [plan](skills/plan/SKILL.md) skill. Build an approved plan with the [build](skills/build/SKILL.md) skill.
- Write every reply and every document by the [voice](skills/voice/SKILL.md) skill, with the terms of the [glossary](docs/glossary.md).
- Keep the docs current truth. When behaviour changes, the same plan updates the affected docs.
- Push only when the person says so.

## Code

- memcore is one Go module, and it builds with `CGO_ENABLED=0`.
- `cmd/memcore` holds the entry point. `internal/` holds one package for each part in [Architecture](docs/architecture.md): `commands`, `store`, `sqlstore`, `readers`, `guards`, `thinking`, `ui`, `wiki`, `archive`, `bucket`, `sealed` and `mailbox`. `store` holds the rules of the layout, and `sqlstore` holds the database. The files of `internal/commands` carry no prefix for the store.
- The store is one SQLite database in `internal/sqlstore`, in the folder `$MEMCORE_HOME` or `~/.memcore`. It is the only store. These commands use it: `orient`, `show`, `history`, `search`, `remember`, `revise`, `forget`, `purge`, `move`, `draft`, `post`, `wait`, `stats`, `reflect`, `verify`, `review`, `ui`, `accept`, `import`, `export`, `init` and `join`. The hidden commands `sync` and `hook` use it too. Each of them apart from `init`, `join` and `purge` starts `sync` in a detached process at its end, and so does `hook` apart from `hook tool`. It starts one when the store has the file `bucket.json`, or when the machine holds transcripts: the folder `projects` of Claude Code, or the sessions of Codex. It starts none when a sync started or ended less than 30 seconds ago. With a bucket, the purge of a body holds the sync lock through a fetch, the local purge, a second fetch and a delivery. Each command of the store appends its event to the use log `log.jsonl` in the folder of the store, which no sync sends. `sync`, `serve` and a `hook tool` that reads no document append none. `show`, `remember`, `revise` and `forget` log the id of their document, and `stats` counts by that id. `stats` and `reflect` read the use log `log.jsonl` of the store. The files `reflect.jsonl` and `answers.jsonl` in the folder of the store hold the records and the answers. No sync sends them. Only the person runs a reflect pass, and a pass holds the lock `reflect.lock` in the folder of the store. A removal of a session drops its records from `reflect.jsonl`, and each sync tries the drop again. `post` holds the lock `post.lock` in the folder of the store from before it reads the note to after it writes, so two posts on one machine never read the same head.
- `internal/wiki` holds the wiki: an HTTP server that only reads, and its page. The hidden command `serve` is the resident memcore. It serves the wiki of the store on port 6362 of `127.0.0.1` and of `::1`, and holds the lock `serve.lock` in the folder of the store. The file `port` in the folder of the store, or `MEMCORE_PORT`, names another port, and `MEMCORE_PORT` wins. `serve` never takes another port by itself. When another program holds the port, it writes the cause to `serve.error`, and `ui` prints it. The server answers only GET and HEAD, and sends no CORS header. It refuses another `Host`, and a request that `Sec-Fetch-Site` marks as `cross-site` or `same-site`. It answers such a request only when it is a GET that loads a whole tab. Every answer carries a strict Content Security Policy. The page cleans each Markdown document with DOMPurify, and highlights code with Prism after the cleaning. The prefix `/-/` holds the pages of memcore itself, and the store refuses a write to a path that starts with `-/`. At its end, each command of the store that succeeds starts `serve` in a detached process. `help`, `sync`, `serve` and `hook tool` start none. This automatic start skips a store with no `memory.db`, and waits while the mark `serve.stopped` exists. It also waits until 30 seconds after the last start. It sends no request to the resident memcore. A new `serve` asks the running one for its version and its store at `/-/version`, and replaces it when the version differs. Only the person runs `ui`. `ui [<address>]` opens the wiki in the default browser, and removes the mark. `ui --stop` stops the resident memcore, and writes the mark. An address of the scheme `memcore` names a page: `memcore:///<path>` a document or a folder, and `memcore://app/<path>` the page `/-/<path>`. Every other host is an error. `ui --install` registers the scheme. On macOS, it writes memcore.app as an AppleScript applet from `osacompile`, and signs it ad hoc. On Linux, it writes a desktop entry. Its launcher sets `MEMCORE_HOME` and `MEMCORE_PORT` when the call of `ui --install` has them set.
- `internal/archive` holds the archive of transcripts: `archive.db` in the folder of the store. It holds the trimmed and redacted lines of each transcript, an FTS5 index of their text, and the state of the sync of transcripts. A transcript rests when no source file of it changed in the last 10 minutes. Each transcript that rests travels whole as one sealed object under `session/`, and again after it grew. Each run of `sync` runs three parts in order. First, the bucket work of the rows runs under `sync.lock`. Second, one archive pass runs under its own lock, `archive.lock`. Third, the transcript work runs under `sync.lock` and `archive.lock`: a fetch of `removed/` and `session/`, and then a delivery. The transcript work runs only after a row sync that did not stop, and after a pass that read every source file. A store with no bucket skips the bucket work and the transcript work. A fetch merges each transcript into its family, and a machine keeps only the transcripts that no other transcript covers. Only the person runs `purge session:<id>`. It removes the family of the session: each transcript whose key has the same root. It cleans the files of the store before any request. With a bucket, it then runs the archive pass and the transcript work once. That work deletes the objects of the family, and puts a removal object under `removed/`, which stays for good. Each machine that knows a removal refuses the family, and deletes each object of it that it meets. A machine that was offline can still put such an object later, and no machine prevents that. `search <words>` searches the documents and then the transcripts. `search --memory <words>` searches only the documents, and `search --transcripts <words>` only the transcripts. `show session:<id>` prints one transcript. `--from` and `--to` cut it by time, and `--who` keeps the lines of a speaker. `import --transcripts <dir>` reads a folder in the layout of the transcripts of the old git store into the archive, and only the person runs it.
- CLI scope lists and wiki history lists use one read transaction each. They read version metadata, known parent metadata and held state. The CLI still reads bodies for line counts in a document list. Scope and exact path lists sort by write time descending, then by full version id ascending. A document list puts each child before its parents.
- Git Ribbon supplies `textdiff` for CLI counts and patches, and `viewer` for the whole wiki’s theme and readers. Serve the eleven release files unchanged. Keep the hashes and checks in [the file list](internal/wiki/static/README.md#update-a-file) current.
- Review shares one response between the header count and `mountComparison`. Show each summary once in the reader. Use full version ids for the commands. Only the person runs `accept` at a terminal.
- History uses one `mountInspector`. Keep the path in the header fixed to the route. Put the controls in `actions` and the reason in `entry.message`. Group changes by document id and follow first parents. Compare competing changes separately. Disable automatic totals for split groups and Review. Read each requested endpoint separately and check both ids. Keep bodies out of browser history. The wiki shows earlier text of forgotten documents while the store holds those bodies.
- A skill, a script and a conventions file wait for the accept of the person. `review` lists what waits, and only the person runs `accept`. The folder `files` in the folder of the store holds each accepted skill and script, and `~/.local/bin` links each accepted executable script into it. `accept`, `import`, `join`, `purge` and each run of `sync` write that folder. No command reads it as input.
- `internal/bucket` gives the five requests of the sync on an S3 bucket or a local folder.
- `internal/sealed` holds the keys and the sealed objects of the sync.
- `internal/mailbox` delivers, fetches and compacts the rows of the store through a bucket, and delivers and fetches the transcripts of the archive. It runs behind `sync`.
- Use the standard library first. A new dependency is an open question in the plan.
- memcore runs no git, and links no git library.
- Wrap each error with its context: `fmt.Errorf("<what failed>: %w", err)`.

## Tests

- Write the tests of a step before its code. Use table-driven tests where cases repeat.
- No test calls a real agent. Tests replace the headless agent, `thinking.Run`, with a fake.
- Checks with a real agent live in `scripts/`, and run by hand. `go test` never runs them.
- The tests of the page of the wiki live in `internal/wiki/js`. `node --test` runs them, with no npm and no `package.json`. The test of both Git Ribbon exports locates the release with `go list -mod=readonly`. Use only the temporary store and address of `go run ./scripts/wiki-check` for browser checks.
- The tests of `internal/commands` set the process environment, so `t.Parallel()` cannot run them. `TestMain` runs each top-level test in its own process instead, `MEMCORE_TEST_PROCS` at a time. `MEMCORE_TEST_PROCS=1` runs them all in one process.

## Verification

Run the checks from the root of the repo. Each command must pass, and `gofmt -l .` must print nothing.

The step checks run while a step is built, and before its commit. They run only the tests of the step:

    gofmt -l .
    go vet ./...
    go test -run '<the tests of the step>' <their packages>
    node --test 'internal/wiki/js/*.test.js'
    CGO_ENABLED=0 go build ./cmd/memcore

The full checks run every test. They run in the background during the review of each commit, and on the final commit of a branch, before a merge or a push:

    gofmt -l .
    go vet ./...
    go test ./...
    node --test 'internal/wiki/js/*.test.js'
    CGO_ENABLED=0 go build ./cmd/memcore

A step that changes a helper of many tests, such as `run`, runs the full checks as its step checks.

## Worktree

Create the worktree next to the main checkout, as `~/dev/memcore-<slug>`. Go shares its module cache, so a worktree needs no other setup.

## Commits

Write one line with no body: `<type>: <imperative subject>`, as in Conventional Commits.
