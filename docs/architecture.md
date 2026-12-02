# Architecture

memcore is one Go executable. It runs the installed git, so it ships no git of its own.

## Parts

1. **Commands.** The `memcore` command line. Its output, such as the output of `orient`, is plain text that an agent reads.
2. **Store.** The memory repo, its indexes and the transcripts branch. memcore changes the store only through the installed git.
3. **Readers.** Two adapters, one for the JSONL of Claude Code and one for the JSONL of Codex. They convert each format into one trimmed conversation format. A snapshot reads a compressed session of Codex with the module `github.com/klauspost/compress`, in pure Go. The readers also read the auto-memory of Claude Code, and find the directory behind each of its project folders.
4. **Guards.** Redaction, `verify`, the write lock, the confirmation behind `push`, and the check of the files that an agent pushes.
5. **Thinking.** The work that needs judgment: a reflect pass extracts your corrections from a transcript, and judges each one. memcore ships no model. It runs your agent headless for this work, with no tools, no settings and no transcript. Only one file knows the agent, Claude Code, so another agent is one more file. The commands give thinking the text, and thinking imports nothing of them.
6. **UI.** The server and the page of `memcore ui`. It imports nothing of the commands: they give it the data, and run its actions. The page embeds six vendored files, pinned by SHA-256: marked, DOMPurify, pele, Preact, the hooks of Preact and htm. Preact renders Review, Browse and the finder, with no build step. The window is a native window of glaze, which reaches AppKit and WebKitGTK through purego, with no cgo. Its loop runs on the main thread, which `main` locks, and the server runs beside it. The page talks to the server over HTTP only.

Redaction stays local, with patterns and entropy.

Thinking has three costs:
- A reflect pass spends the limits of the plan of your agent, or its tokens.
- Redacted text leaves your machine, for the provider of your agent.
- With several agents, one provider can see the sessions of another.

## Git

memcore runs the installed git. It needs rebase with autosquash, git plumbing, and your credential helpers and SSH keys. So a git library is not enough. Everyone who runs coding agents already has git.

## Concurrency

Several sessions and worktrees can call memcore at the same time. Reads take no lock. A reflect pass writes only its records, so it takes no write lock, and one lock of its own keeps a second pass out. Each write takes one short lock on the memory repo. `inbox` and `push` fetch at once, and rebase the review queue onto the fetched tip under the write lock. The queue of the window fetches the same way, so it takes the write lock too.

## Local state

- Local state lives under `.git/memcore/`, and memcore never commits it. It holds:
  - the write lock;
  - the use log, `log.jsonl`, with one line per call of memcore and no standard input;
  - the checkout of the accepted history, a worktree of the remote-tracking branch;
  - the marker of a remote that lost accepted commits;
  - the state of snapshots, `snapshot.json`, with the time of the last one, and the private index of the transcripts branch;
  - the record of the import of auto-memory, `import.json`, with the outcome of each file;
  - the record of what `init` added to the settings of Claude Code, `init.json`, and a copy of each original file;
  - the log of background work, `background.log`;
  - the newest date of each chain of the review queue, `changed.json`, for the automatic push;
  - the record of an automatic push whose commits may still be in the queue, `autopush.pending`;
  - the lock of a running automatic push, `autopush.pushing`, and the mark of its last start, `autopush.started`;
  - the records of the reflect passes, `reflect.jsonl`, with one line for each judged file of the transcripts branch, and the lock of a running pass, `reflect.lock`;
  - the answers of the corrections, `answers.jsonl`, with one line for each answer;
  - the state of the server of the window, `ui.json`, with its port and its token at mode `0600`, and its lock, `ui.lock`;
  - the heading of the last post that `wait` printed, one file for each participant and note, as `waits/<participant>/<path of the note>` at mode `0600`.
- The tool hooks of Claude Code run after every call of `Bash`, `Read` and `Grep`. So a tool call that reads no document logs no line, and starts no git process.
- memcore keeps each commit that the use log names under `refs/memcore/seen/`. So no fold and no garbage collection loses a version that a session saw. A reflect pass reads the memories at these commits. memcore never pushes these refs.

## Release

- A push to `main` and each pull request run the full checks on GitHub Actions, in the workflow `test`. It only reads the repo.
- A push of a `v*` tag runs the full checks on GitHub Actions. Then it builds memcore for darwin and linux, each on arm64 and amd64, with `CGO_ENABLED=0`.
- The workflow makes a GitHub Release of the tag with six executables and `SHA256SUMS`. macOS gets one build for each processor, `memcore-darwin-<processor>`.
- Linux gets two builds for each processor: the glibc build, `memcore-linux-<processor>-glibc`, and the static build, `memcore-linux-<processor>-static`, built with `-tags nonative`. The install script picks the glibc build only where the glibc loader exists.
- The glibc build holds the native window, which loads WebKitGTK through the glibc loader. The static build has no native window, so it opens the browser window, and it runs on any Linux. A tag with a `-` makes a prerelease. The install script skips it, unless `MEMCORE_RELEASE_URL` names the download folder of that tag.
- The build sets the version to the tag, with `-ldflags -X`. So `memcore version` names the release.
- A separate job, `publish-homebrew`, runs after the release job, and only for a stable tag. It publishes the Homebrew formula of the release to the tap `atmin/homebrew-tap`, which Homebrew names `atmin/tap`.
- The job downloads `SHA256SUMS` from the published release, and renders `Formula/memcore.rb` from it. The formula pins the source URL and the SHA-256 of each download. It covers two operating systems, each on arm64 and amd64. macOS uses `memcore-darwin-<processor>`, and Linux uses `memcore-linux-<processor>-glibc`. It skips the static builds.
- The secret `HOMEBREW_TAP_TOKEN` in `atmin/memcore` holds a fine-grained token with Contents read and write on `atmin/homebrew-tap` alone. Only the tap checkout and its push use it. The job needs no other write access, and its built-in token only reads. To rotate the token, create a new one with the same scope before the old one expires, then replace the secret. The branch rules of the tap must let the token's identity push to the default branch.
- The job pushes a commit of `Formula/memcore.rb` only. It skips a tag that is older than the latest release of GitHub, and it keeps a newer tap. It retries a lost push race three times.
- When checkout or push fails, check the token's expiry, its permissions and the branch rules of the tap. Then rerun only the failed job. When GitHub reports an older release as the latest, the job fails after a short wait. Correct the latest release on GitHub first, then rerun the failed job.
- The site `memco.re` is the folder `site/` with the icon of the window. A push to `main` that changes it deploys it to GitHub Pages. The site serves the install script at `/install`, and the uninstall script at `/uninstall`.
