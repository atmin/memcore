# Store

The store is one SQLite database on each machine. It holds every document as a chain of immutable versions. Commands read it and write it directly, with no server between them. The package `internal/sqlstore` holds it.

A write never needs the network. The [sync](sync.md) later sends the new rows through a bucket, and brings in the rows of other machines.

## The folder of the store

The folder of the store is `~/.memcore`. The variable `MEMCORE_HOME` names another absolute path. memcore creates the folder with the mode `0700`. It holds these files:

- `memory.db`: the documents. It holds every row that this machine wrote or fetched.
- `archive.db`: the archive of transcripts, with its own index. See [Transcripts](transcripts.md).
- `files/`: each accepted skill and script, as a file. See [The accept](#the-accept).
- `root.key` and `bucket.json`: the root key and the address of the bucket, each with the mode `0600`. They exist after `init <bucket>` or `join`. See [Sync](sync.md).
- `sync.log`, `sync.started` and `sync.ended`: the log and the marks of the sync.
- `log.jsonl`: the use log. It holds one line for each call of a command.
- `reflect.jsonl` and `answers.jsonl`: the records and the answers of the reflect passes.
- `init.json` and `automemory.json`: what `init` added to the settings of Claude Code, and what it imported from auto-memory.
- `*.lock`: one lock file for each job that must run alone, such as `sync.lock` and `archive.lock`.

No sync sends the use log, `reflect.jsonl` or `answers.jsonl`. The files of the resident memcore are in [Wiki](wiki.md).

## Versions and heads

A version is one immutable state of a document. A change of a document is a new version that names its parents. The table `version` holds these fields:

- `id`: the hash of the version.
- `doc`: the id of the document. It is 16 random bytes in hex, and it stays the same through every version, move and rename.
- `parents`: the ids of the parent versions, sorted. A first version has none.
- `level`, `kind` and `name`: where the document lives. The kind is `memory`, `plan`, `note`, `skill`, `script`, `conventions`, `glossary` or `topic`.
- `exec`: 1 for an executable file.
- `forgotten`: 1 when the version forgets the document. It has no body.
- `body`: the hash of the body.
- `reason`, `machine`, `session` and `time`: facts about the write.

A head is a version that no other version names as a parent. A document has one head when nobody wrote it at two places at once. The table `head` holds the heads.

### The id of a version

The id is the SHA-256 of a byte string, in lower-case hex. The string starts with the text `memcore version 1` and one line feed. Then one record follows for each of `doc`, `parents`, `level`, `kind`, `name`, `exec`, `forgotten` and `body`, in that order.

A record has five parts: the field name, one space, the byte length of the value in decimal, one line feed, and the value. One more line feed ends it. Every text is UTF-8. An empty value has the length `0`, and its record still has both line feeds. `exec` and `forgotten` are `0` or `1`. The parents are joined by one space.

The id does not cover `reason`, `machine`, `session` and `time`. So two machines that make the same change write the same version. The store keeps one row, and the [sync](sync.md#what-syncs) merges the four fields.

The parents are part of the id. So a change back to an old body gets a new id.

The body `hello` and one line feed has the hash `5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03`. Take a first version of the document `00112233445566778899aabbccddeeff`, at the root, of kind `memory` and name `atanas`. With that body, its id is `87f3252a82068ec28ba16053b27cc5f1ca0e60baeab17f90430b2f529741335d`.

### Bodies

The table `content` holds each body once, under its hash. The hash is the SHA-256 of the bytes, in lower-case hex. A move or a rename writes a version and no second body. A body holds at most 32 MiB.

For a memory, a plan and a note, a write removes the keys `name` and `sessions` from the frontmatter. It does this before it hashes the body. The name lives in the field `name` of the version. The table `provenance` holds the sessions, one row for each session that wrote a document.

So a move changes no body, and two sessions that write the same text write the same body. A read puts `name` back as the first key and `sessions` as the last key. Every other kind, and a body with no frontmatter, is stored byte for byte.

The table `summary` holds the description of each body, by the rule of its kind in [Layout](layout.md). The store derives it at a write, and from a fetch.

### The path of a document

A document has a level, a kind and a name. These rules map them to a path in a tree, and back:

- `<level>/memories/<name>.md`, `plans/` and `notes/` hold the kinds `memory`, `plan` and `note`. The name is the path below the folder, without `.md`.
- `README.md` inside a topic folder of `memories/` or `notes/` is the kind `topic`. Its name is the folder of the kind and the topic, such as `memories/payments`.
- `<level>/skills/<skill>/<file>` is the kind `skill`. Its name is the path below `skills/`.
- `<level>/bin/<file>` is the kind `script`. Its name is the file name.
- `<level>/conventions.md` and `<level>/glossary.md` are the kinds `conventions` and `glossary`, with an empty name.

The index of a level is no document. It is a query: the store holds no `README.md` of a level. The store refuses a write to a path that starts with `-/`. The [wiki](wiki.md) keeps that prefix for its own pages.

### First writes

A write without parents follows the document id that it names:

- With no id, the store chooses. Suppose exactly one forgotten document was last at the path, and no live document holds it. Then the write continues that document, and the forget is its parent. With two or more forgotten documents there, the write fails and names them. Otherwise the store creates a new document id.
- With an id that has no version, the write starts a new document with that id. A caller can put the id into the body first. So two new documents can link to each other.
- With the id of a forgotten document, the write returns that document, with its forget as the parent. A live document at the path refuses it.

A repeated first write returns the stored version. A later version names parents that exist and that all belong to one document. A version can have any count of parents.

## Conflicts

A conflict is a state that memcore never resolves by itself. Two kinds exist:

- **A conflict of heads:** one document has two or more heads. Two machines changed it at the same time.
- **A conflict of paths:** two documents have a live head at the same level, kind and name. Two machines created the same path.

For a skill, a script and a conventions file, the same two kinds apply to the accepted versions. See [The accept](#the-accept).

`review` lists every conflict. A command never picks a winner. These writes end a conflict:

- `revise` of a document with two or more heads names every head as a parent. That ends the conflict of heads.
- `move doc:<id>` of a document whose heads lie at different paths ends its conflict of heads.
- `forget doc:<id>` or `move doc:<id>` of a document at a contested path ends the conflict of paths. One live document must stay there.

A store in conflict takes no other write. The write command prints the conflicts and writes nothing. `export` refuses a store in conflict too.

## The reads

Reads take no lock beyond the one that SQLite takes. A read prints what the matching export would write. A document prints as `export` writes it, and an index prints from a query.

### Which document an argument names

- A path names the document with a live head at that path, also when another head of it is forgotten.
- With no live head, a path names the one document with a forgotten head there.
- In every other case with more than one document, the command stops and lists their ids.
- `doc:<id>` names a document by its id. The first 6 characters of the id are enough.
- A version reference is a version id or its first 6 characters or more, in lower-case hex. A reference that fits no version of the document, or more than one, is an error that lists the versions.

### What a read prints

- `orient` prints the indexes from the working directory up to the root.
- `show` prints one document, one index, or one old version with `<path>@<version>`.
- A document in conflict of heads prints each head in turn. Each head follows a line with its version id, its time and its machine. A forgotten head prints that line and the word `forgotten`. The command exits with 0.
- For a kind that waits, `orient`, the indexes and `show` print the accepted version. `show` then prints each head that is not accepted, after a line that says so.
- `search --memory <words>` prints the best 20 documents that hold every word, as [The search of the documents](interface.md#the-search-of-the-documents) ranks them. `search <words>` prints those documents, and then the best lines of the transcripts.

### `history`

`history <path>` and `history doc:<id>` list the versions of one document. Each child comes before its parents. Of the versions that could come next, the newest comes first. A line names the version, its UTC time, its machine, its session and its reason.

A line compares the version with its first parent. It names a first version, a forget, a return, a move or a change of the executable flag. It also gives the count of added and removed lines. A version with more than one parent says so.

With a version, `history` prints its changed lines in unified format against its first parent. `history --version <id>` takes a full id or a unique prefix across the store. A document list or a unified diff fails when it needs a first parent that has yet to arrive.

`history <scope>` reads versions that touch a level or folder. It includes a child of a version in the scope, so a move out remains visible. An edit after leaving the scope appears only when it touches the scope again. Documents keep their ids through a move. When another document takes a path, both documents keep their own history.

Scope lists and the wiki's lists read version and parent metadata and current held state in one read transaction. They read no bodies. A scope sorts by write time descending, then by full version id ascending. Each row gives the two ids, time, action, path, parents and reason. A move gives its endpoints. A merge and a current held head carry marks.

Scope lists and wiki lists keep the row and mark the gap when a parent has yet to arrive. The wiki identifies each missing parent. It also reports a known first parent whose write time falls after the child’s, even outside the scope.

[History in the wiki](wiki.md#history-of-changes) reads each requested version separately. It checks the document and version ids before comparing the texts. You can still read a version when its first parent or the parent’s body is unavailable.

The scope command shortens ids to 12 hex characters when the prefix is unique across the store. A collision uses the full id. A row with a missing parent keeps the full version and parent ids. The scope command logs one event with no paths. The `--version` form logs the path of its selected version when it has a path in the tree.

### Old bodies

Read an old body in the wiki's History page, or print it with `show doc:<id>@<version>`. Pass the old text to `revise` to write a new version.

## The writes

A write command is one transaction. A move writes the moved document and each document that it rewrites. A forget of a skill writes one forgotten version for each file of the skill. When one change is refused, the command writes nothing.

- A write names as parents every head of its document that the command read. So two commands at the same time make a conflict, and never lose a write.
- A move is a new version of the same document, at the new level and name. A link is a path, so `move` rewrites each document that links to the moved one, as a new version.
- A write checks a temporary tree. The command writes every live head into a temporary folder, as `export` writes it, with the index of each level. The checks run on that folder: dead links, forbidden words, taken names, and the links that a move or a forget breaks. The command removes the folder when it ends.
- A write refuses a likely secret. `remember` and `revise` check the text before they write.
- The sessions of a write join its transaction. A change of only the sessions writes no version.
- A topic index leaves with its last document, in the transaction of the forget or the move.
- No lock orders two write commands. One can forget a document while the other writes a link to it. `verify` finds that link.

The first open of the store creates `memory.db` and the id of the machine: 16 random bytes in hex, in the table `meta`. A write takes the write lock of SQLite when its transaction starts. It waits up to five seconds for a busy file.

### Derived tables

The tables `parent`, `head`, `accepted` and `summary` derive from the tables `version`, `content` and `accept`. An insert adds a version to the heads only when no stored version names it as a parent. So the tables are right when a child arrives before its parent. `Rebuild` makes all four again from the rows.

## The accept

A memory, a plan, a note and a glossary are accepted when memcore writes them. A skill, a script and a conventions file wait for the accept of the person. A script is a file of `bin/`, executable or not.

An accept is a row of the table `accept`: the version id, the machine and the time. The sync sends it, as it sends a version. When two machines accept one version, the row with the smaller tuple of time and machine wins. No command removes an accept.

- The accepted version of a document is an accepted version that is no ancestor of another accepted version.
- A document of a kind that waits has no shown version until the person accepts one. `orient` and the indexes print only accepted versions of these kinds. `show` prints the accepted version, and then each head that is not accepted, under the line `<path> has a version that is not accepted: <id>`.
- Two accepted versions of one document with no order are a conflict of accepted versions. Two documents with accepted versions at one path are a conflict of accepted paths. The accept of a version that has both as ancestors ends the first. The accept of a move or a forget ends the second.
- A forget of a kind that waits also waits. The accepted version stays visible, and its files stay, until the person accepts the forgotten version. So no agent removes a script from the `PATH`.
- An unaccepted version leaves its machine with the sync. So the person reviews on one machine what an agent wrote on another.

### `review`

`review` prints what needs the person, and nothing else:

- each head of a kind that waits and is not accepted, with its changed lines against the accepted version;
- each conflict, of heads, of paths and of accepted versions;
- each object that the last sync refused, with its class;
- one line with the count and the time, when the oldest undelivered version is older than one hour.

It prints one line when nothing waits.

[Review in the wiki](wiki.md#the-review-page) uses the same held heads and accepted versions. The wiki checks both texts for valid UTF-8 before sending them as JSON. The CLI keeps the original bytes.

### `accept`

`accept <version> [<version> ...]` takes full version ids or unique prefixes of at least six characters. A prefix must identify one version in the whole store. The wiki gives the full ids in both the individual command and the command for all held versions. So an accept covers exactly the content that the person read. A write after the review is a new version, and it stays unaccepted.

`accept` accepts nothing when it refuses one version: an unknown one, one that fits two or more versions, or one of a kind that needs no accept. Only the person runs it. An agent that runs it gets an error.

### The files

The folder `files` holds each accepted skill and each accepted script at its path, in the layout of [Layout](layout.md). A file has the mode `0755` when its version is executable, and `0644` otherwise.

memcore writes the folder after `accept`, `import`, `join` and `purge`, and at the end of each sync. It does these jobs:

- It replaces each file that differs from its accepted version, and says nothing.
- It removes each entry that no accepted version has, a symbolic link too.
- It links each accepted executable script into `~/.local/bin`, and removes its own link of a script that is gone. It never replaces a file or a link that it did not make.
- It writes no file for a forget or for a path in conflict. It writes none for a body that is purged or has not arrived.
- Two executable scripts with one name get no link. The command reports an error that names both.

A file is never the source of a document, and no command reads it as input. The job holds `files.lock`.

## `export` and `import`

`export <dir>` writes the documents that are not forgotten as a tree of Markdown files. It writes only into an empty folder, and it refuses a store in conflict. It writes the heads, so it also writes a skill that waits.

- A file has the mode `0755` when its version is executable, and `0644` otherwise. The store keeps no other bit of a file mode.
- A memory, a plan and a note get `name` as the first key of the frontmatter. They get `sessions` as the last key, only when the document has a session.
- It writes no level index.
- It refuses the folder `files` of the store, and any folder inside it.

`import <dir>` reads a tree of Markdown files into the store, and prints a report. Only the person runs it, because it accepts. It walks the folder with the standard library, and runs no other program.

- It skips the folder `.git`, each level index, and each leftover of an operating system or an editor. It reports each symbolic link and each file that is not regular. It also reports each path that fits no rule of a document.
- It compares each file with the head at its path. The same stored body and executable flag write no version. Another file writes a version with that head as its parent. A path with no head gets a first version.
- It skips a path in conflict, and reports it.
- It adds the sessions of a memory, a plan or a note to `provenance`.
- It accepts each version of a kind that waits that its files hold.
- It never forgets a document. The report counts the documents that the tree does not hold.
- It refuses a tree that holds the store folder, and the folder `files`.

`import --transcripts <dir>` reads a folder of transcripts into the archive, and writes no document. See [Transcripts](transcripts.md).

## The purge

`purge <path>@<version>` and `purge doc:<id>@<version>` remove the body of a version for good. Only the person runs it. `purge session:<id>` removes a session from the archive. See [Transcripts](transcripts.md).

The command lists every version that names the body, with its reason. It asks for confirmation at the terminal. After a yes, the store does these steps in one transaction:

1. It inserts the hash of the body into the table `purged`, with the time.
2. It removes the body and its summary.
3. It marks the purge row as undelivered. It returns the rows of each stored outgoing object to the undelivered rows. So no stored object with the body goes out later.

Then the store rewrites the file of the database without its free pages, and truncates its write-ahead log. A failed cleanup stays pending, and the next open of the store finishes it.

The version rows stay with their hashes. A version of a purged body reads as purged. `show`, the CLI's body reads for `history` and the wiki's version detail report the purge. A history metadata list still includes the version. `review` reports a purge for a head or an accepted version of a kind that waits. A write refuses a body whose hash is purged. A forget has no body, so it has nothing to purge.

A purge removes the body once, for every version that names it. With a bucket, the purge also removes the body from the bucket. See [Sync](sync.md#a-purge-in-the-bucket).

A purge leaves copies outside the store, such as a transcript and a backup of the store folder.
