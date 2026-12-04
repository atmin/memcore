package commands

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
)

// yes is an Env in dir whose person answers yes to each question.
func yes(dir string) Env {
	return Env{Dir: dir, Confirm: answer(true, new(string))}
}

// hookCommand returns the command of the first hook of event in the settings file.
func hookCommand(t *testing.T, settings, event string) string {
	t.Helper()
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal([]byte(readT(t, settings)), &s); err != nil {
		t.Fatal(err)
	}
	groups := s.Hooks[event]
	if len(groups) == 0 || len(groups[0].Hooks) == 0 {
		t.Fatalf("the settings hold no hook of %s:\n%s", event, readT(t, settings))
	}
	return groups[0].Hooks[0].Command
}

// voiceHead returns the head of the voice skill of the store in dir, and whether it exists.
func voiceHead(t *testing.T, dir string) (sqlstore.Version, bool) {
	t.Helper()
	level, kind, name, err := sqlstore.ParsePath(voicePath)
	if err != nil {
		t.Fatal(err)
	}
	s := openSQL(t, dir)
	defer s.Close()
	h, err := s.Head(level, kind, name)
	if errors.Is(err, sqlstore.ErrNotFound) {
		return h, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return h, true
}

func TestStoreInitSetsUpClaudeCode(t *testing.T) {
	dir := sqlEnv(t)
	home, settings := claudeHome(t)
	exe := fakeMemcore(t)
	if out, err := runWith(t, yes(home), "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	got := readT(t, settings)
	for _, want := range []string{
		`"theme": "dark"`,
		"MEMCORE_STORE=sqlite MEMCORE_HOME=" + shellQuote(dir) + " '" + exe + "' hook session-start",
		"' hook prompt", "' hook session-end", "' hook tool",
		"Edit(/" + filepath.ToSlash(dir) + "/**)",
		"Bash(memcore accept *)", "Bash(memcore purge *)", "Bash(memcore ui *)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("settings =\n%s\nwant %q", got, want)
		}
	}
	for _, unwanted := range []string{"memcore drop", "memcore recover", "MEMCORE_REPO"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("settings =\n%s\nwant no %q", got, unwanted)
		}
	}
	rec, err := readInitRecord(dir)
	if err != nil || len(rec.Hooks) != 5 || len(rec.Deny) != 4 {
		t.Errorf("record = %+v, %v; want 5 hooks and 4 deny rules", rec, err)
	}

	// A second init adds nothing, and asks nothing.
	out, err := runWith(t, Env{Dir: home, Confirm: func(q string) (bool, error) { t.Errorf("the second init asked %q", q); return false, nil }}, "init")
	if err != nil {
		t.Fatalf("second init: %v\n%s", err, out)
	}
	if readT(t, settings) != got {
		t.Error("the second init changed the settings")
	}
}

func TestStoreInitSeedsTheVoiceSkillOnce(t *testing.T) {
	dir := sqlEnv(t)
	home := newHome(t)
	if out, err := run(t, home, "", "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	h, ok := voiceHead(t, dir)
	if !ok {
		t.Fatal("init seeded no voice skill")
	}
	s := openSQL(t, dir)
	level, kind, name, _ := sqlstore.ParsePath(voicePath)
	if shown, err := s.Shown(level, kind, name); err != nil || shown.ID != h.ID {
		t.Errorf("the accepted voice skill is %v, %v; want the seeded %s", shown.ID, err, h.ID)
	}
	s.Close()
	if _, err := os.Stat(filepath.Join(dir, filesFolder, "skills", "voice", "SKILL.md")); err != nil {
		t.Errorf("the folder files holds no voice skill: %v", err)
	}
	n := versionCount(t, dir)
	if out, err := run(t, home, "", "init"); err != nil {
		t.Fatalf("second init: %v\n%s", err, out)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("the second init wrote %d versions, want none", got-n)
	}

	// A store that holds a document gets no voice skill.
	other := filepath.Join(t.TempDir(), "other")
	writeDoc(t, other, "first", "first\n")
	t.Setenv("MEMCORE_HOME", other)
	if out, err := run(t, home, "", "init"); err != nil {
		t.Fatalf("init of a store with a document: %v\n%s", err, out)
	}
	if _, ok := voiceHead(t, other); ok {
		t.Error("init seeded the voice skill into a store that holds a document")
	}
}

func TestStoreInitWithABucketDeliversTheVoiceSkill(t *testing.T) {
	dir := sqlEnv(t)
	folder := newFolderPath(t)
	initT(t, dir, folder)
	if _, ok := voiceHead(t, dir); !ok {
		t.Fatal("init with a bucket seeded no voice skill")
	}
	second := filepath.Join(t.TempDir(), "second")
	joinT(t, second, rootKeyOf(t, dir).Text(), folder)
	if _, ok := voiceHead(t, second); !ok {
		t.Error("the voice skill did not reach the bucket")
	}
}

func TestStoreInitUndo(t *testing.T) {
	dir := sqlEnv(t)
	home, settings := claudeHome(t)
	fakeMemcore(t)
	before := readT(t, settings)

	out, err := runWith(t, yes(home), "init", "--undo")
	if err != nil || !strings.Contains(out, "holds no record of init, so init changed no settings to undo.") {
		t.Errorf("init --undo before init: %v\n%s", err, out)
	}
	if out, err := runWith(t, yes(home), "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	if out, err := runWith(t, yes(home), "init", "--undo"); err != nil {
		t.Fatalf("init --undo: %v\n%s", err, out)
	}
	if got := readT(t, settings); got != before {
		t.Errorf("settings =\n%s\nwant them as before init:\n%s", got, before)
	}
	if rec, err := readInitRecord(dir); err != nil || len(rec.Hooks)+len(rec.Deny) != 0 {
		t.Errorf("record = %+v, %v; want it empty", rec, err)
	}
	if _, err := runWith(t, yes(home), "init", "--undo", "/some/bucket"); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("init --undo with a bucket: %v, want the usage", err)
	}
}

func TestStoreInitDryRunChangesNothing(t *testing.T) {
	sqlEnv(t)
	home, settings := claudeHome(t)
	exe := fakeMemcore(t)
	before := readT(t, settings)
	t.Setenv("MEMCORE_HOME", "")
	if _, err := run(t, home, "", "init", "--dry-run"); err == nil || !strings.Contains(err.Error(), "MEMCORE_HOME") {
		t.Errorf("init --dry-run without MEMCORE_HOME: %v, want a refusal that names MEMCORE_HOME", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".memcore")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused dry run made the folder of the store: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "scratch")
	t.Setenv("MEMCORE_HOME", dir)
	out, err := runWith(t, Env{Dir: home, Confirm: func(string) (bool, error) { t.Error("--dry-run asked"); return false, nil }}, "init", "--dry-run")
	if err != nil {
		t.Fatalf("init --dry-run: %v\n%s", err, out)
	}
	if got := readT(t, settings); got != before {
		t.Errorf("settings =\n%s\nwant them byte for byte", got)
	}
	if !strings.Contains(out, "+") || !strings.Contains(out, "'"+exe+"' hook session-start") {
		t.Errorf("output =\n%s\nwant the diff of the settings", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "init.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the dry run wrote a record: %v", err)
	}

	// A dry run connects no bucket.
	folder := newFolderPath(t)
	if _, err := run(t, home, "", "init", "--dry-run", folder); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("init --dry-run with a bucket: %v, want the usage", err)
	}
	if _, err := os.Stat(folder); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the dry run touched the bucket: %v", err)
	}
}

func TestStoreInitAcceptsAVoiceSkillThatItSeededBefore(t *testing.T) {
	dir := sqlEnv(t)
	home := newHome(t)
	level, kind, name, _ := sqlstore.ParsePath(voicePath)
	s := openSQL(t, dir)
	v, err := s.Write(sqlstore.Change{Level: level, Kind: kind, Name: name, Body: []byte("---\nname: voice\ndescription: Read before you write.\n---\n\n# Voice\n"), Reason: "init: seed the voice skill"})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if out, err := run(t, home, "", "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	s = openSQL(t, dir)
	if shown, err := s.Shown(level, kind, name); err != nil || shown.ID != v.ID {
		t.Errorf("the accepted voice skill is %v, %v; want the seeded %s", shown.ID, err, v.ID)
	}
}

func TestStoreInitSeedsNothingWhileAnotherInitRuns(t *testing.T) {
	dir := sqlEnv(t)
	home := newHome(t)
	unlock, ok, err := lockStoreFile(dir, initLock)
	if err != nil || !ok {
		t.Fatalf("lock: %v, %v", ok, err)
	}
	defer unlock()
	if _, err := run(t, home, "", "init"); err == nil || !strings.Contains(err.Error(), "another init or join") {
		t.Errorf("init during another init: %v, want a refusal", err)
	}
	if _, ok := voiceHead(t, dir); ok {
		t.Error("init seeded the voice skill while another init ran")
	}
}

func TestStoreInitNamesTheImportOfAGitMemoryRepo(t *testing.T) {
	sqlEnv(t)
	home := newHome(t)
	out, err := run(t, home, "", "init")
	if err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	if strings.Contains(out, "memcore import") {
		t.Errorf("output =\n%s\nwant no import with no git memory repo", out)
	}
	mkdirT(t, filepath.Join(home, "memory", ".git"))
	out, err = run(t, home, "", "init")
	if err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	want := "  memcore import ~/memory\n  git -C ~/memory worktree add <dir> transcripts\n  memcore import --transcripts <dir>\n"
	if !strings.Contains(out, want) {
		t.Errorf("output =\n%s\nwant the three lines\n%s", out, want)
	}
}

func TestStoreInitRefusesAnAgent(t *testing.T) {
	dir := sqlEnv(t)
	home, settings := claudeHome(t)
	fakeMemcore(t)
	before := readT(t, settings)
	t.Setenv("CLAUDECODE", "1")
	for _, args := range [][]string{{"init"}, {"init", "--undo"}, {"join", "/some/bucket"}} {
		if _, err := runWith(t, yes(home), args...); err == nil || !strings.Contains(err.Error(), "CLAUDECODE") {
			t.Errorf("%v by an agent: %v, want a refusal", args, err)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused command made the folder of the store: %v", err)
	}
	if out, err := run(t, home, "", "init", "--dry-run"); err != nil {
		t.Errorf("init --dry-run by an agent: %v\n%s", err, out)
	}
	if readT(t, settings) != before {
		t.Error("an agent changed the settings")
	}
}

func TestJoinSetsUpClaudeCodeAndSeedsNoVoiceSkill(t *testing.T) {
	sqlEnv(t)
	newHome(t)
	first, folder, _ := initedStore(t)
	home, settings := claudeHome(t)
	exe := fakeMemcore(t)
	second := filepath.Join(t.TempDir(), "second")
	t.Setenv("MEMCORE_HOME", second)
	env := yes(home)
	env.In = strings.NewReader(rootKeyOf(t, first).Text())
	if out, err := runWith(t, env, "join", folder); err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	if _, ok := voiceHead(t, second); ok {
		t.Error("join seeded the voice skill")
	}
	got := readT(t, settings)
	for _, want := range []string{"MEMCORE_HOME=" + shellQuote(second) + " '" + exe + "' hook session-start", "Bash(memcore accept *)"} {
		if !strings.Contains(got, want) {
			t.Errorf("settings =\n%s\nwant %q", got, want)
		}
	}
	if rec, err := readInitRecord(second); err != nil || len(rec.Hooks) != 5 {
		t.Errorf("record = %+v, %v; want 5 hooks", rec, err)
	}
}

func TestTheHookOfAnotherStoreNamesItsFolder(t *testing.T) {
	tests := []struct {
		name   string
		folder func(home string) string // the value of MEMCORE_HOME, or empty to unset it
		prefix func(dir string) string
		edit   func(dir string) string
	}{
		{"the default folder", func(string) string { return "" },
			func(string) string { return "MEMCORE_STORE=sqlite '" },
			func(string) string { return "Edit(~/.memcore/**)" }},
		{"the default folder by name", func(home string) string { return filepath.Join(home, ".memcore") },
			func(string) string { return "MEMCORE_STORE=sqlite '" },
			func(string) string { return "Edit(~/.memcore/**)" }},
		{"a folder under home", func(home string) string { return filepath.Join(home, "stores", "work") },
			func(dir string) string { return "MEMCORE_STORE=sqlite MEMCORE_HOME=" + shellQuote(dir) + " '" },
			func(string) string { return "Edit(~/stores/work/**)" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sqlEnv(t)
			home, settings := claudeHome(t)
			fakeMemcore(t)
			dir := tt.folder(home)
			t.Setenv("MEMCORE_HOME", dir)
			if dir == "" {
				os.Unsetenv("MEMCORE_HOME")
				dir = filepath.Join(home, ".memcore")
			}
			if out, err := runWith(t, yes(home), "init"); err != nil {
				t.Fatalf("init: %v\n%s", err, out)
			}
			if got := hookCommand(t, settings, "SessionStart"); !strings.HasPrefix(got, tt.prefix(dir)) {
				t.Errorf("hook = %q, want the prefix %q", got, tt.prefix(dir))
			}
			if got := readT(t, settings); !strings.Contains(got, tt.edit(dir)) {
				t.Errorf("settings =\n%s\nwant %q", got, tt.edit(dir))
			}
		})
	}
}

func TestAHookReachesTheStoreWithNoInheritedVariable(t *testing.T) {
	dir := sqlEnv(t)
	home, settings := claudeHome(t)
	bin := t.TempDir()
	seen := filepath.Join(t.TempDir(), "seen")
	writeT(t, bin, "memcore", "#!/bin/sh\nprintf '%s|%s|%s' \"$MEMCORE_STORE\" \"$MEMCORE_HOME\" \"$*\" > "+shellQuote(seen)+"\n")
	if err := os.Chmod(filepath.Join(bin, "memcore"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := runWith(t, yes(home), "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	cmd := exec.Command("/bin/sh", "-c", hookCommand(t, settings, "SessionStart"))
	cmd.Env = []string{}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the hook: %v\n%s", err, out)
	}
	if got, want := readT(t, seen), "sqlite|"+dir+"|hook session-start"; got != want {
		t.Errorf("the hook ran memcore with %q, want %q", got, want)
	}
}
