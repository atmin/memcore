# memcore

*Long-term memory for you and your agents.*

memcore is long-term memory for the agents you work with, kept as Markdown documents in one local SQLite database. The head of each document holds what is true now, and its versions hold earlier beliefs. The `memcore` command does the work for the agents. It needs no other program. For a reflect pass, it runs the agent that you already use.

Agents forget between sessions, so you repeat the same instructions again and again. Your attention is the scarcest resource in this work. memcore keeps what you teach your agents, so you never tell an agent the same thing twice.

**Status:** the store, the write-read loop and the correction loop exist. `init` sets up the store and Claude Code. It imports auto-memory, and it adds the hooks and the permissions. `orient`, `show`, `history`, `search`, `remember`, `revise`, `forget`, `move`, `draft`, `verify`, `stats` and `reflect` work on the store. `review` and `accept` hold the skills, the scripts and the conventions files until you accept them. `export` writes the documents as a tree, and `import` reads a tree. `post` and `wait` hold a discussion of you and agents in one note.

A sync delivers the store to a bucket as sealed objects, and fetches the objects of your other machines. The same sync archives the transcripts of Claude Code and Codex, redacted. `search` ranks the documents, and then finds the lines of these transcripts. `purge` removes a body or a session for good. `memcore ui` opens the local wiki to browse and search the store.

In the wiki, choose History to see changes to the level, folder or document in the header.
Select a range to compare changes by document. Inspect one version and return to the range.
You can read earlier text even after a forget, while the store holds it.
Review shows all held versions and gives you the commands to accept them at a terminal.

Git Ribbon counts changed lines and prints patches in the CLI. It also draws the comparisons and gives the whole [wiki](docs/wiki.md) its style. You need no Git installation.

`memcore reflect` finds your corrections in new transcripts, and says which of them memory should have prevented. With the learn skill, an agent then turns those corrections into changes of memory.

These docs describe what memcore does today. A trial exists outside this repo: one person's agent memories, imported and consolidated by hand.

## Principles

- **Agents act, and you verify.** An agent writes a memory, a note or a plan, and it takes effect at once. A skill, a script and a conventions file wait for your accept. You read the versions in the wiki, or with `memcore history`, when you choose.
- **Lean context, progressive disclosure.** An agent sees the least it needs. It reaches anything else in a few small hops, as an index keeps a large table one small read away.
- **Plain Markdown, one local database.** Each document is Markdown, and `export` writes the tree. memcore keeps no vector store, and memory needs no service. A sync starts only at the end of a command. The resident memcore only serves the wiki, and `memcore ui --stop` stops it.
- **Local first.** Memory lives in the store on each machine, and it works without a network. Local redaction runs before anything leaves. The store syncs through a bucket of sealed objects, which the bucket cannot read. Redacted transcripts go to the provider of your agent only when you run a reflect pass.
- **Any agent.** A stock agent learns memcore from one instruction. The formats are open standards, so nothing ties memcore to one agent.

## Docs

These docs describe memcore. An agent that uses memcore loads none of them: it runs `memcore orient` and follows it. Each line below says when to read a doc, for you and for an agent that changes this repo.

- [Conventions](AGENTS.md): read before you change code or docs in this repo. It covers the work, the code, the tests, the verification and the commits.
- [Install](docs/install.md): read when you set up memcore on a machine. It covers the install, `memcore init`, a second machine, the import of an earlier git store, what runs on its own, and the uninstall.
- [Glossary](docs/glossary.md): read before you name anything. It gives each term in the docs one meaning.
- [Layout](docs/layout.md): read when you place or find a document. It covers levels, kinds, the index, placement and lookup.
- [A memory](docs/memory.md): read before you write a memory. It covers the frontmatter and the body.
- [Store](docs/store.md): read when you build or change the database, or need the rules of versions, heads and conflicts. It covers the schema and the writes.
- [Sync](docs/sync.md): read when you set up a bucket, or build or change the sync. It covers the keys, the objects and the purge.
- [Wiki](docs/wiki.md): read when you use or build the page of `memcore ui`. It covers the server and its limits.
- [Interface](docs/interface.md): read when you use or build `memcore`. It covers the commands and how a stock agent learns them.
- [Architecture](docs/architecture.md): read when you build or change `memcore`. It covers its parts, concurrency and local state.
- [Transcripts](docs/transcripts.md): read when you work with transcripts. It covers what the archive keeps and how memcore redacts it.
- [Prior art](docs/prior-art.md): read when you compare memcore with other tools. It covers what exists and what memcore adds.

## Skills

memcore ships these skills, and this repo follows them itself. The voice skill applies to every reply and every document. The plan, build and review skills are for changes to code, in this repo and in yours. The cleanup skill tidies a level of the store. The learn skill turns the corrections of a reflect pass into changes of memory.

- [Voice](skills/voice/SKILL.md): read before you write any reply or document. It covers how agents talk and write.
- [Plan](skills/plan/SKILL.md): read when you plan a change that needs more than one commit. It covers the rules and the template of a plan.
- [Build](skills/build/SKILL.md): read when you get an approved plan. It covers the worktree, the steps, the stops and the report.
- [Review](skills/review/SKILL.md): read when a plan or a commit needs a review. It covers the choice of the reviewer and the answers.
- [Cleanup](skills/cleanup/SKILL.md): read when a level of memory is hard to read, or over its budget. It covers the survey, the proposal and the changes.
- [Learn](skills/learn/SKILL.md): read after a reflect pass, when corrections are open. It covers the change for each verdict, the limits and the answers.
