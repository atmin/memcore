# Transcripts

Transcripts are the verbatim store behind the memories. In other systems, recall comes from the verbatim store more than from the hierarchy<sup>[1](#sources)</sup>.

memcore keeps the transcripts in the archive: the file `archive.db` in the folder of the store. The archive holds the trimmed and redacted lines of each transcript. It also holds a full-text index of their text, and the state of the sync of transcripts.

The archive reads the sessions of Claude Code and of Codex. It keeps a transcript after the agent deletes its source file, so a transcript outlives the agent's own cleanup. A sync fills it, and no command of its own does.

The archive keeps only the conversation:
- your text and the agent's text;
- the calls the agent made, as one-line descriptions;
- your reason when you reject a call, which is often your sharpest correction.

It drops tool output, thinking, attachments and per-line metadata.

## Redaction

memcore redacts each text locally, before it stores the line. So no escape of JSON hides a secret. The redaction uses:
- a pattern-and-entropy scanner for keys, tokens, private keys and connection strings;
- typed placeholders such as `[secret:api-key]`, so the conversation still reads correctly.

The same scanner checks every memory that an agent writes.

## The archive pass

An archive pass reads the source files of the agents into the archive. It runs inside `sync`, under the lock `archive.lock` in the folder of the store. Its sources are:
- the folder `projects` of Claude Code;
- the folders `sessions` and `archived_sessions` of Codex.

A pass skips a source file whose size and modification time equal the state that the archive holds. It reads a changed file whole, trims it and redacts it. Then it appends the new lines, and the new state of the file, in one transaction. So a pass that fails keeps the old state, and the next pass reads the file again.

The archive stores a transcript under its key, which is the path that the section The format describes. A pass appends lines to a transcript only when its header equals the header of the lines. The stored lines and the new lines must also agree: one holds the other as its first lines. Otherwise the lines become a new transcript. It takes the key of the source file when no transcript holds that key. Otherwise it takes that key with a SHA-256 of the content in its name, which makes a variant.

A pass never stores a line of a removed family. It stores only the state of the file, so the next pass skips an unchanged file.

A last line without a newline is still being written, so it waits for the next pass. A compressed file of Codex that fails to decompress stops no other file. The next pass reads it again.

Each command of the store that succeeds starts `sync` in a detached process, except `help`, `init`, `join`, `purge`, `serve`, `sync` and `hook tool`. A call with `--help` or `-h` starts none. A sync starts when the store has a bucket, or when the machine holds transcripts. It starts none when a sync started or ended less than 30 seconds ago. The `hook tool` call starts none. The `SessionEnd` hook of Claude Code runs a command of memcore, so a sync also starts at the end of each session of Claude Code.

## The format

A transcript has one JSONL form for each session, and one for each subagent. Its key depends on the agent:
- Claude Code: `claude/<project>/<session id>.jsonl`, and `claude/<project>/<session id>/subagents/<file>.jsonl` for a subagent.
- Codex: `codex/<project>/<session id>.jsonl`, and `codex/<project>/<parent id>/subagents/<session id>.jsonl` for a subagent.

`<project>` is a hash of the project folder of Claude Code, or of the working directory of a Codex session. A folder name or a directory can hide a secret from the scanner. The header of each transcript keeps the directory, redacted. A file name that may hold a secret becomes `redacted-` and a hash of the name. Codex moves and renames its session files, so the key of a Codex transcript comes from its content.

A transcript starts with a header line, then holds one line for each part of the conversation:

```
{"agent":"claude","session":"<id>","dir":"<directory>"}
{"time":"<time>","who":"you","text":"Use small commits."}
{"time":"<time>","who":"call","text":"Bash: Run the tests"}
```

The header names the agent, `claude` or `codex`. The header of a `codex exec` run also holds `"source":"exec"`, so a reader can tell such a run apart.

`who` is one of these:
- `you` and `agent` for the text of each side;
- `call` for a call: its name, then the input that describes it best, in 200 characters at most;
- `rejected` for a call that you rejected, and your next message holds your reason;
- `parent` for the text that the main agent gave a subagent. The header of a subagent transcript names the parent session.

A call of Codex is one of these:
- `exec` and the first line of the command;
- `patch` and the paths of the changed files;
- `mcp` and the server and the tool;
- the kind of an extension, such as `web.search`, and its query, its address or its prompt.

Codex records no call that you rejected, so its transcripts hold no `rejected` line. The archive skips two kinds of Codex session:
- a guardian, which reviews the approvals of another session;
- a session that Codex imported from Claude Code, because the archive holds the transcript of Claude Code.

A forked subagent of Codex starts with a copy of the history of its parent. Its transcript leaves that copy out.

Codex compresses a session about 7 days after its last write, into a `.jsonl.zst` file. memcore reads that file itself, with no installed program.

## Search

`search <words>` prints two parts, and each part says so when nothing matches:
1. the line `Documents:`, then the best 20 documents that hold every word, as [The search of the documents](interface.md#the-search-of-the-documents) ranks them;
2. an empty line, the line `Transcripts:`, then the best 20 lines of the transcripts that hold every word.

`--memory` prints only the documents, and `--transcripts` only the lines of the transcripts. Either part then has no line of its own. Both flags together are an input error. An argument with a space is a phrase, and no word is an operator. The best result comes first in each part.

Each hit of the transcripts shows the session, the time and the directory, then who spoke and the text. The text is cut to 200 characters.

The search prints each line once. A session that an agent resumes in a new file gives two transcripts that share lines. Two lines are equal when their agent, session, time, speaker and text are equal. Of equal lines, the search keeps the first in its order. That is the best rank, and of equal ranks the line stored first.

The search leaves out the present session. It drops each line of that agent whose session or parent is that session. So it drops the lines of the session and of its subagents. memcore reads the session from `CLAUDE_CODE_SESSION_ID` or `CODEX_THREAD_ID`. With neither, it leaves out nothing.

The search reads only an archive that a sync made. It never creates one.

## Show a transcript

`show session:<id>` prints one transcript. The `<id>` is a key of the archive, or a prefix of a session. The output starts with the header line. Then it holds one line for each part of the conversation, as `<time> <who>: <text>`.

When the `<id>` fits more than one transcript, `show` prints their keys and fails, with any option. Show one by its key.

Three options print one part of a transcript:
- `--from <time>` keeps each line at or after the time.
- `--to <time>` keeps each line at or before the time.
- `--who <name>` keeps the lines of one speaker, the `who` of a line: `you`, `agent`, `call`, `rejected` or `parent`.

`--who` may repeat. `show` then prints the lines of each named speaker, in the order of the transcript. Every other name fails, also an empty one, and the error lists the five names. A line prints when it is inside the range and a named speaker holds it.

Each option needs a `session:<id>`, and stands before or after it. With another address, an option fails with the usage line. `show` with one argument reads no option, so a path may start with a hyphen.

The part keeps the form of the output: the header line, then each line that prints. Each line keeps its time as the archive holds it. A line whose text holds several lines prints whole, or not at all. A part with no line prints the header line only, and `show` succeeds.

A bound takes a time as `history` prints it, such as `2026-12-17T19:37:43Z`. Its form is `<date>T<time>`, an optional fraction after a dot, and `Z` or an offset `±hh:mm`. The hours of an offset are 00 to 23, and its minutes are 00 to 59. Every other bound fails, such as an empty bound, a comma before the fraction, or an hour of one digit. The error names the bound and shows a valid time. When a bound repeats, each value must be a time, and the last one counts.

`show` compares instants, so `2026-12-17T21:37:43+02:00` names the same instant as `2026-12-17T19:37:43Z`. `history` cuts a write time to its second. So a `--to` with no fraction includes every line of that second. Its end is the next whole second, which the range leaves out. A `--from` later than the last instant of the `--to` fails. So `--from 2026-12-17T19:37:43.500Z --to 2026-12-17T19:37:43Z` is valid.

A line with no valid time counts at the time of the line before it. A first line with no valid time is outside every range. This rule counts every line of the transcript. So a line takes the time of the line before it, even when `--who` leaves that line out. With no range, `--who` prints each line of a named speaker, also a first line with no valid time.

To read the exchange between two versions of a document, take their write times from `history`:

```
memcore history work/shop/notes/example.md
memcore show session:0f3a --from 2026-12-17T14:48:05Z --to 2026-12-17T19:37:43Z --who you --who agent
```

The range holds the whole second of each write time. So the second call prints what you and the agent said from the first write to the second write. It leaves out the calls.

## The sync of transcripts

With a bucket, each machine delivers its transcripts to the bucket, and fetches those of other machines. So every machine keeps every transcript.

A transcript travels whole, in one sealed object of its own. A machine merges it into its family by one rule that does not depend on the order of arrival.

### Terms

- A variant is a transcript whose key is `<key without .jsonl>.<text>.jsonl`. The text is a SHA-256.
- The root of a key is the key with its file name cut at the first dot, and then `.jsonl`. It differs from the root key of the bucket.
- A family is every transcript whose key has the same root.
- A covered transcript has the header of another transcript of its family. Its lines are the first lines of that one, or all of them.
- A transcript rests when no source file of it changed in the last 10 minutes. A transcript with no source file rests.

### The objects

- A transcript object lies under `session/`. Its plain bytes are the line `memcore transcript 1`, one line of JSON with the field `key`, and the trimmed transcript.
- A removal object lies under `removed/`. Its plain bytes are the line `memcore removal 1`, and one line of JSON with the fields `root` and `time`.
- Each object is compressed with zstd, and sealed under a data key as a row object is. Its name is the SHA-256 of its bytes.
- The first line separates the kinds. A row object under `session/` is refused, and so is a transcript object under `live/`.
- A transcript whose plain bytes pass 33 MiB does not travel. The log line counts it as `large`.

The bucket learns the count of the transcripts, the size of each, and when a transcript grew. It learns no text.

### The local state

The archive holds two tables for the sync:
- `object` holds each object under `session/` or `removed/` that the machine put or fetched, with its key, its count of lines, and whether the machine put it;
- `removed` holds each removed root, and whether the cleanup of the files ended.

A transcript is unsent when it has more lines than every row of `object` with its key, or when no row has its key. A removal is unsent when `object` holds no row under `removed/` with its root.

### The order of a sync

A sync runs three parts in order:
1. The work of the rows runs under `sync.lock`.
2. One archive pass runs under `archive.lock`.
3. The transcript work runs under both locks: a fetch, and then a delivery.

A process takes `sync.lock` first and `archive.lock` second, and tries each lock once. A store with no bucket skips the work of the rows and the transcript work. It still runs the archive pass.

The transcript work runs only after a row sync that did not stop. It runs only after a pass that read every source file, and after a finished cleanup of the archive. A failed request stops the transcript work of the run, and never the pass. The next sync goes on.

The transcript work has no limit of time. The first upload of a large archive holds `sync.lock` until it ends.

`sync.log` in the folder of the store gets one line of counts for the transcript work. It names a refused object by its name and its class, and holds no key of a transcript.

### A delivery

1. It puts a removal object for each unsent removal. So a transcript that fails cannot hold a removal back.
2. It merges the family of each unsent transcript. So it never puts a covered transcript.
3. It takes each unsent transcript that rests. It seals it with the data key that the sync of rows would choose.
4. It records the row of `object`, and then puts the object. After a failed put it keeps the row, and stops.

A delivery keeps no queue. The next fetch drops each row whose object the list lacks, and that transcript is unsent again.

### A fetch

1. It lists `removed/`, drops each row that the list lacks, and gets and applies each removal object that is new.
2. It lists `session/`, drops each row that the list lacks, and gets each object that is new.
3. It checks each object: the name, the seal, the size, then the form. A refused object is not recorded, and holds back no other object.
4. It deletes each object whose key lies in a removed family, and stores no line of it.
5. It applies every other object by the merge. Then it deletes each own object that a newer own object of the same key replaces.

Because each fetch corrects the local state from a list, a bucket that lost objects heals without a reset.

### The merge of a family

The merge runs in one transaction, for a fetched transcript and before a delivery. Two transcripts compare only when their headers are equal.

- When a transcript of the family already holds the lines, the merge adds nothing.
- Otherwise the longest transcript that the lines extend gets the rest of them.
- Otherwise the lines become a new transcript, under the key of the object or under a variant.
- Then the merge deletes each covered transcript, and moves its rows of `object` and of source files to the transcript that covers it.

So a family holds exactly the transcripts that no other covers, in any order of arrival. Two machines hold the same headers and lines. The key of a variant can differ between them. After a merge, `show session:<key>` no longer finds a covered transcript by its old key.

## Purge a session

`purge session:<id>` removes a family for good. Only the person runs it, at a terminal.

1. The command lists each transcript that the `<id>` selects. The keys must have one root, or the command prints them and fails.
2. It lists each transcript of the family, and asks for a confirmation.
3. After a yes, it stores the removal and deletes each transcript of the family, in one transaction. That part sends no request.
4. A cleanup truncates the write-ahead log, and rewrites the file of the archive. The option `secure-delete` of the index removes the words from the index at the delete.
5. The command drops the records of the session from `reflect.jsonl`.
6. With a bucket, it runs the archive pass and the transcript work once. The fetch deletes the objects of the family, and the delivery puts the removal object.

The command refuses to run while a reflect pass holds `reflect.lock` or an archive pass holds `archive.lock`. That refusal comes at the start and removes nothing. Run `purge` again after the pass ends. The next sync does not finish such a purge.

A failure after the removal differs. The command fails with the words "the bucket may still hold the session" in four cases: a held lock of the transcript work, a failed request, a refused object, or two failed cleanups. The local removal stays, and the next sync goes on.

A removed family stays removed. The archive pass and a fetch add no line under a key whose root is removed.

### What a removal promises

Each machine that knows the removal refuses the family, and deletes each object of it that it meets. A machine that was offline can still put such an object later, and no machine prevents that.

A removal object stays in the bucket for good. A removal does not delete the session file of the agent, on any machine. It does not delete a backup of the folder of the store.

## Import transcripts

`import --transcripts <dir>` reads a folder in the layout of the transcripts branch into the archive. The layout is `claude/<project>/<session>.jsonl` and `codex/<project>/<session>.jsonl`. Only the person runs it.

The command writes no document. It refuses a folder that holds no transcript.

It runs the redaction again over each text, and over each field of a header. It skips a file whose key the redaction changes, and counts it. It also counts a file that is no trimmed transcript.

The report holds five counts:
- the transcripts with new lines;
- the new lines;
- the unchanged transcripts;
- the skipped keys with a secret;
- the broken files.

An import appends lines as an archive pass does. So it adds nothing that the archive holds already, and a second run of the same folder is safe. The next sync delivers what the import added.

## Sources

1. MemPalace <https://github.com/mempalace/mempalace>
