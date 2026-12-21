# Interface

memcore is a command-line tool, since every agent has a shell.

Agents touch memory only through `memcore`. They edit no file of the store and run no SQL. memcore owns placement, naming, indexing and checking. The agent brings only the content.

Each document has versions, and the head is the version that no other version replaces. See [Store](store.md). A write adds a version. It takes effect at once for a memory, a plan and a note. A skill, a script and a conventions file wait for your accept.

| | Command | Does |
| --- | --- | --- |
| read | `orient` | Shows the voice, then the indexes from the working directory up to the root. At each level it prints the memories, skills, scripts, conventions and glossary, and the plans and notes as counts. It prints no sibling level. Before the indexes, it lists the commands of memcore with one sentence each. With a bucket, it adds one line when the oldest undelivered version is over an hour old. |
| | `show <path or name>` | Prints a document by its path, a memory also by its name, or an index. `show <path>@<version>` prints an old version, and `show doc:<id>` names a document by its id. It prints a skill as you accepted it. It prints each head of a document in conflict. `show session:<id>` prints a transcript of the archive. `--from <time>` and `--to <time>` cut it to a range of time, and `--who <name>` keeps the lines of chosen speakers. A path also takes a leading slash or the scheme `memcore`. See **Addresses of show** below. |
| | `history <path or name> [<version>]` | Lists the versions of a document and what each changed. With a version, `history` prints its changed lines. |
| | `history doc:<id> [<version>]` | Gives the same history by document id, which follows the document through moves. |
| | `history [--recursive] [--since Nd] <scope>` | Lists changes to a level or folder. See **History** below. |
| | `history --version <id>` | Prints the changed lines of a version by its full id or a unique prefix. |
| | `search [--memory \| --transcripts] <words>` | Prints the best 20 documents that hold every word, then the best 20 lines of the transcripts. `--memory` prints only the documents, and `--transcripts` only the lines. See [Transcripts](transcripts.md) and [The search of the documents](#the-search-of-the-documents). |
| | `help [<command>]` | Shows the input of a command, with one valid example. `memcore <command> --help` does the same. |
| | `version` | Prints the version of memcore, and the commit that it was built from when the build records one. A build from source prints `dev` as its version. |
| | `stats [<path>]` | Measures whether memory helps, per week, from the use log of the store. With a path, it counts the reads of each memory, note and plan under that path instead. It calls no agent, so an agent may run it. See **Stats** below. |
| write | `remember` | Places, checks and stores a memory, which it reads from standard input with its frontmatter (see [A memory](memory.md)). `--at <dir>` places it at the level of a directory on the path up to home. `--at ~` places a fact about you at the root. `--topic <topic>` places it in a topic folder. When a memory on the path shares most words of the new description, it lists the matches and writes nothing. `remember --new` writes anyway. It also warns when the `orient` of its level passes 9,500 bytes. |
| | `revise <path or name> --reason <text>` | Replaces a document with the whole new version from standard input, and records the reason. A memory keeps its name and its sessions. A document in conflict gets one new version that ends the conflict. |
| | `forget <path or name> --reason <text>` | Forgets a document, or the folder of a skill, and records the reason. It refuses while another document links to it. The versions stay, and `history` lists them. |
| | `move <path or name> <new name or path> --reason <text>` | Renames a memory, a note or a plan, or moves it to a topic folder or another level. A move carries the document whole, with its sessions. It rewrites every link to the document, and the relative links inside it, in the same write. For a memory it rewrites every `[[name]]` too. It refuses a taken name, an existing path, a missing topic folder, and a move that adds a fault. |
| | `draft <kind> [<name>]` | Starts any kind of document from its template, as `memcore help draft` lists them. It writes at the level of the working directory, or of `--at`. `draft topic memories/<topic> --description <text>` starts a topic folder, and `draft note <name> --topic <topic>` starts a note in one. `revise` then fills it. |
| | `post <note> --as <participant>` | Appends a post to a note, with the text of standard input. `--to <participant>` addresses the post, and may repeat. `--re <number>` names the post that it answers. See **Discussions** below. |
| | `wait <note> --as <participant>` | Blocks until an unread post of a note addresses the participant, then prints each unread post. `--limit <seconds>` ends the wait, after 100 seconds by default. See **Discussions** below. |
| upkeep | `verify <path>` | Checks the documents at a path against the references they name and the glossaries on their path. It checks only documents of the store. See **Verify** below. |
| | `reflect` | Runs one reflect pass: your agent, headless, lists your corrections in the new transcripts of the archive, and judges them against memories. Only you run a pass, at a terminal. `--budget <dollars>`, `--model <model>` and `--sessions <n>` limit it. `reflect --list` prints the open corrections, and `reflect --answer <id>` records what happened to one. An agent may run both. See **Reflect** below. |
| | `export <dir>` | Writes the documents of the store as a tree of files into an empty folder. It writes no index. It refuses a store with a conflict. |
| | `import <dir>` | Reads a tree of Markdown files into the store, and prints a report. `import --transcripts <dir>` reads a folder in the layout of the transcripts branch into the archive, and writes no document. Only you run it. See [Install](install.md). |
| yours | `review` | Prints what waits for you: each skill, script and conventions file that is not accepted, with its changed lines, and each conflict. It prints one line when nothing waits. `ui memcore://app/review` opens [Review](wiki.md#the-review-page) with the held versions and notices. |
| | `accept <version> ...` | Accepts the versions that `review` lists, so `orient` and `show` print them. Use a full version id or a unique prefix of at least six lower-case hex characters. It accepts nothing when it refuses one. |
| | `purge <path>@<version>` | Removes the body of a version for good, after you confirm at your terminal. It lists every version that names the body, and keeps the version rows. `purge session:<id>` removes a session from the archive, here and in the bucket. See [Store](store.md) and [Transcripts](transcripts.md). |
| | `ui` | Opens the wiki in the default browser. See **The wiki** below. |
| setup | `init [<bucket>]` | Sets up a machine: the store, the voice skill of a new store, and the hooks and the deny rules of Claude Code. It imports the auto-memory of Claude Code. With a bucket, it connects the store to the empty bucket, prints the new root key once, and delivers every row. `--dry-run` rehearses it, and `--undo` removes its changes to the settings. See [Install](install.md). |
| | `join <bucket>` | Connects the store to the bucket of another machine, with the root key on standard input. It fetches every row, and sets up Claude Code. It seeds no voice skill. See [Sync](sync.md). |
| | `hook <event>` | Runs a hook of Claude Code, with the hook input on standard input: `session-start`, `prompt`, `session-end` or `tool`. Only Claude Code runs it, so `orient` and `help` leave it out. |

`sync` and `serve` are two more hidden commands. Each command of the store starts them in the background, as [Sync](sync.md) and [Wiki](wiki.md) describe. Nobody needs to run them.

Only you run `accept`, `import`, `purge`, `ui`, `init`, `join` and a reflect pass. Each of them refuses an agent, except `init --dry-run`. `purge` and `init` also ask at your terminal. See **Claude Code** below for the deny rules.

**Addresses of show.** `show` takes a path of the store in three forms, which name one document:
- `work/shop/notes/example.md`, a path from the root of the store;
- `/work/shop/notes/example.md`, the path with a leading slash;
- `memcore:///work/shop/notes/example.md`, a link of the scheme `memcore`.

A memory also goes by its name, as `show example-memory`. An argument with no `/` names a memory by its name before any path, as in `revise` and `forget`. A memory in a topic folder goes by the last part of its name. A live memory comes before a forgotten one. When two live memories share a name, `show` names each by its path and its `doc:<id>`. With no live memory, the same holds for two forgotten memories.

Each form starts at the root of the store, from any working directory. A leading slash never names a file on disk. A link takes no host, no query and no fragment. So a raw `?` or `#` in a link is an error. A plain path keeps `%`, `?` and `#` as they are.

A link decodes its escapes once, as these examples show:
- `%20` is a space, and `%25` is a literal `%`.
- `%2F` is a slash, and `%40` is an `@`.
- `%3F` is a literal `?`, and `%23` is a literal `#`.

Each form takes a version, as `/work/shop/notes/example.md@<version>`. A name that ends in `@` and hex stays a name while a document holds that name. The root and a folder name no document. `show README.md` prints the index of the root. `show <level>/README.md` prints the index of a level, and `show <topic folder>/README.md` the index of a topic folder.

An argument that starts with `memcore:` is always a link. So a path whose first folder starts with `memcore:` needs a leading slash. `doc:<id>` and `session:<id>` take no slash and no scheme. A document path for `history` or a write command starts at the root of the store. Give it without a leading slash or scheme. `history`, `revise` and `forget` also take the name of a memory. `ui` takes all three forms, as [Wiki](wiki.md) describes.

**History.** `history .` lists changes to the level of the working directory. Outside home, `.` names the root. `history /` names the root from any directory. Give a trailing slash for a named level or folder, as in `history work/` or `history /work/notes/`.

A level includes every kind and topic folder at that level. Use `--recursive` to include child levels. A folder includes its documents and nested folders. A move appears in the scopes of both paths. A valid scope can have no changes.

Use `--since 7d` to include changes at or after the time seven 24-hour days before the call. The number of days must be positive. The CLI prints times in UTC.

Use `history --version <id>` to print a unified patch against the first parent. A prefix needs at least six lower-case hex characters and must fit one version in the whole store. See [Store](store.md#history) for how the lists order changes and report missing parents. In the [wiki](wiki.md#history-of-changes), you can also compare a range and inspect one version at a time.

**The wiki.** `memcore ui` opens the wiki, a local page that shows the store in the default browser. The resident memcore serves it. It only reads, so it changes no document. `ui --stop` stops the resident memcore, and `ui --install` registers the scheme `memcore`. See [Wiki](wiki.md).

**Verify.** `verify` blocks a write only on exact faults. These are a dead reference, or a word that a glossary on the path forbids. A forbidden word counts as a whole word or phrase, outside code and links. `verify` only warns on heuristic faults in a description. Such a description names no moment to read, or has over 25 words. A description without "when" or "before" names no moment.

`verify` also warns on a memory, a plan, a note or a skill without a description. Its index line then says so, and no read fails on it. `verify` warns on no former name of a memory. A memory that moved or went leaves no warning behind.

A write command checks a temporary tree first. memcore writes the heads of the store and the indexes into a new folder, applies the change there, and runs the checks. It stores the change only when the checks pass. So a write that adds a fault stores nothing. `verify` checks the same tree, and reads no path on disk. It checks no file outside the store.

Agents seldom call `verify` themselves, because the write commands run it. Every write command also refuses a likely secret.

**Stats.** `stats` measures whether memory helps, from the use log of the store and the records of the reflect passes. It reads no transcript and calls no agent. A week is 7 days that end at the time of the call, in UTC. `stats` prints the four newest weeks, newest first. It leaves out a week that ends before the log starts. For each week, it shows:
- **Capture:** the writes of `remember`, `revise`, `forget` and `draft`, for memories and for other documents.
- **New memories:** the memories that a `remember` of this machine wrote. A memory that a `revise` or a `forget` changes within 14 days of its `remember` is a mistake. The precision is the share of new memories that are no mistake. The two newest weeks say "so far", because their mistakes can still grow.
- **Use:** the sessions, the reads per session, the reads around memcore, and the five most-read memories. Only reads with a session count here. The sessions are those of each agent that sets a session id, Claude Code and Codex. A `codex exec` run counts too, because it uses memory.
- **Context:** the prints of `orient` per session with a print, and the words and estimated tokens of one print. Each level also shows its lines against the budget of 40.
- **Friction:** the failed calls of memcore, grouped by command and error. Errors that differ only in a path or a number fall in one group.
- **Marks:** the counts of `#again`, `#wrong` and `#stale`.
- **Misses:** the capture, retrieval and application misses and the stale memories, from the records of the reflect passes. A correction counts in the week of its own time. A correction with the verdict "before memory" or "unrelated" counts as no miss. Then come the judged sessions of Claude Code, of the sessions of Claude Code with their first logged start in the week.

`stats` has no review part: a store has no queue of commits.

More rules of `stats`:
- A line without a session still counts for capture, friction and marks. A line that does not parse stays out, and `stats` names the count.
- `stats` follows a document by its id. A read counts for the document under the path that it has now. A forgotten document prints its last path and its id.
- The estimated tokens are the words times 4 divided by 3. The estimate serves to compare weeks and levels.
- Averages round half away from zero. The reads and the prints per session keep one decimal, and the words per print keep none.

Then `stats` lists the memories with no logged read in 30 days, 20 at most:
- A memory counts when it is live and its first version is older than 30 days.
- Every read counts here, with or without a session.
- A use log younger than 30 days lists nothing, and says so.

`stats <path>` prints only the reads of each memory, note and plan under a path of the store, such as `work/shop`. `.` covers the whole store. It counts the whole use log. The most-read document comes first, and ties sort by path. An unread document prints 0.

**The use log.** Each command of the store appends one line to `log.jsonl` in the folder of the store, when it ends. The file has the mode `0600`, and no sync sends it. A line holds these fields:
- the time, the agent and the session, the level of the working directory, the command, and its outcome with the error;
- the paths and the ids of the documents that the command read or wrote, and the ids of the versions that it made;
- for a hook, its name, its directory and, for `session-start`, its source;
- for `orient` and the `session-start` hook, the words of each part and the lines of each level;
- for `prompt`, the marks of the prompt;
- for `search`, the ids of the documents that it printed, in the printed order.

A line holds no standard input, no prompt and no word of a search. An error that quotes the input shows `[input]` in its place. `sync` and `serve` append no line. A `hook tool` call that reads no document appends none either. A session of a reflect pass appends none and starts no background work.

`show`, `remember`, `revise` and `forget` log the id of their document, so `stats` counts by that id. `stats` counts no document that a search printed as a read.

**Reflect.** `memcore reflect` runs one reflect pass, in the foreground. A pass never starts by itself, proposes no change and writes no document. An agent in a session with you turns its corrections into changes, by the learn skill below. Only you run a pass, because it has two costs: it sends redacted transcripts to the provider of your agent, and it spends the limits of your plan.

A pass judges each transcript of the archive that fits all of these:
- It is the transcript of a main session of Claude Code or Codex. A subagent gets its words from the agent, so a pass skips its transcript. A `codex exec` run is no session with you, because another agent writes its prompt. So a pass skips a transcript whose header holds `"source":"exec"`.
- The use log holds a start of the session. Only then memcore knows what the session saw.
  - A session of Claude Code starts at its first `SessionStart` hook. Its level and its directory come from that line.
  - A session of Codex has no hook, so it starts at its first call of memcore, such as the `memcore orient` of the instruction.
- No record holds its current lines. A pass judges a transcript that grew again, and a correction counts once, by its session, its time and its quote.
- Its last line is older than one hour, so the session has most likely ended.

A pass works on the oldest session first, in two stages:
1. **Extract.** The agent lists your corrections in the transcript. A long transcript goes in parts. memcore keeps a correction only when its quote matches your text in one line. The record holds the time and the words of that line, and the one-sentence rule of the agent.
2. **Judge.** Each correction gets the memories of the store at its own time. These are the heads whose write time is not later than the correction, on the path of the session. The judge gets together the corrections that saw the same memories. If the path holds five memories or fewer, the judge gets them all. Otherwise, memcore chooses memories without a model.
   - For each correction, BM25 ranks the memories. It scores the words that the quote and the summary share with the description and the body. memcore chooses up to five memories with scores above zero.
   - memcore also includes every memory on that path that the session read by the last correction of the group.

   The judge can find that a chosen memory holds the fact or contradicts it. It can also find that none holds the fact, or that the correction concerns no memory.

memcore turns each answer into a verdict:
- **capture miss:** no memory held the fact.
- **retrieval miss:** a memory held the fact, and the session did not read it before the correction.
- **application miss:** the session read that memory before the correction, and acted against it.
- **stale memory:** a memory says otherwise.
- **unrelated:** the correction concerns only the task of that session.
- **before memory:** memcore saw the session only after the correction. So no agent judges the correction, and it counts as no miss.

The use log decides between a retrieval miss and an application miss, not the agent. A line of `orient` is no read. A read of a session of Codex is a `memcore show`.

A pass has two limits, and ends at the first:
- **The budget**, 2 dollars unless `--budget` says otherwise. The cost is what the agent reports, at API prices. On a subscription, a pass spends the limits of the plan and no money. A pass compares its cost with the budget before it starts a session. It finishes each session that it starts, so it can pass the budget by one session.
- **`--sessions <n>`**, the most sessions of one pass. It needs no price, so it also limits an agent that reports no cost.

`--model <model>` names the model of the agent, `sonnet` by default. The agent is `claude`, the only one that a pass runs. A pass reads no stored setting.

A pass prints one line for each session. Then it prints the totals: the judged sessions, the corrections by verdict, the cost and the sessions that wait. An error of the agent ends the pass with its cause, and the finished sessions stay recorded. A second pass refuses to run beside the first.

The headless session of a pass is memcore's own. It runs in an empty folder, with no tools, no settings, no `CLAUDE.md` and no auto-memory, and it leaves no transcript. memcore marks it with `MEMCORE_INTERNAL`. A call of memcore from a marked session logs nothing, and starts no background work.

A pass appends one record for each transcript to `reflect.jsonl` in the folder of the store. A record names the key of the transcript and the count of lines that the pass read. To judge every session again, delete `reflect.jsonl`, and run a pass. The pass then reads each transcript again, at its full cost. No sync sends the records or the answers.

Each correction has an id: the SHA-256 of its session, its time and its quote. So the id stays the same when a later pass finds the same words. A print shows the first 7 digits of an id, and more while two recorded corrections share them.

A correction is open when it is a miss or a stale memory, and it has no answer. `memcore reflect --list` prints the open corrections, the newest session first. Each one has these lines:
- a head line: the id, the time, the level of the session, the verdict and the memory if any;
- your words, the rule and the reason of the judge, one line each.

A session outside home has no level, so the list shows its directory instead. The first line of the list counts every correction, and the open ones. `memcore reflect --list --all` prints every correction, and the answer of each answered one. The answer of a moved document shows the path that the document has now.

`--list --all` prints a copied turn once. A turn is one redacted `you` line of a transcript. A quote is the words of that line that state a correction. A session that continues another holds the same early turns, so one turn can carry corrections of several sessions.

A group needs two or more distinct sessions. They must share every transcript event through the quoted turn. Each quote must match exactly one `you` line at the recorded time. Later events may differ. A correction without this proof stays separate, such as one with a missing, unreadable or ambiguous transcript. Other verified copies can still group.

A group takes the place of its first member. Its heading shows the time. Each child heading carries its id, session, location and verdict. Each child shows its rule, followed by the reason and answer when present.

When every child quotes the same part of the turn, the group shows only that `Quote`, and no `You` line. When every child quotes the whole turn, the group shows the whole turn once under `You`. When the quotes differ, the group shows the whole turn under `You`, and each child shows its own partial quote. A quote of the full turn never repeats under a child. This example uses invented text and different quotes:

```text
2026-11-23 09:10  Copied turn
  You: Use the project template. Include the impact.
  f1995c2  ~/dev/shop  session 4e14814: before memory
    Quote: Use the project template.
    Rule: Use the project template.
  22a38b6  ~/dev/shop  session 6ef110c: retrieval miss, dev/shop/memories/template.md
    Quote: Include the impact.
    Rule: State the impact in the description.
    Why: The session did not read the memory.
    Answer: dev/shop/memories/template.md
```

`--list` groups its open corrections with the same proof and the same layout. Only open corrections can be members of a group there, so a group needs two open members, and a lone one stays flat. One session can form a group there. Its heading is `Same turn`. A group of several sessions keeps the heading `Copied turn`. Each child keeps its id, so every id stays answerable.

The totals count every correction once, including corrections outside the open list. Use `--answer` with the ids of the corrections you want to answer.

`memcore reflect --answer <id>[,<id>]` records an answer: what happened to a correction. It takes an id, or its first 7 digits or more.
- `--with <path>` names the document of the store that now holds the rule. Exactly one live document must hold the path.
- `--reason <text>` says why. It stands alone for no change, and after `forget` removed the document.

An answer needs `--with`, `--reason` or both, and a second answer of a correction replaces the first. An answer changes no document. It is a line of `answers.jsonl` in the folder of the store. It still holds after you delete `reflect.jsonl`, when the next pass finds the same words. Its print follows each later `move` of its document, so a move needs no second answer. `--list` and `--answer` run no agent, so an agent may run them.

**Learn.** memcore ships the [learn](../skills/learn/SKILL.md) skill, which an agent follows in a session with you after a pass. The agent checks each open correction against memory as it is now. It groups corrections by rule and level, and ranks the groups by independent turns. A turn counts once for each rule and level. A correction outside a proven block counts as one, provisionally, and identical wording proves no copy. Equal groups keep the order of the open list.

The CLI supplies the proof. The skill decides which corrections state one rule. Then it makes the change that fits the verdict, with `remember`, `revise` or `forget`, and records the answer. A new memory goes to the level of the session, or to a wider level that you state. A correction that concerns only its task gets a reason and no memory.

The skill makes at most ten changes in one session. When `remember` warns about the bytes of `orient`, the skill adds no more memories at the top of that level.

**Reads around memcore.** The `PostToolUse` and `PostToolUseFailure` hooks log each file of the folder `files` that a call of `Bash`, `Read` or `Grep` reads. That folder holds each accepted skill and script as a file. So the reads also count what an agent reads around `memcore show`. A file counts when it is a regular file of that folder, with no symlink on its path. The hooks find the files by these rules:
- `Read` reads its `file_path`, and `Grep` reads its `path` when the path is a file. A relative path starts at `cwd`.
- `Bash` reads the files that `cat`, `head`, `tail`, `sed`, `awk`, `grep`, `rg` and `wc` name. A table holds the short options of each. A long option or a letter outside the table makes the command read nothing, as with `sed -i`. A pattern, the text after `<<<`, a heredoc and a destination after `>` read nothing.
- The hooks read a command as a shell does, in a simple form. They know quotes, `#` comments, heredocs, and a `\` that continues a line. They know the redirections `<`, `>`, `>>`, `>&`, `<&`, `&>`, `&>>` and `|&`, with a number before them. `cd` sets the folder of the later commands, unless a `|` joins it or a single `&` ends its list. Backticks and `(` run a subshell, so a `cd` inside them changes no folder after them.
- Only the input of `PostToolUse` and `PostToolUseFailure` counts. A failed call counts only for `Bash`, and only when its error starts with `Exit code `. That error means that the command ran.

The hooks read only this simple form, so `stats` calls these reads "around memcore". Their limits:
- a variable other than `$HOME`, such as a loop variable, counts nothing;
- globs and scripts count nothing either;
- a literal path inside a loop counts once, however often the loop runs;
- `~user`, `cd -` and a `cd` of several words resolve to nothing, as does a later relative path;
- the hooks cannot tell which side of `&&` or `||` ran, so they count both.

**Discussions.** You and agents of several providers hold a discussion in one note. A discussion is a note with at least one post, so it adds no kind. Each participant posts under its own name, and addresses any other participant. A waiting agent gets each post that addresses it, so you relay no message.

`memcore post <note> --as <participant>` appends a post, and memcore writes its heading in ASCII:
- The heading is `## <number> - <author> - <YYYY-MM-DD HH:MM>`, then optionally ` - to <name>, <name>`, then optionally ` - re <number>`.
- The number is the highest number in the note plus one. The lock `post.lock` in the folder of the store keeps it unique on one machine.
- The time is the local time of the machine, to the minute.
- A participant name is lower case letters and digits, in groups joined by one hyphen, 32 characters at most.
- `post` refuses a text that holds a post heading, a `--re` that names no post, and a likely secret.

A post is a new version of the note. Two machines that post to one note at the same time make a conflict of heads. You end it with `revise`, as [Store](store.md) describes.

A participant runs a loop: it posts, runs `memcore wait <note> --as <participant>`, and answers what `wait` prints. Only `--to` wakes a participant. So a post with no `--to` wakes nobody, and two agents answer each other only by explicit address. `wait` returns when an unread post by another participant addresses it. It prints the note from the first unread post to the end.

A post is unread when it comes after the last post that `wait` printed to the participant. `wait` records the heading of that post in the folder of the store, for each participant and note. Without that record, or when no post holds its heading, the last post of the participant counts instead. So a lost record skips only the posts before the last post of the participant. And a post that arrives while the participant writes an answer is still unread at the next `wait`.

`wait` reads the note at its head in the store, once each second. It takes no lock and writes no version. After `--limit <seconds>`, it prints one line that says to run it again. A tool call that runs `wait` needs a timeout above that limit.

More rules of a discussion:
- Nothing proves a name. Every agent runs as you on one machine, so `--as` is a claim.
- `orient` leaves both commands out, because they are rare. An agent finds them through `memcore help`, and learns the loop from `memcore help post` and `memcore help wait`.

**Any agent.** The whole integration is one instruction in `AGENTS.md`<sup>[1](#sources)</sup>. It says: run `memcore orient` at the start of every session and follow it. The output of `orient` teaches the rest: the commands, the rules, the indexes and the skill descriptions. `memcore help <command>` holds the full text and the input of a command.

At session start, `orient` tells the agent when to record a rule. When you correct it or settle a choice, it checks whether future sessions need the rule. A correction needs no mark, and a fix for one task needs no memory. The agent keeps your conditions.

It uses the config or spec when one holds the rule, and else searches the memories. Then it does one of these:
- it leaves a correct memory unchanged;
- it revises one within its scope;
- it remembers one fact.

A new memory stays at the level of the project, unless you state a wider scope. The agent records the rule before it goes on.

memcore reads the session of Codex from `CODEX_THREAD_ID`, which Codex sets for each command that it runs. So the use log and a memory name the session of Codex. memcore logs no session of another agent.

**Claude Code.** Claude Code needs no instruction, because `init` adds five hooks to its settings:
- The `SessionStart` hook runs `orient` for the directory of the session, at every start, resume, clear, compaction and fork. Claude Code adds the output to the context, so a session sees `orient` without an instruction. The hook also logs the start of the session. Claude Code passes a hook output over 10,000 characters only as a file and a preview. So the hook prints at most 9,500 bytes:
  - When the full `orient` fits, the hook prints it unchanged.
  - Otherwise, the first line names each level that the print shortens, and tells the agent to run `memcore orient`.
  - A short print first leaves out the descriptions of the largest levels, one level at a time. Each path stays.
  - When the paths of every level do not fit, the print replaces levels with one line each, the largest first. The line counts the documents of the level.
  - When even the header and the first line do not fit, the hook prints one fixed line. That line tells the agent to run `memcore orient`.
- The `UserPromptSubmit` hook finds your marks: `#again`, `#wrong` and `#stale`. It logs each mark, and tells the agent to find the memory and revise it, or to remember the fact. It logs no word of your prompt.
- The `SessionEnd` hook only logs its event. The sync that the call starts archives the transcript.
- The `PostToolUse` and `PostToolUseFailure` hooks run after each call of `Bash`, `Read` or `Grep`, by the matcher `Bash|Read|Grep`. They log the files that the call read, as **Reads around memcore** above describes. They log no text of the call, always exit 0 and print nothing. A call that reads no file logs no line.

Each hook runs memcore by its full path, so it does not depend on the `PATH` of Claude Code. When the folder of the store is not `~/.memcore`, each hook also sets `MEMCORE_HOME`. The `SessionStart` hook passes it on to the commands of the agent, through the environment file of the session.

Where the agent's permissions allow it, `init` also denies the agent direct edits in the folder of the store. So `memcore` stays the only way in. It denies `accept`, `purge` and `ui` there too, the commands that only you run. `init` gets no rule, because a rule cannot tell `--dry-run` apart. memcore refuses an agent for the rest of `init` and `join`. `--undo` removes the hooks and the rules that `init` and `join` added.

**Voice.** memcore ships the [voice](../skills/voice/SKILL.md) skill, which sets how agents talk to you and write. An agent never thinks to look up how to write, because it writes all the time. So `orient` pins the skill's "Always" and "Talking" parts, and the "Writing" part loads when an agent writes a document.

**Cleanup.** memcore also ships the [cleanup](../skills/cleanup/SKILL.md) skill. It tidies one level of the store while you watch: names, descriptions, topic folders, levels and sizes. It proposes every change before it applies one, and records its findings in a note at the level. Its survey counts the lines of the level in `orient`, and the bytes of the whole print. A print can pass the 9,500 bytes of the `SessionStart` hook far under the budget of 40 lines.

**Building.** memcore also ships three skills for changes to code: [plan](../skills/plan/SKILL.md), [build](../skills/build/SKILL.md) and [review](../skills/review/SKILL.md). The plan skill turns a task into small steps that an agent with no context can build. After you approve the plan, the build skill builds every step in a worktree. Each step gets one commit and one review. The review skill prefers an agent from another provider as the reviewer.

memcore ships as one static executable for each target, with SQLite inside. For a reflect pass it runs the agent that you already use. So you install nothing else. See [Architecture](architecture.md).

## The search of the documents

The search of the wiki, `search --memory <words>` and the first part of `search <words>` share one rank.

Each search builds an FTS5 index of the shown documents in a database in memory. It drops the index at its end. No file holds the index, so a purge, a fetch and a sync have nothing to update.

The index holds three columns of each document: its path, its description, and its body after the frontmatter. A document with no frontmatter has no description, and its whole text is its body.

A word matches a whole word of a column, without regard to case. The tokenizer `unicode61` splits a path at each `/`, `.` and `-`, so `search` matches a word of a path. An argument with a space is a phrase, and no word is an operator. A document must hold every word.

Each column also has an index of its own. The score is the sum of the `bm25` of each column, times its weight. The weight is 10 for the path, 5 for the description and 1 for the body. `bm25` counts how often a word occurs, and how long its column is. So a long body does not weaken a match in the path.

A match in the path usually ranks above a match in the description. A match in the description usually ranks above a match in the body. A word that most paths hold weighs little in the path, as any common word does.

`search` at the terminal doubles the score of a document at a level on the path of the working directory. Those levels are the root, the level of the directory, and each level between them. Outside home, no level gets the boost. The wiki has no working directory, so it boosts no level. A tie keeps the order in which the store lists the documents.

The text of a hit is a cut of about 16 words around the match. It comes from the body when the body matches, and else from the description. A match in the path alone gives the start of the body. With no body, it gives the description, and with neither, the path.

`search --memory` prints the best 20 documents, and the wiki gives the best 50.

## Sources

1. AGENTS.md <https://agents.md>
