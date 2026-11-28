package commands

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/atmin/memcore/internal/store"
)

// helps holds the help of each command: its input and format, with one minimal valid input.
var helps = map[string]string{
	"orient": `memcore orient

Takes no input. It prints the commands, the voice skill to follow, and the indexes
from the working directory up to the root. Run it at the start of every session.
`,
	"show": `memcore show <path>

Prints one document by its path in the memory repo, as orient lists it.
A skill prints as the person accepted it. For example:

  memcore show dev/memories/tests-before-code.md
`,
	"remember": `memcore remember [--new] [--at <dir>] [--topic <topic>] < memory.md

Reads one memory from standard input: a frontmatter between two --- lines, then the body.

  name         the subject, in lower case with hyphens, unique in the memory repo
  description  one line that says when to read the memory, such as "Read before you ..."
  type         user, feedback, project or reference
  sessions     leave it out: memcore fills it from the session of the agent

The body states one fact. A feedback memory ends with **Why:** and **How to apply:**.
Link another memory with [[name]].

memcore places the memory at the level of the working directory. --at places it at the
level of a directory on the path up to home: --at ~ for a fact about the person, in every
project. --topic places it in a topic folder of the memories folder, as --topic stedo/cost,
and memcore draft topic starts that folder. When memories on the path share most words of
the description, memcore lists them and writes nothing, unless --new.

Example:

memcore remember <<'EOF'
---
name: tests-before-code
description: Read before you write code: the tests of a step come first.
type: feedback
---

Write the tests of a step before its code.

**Why:** A test written after the code proves what the code does, not what it should do.
**How to apply:** Name the tests in the plan, and commit them in the step with their code.
EOF
`,
	"revise": `memcore revise <path or name> --reason <text> < document

Replaces one document with the whole new version on standard input, and records the reason.
Name a memory by its name, and any other document by its path, as orient lists it.

For a memory, the input has the frontmatter of memcore remember, with the same name: a new
name is memcore move. memcore keeps the sessions and adds this one.
A plan, a note or a skill keeps its frontmatter, and a script keeps its mode.

When the last change of the document is not pushed yet, the revision folds into that change
at the next push. Example:

memcore revise tests-before-code --reason "The tests go in the same commit." <<'EOF'
---
name: tests-before-code
description: Read before you write code: the tests of a step come first, in its commit.
type: feedback
---

Write the tests of a step before its code, and commit them with it.
EOF
`,
	"forget": `memcore forget <path or name> --reason <text>

Removes one document, and records the reason. Name a memory by its name, and any other
document by its path, as orient lists it. A skill goes by its folder or its SKILL.md, with
everything in the folder.

forget refuses while another document links to the one it removes, and names that document:
revise it first. A level left with no document goes too. When the document was never pushed,
the removal folds into the commit that added it at the next push, so neither remains.
For example:

  memcore forget tests-before-code --reason "The plan template now says it."
`,
	"move": `memcore move <path or name> <new name or path> --reason <text>

Renames a memory, a note or a plan, or moves it to a topic folder or another level, and
records the reason. Name a memory by its name, and any other document by its path, as
orient lists it. The second argument is one of these:

  <name>                a new name in the same folder
  <folder>/             a folder of the same kind at any level, which keeps the name
  <folder>/<name>.md    a new path, with a new name

The same commit sets the name in the frontmatter, and rewrites every link to the document
and the relative links inside it. For a memory, it rewrites every [[name]] too. A topic
folder or a level that the move leaves empty goes. move refuses a name that another memory
holds, a path that exists, a topic folder that does not exist, and a move that adds a fault.

move carries a document whole, with its sessions. A promotion rewrites a lesson without the
names of its projects, so it is a new memory: memcore remember --at. For example:

  memcore move reference-payments payments-api --reason "The name states the topic."
  memcore move payments-api work/shop/memories/payments/ --reason "It belongs to payments."
  memcore move payments-api work/memories/ --reason "It holds for every repo under work."
`,
	"draft": `memcore draft <kind> [<name>] [--description <text>] [--at <dir>] [--topic <topic>] [--exec]

Starts a document from its template at the level of the working directory, or of --at,
and commits it. Then memcore revise fills it. The kinds:

  plan <name>          plans/<name>.md, from the plan template; needs --description
  note <name>          notes/<name>.md, a dated investigation; needs --description;
                       --topic places it in a topic folder, as notes/<topic>/<name>.md
  topic <kind>/<topic> the README.md of a topic folder in memories or notes, as
                       memories/stedo; needs --description, which says when to read it
  script <name>        bin/<name>, executable; --description is its comment line
  helper <name>        bin/<name>, a file beside the scripts, not executable
  skill <name>         skills/<name>/SKILL.md; needs --description
  skill <name>/<file>  a file inside an existing skill; --exec makes it executable
  conventions          conventions.md, the rules of the repo
  glossary             glossary.md, the terms of the level

A name is lower case with hyphens. A script name is unique in the memory repo, and no
command on PATH may hold it. A topic folder groups the memories or notes of one topic, and
memcore writes its index below the frontmatter. A nested topic needs its parent first. A description says when to read, or when to run. For example:

  memcore draft note slow-search --description "Read when search is slow."
`,
	"post": `memcore post <note> --as <participant> [--to <participant>] [--re <number>] < text

Appends one post to a note, and commits it. The text of the post comes from standard input.
A note with posts is a discussion, and memcore draft note starts the note. memcore writes
the heading of each post, with its number and the local time to the minute:

  ## <number> - <author> - <YYYY-MM-DD HH:MM> - to <name>, <name> - re <number>

The parts "to" and "re" are optional. The number is the highest number in the note plus one.

  --as <participant>  the author, such as fable: lower case letters and digits, in groups
                      joined by one hyphen, 32 characters at most
  --to <participant>  a participant whom the post addresses; it may repeat
  --re <number>       the post that this one answers, which must exist

--to wakes a participant who runs memcore wait on the note. A post with no --to wakes
nobody. The text holds no post heading. When the last change of the note is not pushed,
the post folds into that change at the next push. For example:

  echo "Is the API stable?" | memcore post notes/api-review.md --as fable --to astra
`,
	"wait": `memcore wait <note> --as <participant> [--limit <seconds>]

Blocks until a post of a note addresses the participant, then prints each unread post.
It prints the note from the first unread post to the end, and returns.

A post is unread when it comes after the last post that wait printed to the participant.
Before the first wait, a post is unread when it comes after the last post of the participant.
Only a post with --to <participant> by another participant ends the wait.

wait reads only committed posts, as the tip of main holds them. A post that the person
writes in a text editor counts after the person commits it. Without such a post, wait reads
the note again each second. After --limit seconds, 100 by default and 3600 at most, it
prints one line that says to run it again, and returns no error. So a tool call of an agent
that runs wait needs a timeout above the limit.

A participant in a discussion runs this loop:

  1. memcore post addresses the others.
  2. memcore wait gets their answers.
  3. memcore post answers what wait printed, and the loop starts again.

For example:

  memcore wait notes/api-review.md --as astra
`,
	"verify": `memcore verify <path>

Checks a document, or every document under a path, for dead references and forbidden
words, and warns on a description that names no moment to read. Outside notes, it also
warns on a name with a hyphen that a memory held before a move or a forget. For example:

  memcore verify dev/memories/tests-before-code.md
`,
	"snapshot": `memcore snapshot [--from <dir>]

Takes no input. It commits the new transcripts of Claude Code and Codex to the transcripts
branch of the memory repo, trimmed to the conversation and redacted. memcore never pushes
that branch. --from reads only another folder in the layout of ~/.claude/projects, such as
an old copy, and no folder of Codex:

  memcore snapshot --from ~/old-projects
`,
	"inbox": `memcore inbox

Takes no input. It fetches, then prints a summary of the newest week in three lines, as
memcore stats measures it. Then it lists the unpushed commits as the fold at push leaves
them, for the review of the person. Each entry counts the fixups that fold into it. When the
fold drops commits, the list ends with their count.
`,
	"reflect": `memcore reflect [--budget <dollars>] [--sessions <n>] | --list [--all] | --answer <id>[,<id>] [--with <path>] [--reason <text>]

It runs one reflect pass. Only the person runs a pass, at a terminal, because a pass sends
redacted transcripts to the provider of the agent, and spends the limits of its plan.

A pass reads each transcript of the transcripts branch that it has not judged yet, of a
main session of Claude Code or Codex with a logged start. It skips a codex exec run. Your
agent, headless, lists your corrections in it. The judge gets together the corrections
that saw the same commit of memory. If the path of the session holds five memories or
fewer, it gets them all. Otherwise, memcore chooses up to five matches per correction. It
also includes each memory on that path that the session read by the last correction in
the group. The pass gives each correction one verdict.

  capture      no memory held the fact
  retrieval    a memory held the fact, and the session did not read it
  application  the session read the memory, and acted against it
  stale        a memory says otherwise
  unrelated    the correction concerns no memory
  before       memcore saw the session only after the correction, so no agent judges it

A pass proposes no change and commits nothing. It ends at its budget, or after --sessions
sessions, whichever comes first. The budget is in dollars at API prices, as the agent
reports them: on a subscription, a pass spends the limits of the plan, and no money. A
pass starts a session only while its cost is below the budget, and it finishes each
session that it starts. So a pass can pass its budget by one session. These settings of
the memory repo change the defaults:

  git config memcore.reflectbudget 2       the budget of a pass
  git config memcore.reflectmodel sonnet   the model of the agent
  git config memcore.reflectagent claude   the agent, and claude is the only one now

--list runs no pass, and an agent may run it. It prints the open corrections, the newest
session first, each with its id, its verdict, your words, the rule and the reason of the
judge. A correction is open when it is a miss or a stale memory, and it has no answer.
--list --all prints every correction, and the answer of each answered one.

--list --all prints a copied turn once. A turn is one of your lines in a transcript. A
quote is the part of that line that states the correction. Two or more distinct sessions
form a group when they share every transcript event through the quoted turn. Each quote
must match exactly one of your lines at the recorded time. Later events may differ. A
correction without this proof stays single. The first line counts each correction once,
including every correction in a group.

--list groups its open corrections the same way, and two open corrections of one session
can form a group, headed Same turn. A group of several sessions is headed Copied turn. A
lone open correction stays flat. The learn skill counts a turn once for each rule at each
level. A correction outside a group counts as one, provisionally. Identical wording proves
no copy.

--answer runs no pass either, and an agent may run it. It records what happened to a
correction, by the id that --list prints, or by its first 7 digits or more. Name one or
more correction ids. Each receives its own answer. It takes these flags:

  --with <path>    the document of the memory repo that now holds the rule
  --reason <text>  why: for no change, or after forget removed the document

An answer needs --with, --reason or both. A second answer replaces the first. An answer
changes no document: it is a line of the local state, in .git/memcore/answers.jsonl.

Examples:

memcore reflect --list
memcore reflect --list --all
memcore reflect --answer 3f9c2ab --with dev/memories/ask-before-push.md
memcore reflect --answer 3f9c2ab,80d41e7 --reason "It concerns only its task."
`,
	"stats": `memcore stats [<path>]

It measures whether memory helps, from the use log and git history,
and calls no agent. For each week of 7 days up to now, newest first, it prints:

  capture   the memories and the other documents written, by command
  review    the commits of the queue created, pushed and dropped, and the accepted memories:
            a memory revised or forgotten within 14 days after its push is a mistake
  use       the sessions, the reads per session, and the five most-read memories
  context   the prints of orient per session, and the words and estimated tokens of one print
  friction  the failed calls of memcore, grouped by error
  marks     the count of #again, #wrong and #stale

Then it lists the memories with no logged read in 30 days.

With a path of the memory repo, such as work/shop, it prints only the reads of each memory,
note and plan under that path instead, most read first. It counts the whole use log, and a
read counts under the path that its document has now. The path . covers the whole repo.
`,
	"push": `memcore push [--expect <commit> | --auto]

The person runs it at a terminal, and confirms. An agent runs it only when the person asks.
It refuses uncommitted changes, fetches, and folds each fixup into the commit it corrects.
Then it pushes the unpushed commits. An agent pushes only memories, notes, plans and
indexes. For a skill, a script, a helper, a conventions file or a glossary, it names the
commits, and the person pushes them. With --expect <commit>, it pushes nothing unless main
is at that commit, so it pushes only the queue that the person reviewed.

With --auto, it is the automatic push, which memcore starts itself. It asks nothing, and
it pushes nothing unless the person set memcore.autopush in the git configuration of the
memory repo, as git config memcore.autopush 24h. Then it pushes each commit of memories,
notes and plans whose newest change is older than that delay, with its fixups folded in.
Every other commit waits for the person. memcore inbox shows the state of each commit.
`,
	"recover": `memcore recover

Only the person runs it, at a terminal, after a fetch finds that the remote no longer holds
the accepted history. It lists the accepted commits that the remote lost, and the queue.
After the person confirms, it drops the lost commits here and moves the queue onto the remote.
`,
	"drop": `memcore drop <commit> [--reason <text>]

Only the person runs it, at a terminal. It removes one commit of the review queue, with the
fixups that fold into it, and records the reason.
It refuses an accepted commit, and a drop that leaves a reference dead. memcore inbox lists
the commits. For example:

  memcore drop 1a2b3c4 --reason "Not a fact: a status of one ticket."
`,
	"ui": `memcore ui
memcore ui --install | --uninstall

Only the person runs it. It opens a window to review the queue, drop commits, push, browse
the memory repo and search its text. A push from the window pushes the queue that the window
shows, after the person confirms there.
The window is a native window. Without one, as on a Linux without WebKitGTK, it is a
Chromium app window or the default browser. Its server listens on 127.0.0.1 only, and stops
when the last window closes. A second memcore ui opens one more window on the same server.

--install writes the application of the window: memcore.app in ~/Applications on macOS,
with a copy of memcore, or a desktop entry on Linux. Run it again after a build from source.
It keeps the PATH of the call, and MEMCORE_REPO when it is set.
--uninstall removes the application. Both work before init.
`,
	"help": `memcore help [<command>]

Lists the commands, or shows the input of one command, with an example. For example:

  memcore help remember
`,
	"init": `memcore init [--dry-run] <remote>
memcore init --undo

Only the person runs it, at a terminal. It creates the memory repo when the remote is empty,
and clones the remote otherwise. With Claude Code, it then snapshots the transcripts, imports
auto-memory, and adds the hooks and the permissions to ~/.claude/settings.json, after it shows
the diff and asks. It ends with the report of inbox. A second run adds only what is new.

--dry-run builds the memory repo at MEMCORE_REPO, and prints the change of the settings
without making it. An agent may run it. --undo removes what init added to the settings.
It fails when you answer no to its diff, and while a hook in the settings still runs memcore.
Without a memory repo, it has nothing to undo.
For example:

  memcore init git@example.com:you/memory.git
`,
}

// help returns the help of a command.
func help(c Command) string {
	if h, ok := helps[c.Name]; ok {
		return h
	}
	return fmt.Sprintf("memcore %s\n\n%s\n", strings.TrimSpace(c.Name+" "+c.Args), c.Text())
}

// runHelp lists the commands, or prints the help of one.
func runHelp(env Env, args []string) error {
	if len(args) > 1 {
		return usageErr("usage: memcore help [<command>]")
	}
	if len(args) == 1 {
		for _, c := range Table() {
			if c.Name == args[0] {
				_, err := io.WriteString(env.Out, help(c))
				return err
			}
		}
	}
	for _, c := range Table() {
		if !c.Hidden {
			fmt.Fprintf(env.Out, "  memcore %-20s %s\n", strings.TrimSpace(c.Name+" "+c.Args), c.Text())
		}
	}
	fmt.Fprintln(env.Out, "\nmemcore help <command> shows the input of a command, with an example.")
	if len(args) == 1 {
		return usageErr(fmt.Sprintf("no command %q", args[0]))
	}
	return nil
}

// inputError is a wrong argument or a wrong input, which Run ends with the pointer to the help.
type inputError struct{ err error }

func (e *inputError) Error() string { return e.err.Error() }
func (e *inputError) Unwrap() error { return e.err }

// usageErr returns the error of a wrong argument.
func usageErr(msg string) error {
	return &inputError{errors.New(msg)}
}

// inputErrf returns an input error with a formatted message.
func inputErrf(format string, a ...any) error {
	return &inputError{fmt.Errorf(format, a...)}
}

// isInput reports whether an error comes from a wrong argument or a wrong input.
func isInput(err error) bool {
	if err == nil {
		return false
	}
	var ie *inputError
	var se *store.InputError
	return errors.As(err, &ie) || errors.As(err, &se)
}
