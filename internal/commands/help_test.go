package commands

import (
	"path/filepath"
	"strings"
	"testing"
)

// example returns the input between the heredoc lines of a help text.
func example(t *testing.T, help string) string {
	t.Helper()
	_, rest, ok := strings.Cut(help, "<<'EOF'\n")
	if !ok {
		t.Fatalf("the help holds no example:\n%s", help)
	}
	in, _, ok := strings.Cut(rest, "\nEOF")
	if !ok {
		t.Fatalf("the example has no EOF line:\n%s", help)
	}
	return in + "\n"
}

// pipedExample returns the text and the arguments of an example line of a help text:
// echo "<text>" | memcore <command> <arguments>.
func pipedExample(t *testing.T, help, command string) (string, []string) {
	t.Helper()
	for _, line := range strings.Split(help, "\n") {
		before, after, ok := strings.Cut(strings.TrimSpace(line), " | memcore "+command+" ")
		if !ok {
			continue
		}
		text, ok := strings.CutPrefix(before, "echo ")
		if !ok || len(text) < 2 || text[0] != '"' || text[len(text)-1] != '"' {
			t.Fatalf("the example pipes no quoted text: %q", line)
		}
		return text[1:len(text)-1] + "\n", strings.Fields(after)
	}
	t.Fatalf("the help holds no example of the form echo \"<text>\" | memcore %s:\n%s", command, help)
	return "", nil
}

func TestHelp(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, repo, _ := newMemory(t)
	dev := mkdirT(t, filepath.Join(home, "dev"))

	t.Run("the example of remember commits", func(t *testing.T) {
		help, err := run(t, home, "", "help", "remember")
		if err != nil {
			t.Fatalf("help remember: %v\n%s", err, help)
		}
		for _, key := range []string{"name", "description", "type", "sessions"} {
			if !strings.Contains(help, "  "+key+" ") {
				t.Errorf("the help does not explain %s:\n%s", key, help)
			}
		}
		if out, err := run(t, dev, example(t, help), "remember"); err != nil {
			t.Fatalf("remember of the example: %v\n%s", err, out)
		}
		if got := head(t, repo); !strings.HasPrefix(got, "remember: dev/memories/") {
			t.Errorf("commit = %q", got)
		}
	})

	t.Run("drop records the reason and promises nothing", func(t *testing.T) {
		help, err := run(t, home, "", "help", "drop")
		if err != nil {
			t.Fatalf("help drop: %v\n%s", err, help)
		}
		if !strings.Contains(help, "and records the reason.\n") || strings.Contains(help, "reflect") {
			t.Errorf("help drop = %q", help)
		}
	})

	t.Run("reflect names each verdict", func(t *testing.T) {
		help, err := run(t, home, "", "help", "reflect")
		if err != nil {
			t.Fatalf("help reflect: %v\n%s", err, help)
		}
		for _, verdict := range []string{"capture", "retrieval", "application", "stale", "unrelated", "before"} {
			if !strings.Contains(help, "\n  "+verdict+" ") {
				t.Errorf("the help of reflect does not name the verdict %s:\n%s", verdict, help)
			}
		}
		for _, want := range []string{"memcore reflect [--budget <dollars>] [--sessions <n>] | --list [--all] | --answer <id>[,<id>] [--with <path>] [--reason <text>]\n", "memcore reflect --answer 3f9c2ab --with "} {
			if !strings.Contains(help, want) {
				t.Errorf("the help of reflect lacks %q:\n%s", want, help)
			}
		}
		if !strings.Contains(help, "by one session") {
			t.Errorf("the help of reflect does not say how far a pass can pass its budget:\n%s", help)
		}
	})

	t.Run("reflect describes the copied turns", func(t *testing.T) {
		help, err := run(t, home, "", "help", "reflect")
		if err != nil {
			t.Fatalf("help reflect: %v\n%s", err, help)
		}
		// The help wraps its lines by hand, so compare the words and not the line breaks.
		words := strings.Join(strings.Fields(help), " ")
		for _, want := range []string{
			"prints a copied turn once",
			"share every transcript event through the quoted turn",
			"without this proof stays single",
			"counts each correction once, including every correction in a group",
		} {
			if !strings.Contains(words, want) {
				t.Errorf("the help of reflect lacks %q:\n%s", want, help)
			}
		}
	})

	t.Run("the example of post posts", func(t *testing.T) {
		help, err := run(t, home, "", "help", "post")
		if err != nil {
			t.Fatalf("help post: %v\n%s", err, help)
		}
		if !strings.HasPrefix(help, "memcore post <note> --as <participant> [--to <participant>] [--re <number>] < text\n") {
			t.Errorf("the help of post starts with no usage line:\n%s", help)
		}
		words := strings.Join(strings.Fields(help), " ")
		for _, want := range []string{"## <number> - <author> - <YYYY-MM-DD HH:MM>", "memcore wait", "A post with no --to wakes nobody"} {
			if !strings.Contains(words, want) {
				t.Errorf("the help of post lacks %q:\n%s", want, help)
			}
		}
		text, args := pipedExample(t, help, "post")
		if out, err := run(t, home, "", "draft", "note", "api-review", "--description", "Read when you review the API."); err != nil {
			t.Fatalf("draft note: %v\n%s", err, out)
		}
		if out, err := run(t, home, text, append([]string{"post"}, args...)...); err != nil {
			t.Fatalf("post of the example: %v\n%s", err, out)
		}
		if got := head(t, repo); got != "fixup! draft: notes/api-review.md" {
			t.Errorf("commit = %q", got)
		}
	})

	t.Run("the example of wait prints the post of the example of post", func(t *testing.T) {
		help, err := run(t, home, "", "help", "wait")
		if err != nil {
			t.Fatalf("help wait: %v\n%s", err, help)
		}
		if !strings.HasPrefix(help, "memcore wait <note> --as <participant> [--limit <seconds>]\n") {
			t.Errorf("the help of wait starts with no usage line:\n%s", help)
		}
		words := strings.Join(strings.Fields(help), " ")
		for _, want := range []string{"timeout above the limit", "committed posts", "memcore post"} {
			if !strings.Contains(words, want) {
				t.Errorf("the help of wait lacks %q:\n%s", want, help)
			}
		}
		var args []string
		for _, line := range strings.Split(help, "\n") {
			if rest, ok := strings.CutPrefix(line, "  memcore wait "); ok {
				args = strings.Fields(rest)
			}
		}
		if args == nil {
			t.Fatalf("the help of wait holds no example:\n%s", help)
		}
		out, err := run(t, home, "", append([]string{"wait"}, args...)...)
		if err != nil || !strings.HasPrefix(out, "## 1 - fable - ") {
			t.Errorf("wait of the example: %v, output %q, want post 1", err, out)
		}
	})

	t.Run("--help", func(t *testing.T) {
		help, _ := run(t, home, "", "help", "remember")
		for _, flag := range []string{"--help", "-h"} {
			if out, err := run(t, home, "", "remember", flag); err != nil || out != help {
				t.Errorf("remember %s: %v, output %q, want the help", flag, err, out)
			}
		}
	})

	t.Run("the list", func(t *testing.T) {
		out, err := run(t, home, "", "help")
		if err != nil || !strings.Contains(out, "remember") || !strings.Contains(out, "memcore stats") || !strings.Contains(out, "\n  memcore post <note> ") || !strings.Contains(out, "\n  memcore wait <note> ") || !strings.Contains(out, "memcore help <command>") {
			t.Errorf("help: %v, output %q, want the list of commands", err, out)
		}
		out, err = run(t, home, "", "help", "nope")
		if err == nil || !strings.Contains(out, "remember") {
			t.Errorf("help nope: %v, output %q, want an error and the list", err, out)
		}
	})

	t.Run("push", func(t *testing.T) {
		row := "  memcore push                 Fetches, folds and pushes the unpushed commits. The person confirms at the terminal. An agent runs it only when the person asks, and pushes only memories, notes, plans and indexes.\n"
		if out, err := run(t, home, "", "help"); err != nil || !strings.Contains(out, row) {
			t.Errorf("help: %v, output %q, want the row %q", err, out, row)
		}
		want := `memcore push [--expect <commit> | --auto]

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
`
		if out, err := run(t, home, "", "help", "push"); err != nil || out != want {
			t.Errorf("help push: %v, output\n%s\nwant\n%s", err, out, want)
		}
	})

	t.Run("ui names the application", func(t *testing.T) {
		out, err := run(t, home, "", "help", "ui")
		if err != nil || !strings.HasPrefix(out, "memcore ui\nmemcore ui --install | --uninstall\n") ||
			!strings.Contains(out, "--uninstall removes the application") || !strings.Contains(out, "work before init") {
			t.Errorf("help ui: %v, output\n%s", err, out)
		}
	})

	t.Run("input errors point to the help", func(t *testing.T) {
		for _, c := range []struct {
			dir, stdin string
			args       []string
		}{
			{dev, "Commit one change at a time.\n", []string{"remember"}},
			{dev, "", []string{"remember", "--bogus"}},
			{home, "", []string{"show"}},
			{home, "", []string{"orient", "extra"}},
			{home, "", []string{"verify"}},
			{home, "", []string{"inbox", "extra"}},
			{home, "", []string{"push", "extra"}},
			{home, "", []string{"stats", "extra"}},
			{dev, memoryText("tests-before-code", "Read when the name is taken.", "A fact."), []string{"remember"}},
			{dev, memoryText("code-tests-first", "Read before you write code: the tests of a step come first.", "A fact."), []string{"remember"}},
			{dev, memoryText("leaky", "Read when you test a secret.", "ghp_"+strings.Repeat("a1B2", 9)), []string{"remember"}},
			{home, "", []string{"show", "../outside.md"}},
			{home, "", []string{"show", "dev/memories/absent.md"}},
			{home, "", []string{"verify", "no/such/path.md"}},
			{dev, memoryText("dead-link", "Read when a link is dead.", "See [[no-such-memory]]."), []string{"remember"}},
		} {
			_, err := run(t, c.dir, c.stdin, c.args...)
			want := "memcore help " + c.args[0] + " shows the input"
			if err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("%s: error = %v, want one that ends with %q", strings.Join(c.args, " "), err, want)
			}
		}
	})
}

func TestTableDoes(t *testing.T) {
	for _, c := range Table() {
		if !strings.HasSuffix(c.Does, ".") || strings.Contains(c.Does, ". ") {
			t.Errorf("the Does of %s is not one sentence: %q", c.Name, c.Does)
		}
	}
}

func TestTableText(t *testing.T) {
	want := map[string]string{
		"show":     "Prints a document by its path in the memory repo. It prints a skill as the person accepted it.",
		"remember": "Places, checks, indexes and commits a memory that it reads from standard input. It lists near-duplicates and writes nothing, unless --new.",
		"stats":    "Measures whether memory helps, per week, from the use log and git history. With a path, it counts the reads of each document under it.",
		"reflect":  "Finds the corrections in new transcripts, and judges each one against memory. Only the person runs a pass. --list prints the open corrections, and --answer records what happened to one.",
		"push":     "Fetches, folds and pushes the unpushed commits. The person confirms at the terminal. An agent runs it only when the person asks, and pushes only memories, notes, plans and indexes.",
	}
	seen := map[string]bool{}
	for _, c := range Table() {
		if text, ok := want[c.Name]; ok {
			seen[c.Name] = true
			if c.Text() != text {
				t.Errorf("the text of %s = %q, want %q", c.Name, c.Text(), text)
			}
		}
		if c.Name == "orient" && c.Text() != c.Does {
			t.Errorf("the text of orient = %q, want its Does %q", c.Text(), c.Does)
		}
	}
	if len(seen) != len(want) {
		t.Errorf("the table holds %d of the %d commands with more than one sentence", len(seen), len(want))
	}
}
