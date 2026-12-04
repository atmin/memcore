package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// hookJSON returns the input of a hook of Claude Code, as JSON.
func hookJSON(fields map[string]string) string {
	b, _ := json.Marshal(fields)
	return string(b)
}

// toolJSON returns the input of a hook after a tool call, as JSON. fields hold any other field, such as error.
func toolJSON(event, cwd, tool string, input map[string]string, fields map[string]any) string {
	all := map[string]any{"session_id": "s9", "cwd": cwd, "hook_event_name": event, "tool_name": tool, "tool_input": input}
	for k, v := range fields {
		all[k] = v
	}
	b, _ := json.Marshal(all)
	return string(b)
}

// hookStore sets up a new home and a new store with the memory fact, and returns the home, the folder of the store
// and the working directory ~/dev/app of a session.
func hookStore(t *testing.T) (home, dir, work string) {
	t.Helper()
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	return logStore(t)
}

// startJSON returns the input of the hook session-start in the folder cwd.
func startJSON(cwd string) string {
	return hookJSON(map[string]string{"session_id": "s9", "cwd": cwd, "hook_event_name": "SessionStart", "source": "startup"})
}

// acceptedSkill drafts the skill tidy in the store and accepts it, so the folder files holds it, and returns the
// path of its file there.
func acceptedSkill(t *testing.T, home, dir string) string {
	t.Helper()
	if out, err := run(t, home, "", "draft", "skill", "tidy", "--description", "Read when you tidy."); err != nil {
		t.Fatalf("draft skill: %v\n%s", err, out)
	}
	if out, err := run(t, home, "", "accept", headOf(t, dir, "", "skill", "tidy/SKILL.md").ID); err != nil {
		t.Fatalf("accept: %v\n%s", err, out)
	}
	p := filepath.Join(dir, filesFolder, "skills", "tidy", "SKILL.md")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("the folder files holds no skill: %v", err)
	}
	return p
}

func TestStoreHookSessionStartPrintsOrient(t *testing.T) {
	home, _, work := hookStore(t)
	out, err := run(t, home, startJSON(work), "hook", "session-start")
	if err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	want, err := run(t, work, "", "orient")
	if err != nil {
		t.Fatalf("orient: %v\n%s", err, want)
	}
	if out != want || !strings.Contains(out, "- memories/fact.md: Read when you need a fact.") {
		t.Errorf("hook =\n%s\nwant the print of orient of the store\n%s", out, want)
	}
}

func TestStoreHookSessionStartFits(t *testing.T) {
	home, dir, _ := hookStore(t)
	shop := mkdirT(t, filepath.Join(home, "shop"))
	tree := t.TempDir()
	var paths []string
	for i := range 30 {
		name := fmt.Sprintf("part-%02d", i)
		p := "shop/memories/" + name + ".md"
		paths = append(paths, p)
		writeT(t, tree, p, memoryText(name, fmt.Sprintf("Read when you change part %d of the shop: the checkout, the cart, the stock, the prices, the taxes, the shipping, the returns, the coupons, the reviews and the photos of each product, in each country where the shop sells.", i), "A fact."))
	}
	importT(t, tree)

	out, err := run(t, home, startJSON(shop), "hook", "session-start")
	if err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	if len(out) > hookBytes {
		t.Errorf("the hook printed %d bytes, over %d", len(out), hookBytes)
	}
	notice := "Run memcore orient before you act. This print leaves out the descriptions of ~/shop, to fit the output limit of Claude Code hooks.\n"
	if !strings.HasPrefix(out, notice) {
		t.Errorf("output starts %q, want the notice %q", out[:min(len(out), 200)], notice)
	}
	for _, p := range paths {
		if !strings.Contains(out, "\n- "+p+"\n") {
			t.Errorf("output has no line for %s:\n%s", p, out)
		}
	}
	e := lastStoreEvent(t, dir)
	if !reflect.DeepEqual(e.Short, []string{"~/shop"}) {
		t.Errorf("short = %v, want ~/shop", e.Short)
	}
	sum := 0
	for _, n := range e.Words {
		sum += n
	}
	if sum != len(strings.Fields(out)) {
		t.Errorf("words = %v, %d in all, want the %d words of the print", e.Words, sum, len(strings.Fields(out)))
	}
	if e.Lines["~/shop"] != len(paths) {
		t.Errorf("lines = %v, want %d for ~/shop", e.Lines, len(paths))
	}
}

func TestStoreHookSessionStartLogsItsSource(t *testing.T) {
	home, dir, work := hookStore(t)
	if out, err := run(t, home, startJSON(work), "hook", "session-start"); err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	e := lastStoreEvent(t, dir)
	if e.Command != "hook" || e.Hook != "session-start" || e.Outcome != "ok" {
		t.Errorf("event = %+v, want an ok hook session-start", e)
	}
	if e.Source != "startup" || e.Dir != "~/dev/app" || e.Level != "~/dev/app" || e.Session != "s9" || e.Agent != "claude" {
		t.Errorf("source %q, dir %q, level %q, session %q, agent %q; want startup, ~/dev/app, ~/dev/app, s9 and claude",
			e.Source, e.Dir, e.Level, e.Session, e.Agent)
	}
	if e.Words["header"] == 0 || e.Lines["~"] != 1 || e.Short != nil {
		t.Errorf("words %v, lines %v, short %v; want the counts of the print, and no short level", e.Words, e.Lines, e.Short)
	}
}

func TestStoreHookSessionStartWritesTheEnvironment(t *testing.T) {
	home, dir, work := hookStore(t)
	for _, c := range []struct {
		name string
		home string
		want string
	}{
		{"with MEMCORE_HOME", dir, "export MEMCORE_HOME=" + shellQuote(dir) + "\n"},
		{"without MEMCORE_HOME", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.home == "" {
				os.Unsetenv("MEMCORE_HOME") // the test of storeEnv sets it back at the end
			}
			envFile := filepath.Join(t.TempDir(), "env")
			t.Setenv("CLAUDE_ENV_FILE", envFile)
			if out, err := run(t, home, startJSON(work), "hook", "session-start"); err != nil {
				t.Fatalf("hook: %v\n%s", err, out)
			}
			got, err := os.ReadFile(envFile)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("the environment file holds %q, want %q", got, c.want)
			}
		})
	}
}

func TestStoreHookLogsTheLevelOfTheSession(t *testing.T) {
	_, dir, work := hookStore(t)
	outside := t.TempDir() // a folder outside home
	in := hookJSON(map[string]string{"session_id": "s9", "cwd": outside, "hook_event_name": "UserPromptSubmit", "prompt": "Hi."})
	if out, err := run(t, work, in, "hook", "prompt"); err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	if e := lastStoreEvent(t, dir); e.Hook != "prompt" || e.Level != "" {
		t.Errorf("event = %+v, want no level for a session outside home, whatever folder runs the hook", e)
	}
}

func TestStoreHookPromptPrintsTheMarks(t *testing.T) {
	home, dir, work := hookStore(t)
	in := hookJSON(map[string]string{"session_id": "s9", "cwd": work, "hook_event_name": "UserPromptSubmit", "prompt": "No, #wrong. I said this #again."})
	out, err := run(t, home, in, "hook", "prompt")
	if err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	if want := markLines["again"] + "\n" + markLines["wrong"] + "\n"; out != want {
		t.Errorf("hook prompt prints %q, want %q", out, want)
	}
	if e := lastStoreEvent(t, dir); e.Hook != "prompt" || !reflect.DeepEqual(e.Marks, []string{"again", "wrong"}) || e.Level != "~/dev/app" {
		t.Errorf("event = %+v, want the marks again and wrong at ~/dev/app", e)
	}
}

func TestStoreHookPromptLogsNoPrompt(t *testing.T) {
	home, dir, work := hookStore(t)
	in := hookJSON(map[string]string{"session_id": "s9", "cwd": work, "hook_event_name": "UserPromptSubmit", "prompt": "prompt-token-1187 #stale"})
	if out, err := run(t, home, in, "hook", "prompt"); err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	// A broken input fails, and its error quotes no part of it.
	if _, err := run(t, home, `{"prompt": "prompt-token-1187`, "hook", "prompt"); err == nil {
		t.Fatal("hook prompt of a broken input: no error")
	}
	if e := lastStoreEvent(t, dir); e.Outcome != "error" {
		t.Errorf("event = %+v, want the error of a broken input", e)
	}
	if log := readT(t, filepath.Join(dir, storeLogFile)); strings.Contains(log, "prompt-token-1187") {
		t.Errorf("the use log of the store holds the prompt:\n%s", log)
	}
}

func TestStoreHookSessionEndStartsASync(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	starts := syncStarts(t, nil)
	in := hookJSON(map[string]string{"session_id": "s9", "cwd": home, "hook_event_name": "SessionEnd"})
	if out, err := run(t, home, in, "hook", "session-end"); err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	if want := []string{dir + " sync"}; !reflect.DeepEqual(*starts, want) {
		t.Errorf("hook session-end started %v, want %v", *starts, want)
	}
	if e := lastStoreEvent(t, dir); e.Hook != "session-end" || e.Session != "s9" || e.Outcome != "ok" {
		t.Errorf("event = %+v, want an ok hook session-end of s9", e)
	}
}

func TestStoreHookSessionEndStartsNoSyncRightAfterASync(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	ended := filepath.Join(dir, syncEnded)
	writeT(t, dir, syncEnded, "")
	now := time.Now()
	if err := os.Chtimes(ended, now, now); err != nil {
		t.Fatal(err)
	}
	starts := syncStarts(t, nil)
	in := hookJSON(map[string]string{"session_id": "s9", "cwd": home, "hook_event_name": "SessionEnd"})
	if out, err := run(t, home, in, "hook", "session-end"); err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	if len(*starts) != 0 {
		t.Errorf("hook session-end right after a sync started %v", *starts)
	}
	if e := lastStoreEvent(t, dir); e.Hook != "session-end" {
		t.Errorf("event = %+v, want the hook session-end", e)
	}
}

func TestStoreHookToolLogsAReadOfAnAcceptedSkill(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	file := acceptedSkill(t, home, dir)
	os.Remove(filepath.Join(dir, syncStarted)) // the accept started a sync, which would hold back the next
	work := mkdirT(t, filepath.Join(home, "dev", "app"))
	starts := syncStarts(t, nil)
	in := toolJSON("PostToolUse", work, "Read", map[string]string{"file_path": file}, nil)
	out, err := run(t, home, in, "hook", "tool")
	if err != nil || out != "" {
		t.Fatalf("hook tool returns %v and prints %q, want nothing", err, out)
	}
	e := lastStoreEvent(t, dir)
	if e.Hook != "tool" || !reflect.DeepEqual(e.Paths, []string{"skills/tidy/SKILL.md"}) || e.Dir != "~/dev/app" || e.Level != "~/dev/app" {
		t.Errorf("event = %+v, want the read of skills/tidy/SKILL.md in ~/dev/app", e)
	}
	// A shell command that reads the file logs it too.
	in = toolJSON("PostToolUse", filepath.Join(dir, filesFolder), "Bash", map[string]string{"command": "cat skills/tidy/SKILL.md"}, nil)
	if out, err := run(t, home, in, "hook", "tool"); err != nil || out != "" {
		t.Fatalf("hook tool returns %v and prints %q, want nothing", err, out)
	}
	if e := lastStoreEvent(t, dir); !reflect.DeepEqual(e.Paths, []string{"skills/tidy/SKILL.md"}) {
		t.Errorf("event = %+v, want the read of skills/tidy/SKILL.md", e)
	}
	if len(*starts) != 0 {
		t.Errorf("hook tool started %v, want no sync", *starts)
	}
}

func TestStoreHookToolIsQuietForAnotherFile(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t) // a store folder that does not exist yet
	mkdirT(t, filepath.Join(home, ".claude", "projects"))
	starts := syncStarts(t, nil)
	other := filepath.Join(home, "notes.md")
	writeT(t, home, "notes.md", "# Notes\n")
	for _, in := range []string{
		toolJSON("PostToolUse", home, "Read", map[string]string{"file_path": other}, nil),
		toolJSON("PreToolUse", home, "Read", map[string]string{"file_path": other}, nil),
	} {
		if out, err := run(t, home, in, "hook", "tool"); err != nil || out != "" {
			t.Fatalf("hook tool returns %v and prints %q, want nothing", err, out)
		}
	}
	if len(*starts) != 0 {
		t.Errorf("a quiet call started %v", *starts)
	}
	for _, name := range []string{storeLogFile, "memory.db"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a quiet call left %s in the store folder, or the check failed: %v", name, err)
		}
	}
}

func TestStoreHookToolReturnsNoError(t *testing.T) {
	home, _, _ := hookStore(t)
	for _, c := range []struct {
		name, in string
	}{
		{"a broken input", `{"tool_name": `},
		{"a store folder that is no absolute path", toolJSON("PostToolUse", home, "Read", map[string]string{"file_path": "x"}, nil)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "a store folder that is no absolute path" {
				t.Setenv("MEMCORE_HOME", "relative/store")
			}
			if out, err := run(t, home, c.in, "hook", "tool"); err != nil || out != "" {
				t.Errorf("hook tool returns %v and prints %q, want nothing", err, out)
			}
		})
	}
}

func TestStoreHookRunsNoGit(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	file := acceptedSkill(t, home, dir)
	marker := markerGit(t)
	tmp := emptyTmp(t)
	envFile := filepath.Join(t.TempDir(), "env")
	t.Setenv("CLAUDE_ENV_FILE", envFile)
	for _, c := range []struct{ hook, in string }{
		{"session-start", startJSON(home)},
		{"prompt", hookJSON(map[string]string{"session_id": "s9", "cwd": home, "prompt": "#again"})},
		{"session-end", hookJSON(map[string]string{"session_id": "s9", "cwd": home})},
		{"tool", toolJSON("PostToolUse", home, "Read", map[string]string{"file_path": file}, nil)},
	} {
		if out, err := run(t, home, c.in, "hook", c.hook); err != nil {
			t.Errorf("hook %s: %v\n%s", c.hook, err, out)
		}
		if e := lastStoreEvent(t, dir); e.Hook != c.hook || e.Outcome != "ok" {
			t.Errorf("hook %s logs %+v", c.hook, e)
		}
	}
	wantNoGit(t, marker, tmp)
}

func TestStoreHookInAnInternalSessionDoesNothing(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	file := acceptedSkill(t, home, dir)
	before := readT(t, filepath.Join(dir, storeLogFile))
	starts := syncStarts(t, nil)
	t.Setenv(internalEnv, "1")
	envFile := filepath.Join(t.TempDir(), "env")
	t.Setenv("CLAUDE_ENV_FILE", envFile)
	for _, c := range []struct{ hook, in string }{
		{"session-start", startJSON(home)},
		{"prompt", hookJSON(map[string]string{"session_id": "s9", "cwd": home, "prompt": "#again"})},
		{"session-end", hookJSON(map[string]string{"session_id": "s9", "cwd": home})},
		{"tool", toolJSON("PostToolUse", home, "Read", map[string]string{"file_path": file}, nil)},
	} {
		if out, err := run(t, home, c.in, "hook", c.hook); err != nil || out != "" {
			t.Errorf("hook %s returns %v and prints %q, want nothing", c.hook, err, out)
		}
	}
	if got := readT(t, filepath.Join(dir, storeLogFile)); got != before {
		t.Errorf("a hook in a session of a reflect pass logged:\n%s", strings.TrimPrefix(got, before))
	}
	if len(*starts) != 0 {
		t.Errorf("a hook in a session of a reflect pass started %v", *starts)
	}
	if _, err := os.Stat(envFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a hook in a session of a reflect pass wrote the environment file, or the check failed: %v", err)
	}
}

func TestStoreHelpDoesNotListHook(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	for _, args := range [][]string{{"help"}, {"orient"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out)
		}
		if strings.Contains(out, "memcore hook") {
			t.Errorf("%s lists hook:\n%s", args[0], out)
		}
	}
}
