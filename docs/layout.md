# Layout

The store mirrors your home directory. Each document lives at the highest level where it holds. When an agent cannot tell how far a memory holds, it keeps the memory at the level of the project. You state a wider scope. A path names a document as if the store were a tree of files. The store keeps rows, and `export` writes the tree.

```
store/
├── memories/            you, in every project
├── skills/              procedures that hold everywhere
├── bin/                 scripts, linked onto your PATH
├── dev/                 ~/dev
│   ├── memories/        what holds across your personal projects
│   └── app/             ~/dev/app
│       └── …
└── work/                ~/work
    ├── memories/        what holds across work repos
    ├── plans/           plans that span work repos
    ├── bin/             scripts for your work repos
    └── shop/            ~/work/shop
        ├── conventions.md
        ├── glossary.md
        ├── memories/
        │   └── payments/    a topic folder, with its own index
        ├── plans/
        ├── notes/
        ├── skills/
        └── bin/
```

Every level has the same parts:
- an index, with one line per document or child level;
- a folder per kind of document;
- a folder per child level.

An index is a query, and a level has no `README.md` file. memcore builds the index of a level from the shown versions of its documents each time it prints one. The sections below say how. `memcore show <level>/README.md` prints it, as `show work/shop/README.md` does for `~/work/shop`. The root index is `show README.md`. No version holds an index, and `export` writes none.

The root is a level like any other, so nothing sits there loose. The folder gives the kind, so a filename gives only the topic.

| Kind | Holds |
| --- | --- |
| `memories/` | One current fact per file. When a fact is superseded, `forget` removes it, and its versions stay in the store. |
| `plans/` | How to do one piece of work, written for an agent with no context. A plan is forgotten when its work merges. |
| `notes/` | Dated investigations. A note records findings at the time, not current truth. A note can hold a [discussion](interface.md), in posts of you and agents. |
| `skills/` | One folder per skill, in the open SKILL.md format<sup>[1](#sources)</sup>. A skill is a procedure that an agent follows, with any scripts it needs. |
| `bin/` | Scripts: one executable file each, with any shared helper beside it. `accept` links each script onto your `PATH`. |
| `conventions.md` | The rules of one repo, for an agent with no context. A repo that keeps its own `AGENTS.md` needs no conventions file. |
| `glossary.md` | The agreed terms at this level, each with one meaning. Agents use these terms and no synonyms for them. An entry may end with the words it forbids. `verify` blocks a document that uses one of them. Such an ending reads `Not: notebook, vault.` Any level can have a glossary. |

The indexes use the shown version of each document. A document that `forget` removed has no line in any index, except a skill, a script or a conventions file. Such a forget waits, so its accepted version keeps its line until you accept the forgotten version.

A path that you name, as in `memcore show <path>`, starts at the root of the store. `show` also takes that path with a leading slash, or as a link `memcore:///<path>`. It decodes the escapes of a link once. See [Interface](interface.md). `show <path>@<version>` prints an old version of a removed document.

**Topic folders.** A large level groups its memories or notes in topic folders:
- A topic folder sits inside `memories/` or `notes/`, as `memories/payments/`. It can hold more topic folders.
- A folder directly in a level is a child level. So a topic folder never sits there.
- Its `README.md` is its index, and a stored document. You or an agent write its frontmatter, with a `name` and a `description`. `show` prints the list of the folder below the frontmatter.
- A topic folder name is lower case with hyphens, and no reserved name of a level.

`draft topic memories/payments --description <text>` starts a topic folder. `remember --topic` and `draft note --topic` write into one, and `move` files a document into or out of one. `move` also carries a document to another level. The last document out takes the folder with it, and `forget` removes the index of an empty one. memcore never picks a topic: an agent or a skill picks it.

**Scripts.** An agent writes one-off scripts wherever it works. A script enters `bin/` only when it recurs: you ask for it. `draft script <name>` starts it from the template, and `revise` fills it. The template starts with a shebang, then one comment line that says when to run the script, then its usage. That comment line is the script's index line.

**Drafts.** `draft <kind> [<name>]` starts a document from its template, at its level, and `revise` then fills it. A conventions file and a glossary take no name:
- a plan: the template of the [plan](../skills/plan/TEMPLATE.md) skill, with its name and description;
- a note: its name, its description, a title and the date of the draft;
- a topic folder: the frontmatter of its index, with its name and its description;
- a script: a shebang, its comment line, its usage and `set -eu`;
- a helper, or a file inside a skill: an empty file;
- a skill: its `SKILL.md`, with its name, its description and a title;
- a conventions file or a glossary: a title for the level.

A script runs the same way every time, from its arguments, with no decision inside. A procedure with judgment is a skill, and a skill carries any scripts that it needs. So a script is one executable file, and a shared helper sits beside it, not executable and never linked. Anything that needs a folder or a decision is a skill. Starting the local stack with one command is a script. Setting up a worktree, with steps and a check at the end, is a skill.

A script name is global, because a command name is. It is unique in the store, and memcore refuses a name that a command on your `PATH` already uses. The level says only where the script lives and which agents see it in their index.

`accept` links each accepted script onto `~/.local/bin`, and the next update of the folder `files` removes the links of the scripts that went. A link points into the folder `files` of the store, which holds each script as you accepted it. So a script and its helpers run as you accepted them. A revision waits for your `accept`. Until you accept, a new script has no link, and `orient` lists no line for it. `accept` links no script whose name a file in `~/.local/bin` already holds, unless memcore made that link.

**Index.** memcore generates every index from the frontmatter of the documents, each time it prints one. So an index is a query over the store, and it never goes stale. Nobody writes an index by hand. The one exception is the frontmatter of a topic index, a stored document that `draft topic` and `revise` write. Each line says when to read:
- the line of a memory, a plan, a note or a skill is the `description` in its frontmatter;
- the line of a conventions file is fixed: "Read before you change anything in this repo.";
- the line of a glossary is fixed: "Read before you name anything at this level.";
- the line of a script is the first comment line of the script;
- the line of a document without a description, or a script without a comment line, says so;
- the line of a topic folder is the `description` of its index, and its link text ends in `/`;
- the line of a child level is fixed: "Read when you work under ~/<level>."

An index starts with a title: `# ~` for the root, and `# ~/<level>` for any other level. A section for each kind follows, in a fixed order: Memories, Skills, Scripts, Conventions, Glossary, Plans, Notes and Levels. The index leaves out an empty section. Each line links to its document by the path from the level, then gives the line. The line of a child level names the directory and links to its folder, as `[bin](+bin/README.md)`. The index of a topic folder starts with its frontmatter, then the title `# <folder in the level> in ~/<level>`. A Topics section lists its topic folders, then a section of its kind lists its documents. The index of a shop repo looks like this:

```markdown
# ~/work/shop

## Memories

- [api-versions](memories/api-versions.md): Read when you call the API: it has two versions.

## Conventions

- [conventions](conventions.md): Read before you change anything in this repo.

## Levels

- [web](web/README.md): Read when you work under ~/work/shop/web.
```

A level has a budget of 40 lines. The budget counts what `orient` prints for the level: its memories, skills, scripts, conventions and glossary. `orient` prints no child level, because an agent never loads a sibling. It prints a topic folder of memories as one line, and the budget counts it once. It prints plans and notes as one line with their counts, inside topic folders too. So the budget limits what an agent sees, not what a level stores. `remember` warns past the budget and does not block.

The budget counts lines, and the `SessionStart` hook adds a limit in bytes for the whole path. The hook shows `orient` in full only up to 9,500 bytes. That limit covers the header and every level up to the root (see [Interface](interface.md)). Long descriptions can pass that limit within the budget. So `remember` also warns when the `orient` of its level passes 9,500 bytes.

**Placement.** Where a document goes follows from where the agent works:
- The working directory maps to the toplevel of the git repo that holds it, as a path relative to home. A worktree maps to its main checkout, through the common git directory. memcore reads the `.git` entry and runs no git.
- A directory in no repo maps to itself. Home maps to the root.
- A document that spans repos goes to the level of their common parent.
- A document about you goes to the root.

So a plan that you ask for anywhere in `~/work/shop` goes to `work/shop/plans/`. memcore creates a level and its missing ancestors on the first write there. A directory outside home has no level: reads there show the root, and writes fail with that reason.

A directory can carry any name, so its folder could collide with a kind folder of the level. So memcore escapes each segment of the level on its own:
- A segment gets a `+` in front when it names a kind folder or file, `README.md` or `.git`, ignoring case. So `~/bin` maps to `+bin/`, and `~/dev/Notes` maps to `dev/+Notes/`.
- A segment that starts with `+` gets one more, so `~/+tmp` maps to `++tmp/`.
- Every other segment stays as it is.

So each directory maps to one folder, and each folder maps back to one directory. A folder that no directory maps to, such as `+tmp/`, is not a level, and the index leaves it out.

**Lookup.** An agent reads the indexes from its own level up to the root, as `orient` prints them. Then it opens documents on demand. A skill's index line is its description. So skills load the way agents expect: the description first, the body on demand. Each memory names the sessions it came from.

## Sources

1. Agent Skills, the SKILL.md specification <https://agentskills.io>
