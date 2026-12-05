package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// ErrUnknown means that the table holds no command of that name.
var ErrUnknown = errors.New("unknown command")

// Event is one line of a use log: .git/memcore/log.jsonl of the memory repo, or log.jsonl in the folder of the
// SQLite store. No field holds standard input.
type Event struct {
	Time     string         `json:"time"`
	Session  string         `json:"session,omitempty"`
	Agent    string         `json:"agent,omitempty"`
	Commit   string         `json:"commit,omitempty"`   // the commit of the memory repo when the command started
	Accepted string         `json:"accepted,omitempty"` // the accepted commit then, which serves skills and the voice
	Level    string         `json:"level,omitempty"`    // the level of the working directory, as ~ or ~/<level>
	Command  string         `json:"command"`
	Hook     string         `json:"hook,omitempty"` // the argument of memcore hook: session-start, prompt, session-end or tool
	Paths    []string       `json:"paths,omitempty"`
	Docs     []string       `json:"docs,omitempty"`  // the ids of the documents that a command of the SQLite store read or wrote
	Found    []string       `json:"found,omitempty"` // the ids of the documents that a search printed, in the printed order
	Outcome  string         `json:"outcome"`         // ok or error
	Error    string         `json:"error,omitempty"`
	Made     []string       `json:"made,omitempty"`
	Dropped  []string       `json:"dropped,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Folded   []string       `json:"folded,omitempty"`
	Pushed   []string       `json:"pushed,omitempty"`
	By       string         `json:"by,omitempty"`     // who ran a push without the person: agent, or auto for the automatic push
	Words    map[string]int `json:"words,omitempty"`  // the words that orient printed: the header, then each level
	Lines    map[string]int `json:"lines,omitempty"`  // the lines of each level that the budget counts, in the full orient even when the hook shortens it
	Short    []string       `json:"short,omitempty"`  // the levels that the SessionStart hook shortened to fit the output limit of Claude Code
	Dir      string         `json:"dir,omitempty"`    // the directory of a hook, as ~/<path>
	Source   string         `json:"source,omitempty"` // the source of a session start: startup, resume, clear, compact or fork
	Marks    []string       `json:"marks,omitempty"`  // the marks of a prompt, but no field holds the prompt

	inputs  []string // text from standard input, which redact removes from the error
	started bool     // the command started a snapshot itself, so Run starts no second one
	quiet   bool     // a tool call read no document, so Run logs nothing
}

// Late reports whether a call is hook tool, which runs after every tool call of an agent. Run finds its level and
// its commits after the command, and only when it logs a line. Run returns no error for it and prints no warning,
// so the agent never sees it.
func Late(name string, args []string) bool {
	return name == "hook" && len(args) == 1 && args[0] == "tool"
}

// Run runs one command of the store, and runStore appends its event to the use log of the store.
func Run(env Env, name string, args []string) error {
	run, ok := storeCommand(name)
	if !ok {
		return fmt.Errorf("%w %q", ErrUnknown, name)
	}
	return runStore(env, name, args, run)
}

// runCommand runs a command of the SQLite store. It prints the help for --help and -h, and ends an input error with
// the pointer to the help. runStore writes its event.
func runCommand(env Env, name string, args []string, run func(Env, []string) error) error {
	var err error
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		err = runHelp(env, []string{name})
	} else {
		err = run(env, args)
	}
	if isInput(err) {
		err = fmt.Errorf("%w; memcore help %s shows the input", err, name)
	}
	return err
}

// internalEnv marks a headless session that memcore started itself, for a reflect pass.
const internalEnv = "MEMCORE_INTERNAL"

// internal reports whether a session of memcore's own runs this call.
func internal() bool {
	return os.Getenv(internalEnv) != ""
}

// title writes a level as orient titles it: ~ for the root, ~/<level> otherwise.
func title(level string) string {
	if level == "" {
		return "~"
	}
	return "~/" + level
}

// input marks text that came from standard input, so the log never holds it, even inside an error.
func (e *Event) input(texts ...string) {
	for _, t := range texts {
		if t != "" {
			e.inputs = append(e.inputs, t)
		}
	}
}

// redact returns the message of an error without the parts of the input that it quotes. It also leaves out
// any text that the command marked as input.
func redact(err error, inputs []string) string {
	msg := err.Error()
	var ie *store.InputError
	if errors.As(err, &ie) {
		msg = strings.Replace(msg, ie.Error(), ie.Redacted(), 1)
	}
	sort.Slice(inputs, func(i, j int) bool { return len(inputs[i]) > len(inputs[j]) })
	for _, t := range inputs {
		msg = strings.ReplaceAll(msg, t, "[input]")
	}
	return msg
}

// storeLogFile is the use log of the SQLite store, in the folder of the store. It holds one event for each line,
// in the form of the use log of the memory repo. It does not sync.
const storeLogFile = "log.jsonl"

// runStore runs a command of the SQLite store, then appends its event to the use log of the store, starts a sync,
// and starts the resident memcore by autoServe. The event holds no commit of git, and Run calls no keep for it: the store has no ref. Run appends nothing
// for sync and serve, for a quiet call, in a session of a reflect pass, and when the folder of the store does not exist after
// the command. A session of a reflect pass starts no sync either. A failed append or start warns, and keeps the
// result of the command. For a late call, Run returns no error and prints no warning.
func runStore(env Env, name string, args []string, run func(Env, []string) error) error {
	late := Late(name, args)
	e := &Event{Command: name}
	e.Agent, e.Session = agentSession()
	if !late {
		e.Level = storeLevel(env.Dir)
	}
	env.Event = e
	err := runCommand(env, name, args, run)
	if internal() {
		// A session of a reflect pass is memcore's own work, so it logs nothing and starts no background work.
		if late {
			return nil
		}
		return err
	}
	warnings := env.Err
	if late {
		warnings = io.Discard
	}
	if name != "sync" && name != "serve" && !(late && e.quiet) {
		e.Time = time.Now().UTC().Format(time.RFC3339)
		e.Outcome = "ok"
		if err != nil {
			e.Outcome, e.Error = "error", redact(err, e.inputs)
		}
		if dir, derr := storeDir(); derr == nil {
			if lerr := appendStoreEvent(dir, e); lerr != nil {
				fmt.Fprintf(warnings, "warning: %v\n", lerr)
			}
		}
	}
	if serr := autoSync(name, args); serr != nil {
		fmt.Fprintf(warnings, "warning: %v\n", serr)
	}
	autoServe(name, args, err)
	if late {
		return nil
	}
	return err
}

// storeLevel returns the level of the working directory dir as orient titles it, by levelOf, or "" outside home.
func storeLevel(dir string) string {
	h, err := home()
	if err != nil {
		return ""
	}
	level, err := levelOf(dir, h)
	if err != nil {
		return ""
	}
	return title(level)
}

// appendStoreEvent appends one event to the use log of the store in dir, as one line with one write, when the
// folder exists. The file has the mode 0600, also when it existed with a wider mode.
func appendStoreEvent(dir string, e *Event) error {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the store folder: %w", err)
	}
	if !info.IsDir() {
		return nil
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode the event: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, storeLogFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open the use log of the store: %w", err)
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("make the use log of the store private: %w", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("append to the use log of the store: %w", err)
	}
	return nil
}

// readStoreLog reads the use log of the store in dir, as readLog reads the use log of the memory repo. It returns
// the events, and the count of the broken lines.
func readStoreLog(dir string) ([]Event, int, error) {
	return readLogFile(filepath.Join(dir, storeLogFile))
}

// versionPaths returns the paths of the versions vs, each once and sorted, for the event of a command.
func versionPaths(vs ...sqlstore.Version) []string {
	var out []string
	for _, v := range vs {
		if p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name); err == nil {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// versionIDs returns the ids of the versions vs, in their order, for the field Made of an event.
func versionIDs(vs []sqlstore.Version) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.ID)
	}
	return out
}
