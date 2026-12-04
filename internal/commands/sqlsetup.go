package commands

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/atmin/memcore"
	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
)

// initLock is the lock of the setup of Claude Code, in the folder of the store. One init or join at a time reads
// and writes the record init.json.
const initLock = "init.lock"

// initUsage is the usage of init of the store.
const initUsage = "usage: memcore init [--dry-run] [" + bucketArgs + "] | --undo, with " + storeSwitch + "=sqlite"

// runSQLInit sets up a machine: it creates the store, seeds the voice skill in a new store, and sets up Claude
// Code. With a bucket, it seeds the voice skill once the bucket passes its checks, connects the bucket, and then
// sets up Claude Code, so the voice skill reaches the bucket. --dry-run needs MEMCORE_HOME, asks nothing, and prints the change of the settings.
// --undo removes what init and join added to the settings. Only --dry-run runs for an agent.
func runSQLInit(env Env, args []string) error {
	var dryRun, undo bool
	var rest []string
	for _, a := range args {
		switch a {
		case "--dry-run":
			dryRun = true
		case "--undo":
			undo = true
		default:
			rest = append(rest, a)
		}
	}
	if undo {
		if dryRun || len(rest) != 0 {
			return usageErr(initUsage)
		}
		if err := guards.Agent(); err != nil {
			return err
		}
		return undoStoreSettings(env)
	}
	// A dry run changes nothing outside the folder of the store, so an agent may rehearse it.
	if dryRun {
		if os.Getenv("MEMCORE_HOME") == "" {
			return inputErrf("--dry-run sets up the store at MEMCORE_HOME, which is not set: set it to a scratch folder")
		}
		if len(rest) != 0 {
			return usageErr("usage: memcore init --dry-run takes no bucket, since it connects none, with " + storeSwitch + "=sqlite")
		}
	} else if err := guards.Agent(); err != nil {
		return err
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		if err := setupMachine(env, dir, true, dryRun); err != nil {
			return err
		}
		return nameGitImport(env)
	}
	cfg, err := parseBucketArgs("init", rest, os.Getenv)
	if err != nil {
		return err
	}
	if cfg.Folder != "" {
		if err := checkApart(dir, cfg.Folder); err != nil {
			return err
		}
	}
	if err := connectBucket(env, dir, cfg); err != nil {
		return err
	}
	if err := setupMachine(env, dir, false, dryRun); err != nil {
		return err
	}
	return nameGitImport(env)
}

// setupMachine creates the folder of the store dir and opens the store. With seedVoice, a store with no version
// gets the voice skill. Then it adds the hooks and the deny rules of Claude Code to its settings, and records them
// in init.json in the folder of the store. A dry run asks nothing, and prints the change of the settings.
func setupMachine(env Env, dir string, seedVoice, dryRun bool) error {
	if err := seedStore(dir, seedVoice); err != nil {
		return err
	}
	return setupStoreClaude(env, dir, dryRun)
}

// seedStore creates the folder of the store dir and the store. With voice, it seeds the voice skill under the lock
// init.lock.
func seedStore(dir string, voice bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create the folder of the store: %w", err)
	}
	s, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	if !voice {
		return nil
	}
	return seedVoice(s, dir)
}

// errInitLocked is the error of init and join while another init or join holds the lock init.lock.
var errInitLocked = errors.New("another init or join sets up this store: run the command again when it ends")

// seedVoice gives a store with no version the voice skill of memcore.Skills as a first version, which it accepts
// at once, and brings the folder files up to date. It holds the lock init.lock, so two inits seed one voice skill.
// A store whose one head is a voice skill that waits gets it accepted, as when an earlier seed stopped before its
// accept.
func seedVoice(s *sqlstore.Store, dir string) error {
	unlock, ok, err := lockStoreFile(dir, initLock)
	if err != nil {
		return err
	}
	if !ok {
		return errInitLocked
	}
	defer unlock()
	level, kind, name, err := sqlstore.ParsePath(voicePath)
	if err != nil {
		return err
	}
	heads, err := s.Heads()
	if err != nil {
		return err
	}
	var id string
	switch {
	case len(heads) == 0:
		voice, err := memcore.Skills.ReadFile(voicePath)
		if err != nil {
			return fmt.Errorf("read the shipped voice skill: %w", err)
		}
		v, err := s.Write(sqlstore.Change{Level: level, Kind: kind, Name: name, Body: voice, Reason: "init: seed the voice skill"})
		if err != nil {
			return fmt.Errorf("seed the voice skill: %w", err)
		}
		id = v.ID
	case len(heads) == 1 && !heads[0].Forgotten && heads[0].Level == level && heads[0].Kind == kind && heads[0].Name == name:
		if _, err := s.Shown(level, kind, name); err == nil {
			return nil
		} else if !errors.Is(err, sqlstore.ErrNotFound) {
			return err
		}
		id = heads[0].ID
	default:
		return nil
	}
	if err := s.Accept([]string{id}); err != nil {
		return fmt.Errorf("accept the voice skill: %w", err)
	}
	return syncFiles(s, dir)
}

// setupStoreClaude adds the hooks and the deny rules of the store dir to the settings of Claude Code. A home
// without the folder of Claude Code skips it.
func setupStoreClaude(env Env, dir string, dryRun bool) error {
	claude, err := claudeDir()
	if err != nil {
		return err
	}
	info, err := os.Stat(claude)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(env.Out, "No Claude Code folder at %s, so memcore sets up nothing for Claude Code.\n", tilde(claude))
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the Claude Code folder %s: %w", tilde(claude), err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder, so memcore cannot set up Claude Code: move it away", tilde(claude))
	}
	unlock, ok, err := lockStoreFile(dir, initLock)
	if err != nil {
		return err
	}
	if !ok {
		return errInitLocked
	}
	defer unlock()
	h, err := home()
	if err != nil {
		return err
	}
	found, err := exec.LookPath("memcore")
	if err != nil {
		return errors.New("memcore is not on PATH, so memcore adds no hook: put it on PATH, then run init again")
	}
	exe, err := filepath.Abs(found)
	if err != nil {
		return fmt.Errorf("find the path of memcore: %w", err)
	}
	if strings.Contains(exe, "'") {
		return fmt.Errorf("the path of memcore, %s, holds a single quote, which a hook cannot hold: move memcore", exe)
	}
	settings := filepath.Join(claude, "settings.json")
	old, err := os.ReadFile(settings)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the settings %s: %w", settings, err)
	}
	tree, err := parseSettings(old)
	if err != nil {
		return err
	}
	add := claudeChanges(tree, storeHookPrefix(dir, h), denyRules(dir, h, "accept", "purge", "ui"), exe, false)
	if !dryRun {
		return applySettings(env, dir, settings, tree, add)
	}
	diff, err := settingsDiff(old, tree.encode(), tilde(settings))
	if err != nil || diff == "" {
		return err
	}
	fmt.Fprintf(env.Out, "A dry run changes no setting. init would change %s as below:\n%s", tilde(settings), diff)
	return nil
}

// storeHookPrefix is the start of each hook command for the store dir. A hook runs without the environment of
// init, so it sets the switch, and the folder of the store when it is not ~/.memcore.
func storeHookPrefix(dir, home string) string {
	prefix := storeSwitch + "=sqlite "
	if filepath.Clean(dir) != filepath.Join(home, ".memcore") {
		prefix += "MEMCORE_HOME=" + shellQuote(dir) + " "
	}
	return prefix
}

// undoStoreSettings removes what init and join added to the settings of Claude Code, from the record in the folder
// of the store.
func undoStoreSettings(env Env) error {
	dir, err := storeDir()
	if err != nil {
		return err
	}
	claude, err := claudeDir()
	if err != nil {
		return err
	}
	settings := filepath.Join(claude, "settings.json")
	if _, err := os.Stat(filepath.Join(dir, "init.json")); errors.Is(err, fs.ErrNotExist) {
		return undoWithoutRecord(env, settings, tilde(dir)+" holds no record of init, so init changed no settings to undo.")
	}
	unlock, ok, err := lockStoreFile(dir, initLock)
	if err != nil {
		return err
	}
	if !ok {
		return errInitLocked
	}
	defer unlock()
	return undoSettings(env, dir, settings)
}

// nameGitImport prints the commands that import a git memory repo at ~/memory and its transcripts, when it exists.
// init runs no import itself: the person runs each command.
func nameGitImport(env Env) error {
	h, err := home()
	if err != nil {
		return err
	}
	repo := filepath.Join(h, "memory")
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		return nil
	}
	r := tilde(repo)
	_, err = io.WriteString(env.Out, fmt.Sprintf("\n%s holds a git memory repo. Import it, and its transcripts, with:\n"+
		"  memcore import %s\n  git -C %s worktree add <dir> transcripts\n  memcore import --transcripts <dir>\n", r, r, r))
	return err
}
