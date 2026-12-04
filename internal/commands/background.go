package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// backgroundEnv returns the environment of background work: env, a list of NAME=value, without the variables
// that name the session of an agent. The work belongs to no session, so the use log does not count it as one.
func backgroundEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains([]string{"CLAUDE_CODE_SESSION_ID", "CLAUDECODE", "CODEX_THREAD_ID"}, name) {
			out = append(out, kv)
		}
	}
	return out
}

// syncEvery is the least time between the end or the start of a sync and the start of the next.
const syncEvery = 30 * time.Second

// syncStarted is the mark of the start of a sync in the background, in the folder of the store.
const syncStarted = "sync.started"

// startStoreBackground runs memcore with args in the background for the store in dir, and does not wait for it.
// Tests replace it.
var startStoreBackground = launchStoreBackground

// launchStoreBackground runs memcore with args in its own session, detached, in the folder of the store dir, and
// does not wait for it. Its standard streams go to the null device: a sync writes its own log, sync.log.
func launchStoreBackground(dir string, args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the executable of memcore: %w", err)
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open the null device: %w", err)
	}
	defer null.Close()
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("find the working directory: %w", err)
	}
	cmd.Env = storeBackgroundEnv(os.Environ(), wd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start memcore %s in the background: %w", strings.Join(args, " "), err)
	}
	return cmd.Process.Release()
}

// autoSync starts memcore sync in the background after the command of the store command, when all of these hold:
//   - The command is not help, init, join, purge, serve or sync, and its arguments ask for no help.
//   - The command is not hook tool, which runs after every tool call of an agent.
//   - The store has a file of the bucket, or the machine holds transcripts: the folder projects of Claude Code, or
//     the sessions of Codex.
//   - No sync ended or started less than syncEvery ago, by sync.ended and sync.started.
//
// It never waits for the sync.
func autoSync(command string, args []string) error {
	if slices.Contains([]string{"help", "init", "join", "purge", "serve", "sync"}, command) || slices.Contains(args, "--help") || slices.Contains(args, "-h") || Late(command, args) {
		return nil
	}
	dir, err := storeDir()
	if err != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, bucketFile)); err != nil && !holdsTranscripts() {
		return nil
	}
	// One call at a time checks and marks. A call that finds another call at it leaves the start to that call.
	unlock, ok, err := lockStoreFile(dir, "sync.schedule")
	if err != nil || !ok {
		return err
	}
	defer unlock()
	if last, ok := lastSync(dir); ok && time.Since(last) < syncEvery {
		return nil
	}
	// The mark comes first, so the calls during a long sync start no second one.
	mark := filepath.Join(dir, syncStarted)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		return fmt.Errorf("mark the start of a sync: %w", err)
	}
	now := time.Now()
	if err := os.Chtimes(mark, now, now); err != nil {
		return fmt.Errorf("mark the start of a sync: %w", err)
	}
	if err := startStoreBackground(dir, "sync"); err != nil {
		os.Remove(mark) // a start that failed holds back no later one
		return err
	}
	return nil
}

// lastSync returns when the last sync ended or started, whichever is later, and false when none did.
func lastSync(dir string) (time.Time, bool) {
	var last time.Time
	for _, name := range []string{syncEnded, syncStarted} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err == nil && info.ModTime().After(last) {
			last = info.ModTime()
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return time.Time{}, false
		}
	}
	return last, !last.IsZero()
}

// holdsTranscripts reports whether the machine holds transcripts for the archive: the folder projects of Claude
// Code, or the sessions of Codex. A folder that fails to read counts too, so the sync logs the failure.
func holdsTranscripts() bool {
	claude, codex, err := transcriptSources()
	return err != nil || claude != "" || codex != ""
}

// storeBackgroundEnv returns the environment of a sync in the background: backgroundEnv of env, with a relative
// CLAUDE_CONFIG_DIR and CODEX_HOME made absolute from wd, the working directory of the caller. The sync runs in the
// folder of the store, so a relative folder would name another one there.
func storeBackgroundEnv(env []string, wd string) []string {
	out := backgroundEnv(env)
	for i, kv := range out {
		name, value, _ := strings.Cut(kv, "=")
		if (name == "CLAUDE_CONFIG_DIR" || name == "CODEX_HOME") && value != "" && !filepath.IsAbs(value) {
			out[i] = name + "=" + filepath.Join(wd, value)
		}
	}
	return out
}
