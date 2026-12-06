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
	"remember": `memcore remember [--new] [--at <dir>] [--topic <topic>] < memory.md

Reads one memory from standard input: a frontmatter between two --- lines, then the body.

  name         the subject, in lower case with hyphens, unique in the store
  description  one line that says when to read the memory, such as "Read before you ..."
  type         user, feedback, project or reference
  sessions     leave it out: memcore fills it from the session of the agent

The body states one fact. A feedback memory ends with **Why:** and **How to apply:**.
Link another memory with [[name]].

memcore places the memory at the level of the working directory. Place it as low as its
rule holds. --at places it at the level of a directory on the path up to home. Use --at
only for a scope that the person states: --at ~ for "in every project". A match in a
sibling project widens no scope by itself: compare the conditions, and ask the person.

--topic places it in a topic folder of the memories folder, as --topic stedo/cost. memcore
draft topic starts that folder. When memories on the path share most words of the
description, memcore lists them and writes nothing, unless --new. When remember warns that
a level passes its lines or bytes, place the next memory with --topic.

Example:

memcore remember <<'EOF'
---
name: tests-before-code
description: Read before you write code: the tests of a step come first.
type: feedback
---

Write the tests of a step before its code.

**Why:** A test written after the code proves what the code does, not what it should do.
**How to apply:** Name the tests in the plan, and write them before the code of the step.
EOF
`,
	"revise": `memcore revise <path or name> --reason <text> < document

Replaces one document with the whole new version on standard input, and records the reason.
Name a memory by its name, and any other document by its path, as orient lists it.

For a memory, the input has the frontmatter of memcore remember, with the same name: a new
name is memcore move. memcore keeps the sessions and adds this one.
A plan, a note or a skill keeps its frontmatter, and a script keeps its mode.
Each revision is a new version, and memcore history lists the versions. Example:

memcore revise tests-before-code --reason "The tests go in the same change." <<'EOF'
---
name: tests-before-code
description: Read before you write code: the tests of a step come first, in the same change.
type: feedback
---

Write the tests of a step before its code, and keep them in the same change.
EOF
`,
	"forget": `memcore forget <path or name> --reason <text>

Removes one document, and records the reason. Name a memory by its name, and any other
document by its path, as orient lists it. A skill goes by its folder or its SKILL.md, with
everything in the folder.

forget refuses while another document links to the one it removes, and names that document:
revise it first. The store keeps the versions of the document, and memcore history
lists them. For example:

  memcore forget tests-before-code --reason "The plan template now says it."
`,
	"move": `memcore move <path or name> <new name or path> --reason <text>

Renames a memory, a note or a plan, or moves it to a topic folder or another level, and
records the reason. Name a memory by its name, and any other document by its path, as
orient lists it. The second argument is one of these:

  <name>                a new name in the same folder
  <folder>/             a folder of the same kind at any level, which keeps the name
  <folder>/<name>.md    a new path, with a new name

The same write sets the name in the frontmatter, and rewrites every link to the document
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
and stores it. Then memcore revise fills it. The kinds:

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

A name is lower case with hyphens. A script name is unique in the store, and no
command on PATH may hold it. A topic folder groups the memories or notes of one topic, and
memcore writes its index below the frontmatter. A nested topic needs its parent first. A description says when to read, or when to run. For example:

  memcore draft note slow-search --description "Read when search is slow."
`,
	"post": `memcore post <note> --as <participant> [--to <participant>] [--re <number>] < text

Appends one post to a note, and stores it. The text of the post comes from standard input.
A note with posts is a discussion, and memcore draft note starts the note. memcore writes
the heading of each post, with its number and the local time to the minute:

  ## <number> - <author> - <YYYY-MM-DD HH:MM> - to <name>, <name> - re <number>

The parts "to" and "re" are optional. The number is the highest number in the note plus one.

  --as <participant>  the author, such as fable: lower case letters and digits, in groups
                      joined by one hyphen, 32 characters at most
  --to <participant>  a participant whom the post addresses; it may repeat
  --re <number>       the post that this one answers, which must exist

--to wakes a participant who runs memcore wait on the note. A post with no --to wakes
nobody. The text holds no post heading. For example:

  echo "Is the API stable?" | memcore post notes/api-review.md --as fable --to astra
`,
	"wait": `memcore wait <note> --as <participant> [--limit <seconds>]

Blocks until a post of a note addresses the participant, then prints each unread post.
It prints the note from the first unread post to the end, and returns.

A post is unread when it comes after the last post that wait printed to the participant.
Before the first wait, a post is unread when it comes after the last post of the participant.
Only a post with --to <participant> by another participant ends the wait.

wait reads the posts of the head of the note in the store. Without a post that ends the
wait, it reads the note again each second. After --limit seconds, 100 by default and 3600
at most, it prints one line that says to run it again, and returns no error. So a tool call
of an agent that runs wait needs a timeout above the limit.

A participant in a discussion runs this loop:

  1. memcore post addresses the others.
  2. memcore wait gets their answers.
  3. memcore post answers what wait printed, and the loop starts again.

For example:

  memcore wait notes/api-review.md --as astra
`,
	"verify": `memcore verify <path>

Checks a document, or every document under a path, for dead references and forbidden
words, and warns on a description that names no moment to read. For example:

  memcore verify dev/memories/tests-before-code.md
`,
	"stats": `memcore stats [<path>]

It measures whether memory helps, from the use log of the store, and calls no agent.
For each week of 7 days up to now, newest first, it prints:

  capture        the memories and the other documents written, by command
  new memories   the memories that a remember of this machine wrote: a memory revised or
                 forgotten within 14 days after its remember is a mistake
  use            the sessions, the reads per session, and the five most-read memories
  context        the prints of orient per session, and the words and estimated tokens of one print
  friction       the failed calls of memcore, grouped by error
  marks          the count of #again, #wrong and #stale
  misses         the verdicts of the reflect passes on the corrections of the week

Then it lists the memories with no logged read in 30 days.

A read counts for its document, by the id of the document, and prints under the path that
the document has now. A forgotten document prints its last path and its id.

With a path of the store, such as work/shop, it prints only the reads of each memory,
note and plan under that path instead, most read first. It counts the whole use log. The
path . covers the whole store.
`,
	"reflect": `memcore reflect [--budget <dollars>] [--model <model>] [--sessions <n>] | --list [--all] | --answer <id>[,<id>] [--with <path>] [--reason <text>]

It runs one reflect pass. Only the person runs a pass, at a terminal, because a pass sends
redacted transcripts to the provider of the agent, and spends the limits of its plan.

A pass reads each transcript of the archive that it has not judged yet, or that grew since
it judged it. It reads only a main session of Claude Code or Codex with a logged start,
whose last line is an hour old. It skips a codex exec run. Your agent, headless, lists your
corrections in it. Each correction gets the memories of the store at its own time, on the
path of the session. The judge gets together the corrections that saw the same memories.
If that path holds five memories or fewer, the judge gets them all. Otherwise, memcore
chooses up to five matches per correction. It also includes each memory on that path that
the session read by the last correction in the group. The pass gives each correction one
verdict.

  capture      no memory held the fact
  retrieval    a memory held the fact, and the session did not read it
  application  the session read the memory, and acted against it
  stale        a memory says otherwise
  unrelated    the correction concerns no memory
  before       memcore saw the session only after the correction, so no agent judges it

A pass proposes no change and writes no document. It ends at its budget, or after
--sessions sessions, whichever comes first. The budget is in dollars at API prices, as the
agent reports them: on a subscription, a pass spends the limits of the plan, and no money.
A pass starts a session only while its cost is below the budget, and it finishes each
session that it starts. So a pass can pass its budget by one session. Two flags change the
defaults, and a pass reads no setting:

  --budget 2        the budget of a pass, in dollars
  --model sonnet    the model of the agent, which is claude

A pass appends one record for each transcript to reflect.jsonl in the folder of the store.
A correction of a transcript that grew counts once.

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

  --with <path>    the document of the store that now holds the rule
  --reason <text>  why: for no change, or after forget removed the document

--with takes a path that exactly one live document holds. An answer needs --with, --reason
or both. A second answer replaces the first. An answer changes no document: it is a line of
answers.jsonl in the folder of the store. --list prints the path that the document of the
answer has now.

Examples:

memcore reflect --list
memcore reflect --list --all
memcore reflect --answer 3f9c2ab --with dev/memories/ask-before-deploy.md
memcore reflect --answer 3f9c2ab,80d41e7 --reason "It concerns only its task."
`,
	"help": `memcore help [<command>]

Lists the commands, or shows the input of one command, with an example. For example:

  memcore help remember
`,
}

// help returns the help of a command: its long text, or the text of its row.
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
	var w strings.Builder
	for _, c := range Table() {
		fmt.Fprintf(&w, "  memcore %-20s %s\n", strings.TrimSpace(c.Name+" "+c.Args), c.Text())
	}
	fmt.Fprintln(&w, "\nmemcore help <command> shows the input of a command.")
	if _, err := io.WriteString(env.Out, w.String()); err != nil {
		return err
	}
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
