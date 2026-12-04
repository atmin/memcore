package commands

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// writeCommands names the commands of the SQLite store that take the input of the git store: the five writes and
// verify, in the order of storeCommands.
var writeCommands = []string{"remember", "revise", "forget", "move", "draft", "verify"}

// storeCommands returns the commands that work on the SQLite store, in the order that orient and help print
// them. orient leaves out a rare command. The switch MEMCORE_STORE=sqlite turns them on.
func storeCommands() []Command {
	return []Command{
		{Name: "orient", Does: "Shows these commands, the voice and the indexes from the working directory up to the root.", Run: runSQLOrient},
		{Name: "show", Args: "<path>[@<version>] | doc:<id>[@<version>] | session:<id>", Does: "Prints a document, an index, or an old version of a document from the store.", More: "It prints each head of a document in conflict. With session:<id>, it prints a transcript of the archive: <id> is its key, or a prefix of its session.", Run: runSQLShow},
		{Name: "history", Args: "<path> [<version>] | doc:<id> [<version>]", Does: "Lists the versions of a document, the newest first, with what each changed.", More: "With a version, it prints the changed lines of that version.", Run: runSQLHistory},
		{Name: "search", Args: "[--memory] <words>", Does: "Prints the best 20 lines of the transcripts that hold every word, best first, each line once.", More: "An argument with a space is a phrase. With --memory, it prints each document of the store that holds every word, with its path and the first line that matches.", Run: runSQLSearch},
		{Name: "remember", Args: "[--new] [--at <dir>] [--topic <topic>]", Does: "Places, checks and stores a memory that it reads from standard input.", More: "It lists near-duplicates and writes nothing, unless --new.", Run: runSQLRemember},
		{Name: "revise", Args: "<path or name> --reason <text>", Does: "Replaces a document with the one on standard input, checks it, and stores it with the reason.", Run: runSQLRevise},
		{Name: "forget", Args: "<path or name> --reason <text>", Does: "Forgets a document, or the folder of a skill, with the reason.", Run: runSQLForget},
		{Name: "purge", Args: "<path>@<version> | doc:<id>@<version> | session:<id>", Does: "Removes the body of a version for good, after the person confirms at the terminal.", More: "Only the person runs it. It lists every version that names the body, with its reason, and keeps the version rows. With session:<id>, it removes a session from the archive of transcripts, here and in the bucket: the transcript that <id> selects and each variant of its key.", Yours: true, Run: runSQLPurge},
		{Name: "move", Args: "<path or name> <new name or path> --reason <text>", Does: "Renames a memory, a note or a plan, or moves it to a topic folder or another level, and rewrites every link to it in the same write.", Run: runSQLMove},
		{Name: "draft", Args: "<kind> [<name>]", Does: "Starts a plan, a note, a script, a helper, a skill, a topic folder, a conventions file or a glossary from its template, and stores it.", Run: runSQLDraft},
		{Name: "post", Args: "<note> --as <participant> [--to <participant>] [--re <number>]", Does: "Appends a post that it reads from standard input to a note, and stores it.", Rare: true, Run: runSQLPost},
		{Name: "wait", Args: "<note> --as <participant> [--limit <seconds>]", Does: "Blocks until a post of a note addresses the participant, then prints each unread post.", Rare: true, Run: runSQLWait},
		{Name: "stats", Args: "[<path>]", Does: "Measures whether memory helps, per week, from the use log of the store.", More: "With a path, it counts the reads of each document under it.", Rare: true, Run: runSQLStats},
		{Name: "reflect", Args: "[--budget <dollars>] [--model <model>] [--sessions <n>] | --list [--all] | --answer <id>[,<id>] [--with <path>] [--reason <text>]", Does: "Finds the corrections in new transcripts of the archive, and judges each one against memory.", More: "Only the person runs a pass. --list prints the open corrections, and --answer records what happened to one.", Rare: true, Run: runSQLReflect},
		{Name: "verify", Args: "<path>", Does: "Checks a document, or every document under a path of the store, for dead references and forbidden words.", Run: runSQLVerify},
		{Name: "review", Does: "Prints what waits for the person: each skill, script and conventions file that is not accepted, with its changed lines, and each conflict.", More: "It prints one line when nothing waits.", Run: runSQLReview},
		{Name: "ui", Args: "[<address>] | --stop | --install | --uninstall", Does: "Opens the wiki of the store in the default browser, at http://localhost:6362.", More: "Only the person runs it. It starts the resident memcore, which serves the wiki and writes nothing. It opens the root, or an address: a path as show takes it, or memcore:///<path>. memcore://app opens the start page. --stop stops it, and no command starts it again until memcore ui. --install writes memcore.app on macOS, or a desktop entry on Linux, which opens each link of the scheme memcore, and --uninstall removes it.", Yours: true, Rare: true, Run: runSQLUI},
		{Name: "accept", Args: "<version> [<version> ...]", Does: "Accepts the versions that review lists, so orient and show print them.", More: "Only the person runs it. It takes a version id as review prints it, and accepts nothing when it refuses one.", Yours: true, Run: runSQLAccept},
		{Name: "import", Args: "<dir> | --transcripts <dir>", Does: "Reads a tree of Markdown files into the store, and prints a report.", More: "With --transcripts, it reads a folder in the layout of the transcripts branch into the archive of transcripts, and writes no document.", Run: runSQLImport},
		{Name: "export", Args: "<dir>", Does: "Writes the documents of the store as a tree into an empty folder.", More: "It refuses a store with a conflict.", Run: runSQLExport},
		{Name: "init", Args: "[--dry-run] [<bucket> [--region <region>] [--path-style]] | --undo", Does: "Sets up a machine: the store, the voice skill of a new store, and the hooks and the deny rules of Claude Code.", More: "Only the person runs it, apart from --dry-run, which needs MEMCORE_HOME, asks nothing and prints the change of the settings. With a bucket, it also connects the store to the empty bucket, prints the new root key once, and delivers every row. An absolute path names a folder, and https://<endpoint>/<bucket>[/<prefix>] an S3 bucket, whose keys come from AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY. On a store with a root key, it fills an empty bucket again, and prints no key. --undo removes what init and join added to the settings of Claude Code.", Yours: true, Run: runSQLInit},
		{Name: "join", Args: "<bucket> [--region <region>] [--path-style]", Does: "Connects the store to the bucket of another machine with the root key on standard input, fetches every row, and sets up Claude Code.", More: "Only the person runs it. It takes the bucket as init does. It refuses a root key that opens no key object of the bucket, and prints no key. It seeds no voice skill. The rows that the store held before go out at the next sync.", Yours: true, Run: runSQLJoin},
	}
}

// storeHelps holds the long help of each command of the SQLite store whose help of the git store names a commit:
// the text of helps, true for the store.
var storeHelps = map[string]string{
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
memcore reflect --answer 3f9c2ab --with dev/memories/ask-before-push.md
memcore reflect --answer 3f9c2ab,80d41e7 --reason "It concerns only its task."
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
}

// runSQLHelp lists the commands of the SQLite store, or prints the help of one. A write command takes the input of
// the git store, so it prints the long text of the git store. A command of storeHelps prints its long text for the
// store. For a command of the git store alone, it prints the help of the git store.
func runSQLHelp(env Env, args []string) error {
	if len(args) > 1 {
		return usageErr("usage: memcore help [<command>]")
	}
	if len(args) == 1 {
		for _, c := range storeCommands() {
			if c.Name != args[0] {
				continue
			}
			text := fmt.Sprintf("memcore %s\n\n%s\n", strings.TrimSpace(c.Name+" "+c.Args), c.Text())
			if slices.Contains(writeCommands, c.Name) {
				text = help(c)
			}
			if h, ok := storeHelps[c.Name]; ok {
				text = h
			}
			_, err := io.WriteString(env.Out, text)
			return err
		}
		return runHelp(env, args)
	}
	var w strings.Builder
	for _, c := range storeCommands() {
		fmt.Fprintf(&w, "  memcore %-20s %s\n", strings.TrimSpace(c.Name+" "+c.Args), c.Text())
	}
	fmt.Fprintf(&w, "\nThese are the commands of the SQLite store, which %s=sqlite turns on. memcore help <command> shows the input of a command.\n", storeSwitch)
	_, err := io.WriteString(env.Out, w.String())
	return err
}

// runSQLOrient prints what orient of the git store prints, from the SQLite store: the header, the voice skill and
// the indexes from the working directory to the root. The header names the folder of the store and lists the
// commands of the store. No line carries the label [unreviewed], and the voice comes from the accepted version of
// the voice skill. It runs no git.
func runSQLOrient(env Env, args []string) error {
	if len(args) != 0 {
		return usageErr("usage: memcore orient, with " + storeSwitch + "=sqlite")
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	o, err := sqlOrientation(s, env.Dir)
	if err != nil {
		return err
	}
	text, words, lines := o.full()
	env.event().Words, env.event().Lines = words, lines
	_, err = io.WriteString(env.Out, text)
	return err
}

// undeliveredAge is the age of the oldest undelivered version from which orient names the undelivered versions.
const undeliveredAge = time.Hour

// undeliveredTime is the layout of the time in the line of orient about the undelivered versions.
const undeliveredTime = "2006-01-02 15:04 MST"

// undeliveredNotice returns the line of orient about the undelivered versions of the store in dir, when the store
// has a file of the bucket and its oldest undelivered version is older than undeliveredAge. Otherwise it returns
// the empty text.
func undeliveredNotice(s *sqlstore.Store, dir string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, bucketFile)); err != nil {
		return "", nil // no bucket, so nothing waits for a delivery
	}
	count, oldest, err := s.Undelivered()
	if err != nil {
		return "", err
	}
	at := time.Unix(0, oldest)
	if count == 0 || time.Since(at) <= undeliveredAge {
		return "", nil
	}
	are := "versions are"
	if count == 1 {
		are = "version is"
	}
	return fmt.Sprintf("%d %s undelivered since %s: see %s in %s.", count, are, at.Local().Format(undeliveredTime), syncLog, tilde(dir)), nil
}

// sqlOrientation returns the text of orient of the SQLite store in the working directory cwd: the header, the
// voice skill and the indexes from cwd to the root. orient prints it, and remember measures it.
func sqlOrientation(s *sqlstore.Store, cwd string) (orientText, error) {
	dir, err := storeDir()
	if err != nil {
		return orientText{}, err
	}
	h, err := home()
	if err != nil {
		return orientText{}, err
	}
	levels := []string{""}
	level, err := levelOf(cwd, h)
	switch {
	case err == nil:
		levels = store.Path(level)
	case !errors.Is(err, store.ErrOutsideHome):
		return orientText{}, err
	}

	var w strings.Builder
	fmt.Fprintf(&w, "memcore keeps the long-term memory of your agents, in %s. Touch it only through these commands:\n", tilde(dir))
	fmt.Fprintln(&w)
	for _, c := range storeCommands() {
		if c.Rare {
			continue // help lists it
		}
		fmt.Fprintf(&w, "  memcore %-20s %s\n", strings.TrimSpace(c.Name+" "+c.Args), c.Does)
	}
	fmt.Fprintln(&w)
	fmt.Fprintln(&w, "Before you first use a command, run memcore help <command>: it shows the input, with an example.")
	fmt.Fprintln(&w)
	line, err := undeliveredNotice(s, dir)
	if err != nil {
		return orientText{}, err
	}
	if line != "" {
		fmt.Fprintln(&w, line)
		fmt.Fprintln(&w)
	}
	fmt.Fprintln(&w, "When the person settles a choice that future sessions will need, check where it belongs. If the config or spec already records it, use that source. Otherwise, save one scoped memory with memcore remember.")
	fmt.Fprintln(&w)
	if err := writeVoice(&w, s); err != nil {
		return orientText{}, err
	}
	fmt.Fprintln(&w, "\nThe indexes, from the working directory to the root. Each line says when to read a document, and memcore show <path> prints it.")

	o := orientText{header: w.String()}
	counts, err := docCounts(s, levels)
	if err != nil {
		return orientText{}, err
	}
	for _, l := range levels {
		ix, err := s.Index(l)
		if err != nil {
			return orientText{}, err
		}
		part := levelPart{title: title(l)}
		for _, kind := range []string{store.KindMemories, store.KindSkills, store.KindScripts, store.KindConventions, store.KindGlossary} {
			for _, line := range ix.Of(kind) {
				part.lines = append(part.lines, fmt.Sprintf("- %s: %s", line.Path, line.Text))
				part.short = append(part.short, "- "+line.Path)
			}
		}
		plans, notes := counts[l]["plan"], counts[l]["note"]
		if c := countLine(plans, notes); c != "" {
			part.count = fmt.Sprintf("%s: memcore show %s lists them.", c, path.Join(store.Folder(l), "README.md"))
		}
		part.documents = len(part.lines) + plans + notes
		if len(part.lines) == 0 && part.count == "" {
			continue
		}
		o.levels = append(o.levels, part)
	}
	return o, nil
}

// writeVoice writes the parts Always and Talking of the accepted version of the voice skill, as orient of the git
// store writes them.
func writeVoice(w *strings.Builder, s *sqlstore.Store) error {
	h, err := s.Shown("", "skill", "voice/SKILL.md")
	var conflict *sqlstore.ConflictError
	switch {
	case errors.Is(err, sqlstore.ErrNotFound):
		fmt.Fprintf(w, "The store holds no voice skill at %s.\n", voicePath)
		return nil
	case errors.As(err, &conflict):
		fmt.Fprintf(w, "The voice skill is in conflict: memcore show %s prints each version.\n", voicePath)
		return nil
	case err != nil:
		return err
	}
	b, err := s.Body(h.Body)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "Follow the voice skill in every reply and every document:")
	for _, part := range []string{"Always", "Talking"} {
		if text := section(string(b), part); text != "" {
			fmt.Fprintf(w, "\n%s\n", text)
		}
	}
	fmt.Fprintf(w, "\nBefore you write a document, read the Writing part: memcore show %s\n", voicePath)
	return nil
}

// docCounts counts the plans and the notes of each level, as countDocs counts them in a tree: each path with a
// shown version that is not forgotten, in its folders too, with no part of its name that starts with a dot. A
// README.md inside a folder of plans is no plan. Two shown versions at one path count once, as the one file of a
// tree.
func docCounts(s *sqlstore.Store, levels []string) (map[string]map[string]int, error) {
	hs, err := s.ShownAt(levels)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]int{}
	for _, l := range levels {
		out[l] = map[string]int{}
	}
	seen := map[[3]string]bool{}
	for _, h := range hs {
		key := [3]string{h.Level, h.Kind, h.Name}
		if h.Forgotten || (h.Kind != "plan" && h.Kind != "note") || hiddenPart(h.Name) || seen[key] {
			continue
		}
		if strings.Contains(h.Name, "/") && path.Base(h.Name) == "README" {
			continue
		}
		seen[key] = true
		out[h.Level][h.Kind]++
	}
	return out, nil
}

// hiddenPart reports whether a part of a name starts with a dot.
func hiddenPart(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// levelOf returns the level of a working directory, as store.Level does, and runs no git. The level is the
// top folder of the git repo, the first folder up from cwd that holds .git. A worktree maps to its main checkout:
// its .git file names its git folder, and the file commondir there names the common git folder. A repo whose
// common git folder is not named .git maps to itself. A folder in no repo maps to itself, and home maps to "".
func levelOf(cwd, home string) (string, error) {
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", fmt.Errorf("resolve home: %w", err)
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", fmt.Errorf("resolve the working directory: %w", err)
	}
	if _, err := underHome(home, cwd); err != nil {
		return "", fmt.Errorf("%s: %w", cwd, err)
	}
	dir := cwd
	top, dotGit, found, err := findDotGit(cwd)
	if err != nil {
		return "", err
	}
	if found {
		dir = top
		common, err := commonDir(dotGit)
		if err != nil {
			return "", err
		}
		if filepath.Base(common) == ".git" {
			if dir, err = filepath.EvalSymlinks(filepath.Dir(common)); err != nil {
				return "", fmt.Errorf("resolve the main checkout of %s: %w", top, err)
			}
		}
	}
	rel, err := underHome(home, dir)
	if err != nil {
		return "", fmt.Errorf("%s: %w", cwd, err)
	}
	return rel, nil
}

// underHome returns dir relative to home, with slashes, or store.ErrOutsideHome.
func underHome(home, dir string) (string, error) {
	rel, err := filepath.Rel(home, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", store.ErrOutsideHome
	}
	if rel == "." {
		return "", nil
	}
	return filepath.ToSlash(rel), nil
}

// findDotGit walks up from dir to the root of the file system, and returns the first folder that holds an entry
// .git, with the path of that entry.
func findDotGit(dir string) (top, dotGit string, found bool, err error) {
	for {
		p := filepath.Join(dir, ".git")
		_, err := os.Lstat(p)
		if err == nil {
			return dir, p, true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", false, fmt.Errorf("find the repo of %s: %w", dir, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false, nil
		}
		dir = parent
	}
}

// commonDir returns the common git folder of the repo whose entry .git is dotGit. A folder .git is its own common
// folder. A file .git names the git folder in a line "gitdir: <path>". The file commondir in that folder names
// the common folder, and without that file the git folder is the common folder.
func commonDir(dotGit string) (string, error) {
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", dotGit, err)
	}
	if info.IsDir() {
		return dotGit, nil
	}
	b, err := os.ReadFile(dotGit)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", dotGit, err)
	}
	first, _, _ := strings.Cut(string(b), "\n")
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(first), "gitdir: ")
	if !ok {
		return "", fmt.Errorf("read %s: it has no line gitdir", dotGit)
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(filepath.Dir(dotGit), gitDir)
	}
	c, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if errors.Is(err, fs.ErrNotExist) {
		return filepath.Clean(gitDir), nil
	}
	if err != nil {
		return "", fmt.Errorf("read the common git folder of %s: %w", dotGit, err)
	}
	common := strings.TrimSpace(string(c))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	return filepath.Clean(common), nil
}
