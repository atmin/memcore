// Package commands holds the memcore command line.
package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Env is what a command reads and writes besides the memory repo.
type Env struct {
	Dir     string // the working directory
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
	Confirm func(prompt string) (bool, error)
	Event   *Event // the line of the use log that Run appends after the command
}

// Command is one row of the command table.
type Command struct {
	Name   string
	Args   string
	Does   string // the first sentence of the text, which orient prints
	More   string // the sentences after the first, which help and the usage print and orient leaves out
	Yours  bool   // only the person runs it
	Hidden bool   // only a hook of an agent runs it, so orient, help and the usage leave it out
	Rare   bool   // help and the usage print the row, and orient leaves it out
	Help   string // unused: helps, in help.go, holds the help of each command
	Run    func(env Env, args []string) error
}

// Text returns the whole text of a command: Does, then More when it is not empty.
func (c Command) Text() string {
	if c.More == "" {
		return c.Does
	}
	return c.Does + " " + c.More
}

// Table returns the commands in the order that the usage and orient print them.
func Table() []Command {
	return []Command{
		{Name: "orient", Does: "Shows these commands, the voice and the indexes from the working directory up to the root.", Run: runOrient},
		{Name: "show", Args: "<path>", Does: "Prints a document by its path in the memory repo.", More: "It prints a skill as the person accepted it.", Run: runShow},
		{Name: "remember", Args: "[--new] [--at <dir>] [--topic <topic>]", Does: "Places, checks, indexes and commits a memory that it reads from standard input.", More: "It lists near-duplicates and writes nothing, unless --new.", Run: runRemember},
		{Name: "revise", Args: "<path or name> --reason <text>", Does: "Replaces a document with the one on standard input, checks it, and commits it with the reason.", Run: runRevise},
		{Name: "forget", Args: "<path or name> --reason <text>", Does: "Removes a document, or the folder of a skill, and commits the removal with the reason.", Run: runForget},
		{Name: "move", Args: "<path or name> <new name or path> --reason <text>", Does: "Renames a memory, a note or a plan, or moves it to a topic folder or another level, and rewrites every link to it in the same commit.", Run: runMove},
		{Name: "draft", Args: "<kind> [<name>]", Does: "Starts a plan, a note, a script, a helper, a skill, a topic folder, a conventions file or a glossary from its template, and commits it.", Run: runDraft},
		{Name: "post", Args: "<note> --as <participant> [--to <participant>] [--re <number>]", Does: "Appends a post that it reads from standard input to a note, and commits it.", Rare: true, Run: runPost},
		{Name: "wait", Args: "<note> --as <participant> [--limit <seconds>]", Does: "Blocks until a post of a note addresses the participant, then prints each unread post.", Rare: true, Run: runWait},
		{Name: "verify", Args: "<path>", Does: "Checks a document, or every document under a path, for dead references and forbidden words.", Run: runVerify},
		{Name: "snapshot", Args: "[--from <dir>]", Does: "Commits the new transcripts of Claude Code and Codex to the transcripts branch, trimmed and redacted.", Run: runSnapshot},
		{Name: "inbox", Does: "Fetches, then lists the unpushed commits as the fold at push leaves them.", Run: runInbox},
		{Name: "stats", Args: "[<path>]", Does: "Measures whether memory helps, per week, from the use log and git history.", More: "With a path, it counts the reads of each document under it.", Run: runStats},
		{Name: "reflect", Args: "[--budget <dollars>] [--sessions <n>] | --list [--all] | --answer <id>[,<id>] [--with <path>] [--reason <text>]", Does: "Finds the corrections in new transcripts, and judges each one against memory.", More: "Only the person runs a pass. --list prints the open corrections, and --answer records what happened to one.", Run: runReflect},
		{Name: "push", Does: "Fetches, folds and pushes the unpushed commits.", More: "The person confirms at the terminal. An agent runs it only when the person asks, and pushes only memories, notes, plans and indexes.", Run: runPush},
		{Name: "recover", Does: "Drops the accepted commits that the remote lost, and moves the queue onto the remote, after the person confirms.", Yours: true, Run: runRecover},
		{Name: "drop", Args: "<commit> [--reason <text>]", Does: "Removes a commit of the review queue, with its fixups, after the person confirms.", Yours: true, Run: runDrop},
		{Name: "ui", Does: "Opens a window to review, push, browse and search the memory repo.", Yours: true, Run: runUI},
		{Name: "hook", Args: "session-start|prompt|session-end|tool", Does: "Runs a hook of Claude Code, with the hook input on standard input.", Hidden: true, Run: runHook},
		{Name: "help", Args: "[<command>]", Does: "Shows the input of a command, with an example.", Run: runHelp},
		{Name: "version", Does: "Prints the version of memcore and the commit that it was built from.", Run: runVersion},
		{Name: "init", Args: "[--dry-run] <remote> | --undo", Does: "Sets up the memory repo, ~/memory or $MEMCORE_REPO, and Claude Code: its transcripts, its auto-memory, its hooks and its permissions.", Yours: true, Run: runInit},
	}
}

// home returns the home directory, from $HOME.
func home() (string, error) {
	h := os.Getenv("HOME")
	if h == "" {
		return "", errors.New("HOME is not set")
	}
	return h, nil
}

// memoryRepo returns the path of the memory repo: $MEMCORE_REPO when it is set, and ~/memory otherwise.
func memoryRepo() (string, error) {
	if r := os.Getenv("MEMCORE_REPO"); r != "" {
		if !filepath.IsAbs(r) {
			return "", fmt.Errorf("MEMCORE_REPO is %q, not an absolute path", r)
		}
		return filepath.Clean(r), nil
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "memory"), nil
}

// claudeDir returns the folder of Claude Code: $CLAUDE_CONFIG_DIR when it is set, and ~/.claude otherwise.
func claudeDir() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Clean(d), nil
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".claude"), nil
}

// codexDir returns the folder of Codex: $CODEX_HOME, or ~/.codex.
func codexDir() (string, error) {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return filepath.Clean(d), nil
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".codex"), nil
}

// hasCodexSessions reports whether the folder of Codex holds sessions or archived_sessions.
func hasCodexSessions(dir string) bool {
	for _, name := range []string{"sessions", "archived_sessions"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// tilde writes a path under home with ~ in front, for a message.
func tilde(p string) string {
	h, err := home()
	if err != nil {
		return p
	}
	rel, err := filepath.Rel(h, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return p
	}
	if rel == "." {
		return "~"
	}
	return "~/" + filepath.ToSlash(rel)
}

// event returns the event of the command, or a throwaway one when no Run logs the call.
func (env Env) event() *Event {
	if env.Event != nil {
		return env.Event
	}
	return &Event{}
}
