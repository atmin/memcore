// Package commands holds the memcore command line.
package commands

import (
	"errors"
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

// Table returns the commands in the order that the usage and help print them.
func Table() []Command {
	return storeCommands()
}

// home returns the home directory, from $HOME.
func home() (string, error) {
	h := os.Getenv("HOME")
	if h == "" {
		return "", errors.New("HOME is not set")
	}
	return h, nil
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
