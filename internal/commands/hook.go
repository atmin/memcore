package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// hookInput is the input that Claude Code gives a hook on standard input. See its docs, page hooks.
type hookInput struct {
	SessionID string    `json:"session_id"`
	Cwd       string    `json:"cwd"`
	Event     string    `json:"hook_event_name"`
	Source    string    `json:"source"`
	Prompt    string    `json:"prompt"`
	ToolName  string    `json:"tool_name"`
	ToolInput toolInput `json:"tool_input"`
	Error     string    `json:"error"` // the error of a failed tool call, of which only the start counts
}

// toolInput holds the fields of a tool call that name what the call reads. These are the command of Bash,
// the file of Read and the path of Grep.
type toolInput struct {
	Command  string `json:"command"`
	FilePath string `json:"file_path"`
	Path     string `json:"path"`
}

// marks are the words that the person adds to a prompt, in the order that the hook reports them.
var marks = []string{"again", "wrong", "stale"}

// markRE finds a mark in any case. findMarks then keeps only a mark that stands as a whole word.
var markRE = regexp.MustCompile(`(?i)#(again|wrong|stale)`)

// markLines are what the agent reads for each mark.
var markLines = map[string]string{
	"again": "The person marked #again: you were told this before. Find the memory with memcore orient or memcore show, and follow it. If no memory covers it, remember the fact now.",
	"wrong": "The person marked #wrong: a memory or your action is wrong. Find the memory with memcore orient or memcore show, and revise it. If no memory covers it, remember the right fact now.",
	"stale": "The person marked #stale: a memory is out of date. Find it with memcore orient or memcore show, then revise it or forget it.",
}

// checkHookArg refuses an argument of memcore hook that names no hook.
func checkHookArg(args []string) error {
	if len(args) != 1 || !slices.Contains([]string{"session-start", "prompt", "session-end", "tool"}, args[0]) {
		return usageErr("usage: memcore hook session-start|prompt|session-end|tool < input.json")
	}
	return nil
}

// readHookInput reads the hook input of the hook name on standard input. It fills the hook of the event, and the
// session and the agent when the input names a session. It marks the whole input, which holds the prompt, so no
// line of the log holds it.
func readHookInput(env Env, name string) (hookInput, error) {
	e := env.event()
	e.Hook = name
	raw, err := io.ReadAll(env.In)
	if err != nil {
		return hookInput{}, fmt.Errorf("read the hook input: %w", err)
	}
	e.input(string(raw))
	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return hookInput{}, fmt.Errorf("read the hook input: %w", err)
	}
	if in.SessionID != "" {
		e.Session, e.Agent = in.SessionID, "claude"
	}
	return in, nil
}

// hookPrompt prints the line of each mark of the prompt, and logs the marks, but not the prompt.
func hookPrompt(w io.Writer, e *Event, in hookInput) {
	found := findMarks(in.Prompt)
	for _, m := range marks {
		if found[m] {
			e.Marks = append(e.Marks, m)
			fmt.Fprintln(w, markLines[m])
		}
	}
}

// ran reports whether a tool call ran, so that it read what it names. That is any call after PostToolUse,
// and a Bash call after PostToolUseFailure whose command ran and exited.
func ran(in hookInput) bool {
	switch in.Event {
	case "PostToolUse":
		return true
	case "PostToolUseFailure":
		return in.ToolName == "Bash" && strings.HasPrefix(in.Error, "Exit code ")
	}
	return false
}

// findMarks returns the marks in a prompt. A mark stands as a whole word. No letter, digit or underscore of
// any script touches it, and no # comes before it.
func findMarks(prompt string) map[string]bool {
	found := map[string]bool{}
	for _, m := range markRE.FindAllStringSubmatchIndex(prompt, -1) {
		before, _ := utf8.DecodeLastRuneInString(prompt[:m[0]])
		after, _ := utf8.DecodeRuneInString(prompt[m[1]:])
		if (m[0] > 0 && (wordRune(before) || before == '#')) || (m[1] < len(prompt) && wordRune(after)) {
			continue
		}
		found[strings.ToLower(prompt[m[2]:m[3]])] = true
	}
	return found
}

// wordRune reports whether a character belongs to a word: a letter or a digit of any script, or an underscore.
func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// appendLine appends one line to a file, and creates the file when it is missing.
func appendLine(p, line string) error {
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write the environment of the session: %w", err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		return fmt.Errorf("write the environment of the session: %w", err)
	}
	return nil
}

// shellQuote quotes a value for a POSIX shell, in single quotes.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runHook runs a hook of Claude Code on the SQLite store: session-start, prompt, session-end or tool. It reads
// the hook input on standard input, and runs no git and reads no memory repo. session-start prints
// orient of the store in the form that fits hookBytes, and writes the variables of the store into the environment
// file of the session. prompt prints the line of each mark. session-end only fills its event, and the sync that
// Run starts after it archives the transcript. tool logs a read of a file in the folder files of the store. A
// session of a reflect pass does nothing.
func runHook(env Env, args []string) error {
	if err := checkHookArg(args); err != nil {
		return err
	}
	if internal() {
		return nil // a session of a reflect pass prints no orient and logs no mark
	}
	in, err := readHookInput(env, args[0])
	if err != nil {
		return err
	}
	e := env.event()
	if args[0] == "tool" {
		return hookTool(e, in)
	}
	if in.Cwd != "" {
		// The level is the level of the session, and none outside home, whatever folder runs the hook.
		env.Dir = in.Cwd
		e.Dir, e.Level = tilde(in.Cwd), storeLevel(in.Cwd)
	}
	switch args[0] {
	case "session-start":
		e.Source = in.Source
		// The commands of the agent run without the environment of the hook. So the folder of the store reaches
		// them through the environment file of the session.
		if f := os.Getenv("CLAUDE_ENV_FILE"); f != "" {
			if d := os.Getenv("MEMCORE_HOME"); d != "" {
				if err := appendLine(f, "export MEMCORE_HOME="+shellQuote(d)); err != nil {
					return err
				}
			}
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
		// Claude Code passes a longer output of a hook only as a file and a preview.
		text, words, short := o.fit(hookBytes)
		_, _, lines := o.full()
		e.Words, e.Lines, e.Short = words, lines, short
		_, err = io.WriteString(env.Out, text)
		return err
	case "prompt":
		hookPrompt(env.Out, e, in)
		return nil
	default: // session-end: the sync that Run starts archives the transcript
		return nil
	}
}

// hookTool logs the files of the folder files of the store that a tool call read, by the paths of their
// documents. A call that read none is quiet, so Run logs nothing for it. It opens no database.
func hookTool(e *Event, in hookInput) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	h, _ := home() // without a home, ~ and $HOME name nothing
	if ran(in) {
		e.Paths = toolReads(in, filepath.Join(dir, filesFolder), h)
	}
	if len(e.Paths) == 0 {
		e.quiet = true
		return nil
	}
	if in.Cwd != "" {
		e.Dir, e.Level = tilde(in.Cwd), storeLevel(in.Cwd)
	}
	return nil
}
