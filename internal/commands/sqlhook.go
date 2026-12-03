package commands

import (
	"io"
	"os"
	"path/filepath"
)

// runSQLHook runs a hook of Claude Code on the SQLite store: session-start, prompt, session-end or tool. It reads
// the hook input on standard input, as runHook does, and runs no git and reads no memory repo. session-start prints
// orient of the store in the form that fits hookBytes, and writes the variables of the store into the environment
// file of the session. prompt prints the line of each mark. session-end only fills its event, and the sync that
// Run starts after it archives the transcript. tool logs a read of a file in the folder files of the store. A
// session of a reflect pass does nothing.
func runSQLHook(env Env, args []string) error {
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
		return sqlHookTool(e, in)
	}
	if in.Cwd != "" {
		// The level is the level of the session, and none outside home, whatever folder runs the hook.
		env.Dir = in.Cwd
		e.Dir, e.Level = tilde(in.Cwd), storeLevel(in.Cwd)
	}
	switch args[0] {
	case "session-start":
		e.Source = in.Source
		// The commands of the agent run without the environment of the hook. So the switch and the folder of the
		// store reach them through the environment file of the session.
		if f := os.Getenv("CLAUDE_ENV_FILE"); f != "" {
			if err := appendLine(f, "export "+storeSwitch+"=sqlite"); err != nil {
				return err
			}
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
		o, err := sqlOrientation(s, env.Dir)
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

// sqlHookTool logs the files of the folder files of the store that a tool call read, by the paths of their
// documents. A call that read none is quiet, so Run logs nothing for it. It opens no database.
func sqlHookTool(e *Event, in hookInput) error {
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
