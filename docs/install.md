# Install

Install memcore on macOS or Linux with Homebrew or with the shell installer. Choose one method.

**Homebrew**

```
brew install atmin/tap/memcore
```

**Shell installer**

```
curl -fsSL https://memco.re/install | sh
```

After either method, check which executable your shell will run.

```
command -v memcore
```

For Homebrew, the expected path is `bin/memcore` under the directory printed by `brew --prefix`.
For the shell installer, the expected path is `~/.local/bin/memcore`.
If the path differs, fix your shell's `PATH` before running `init`.

Then set up the machine. This step is the same for both methods.

```
memcore init
```

## The executable

### Homebrew

The formula pins the URL and the SHA-256 of the executable for your system and processor, and Homebrew checks the SHA-256 on download. To update, run `brew upgrade atmin/tap/memcore`.

The desktop application is optional with Homebrew. To add it, run `memcore ui --install` after `brew install` and after each `brew upgrade`. Then the application uses the upgraded executable.

The launcher of the application records the resolved path of the executable, which names a version in the Homebrew Cellar. After an upgrade, `brew` may already have removed the old path, and the run records the path of the new version, which repairs the launcher.

### Shell installer

The install script downloads the executable of the latest release for your system and processor into `~/.local/bin`. It supports macOS and Linux, each on arm64 and amd64. One static build serves every Linux. It checks the SHA-256 of the download against `SHA256SUMS` of the release, and refuses a download that differs. It needs no `sudo`. Read it before you run it, with `curl -fsSL https://memco.re/install`. To update, run `curl -fsSL https://memco.re/install | sh` again.

Then the install script runs `memcore ui --install`, which adds the application of the wiki. When the application fails to install, the install script warns and still installs memcore. Then open the wiki with `memcore ui`.

### The desktop application

`memcore ui --install` adds the application of the wiki. The application opens the wiki in your default browser, and shows no window of its own.

- On macOS, it writes `memcore.app` in `~/Applications` as an AppleScript applet, and signs it ad hoc. Spotlight and the Finder open it.
- On Linux, it writes a desktop entry and an icon under `~/.local/share`, or under `XDG_DATA_HOME` when it is set.

Both systems register the scheme `memcore`, so a link such as `memcore:///dev/notes/design` opens that document in the wiki.

The application runs a launcher. The launcher runs the executable that `memcore ui --install` resolved, with the `PATH` of the install, because an application gets no shell profile. It sets `MEMCORE_HOME` and `MEMCORE_PORT` only when the install had them set. After a shell install, the executable is `~/.local/bin/memcore`, so an update of memcore updates the application too. After a move of the executable, run `memcore ui --install` again. To remove the application, run `memcore ui --uninstall`.

### From source

You can also build memcore from source with Go 1.27.1. Clone the memcore repo, and run this command in it:

```
CGO_ENABLED=0 go build -o ~/.local/bin/memcore ./cmd/memcore
```

To update a build from source, pull the repo and build again. Then run `memcore ui --install`, so the launcher names the new build. `memcore version` names the build that runs: the tag of a release, or `dev` for a build from source. It adds the commit of the build when the build records one.

### Before you run `init`

memcore needs no other program at run time. A reflect pass needs Claude Code on `PATH`, logged in, because it runs your agent headless.

Homebrew does not use `~/.local/bin`, but `sync` and `accept` link the accepted scripts onto `~/.local/bin`, with either method. Put `~/.local/bin` on `PATH` to run them.

## `memcore init [<bucket>]`

You can run `init` again safely. Without a bucket, it sets up one machine. It:
- **Creates the store.** The store is one SQLite database in `~/.memcore`. The variable `MEMCORE_HOME` names another folder. A new store gets the voice skill, which `init` accepts at once.
- **Imports auto-memory.** `init` imports each file of the auto-memory of Claude Code as a memory, at its project's level. It makes one write per project. It skips `MEMORY.md`, the index of auto-memory, so a fact that only that index holds stays out. A file that fails a check stays out, and `init` lists it with its reason. When every file is in, or you accepted the rest at the terminal, `init` turns auto-memory off.
- **Connects your agents.** For Claude Code, `init` adds five hooks to `~/.claude/settings.json`. It denies edits under the folder of the store, and the commands `accept`, `purge` and `ui`, which only you run. See [Interface](interface.md). Before it changes the settings, it shows the diff and asks once. It keeps a copy of the original under `init/` in the folder of the store.
- **Names the import of an earlier store.** When `~/memory` holds a git repo, `init` prints the three commands that import it. It runs none of them.

Each file of auto-memory becomes a memory at the level of its project, and keeps its session. `MEMORY.md` is only the index of those files, so `init` skips it, with any fact that it holds alone. A fact that two projects hold stays twice, once at each project.

A second run adds only what is new: new files of auto-memory, and each missing hook. Two flags help you try `init` and leave it:
- `memcore init --dry-run` prints the change of the settings, and makes none. It needs `MEMCORE_HOME`, and it asks nothing, so an agent may run it too.
- `memcore init --undo` removes what `init` and `join` added to the settings, and keeps every later change. It names an addition that you changed since, and leaves it.

### Connect a bucket

A bucket connects the machines of one person. It holds sealed objects that the bucket cannot read. See [Sync](sync.md). Give `init` the bucket on the first machine:

```
memcore init /absolute/path/to/folder
memcore init https://<endpoint>/<bucket>[/<prefix>] --region <region> [--path-style]
```

- An absolute path names a folder, such as a shared disk. A URL names an S3 bucket.
- An S3 bucket takes its keys from `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`.
- The bucket must be empty, and must keep no old versions of its objects. A purge cannot remove a body from a bucket that keeps them.
- `init` prints the root key once. Keep it where you keep your passwords, because `memcore join` asks for it on another machine.
- `init` then delivers every row of the store.

On a store that holds a root key, `init <bucket>` fills a new empty bucket again, and prints no key.

## `memcore join <bucket>`

`join` connects a machine to the bucket of another machine. Run it once on each later machine, in place of `init <bucket>`. It takes the bucket as `init` does. It reads the root key from standard input: paste it and end the input with Ctrl-D, or pipe it in.

```
memcore join <bucket> < root-key.txt
```

`join` refuses a root key that opens no key object of the bucket. It fetches every row, and sets up Claude Code as `init` does. It seeds no voice skill, because the voice skill arrives with the rows. The rows that the store held before go out at the next sync.

## A second machine

1. Install memcore on the machine.
2. Run `memcore join <bucket>` with the root key of the first machine.
3. Open a new session of your agent. It sees the same memory.

The machines then stay in step by themselves. A document that two machines changed at the same time ends in a conflict, which `memcore review` lists. See [Store](store.md).

## Import a git memory repo

An earlier memcore kept memory in a git repo, in `~/memory` by default. Import it into the store once. Run these commands yourself. No agent runs them.

1. With the old build, run `memcore init --undo`. It removes the hooks and the deny rules that the old build recorded. Do this before the new executable replaces the old one. Otherwise the new build does not know those hooks, and an uninstall leaves them.
2. Remove each link in `~/.local/bin` that points into `~/memory/.git/memcore/accepted`. The new build treats such a link as foreign, and leaves it.
3. Install the new build, and run `memcore init`.
4. Read the source tree before you import it. `import` accepts each skill, script and conventions file at once, so none of them waits in `memcore review`. Then import the documents:

   ```
   memcore import ~/memory
   ```

   It reads the tree of Markdown files, and prints a report. The folder `files` then links each script onto `~/.local/bin`.
5. Add a worktree of the transcripts branch, which holds the old transcripts. Use a new folder in place of `<dir>`:

   ```
   git -C ~/memory worktree add <dir> transcripts
   ```
6. Import the transcripts into the archive:

   ```
   memcore import --transcripts <dir>
   ```

   It writes no document. Then `memcore search` finds the old transcripts.

The import writes nothing to the old repo, and no memcore command writes it later. The old repo stays as it is, as an archive. Remove the worktree of step 5 with `git -C ~/memory worktree remove <dir>` when you no longer need it. Remove the repo yourself when you no longer want it.

## What runs by itself

Agents run `memcore` themselves. You run `memcore review` to see what waits for your accept, and `memcore accept` to accept it. Or you run `memcore ui`, which opens the wiki to browse and search. You run `memcore reflect` when you want to know where memory failed you: a reflect pass never starts by itself.

memcore has no scheduled job. Two background processes start at the end of a command:
1. `sync` delivers the new rows to the bucket, fetches the rows of other machines, and archives the new transcripts of Claude Code and Codex. It starts when the store has a bucket, or when the machine holds transcripts. It starts none when a sync started or ended less than 30 seconds ago. A command never waits for it.
2. The resident memcore serves the wiki on `127.0.0.1` and `::1`, port 6362, and only reads the store. A command that succeeds starts it, and it stays until you stop it. `memcore ui --stop` stops it, and no command starts it again until you run `memcore ui`.

The `SessionEnd` hook of Claude Code starts a `sync` at the end of each session. A `sync` also links the accepted scripts onto `~/.local/bin`.

## Uninstall

Both methods keep the store, with your memories and the transcripts. They also keep the links of accepted scripts in `~/.local/bin`, which point into the store. They keep the bucket too. Remove the store yourself when you no longer want it.

### Uninstall a Homebrew install

Run this chain. Each command runs only after the one before it succeeds.

```
memcore init --undo && \
  memcore ui --stop && \
  memcore ui --uninstall && \
  brew uninstall atmin/tap/memcore
```

1. `memcore init --undo` shows the diff of the settings of Claude Code and asks. When `init` never ran, there is nothing to undo, so it asks nothing, unless a hook still runs memcore.
2. `memcore ui --stop` stops the resident memcore, which serves the wiki.
3. `memcore ui --uninstall` removes the application of the wiki.
4. `brew uninstall atmin/tap/memcore` removes the executable.

The chain stops before step 4 when you answer no, or when a step fails. Without memcore, a hook in the settings would fail in every session. Fix the cause, then run the chain again.

### Uninstall a shell install

Run this command.

```
curl -fsSL https://memco.re/uninstall | sh
```

The uninstall script runs `~/.local/bin/memcore`, and never another `memcore` on `PATH`. So it fits only a shell install. It does four steps.
1. It runs `memcore init --undo`, which shows the diff of the settings of Claude Code and asks. When `init` never ran, there is nothing to undo, so it asks nothing, unless a hook still runs memcore.
2. It runs `memcore ui --stop`, which stops the resident memcore.
3. It runs `memcore ui --uninstall`, which removes the application of the wiki.
4. It removes `~/.local/bin/memcore`.

It stops before step 4, with memcore kept, when you answer no, or when a hook in the settings still runs memcore. Without memcore, such a hook would fail in every session. Remove the hook by hand, then run the uninstall again.

The uninstall script names the folder of the store, `$MEMCORE_HOME` or `~/.memcore`, when it finishes.

### Switch from the shell installer to Homebrew

1. Run the shell uninstall until it succeeds and removes `~/.local/bin/memcore`.
2. Run `brew install atmin/tap/memcore`.
3. Open a new shell, or run `hash -r` in Bash, to clear the cached path. Run `command -v memcore` and check that it points to `bin/memcore` under the directory printed by `brew --prefix`.
4. Run `memcore init` again.

Both methods keep the store, so step 4 reuses it. Run `memcore ui --install` after step 4 when you want the desktop application.
