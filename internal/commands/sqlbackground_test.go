package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// syncStarts records the starts of a sync in the background until the end of the test, and returns them. Each
// start is the folder of the store and the arguments.
func syncStarts(t *testing.T, fail error) *[]string {
	t.Helper()
	var starts []string
	old := startStoreBackground
	startStoreBackground = func(dir string, args ...string) error {
		starts = append(starts, dir+" "+strings.Join(args, " "))
		return fail
	}
	t.Cleanup(func() { startStoreBackground = old })
	return &starts
}

// connectedStore returns a new store with a document, connected to a new bucket folder.
func connectedStore(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "store")
	folder, _ := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	writeDoc(t, dir, "fact", "fact\n")
	t.Setenv("MEMCORE_HOME", dir)
	return dir
}

func TestACommandStartsASync(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	tree := t.TempDir()
	writeT(t, tree, "memory/memories/fact.md", memoryText("fact", "Read when you need a fact.", "A fact."))
	tests := []struct {
		args  []string
		stdin string
	}{
		{[]string{"orient"}, ""},
		{[]string{"show", "memories/fact.md"}, ""},
		{[]string{"history", "memories/fact.md"}, ""},
		{[]string{"search", "fact"}, ""},
		{[]string{"remember", "--new"}, memoryText("other", "Read when you need another fact.", "Another fact.")},
		{[]string{"revise", "fact", "--reason", "a test"}, memoryText("fact", "Read when you need a fact.", "A new fact.")},
		{[]string{"move", "fact", "renamed", "--reason", "a test"}, ""},
		{[]string{"forget", "renamed", "--reason", "a test"}, ""},
		{[]string{"draft", "note", "idea", "--description", "Read when you have an idea."}, ""},
		{[]string{"post", "notes/idea.md", "--as", "fable"}, "Is the idea good?"},
		{[]string{"wait", "notes/idea.md", "--as", "fable", "--limit", "1"}, ""},
		{[]string{"stats"}, ""},
		{[]string{"reflect", "--list"}, ""},
		{[]string{"verify", "memories"}, ""},
		{[]string{"review"}, ""},
		{[]string{"accept", "abcdef123456"}, ""},
		{[]string{"import", tree}, ""},
		{[]string{"export", filepath.Join(t.TempDir(), "export")}, ""},
	}
	listed := map[string]bool{}
	for _, c := range storeCommands() {
		listed[c.Name] = true
	}
	for _, tt := range tests {
		delete(listed, tt.args[0])
	}
	delete(listed, "init")
	delete(listed, "join")
	delete(listed, "purge") // purge handles its own sync, after the person confirms
	if len(listed) != 0 {
		t.Fatalf("the table misses the commands %v", listed)
	}
	for _, tt := range tests {
		t.Run(tt.args[0], func(t *testing.T) {
			dir := connectedStore(t)
			starts := syncStarts(t, nil)
			out, err := run(t, home, tt.stdin, tt.args...)
			if want := []string{dir + " sync"}; !reflect.DeepEqual(*starts, want) {
				t.Errorf("%s (%v) started %v, want %v\n%s", tt.args[0], err, *starts, want, out)
			}
			if _, err := os.Stat(filepath.Join(dir, "sync.started")); err != nil {
				t.Errorf("%s wrote no sync.started: %v", tt.args[0], err)
			}
		})
	}
}

func TestACommandStartsNoSyncWithoutABucketOrTranscripts(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	// The folders of the agents, with no transcript in them.
	mkdirT(t, filepath.Join(home, ".claude", "skills"))
	mkdirT(t, filepath.Join(home, ".codex", "memories"))
	starts := syncStarts(t, nil)
	if out, err := run(t, home, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	if len(*starts) != 0 {
		t.Errorf("orient on a store without a bucket file and without transcripts started %v", *starts)
	}
}

func TestACommandStartsSyncForTranscripts(t *testing.T) {
	for _, folder := range []string{".claude/projects", ".codex/sessions", ".codex/archived_sessions"} {
		t.Run(folder, func(t *testing.T) {
			home := newHome(t)
			dir := sqlEnv(t)
			writeDoc(t, dir, "fact", "fact\n")
			mkdirT(t, filepath.Join(home, filepath.FromSlash(folder)))
			starts := syncStarts(t, nil)
			if out, err := run(t, home, "", "orient"); err != nil {
				t.Fatalf("orient: %v\n%s", err, out)
			}
			if want := []string{dir + " sync"}; !reflect.DeepEqual(*starts, want) {
				t.Errorf("orient on a store without a bucket file and with %s started %v, want %v", folder, *starts, want)
			}
		})
	}
}

func TestNoSyncWithin30Seconds(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	dir := connectedStore(t)
	starts := syncStarts(t, nil)
	orient := func() {
		t.Helper()
		if out, err := run(t, home, "", "orient"); err != nil {
			t.Fatalf("orient: %v\n%s", err, out)
		}
	}
	orient()
	orient()
	if len(*starts) != 1 {
		t.Errorf("two commands within 30 seconds started %d syncs, want 1", len(*starts))
	}

	// A start 31 seconds ago, and a sync that ended now.
	old := time.Now().Add(-31 * time.Second)
	if err := os.Chtimes(filepath.Join(dir, "sync.started"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := markSyncEnded(dir); err != nil {
		t.Fatal(err)
	}
	orient()
	if len(*starts) != 1 {
		t.Errorf("a command after a sync that ended now started a sync")
	}

	// Both 31 seconds ago.
	if err := os.Chtimes(filepath.Join(dir, "sync.ended"), old, old); err != nil {
		t.Fatal(err)
	}
	orient()
	if len(*starts) != 2 {
		t.Errorf("a command 31 seconds after the last sync started %d syncs in all, want 2", len(*starts))
	}
}

func TestHelpInitJoinAndSyncStartNoSync(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	dir := connectedStore(t)
	starts := syncStarts(t, nil)
	for _, args := range [][]string{{"help"}, {"help", "orient"}, {"orient", "--help"}, {"init", filepath.Join(t.TempDir(), "bucket")}, {"join", "/nowhere"}, {"sync"}} {
		run(t, home, "", args...)
		if len(*starts) != 0 {
			t.Errorf("%v started %v, want no sync", args, *starts)
		}
		if _, err := os.Stat(filepath.Join(dir, "sync.started")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%v wrote sync.started: %v", args, err)
		}
	}
}

func TestAFailedStartKeepsTheExitCode(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	dir := connectedStore(t)
	starts := syncStarts(t, errors.New("the start failed"))
	out, err := run(t, home, "", "orient")
	if err != nil {
		t.Errorf("orient with a failed start of the sync returned %v, want no error", err)
	}
	if len(*starts) != 1 || strings.Count(out, "the start failed") != 1 {
		t.Errorf("orient printed %q, want one line about the failed start", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "sync.started")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed start kept sync.started: %v", err)
	}
	// The next command tries again.
	run(t, home, "", "orient")
	if len(*starts) != 2 {
		t.Errorf("the command after a failed start started %d syncs in all, want 2", len(*starts))
	}
}

func TestAFailedCommandStillStartsASync(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	dir := connectedStore(t)
	starts := syncStarts(t, nil)
	if _, err := run(t, home, "", "show", "memories/missing.md"); err == nil {
		t.Fatal("show of a missing document returned no error")
	}
	if want := []string{dir + " sync"}; !reflect.DeepEqual(*starts, want) {
		t.Errorf("a failed command started %v, want %v", *starts, want)
	}
}

// launchedVar names the report file of the test executable, when a test of launchStoreBackground starts it. It
// differs from childVar, which marks the process of one test.
const launchedVar = "MEMCORE_TEST_LAUNCHED"

// runTestChild runs the test executable as the child of a test of launchStoreBackground, when launchedVar names a
// file: it writes its session and the device and the inode of its standard streams into that file, and sleeps
// for 5 seconds. It reports whether it ran.
func runTestChild() bool {
	report := os.Getenv(launchedVar)
	if report == "" {
		return false
	}
	text := fmt.Sprintf("%d %s %s\n", sessionID(), streamID(os.Stdin), streamID(os.Stdout)+" "+streamID(os.Stderr))
	os.WriteFile(report, []byte(text), 0o600)
	time.Sleep(5 * time.Second)
	return true
}

// sessionID returns the session of the process. The package syscall has no Getsid on Linux, so it calls getsid.
func sessionID() int {
	sid, _, errno := syscall.RawSyscall(syscall.SYS_GETSID, 0, 0, 0)
	if errno != 0 {
		return -1
	}
	return int(sid)
}

// streamID returns the device and the inode of f, as one text.
func streamID(f *os.File) string {
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return "none"
	}
	return strconv.FormatUint(uint64(st.Dev), 10) + ":" + strconv.FormatUint(st.Ino, 10)
}

// waitForFile waits up to 5 seconds for the file path, and returns its content.
func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(path)
		if err == nil && strings.HasSuffix(string(b), "\n") {
			return string(b)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child wrote no %s", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStartStoreBackgroundDoesNotWait(t *testing.T) {
	report := filepath.Join(t.TempDir(), "child")
	t.Setenv(launchedVar, report)
	start := time.Now()
	if err := launchStoreBackground(t.TempDir(), "sync"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the start took %v, want under 1 second", d)
	}
	waitForFile(t, report)
}

func TestStartStoreBackgroundDetaches(t *testing.T) {
	report := filepath.Join(t.TempDir(), "child")
	t.Setenv(launchedVar, report)
	if err := launchStoreBackground(t.TempDir(), "sync"); err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(waitForFile(t, report))
	if len(fields) != 4 {
		t.Fatalf("the child wrote %q", fields)
	}
	if own := sessionID(); fields[0] == strconv.Itoa(own) {
		t.Errorf("the child runs in the session %s of the test, want its own", fields[0])
	}
	// Each standard stream of the child is the null device, so none is a stream of the test. Under go test, the
	// standard input of the test may be the null device too, so the check compares with the null device.
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for i, id := range fields[1:] {
		if id != streamID(null) {
			t.Errorf("the standard stream %d of the child is %s, want the null device %s", i, id, streamID(null))
		}
	}
}

func TestStoreBackgroundEnvMakesTheAgentFoldersAbsolute(t *testing.T) {
	in := []string{"PATH=/bin", "CLAUDECODE=1", "CLAUDE_CONFIG_DIR=conf/claude", "CODEX_HOME=/abs/codex", "HOME=home"}
	want := "PATH=/bin CLAUDE_CONFIG_DIR=/work/conf/claude CODEX_HOME=/abs/codex HOME=home"
	if got := strings.Join(storeBackgroundEnv(in, "/work"), " "); got != want {
		t.Errorf("storeBackgroundEnv = %q, want %q", got, want)
	}
	in = []string{"CODEX_HOME=../codex"}
	if got := strings.Join(storeBackgroundEnv(in, "/work/sub"), " "); got != "CODEX_HOME=/work/codex" {
		t.Errorf("storeBackgroundEnv = %q, want the folder from the working directory", got)
	}
}

func TestACommandStartsSyncForAnUnreadableFolderOfTranscripts(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	claude := mkdirT(t, filepath.Join(home, ".claude"))
	lockOut(t, claude)
	t.Cleanup(func() { os.Chmod(claude, 0o755) })
	starts := syncStarts(t, nil)
	if out, err := run(t, home, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	if want := []string{dir + " sync"}; !reflect.DeepEqual(*starts, want) {
		t.Errorf("orient with a folder of Claude Code that fails to read started %v, want %v", *starts, want)
	}
}
