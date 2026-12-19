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

// orientText is the print of orient in parts. The header comes first, then one part for each level, from the
// working directory to the root. A level with no line and no count line has no part.
type orientText struct {
	header string
	levels []levelPart
}

// levelPart is the part of one level in the print of orient.
type levelPart struct {
	title     string   // ~ or ~/<level>
	lines     []string // one line for each memory, skill, script, conventions file and glossary: - <path>: <text>, with any label
	count     string   // the line with the counts of plans and notes, or ""
	short     []string // the lines without the text: - <path>, with any label
	documents int      // one for each line, plan and note
}

// full returns the whole print of orient. It also returns the words of the header and of each level.
// And it returns the lines of each level that the budget counts.
func (o orientText) full() (text string, words, lines map[string]int) {
	var w strings.Builder
	w.WriteString(o.header)
	words, lines = map[string]int{"header": len(strings.Fields(o.header))}, map[string]int{}
	for _, l := range o.levels {
		block := l.block(l.lines)
		w.WriteString(block)
		words[l.title] = len(strings.Fields(block))
		lines[l.title] = len(l.lines)
	}
	return w.String(), words, lines
}

// block returns the text of a level: a blank line, its title, the given lines, then its count line.
func (l levelPart) block(lines []string) string {
	all := slices.Clone(lines)
	if l.count != "" {
		all = append(all, l.count)
	}
	return fmt.Sprintf("\n%s\n%s\n", l.title, strings.Join(all, "\n"))
}

// hookBytes is the most that the SessionStart hook prints. Claude Code caps the output of a hook at 10,000 characters.
// A UTF-8 byte count never undercounts the characters, and the margin of 500 covers any framing.
const hookBytes = 9500

// hookFallback is the print of the SessionStart hook when even the notice and the header pass the limit.
// It is under 1,000 bytes, so it always fits.
const hookFallback = "Run memcore orient before you act. Its print passes the output limit of Claude Code hooks.\n"

// The forms of a level in a short print.
const (
	formFull     = iota // the title, the lines and the count line
	formShort           // the title, the lines without the text, and the count line
	formReplaced        // one line with the count of the documents
)

// fit returns the print of orient in at most limit bytes. It also returns the words of the header and of each
// level, and the titles of the shortened levels. The print is the first of these forms that fits:
//  1. the full print
//  2. the notice, the header and the levels, with levels made short one at a time, the largest full block first
//  3. the same, with short levels replaced one at a time, the largest short block first
//  4. the fixed text hookFallback
func (o orientText) fit(limit int) (text string, words map[string]int, short []string) {
	text, words, _ = o.full()
	if len(text) <= limit {
		return text, words, nil
	}
	forms := make([]int, len(o.levels))
	for _, i := range o.bySize(func(l levelPart) string { return l.block(l.lines) }) {
		l := o.levels[i]
		if l.block(l.short) == l.block(l.lines) {
			continue // a level with only a count line has no description to leave out
		}
		forms[i] = formShort
		if text, words, short = o.shortened(forms); len(text) <= limit {
			return text, words, short
		}
	}
	for _, i := range o.bySize(func(l levelPart) string { return l.block(l.short) }) {
		forms[i] = formReplaced
		if text, words, short = o.shortened(forms); len(text) <= limit {
			return text, words, short
		}
	}
	short = nil
	for _, l := range o.levels {
		short = append(short, l.title)
	}
	return hookFallback, map[string]int{"header": len(strings.Fields(hookFallback))}, short
}

// bySize returns the indexes of the levels, the largest block first. Levels with blocks of one size keep their order.
func (o orientText) bySize(block func(levelPart) string) []int {
	order := make([]int, len(o.levels))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return len(block(o.levels[b])) - len(block(o.levels[a]))
	})
	return order
}

// shortened returns a short print, with each level in its form. The first line is the notice,
// which names the shortened levels and tells the agent to run orient. The notice counts as words of the header.
func (o orientText) shortened(forms []int) (text string, words map[string]int, short []string) {
	var blocks strings.Builder
	var described, replaced []string
	words = map[string]int{}
	for i, l := range o.levels {
		var block string
		switch forms[i] {
		case formFull:
			block = l.block(l.lines)
		case formShort:
			block = l.block(l.short)
			described = append(described, l.title)
		default:
			noun := "documents"
			if l.documents == 1 {
				noun = "document"
			}
			block = fmt.Sprintf("\n%s: %d %s, which memcore orient lists.\n", l.title, l.documents, noun)
			replaced = append(replaced, l.title)
		}
		if forms[i] != formFull {
			short = append(short, l.title)
		}
		words[l.title] = len(strings.Fields(block))
		blocks.WriteString(block)
	}
	var left []string
	if len(described) > 0 {
		left = append(left, "the descriptions of "+series(described))
	}
	if len(replaced) > 0 {
		left = append(left, "the lines of "+series(replaced))
	}
	head := fmt.Sprintf("Run memcore orient before you act. This print leaves out %s, to fit the output limit of Claude Code hooks.\n\n%s",
		strings.Join(left, ", and "), o.header)
	words["header"] = len(strings.Fields(head))
	return head + blocks.String(), words, short
}

// section returns a "## " section of a markdown document, with its heading, or "".
func section(doc, heading string) string {
	start := strings.Index(doc, "\n## "+heading+"\n")
	if start < 0 {
		return ""
	}
	rest := doc[start+1:]
	if end := strings.Index(rest[3:], "\n## "); end >= 0 {
		rest = rest[:end+3]
	}
	return strings.TrimSpace(rest)
}

// countLine says how many plans and notes a level holds, or "" when it holds none.
func countLine(plans, notes int) string {
	var parts []string
	for _, c := range []struct {
		n    int
		noun string
	}{{plans, "plan"}, {notes, "note"}} {
		switch {
		case c.n == 1:
			parts = append(parts, "1 "+c.noun)
		case c.n > 1:
			parts = append(parts, fmt.Sprintf("%d %ss", c.n, c.noun))
		}
	}
	return strings.Join(parts, " and ")
}

// series joins words as a list in a sentence: "a", "a and b", "a, b and c".
func series(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// storeCommands returns the commands that work on the SQLite store, in the order that orient and help print
// them. orient leaves out a rare command.
func storeCommands() []Command {
	return []Command{
		{Name: "orient", Does: "Shows these commands, the voice and the indexes from the working directory up to the root.", Run: runOrient},
		{Name: "show", Args: "<path or name>[@<version>] | doc:<id>[@<version>] | session:<id> [--from <time>] [--to <time>] [--who <name>]", Does: "Prints a document, an index, or an old version of a document from the store.", More: "It prints each head of a document in conflict. With session:<id>, it prints a transcript of the archive: <id> is its key, or a prefix of its session. --from and --to take a time as history prints it, and cut the transcript. --who keeps the lines of one speaker, you, agent, call, rejected or parent, and may repeat. A path takes three forms, which name one document: work/shop/notes/example.md, /work/shop/notes/example.md and memcore:///work/shop/notes/example.md. A leading slash names the root of the store, from any working directory. A link of the scheme memcore decodes its escapes once, and takes no host, no query and no fragment. A path that starts with memcore: needs a leading slash. A memory also goes by its name, as in revise.", Run: runShow},
		{Name: "history", Args: historyArgs, Does: "Lists what changed in a document, level or folder, newest first.", More: "A memory also goes by its name, as in revise. A scope is . for the current level, / for the root, or a store path ending in /. With --recursive, a level includes its child levels. With --since Nd, the list includes changes from the last N days. With a version, it prints the changed lines of that version. Use --version <id> to select a version by its id or a unique prefix.", Run: runHistory},
		{Name: "search", Args: "[--memory | --transcripts] <words>", Does: "Prints the best documents of the store that hold every word, then the best lines of the transcripts.", More: "An argument with a space is a phrase, and no word is an operator. It prints at most 20 documents, the best first, each with its path and the text around the match. A word in the path counts most, then a word in the description, then a word in the body. A document at a level on the path of the working directory ranks higher. Then it prints at most 20 lines of the transcripts, the best first, each line once. It leaves out the lines of the session that runs it, and of its subagents. With --memory, it prints only the documents, and with --transcripts, only the lines of the transcripts.", Run: runSearch},
		{Name: "remember", Args: "[--new] [--at <dir>] [--topic <topic>]", Does: "Places, checks and stores a memory that it reads from standard input.", More: "It lists near-duplicates and writes nothing, unless --new.", Run: runRemember},
		{Name: "revise", Args: "<path or name> --reason <text>", Does: "Replaces a document with the one on standard input, checks it, and stores it with the reason.", Run: runRevise},
		{Name: "forget", Args: "<path or name> --reason <text>", Does: "Forgets a document, or the folder of a skill, with the reason.", Run: runForget},
		{Name: "purge", Args: "<path>@<version> | doc:<id>@<version> | session:<id>", Does: "Removes the body of a version for good, after the person confirms at the terminal.", More: "Only the person runs it. It lists every version that names the body, with its reason, and keeps the version rows. With session:<id>, it removes a session from the archive of transcripts, here and in the bucket: the transcript that <id> selects and each variant of its key.", Yours: true, Run: runPurge},
		{Name: "move", Args: "<path or name> <new name or path> --reason <text>", Does: "Renames a memory, a note or a plan, or moves it to a topic folder or another level, and rewrites every link to it in the same write.", Run: runMove},
		{Name: "draft", Args: "<kind> [<name>]", Does: "Starts a plan, a note, a script, a helper, a skill, a topic folder, a conventions file or a glossary from its template, and stores it.", Run: runDraft},
		{Name: "post", Args: "<note> --as <participant> [--to <participant>] [--re <number>]", Does: "Appends a post that it reads from standard input to a note, and stores it.", Rare: true, Run: runPost},
		{Name: "wait", Args: "<note> --as <participant> [--limit <seconds>]", Does: "Blocks until a post of a note addresses the participant, then prints each unread post.", Rare: true, Run: runWait},
		{Name: "stats", Args: "[<path>]", Does: "Measures whether memory helps, per week, from the use log of the store.", More: "With a path, it counts the reads of each document under it.", Rare: true, Run: runStats},
		{Name: "reflect", Args: "[--budget <dollars>] [--model <model>] [--sessions <n>] | --list [--all] | --answer <id>[,<id>] [--with <path>] [--reason <text>]", Does: "Finds the corrections in new transcripts of the archive, and judges each one against memory.", More: "Only the person runs a pass. --list prints the open corrections, and --answer records what happened to one.", Rare: true, Run: runReflect},
		{Name: "verify", Args: "<path>", Does: "Checks a document, or every document under a path of the store, for dead references and forbidden words.", Run: runVerify},
		{Name: "review", Does: "Prints what waits for the person: each skill, script and conventions file that is not accepted, with its changed lines, and each conflict.", More: "It prints one line when nothing waits.", Run: runReview},
		{Name: "ui", Args: "[<address>] | --stop | --install | --uninstall", Does: "Opens the wiki of the store in the default browser, at http://localhost:6362.", More: "Only the person runs it. It starts the resident memcore, which serves the wiki and writes nothing. It opens the root, or an address: a path as show takes it, or memcore:///<path>. memcore://app opens the start page. --stop stops it, and no command starts it again until memcore ui. --install writes memcore.app on macOS, or a desktop entry on Linux, which opens each link of the scheme memcore, and --uninstall removes it.", Yours: true, Rare: true, Run: runUI},
		{Name: "accept", Args: "<version> [<version> ...]", Does: "Accepts the versions that review lists, so orient and show print them.", More: "Only the person runs it. It takes a version id as review prints it, and accepts nothing when it refuses one.", Yours: true, Run: runAccept},
		{Name: "import", Args: "<dir> | --transcripts <dir>", Does: "Reads a tree of Markdown files into the store, and prints a report.", More: "With --transcripts, it reads a folder in the layout of the transcripts branch into the archive of transcripts, and writes no document.", Run: runImport},
		{Name: "export", Args: "<dir>", Does: "Writes the documents of the store as a tree into an empty folder.", More: "It refuses a store with a conflict.", Run: runExport},
		{Name: "init", Args: "[--dry-run] [<bucket> [--region <region>] [--path-style]] | --undo", Does: "Sets up a machine: the store, the voice skill of a new store, and the hooks and the deny rules of Claude Code.", More: "Only the person runs it, apart from --dry-run, which needs MEMCORE_HOME, asks nothing and prints the change of the settings. With a bucket, it also connects the store to the empty bucket, prints the new root key once, and delivers every row. An absolute path names a folder, and https://<endpoint>/<bucket>[/<prefix>] an S3 bucket, whose keys come from AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY. On a store with a root key, it fills an empty bucket again, and prints no key. --undo removes what init and join added to the settings of Claude Code.", Yours: true, Run: runInit},
		{Name: "join", Args: "<bucket> [--region <region>] [--path-style]", Does: "Connects the store to the bucket of another machine with the root key on standard input, fetches every row, and sets up Claude Code.", More: "Only the person runs it. It takes the bucket as init does. It refuses a root key that opens no key object of the bucket, and prints no key. It seeds no voice skill. The rows that the store held before go out at the next sync.", Yours: true, Run: runJoin},
		{Name: "help", Args: "[<command>]", Does: "Shows the input of a command, with an example.", Rare: true, Run: runHelp},
		{Name: "version", Does: "Prints the version of memcore and the commit that it was built from.", Run: runVersion},
	}
}

// runOrient prints, from the SQLite store, the header, the voice skill and
// the indexes from the working directory to the root. The header names the folder of the store and lists the
// commands of the store. No line carries the label [unreviewed], and the voice comes from the accepted version of
// the voice skill. It runs no git.
func runOrient(env Env, args []string) error {
	if len(args) != 0 {
		return usageErr("usage: memcore orient")
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	o, err := orientation(s, env.Dir)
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

// captureRule tells the agent when to record a correction, and at which level. orient prints it in two paragraphs.
const captureRule = "When the person corrects you or settles a choice, check whether future sessions need the rule. A correction needs no mark; a fix for this task alone needs no memory. Keep the person's conditions.\n\n" +
	"If a config or spec holds the rule, use that source. Otherwise, run memcore search --memory and read likely matches. Leave correct memories unchanged. Revise a memory only within its scope, or remember one fact. A new memory stays at this project's level, unless the person states a wider scope. Save before continuing."

// orientation returns the text of orient of the SQLite store in the working directory cwd: the header, the
// voice skill and the indexes from cwd to the root. orient prints it, and remember measures it.
func orientation(s *sqlstore.Store, cwd string) (orientText, error) {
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
	fmt.Fprintln(&w, captureRule)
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
