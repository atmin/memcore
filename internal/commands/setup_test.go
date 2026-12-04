package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/readers"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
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
	s := openStoreT(t, dir)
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
	dir := storeEnv(t)
	home, settings := claudeHome(t)
	exe := fakeMemcore(t)
	if out, err := runWith(t, yes(home), "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	got := readT(t, settings)
	for _, want := range []string{
		`"theme": "dark"`,
		"MEMCORE_HOME=" + shellQuote(dir) + " '" + exe + "' hook session-start",
		"' hook prompt", "' hook session-end", "' hook tool",
		"Edit(/" + filepath.ToSlash(dir) + "/**)",
		"Bash(memcore accept *)", "Bash(memcore purge *)", "Bash(memcore ui *)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("settings =\n%s\nwant %q", got, want)
		}
	}
	for _, unwanted := range []string{"memcore drop", "memcore recover", "MEMCORE_REPO", "MEMCORE_STORE"} {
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
	dir := storeEnv(t)
	home := newHome(t)
	if out, err := run(t, home, "", "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	h, ok := voiceHead(t, dir)
	if !ok {
		t.Fatal("init seeded no voice skill")
	}
	s := openStoreT(t, dir)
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
	dir := storeEnv(t)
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
	dir := storeEnv(t)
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
	storeEnv(t)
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
	dir := storeEnv(t)
	home := newHome(t)
	level, kind, name, _ := sqlstore.ParsePath(voicePath)
	s := openStoreT(t, dir)
	v, err := s.Write(sqlstore.Change{Level: level, Kind: kind, Name: name, Body: []byte("---\nname: voice\ndescription: Read before you write.\n---\n\n# Voice\n"), Reason: "init: seed the voice skill"})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if out, err := run(t, home, "", "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	s = openStoreT(t, dir)
	if shown, err := s.Shown(level, kind, name); err != nil || shown.ID != v.ID {
		t.Errorf("the accepted voice skill is %v, %v; want the seeded %s", shown.ID, err, v.ID)
	}
}

func TestStoreInitSeedsNothingWhileAnotherInitRuns(t *testing.T) {
	dir := storeEnv(t)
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
	storeEnv(t)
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
	dir := storeEnv(t)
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
	storeEnv(t)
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
			func(string) string { return "'" },
			func(string) string { return "Edit(~/.memcore/**)" }},
		{"the default folder by name", func(home string) string { return filepath.Join(home, ".memcore") },
			func(string) string { return "'" },
			func(string) string { return "Edit(~/.memcore/**)" }},
		{"a folder under home", func(home string) string { return filepath.Join(home, "stores", "work") },
			func(dir string) string { return "MEMCORE_HOME=" + shellQuote(dir) + " '" },
			func(string) string { return "Edit(~/stores/work/**)" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storeEnv(t)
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
	dir := storeEnv(t)
	home, settings := claudeHome(t)
	bin := t.TempDir()
	seen := filepath.Join(t.TempDir(), "seen")
	writeT(t, bin, "memcore", "#!/bin/sh\nprintf '%s|%s' \"$MEMCORE_HOME\" \"$*\" > "+shellQuote(seen)+"\n")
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
	if got, want := readT(t, seen), dir+"|hook session-start"; got != want {
		t.Errorf("the hook ran memcore with %q, want %q", got, want)
	}
}

// autoMemoryHome makes a home with a Claude Code folder and the auto-memory of two projects, ~/dev/shop and
// ~/dev/web. With leaky, ~/dev/web holds a file with a likely secret, which stays out.
func autoMemoryHome(t *testing.T, leaky bool) (home, settings, claude string) {
	t.Helper()
	home = newHome(t)
	claude = filepath.Join(home, ".claude")
	settings = filepath.Join(claude, "settings.json")
	writeT(t, claude, "settings.json", "{\n  \"theme\": \"dark\"\n}\n")
	shop := mkdirT(t, filepath.Join(home, "dev", "shop"))
	web := mkdirT(t, filepath.Join(home, "dev", "web"))
	autoMemory(t, claude, shop, "deploy_day.md", nested("deploy_day", "Read before you deploy the shop.", "project", "s1", "Fridays. See [[ci_rules]]."))
	autoMemory(t, claude, shop, "ci_rules.md", flat("ci-rules", "Read before you change CI.", "feedback", "Keep CI green."))
	autoMemory(t, claude, web, "deploy.md", flat("deploy-day", "Read before you deploy the web.", "project", "Mondays."))
	if leaky {
		autoMemory(t, claude, web, "leaky.md", flat("leaky", "Read when you test.", "user", "token ghp_"+strings.Repeat("a1B2", 9)))
	}
	return home, settings, claude
}

// initAnswers runs init in home: the person answers exclusions to the question about the files left out, and yes
// to the change of the settings. It returns the output and the questions.
func initAnswers(t *testing.T, home string, exclusions bool) (string, []string) {
	t.Helper()
	var asked []string
	confirm := func(q string) (bool, error) {
		asked = append(asked, q)
		if strings.Contains(q, "Leave them out") {
			return exclusions, nil
		}
		return true, nil
	}
	out, err := runWith(t, Env{Dir: home, Confirm: confirm}, "init")
	if err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	return out, asked
}

// autoMemoryOff reports whether the settings turn auto-memory off.
func autoMemoryOff(t *testing.T, settings string) bool {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(readT(t, settings)), &v); err != nil {
		t.Fatal(err)
	}
	return v["autoMemoryEnabled"] == false
}

// storedMemory returns the rendered head of the memory at the path p of the store in dir, and its sessions.
func storedMemory(t *testing.T, dir, p string) (string, []string) {
	t.Helper()
	level, kind, name, err := sqlstore.ParsePath(p)
	if err != nil {
		t.Fatal(err)
	}
	s := openStoreT(t, dir)
	defer s.Close()
	h, err := s.Head(level, kind, name)
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	b, err := s.Render(h)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := s.Sessions(h.Doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), sessions
}

func TestStoreInitImportsAutoMemory(t *testing.T) {
	dir := storeEnv(t)
	home, settings, _ := autoMemoryHome(t, false)
	fakeMemcore(t)
	out, asked := initAnswers(t, home, true)
	if len(asked) != 1 {
		t.Errorf("asked %q, want only the change of the settings", asked)
	}
	for _, want := range []string{"Imported 2 memories from ~/dev/shop.", "Imported 1 memory from ~/dev/web."} {
		if !strings.Contains(out, want) {
			t.Errorf("output =\n%s\nwant %q", out, want)
		}
	}
	body, sessions := storedMemory(t, dir, "dev/shop/memories/deploy-day.md")
	if !strings.Contains(body, "[[ci-rules]]") || !slices.Contains(sessions, "claude:s1") {
		t.Errorf("deploy-day =\n%s\nsessions %q; want the link [[ci-rules]] and the session claude:s1", body, sessions)
	}
	storedMemory(t, dir, "dev/shop/memories/ci-rules.md")
	storedMemory(t, dir, "dev/web/memories/deploy-day-web.md")
	if !autoMemoryOff(t, settings) {
		t.Errorf("settings =\n%s\nwant auto-memory off after a complete import", readT(t, settings))
	}
	rec, err := readImportRecordFile(filepath.Join(dir, autoMemoryRecord))
	if err != nil || len(rec.Files) != 3 || len(rec.Pending) != 0 {
		t.Errorf("record = %+v, %v; want 3 files and nothing pending", rec, err)
	}

	// A second init finds nothing new.
	n := versionCount(t, dir)
	_, asked = initAnswers(t, home, true)
	if len(asked) != 0 || versionCount(t, dir) != n {
		t.Errorf("the second init asked %q, and wrote %d versions; want nothing", asked, versionCount(t, dir)-n)
	}
}

func TestStoreInitImportsAProjectInOneWrite(t *testing.T) {
	storeEnv(t)
	home, _, _ := autoMemoryHome(t, false)
	fakeMemcore(t)
	writes := map[string]int{}
	t.Cleanup(func() { applyImport = applyStore })
	applyImport = func(s *sqlstore.Store, w *workTree, c storeChange) ([]sqlstore.Version, error) {
		writes[c.reason]++
		return applyStore(s, w, c)
	}
	initAnswers(t, home, true)
	want := map[string]int{"init: import the auto-memory of ~/dev/shop": 1, "init: import the auto-memory of ~/dev/web": 1}
	if !maps.Equal(writes, want) {
		t.Errorf("writes = %v, want %v", writes, want)
	}
}

func TestStoreInitImportsAChangedFileOnce(t *testing.T) {
	dir := storeEnv(t)
	home, _, claude := autoMemoryHome(t, false)
	fakeMemcore(t)
	initAnswers(t, home, false)
	n := versionCount(t, dir)
	autoMemory(t, claude, filepath.Join(home, "dev", "shop"), "ci_rules.md", flat("ci-rules", "Read before you change CI.", "feedback", "Keep CI fast and green."))
	out, _ := initAnswers(t, home, false)
	if got := versionCount(t, dir); got != n {
		t.Errorf("the second init wrote %d versions, want none", got-n)
	}
	if !strings.Contains(out, "ci_rules.md: it changed since its import") {
		t.Errorf("output =\n%s\nwant the changed file named", out)
	}
	if body, _ := storedMemory(t, dir, "dev/shop/memories/ci-rules.md"); strings.Contains(body, "fast") {
		t.Errorf("ci-rules =\n%s\nwant the first import", body)
	}
}

func TestStoreInitLeavesAutoMemoryOnWhileAFileIsOut(t *testing.T) {
	storeEnv(t)
	home, settings, _ := autoMemoryHome(t, true)
	fakeMemcore(t)
	out, asked := initAnswers(t, home, false)
	if len(asked) != 2 {
		t.Errorf("asked %q, want the exclusions, then the settings", asked)
	}
	if !strings.Contains(out, "leaky.md") || !strings.Contains(out, "These files of auto-memory are not in the store:") {
		t.Errorf("output =\n%s\nwant the file left out", out)
	}
	if strings.Contains(out, "ghp_") {
		t.Errorf("output =\n%s\nwant no secret", out)
	}
	if autoMemoryOff(t, settings) {
		t.Error("auto-memory is off while a file is out")
	}
	if !strings.Contains(readT(t, settings), "hook session-start") {
		t.Error("init added no hook")
	}
}

func TestStoreInitTurnsAutoMemoryOffAfterTheAccept(t *testing.T) {
	dir := storeEnv(t)
	home, settings, claude := autoMemoryHome(t, true)
	fakeMemcore(t)
	initAnswers(t, home, true)
	if !autoMemoryOff(t, settings) {
		t.Errorf("settings =\n%s\nwant auto-memory off after the accept", readT(t, settings))
	}
	rec, err := readImportRecordFile(filepath.Join(dir, autoMemoryRecord))
	if err != nil {
		t.Fatal(err)
	}
	leaky := filepath.Join(claude, "projects", projectFolder(filepath.Join(home, "dev", "web")), "memory", "leaky.md")
	if o := rec.Files[leaky]; !o.Accepted || o.Path != "" {
		t.Errorf("the record of leaky.md = %+v, want it accepted and not imported", o)
	}
}

func TestStoreInitSettlesAProjectWrittenBeforeACrash(t *testing.T) {
	dir := storeEnv(t)
	home, _, _ := autoMemoryHome(t, false)
	fakeMemcore(t)
	t.Cleanup(func() { applyImport = applyStore })
	crash := errors.New("a crash")

	// A crash after the write of ~/dev/shop leaves the project pending.
	applyImport = func(s *sqlstore.Store, w *workTree, c storeChange) ([]sqlstore.Version, error) {
		if strings.HasSuffix(c.reason, "~/dev/shop") {
			if _, err := applyStore(s, w, c); err != nil {
				return nil, err
			}
			return nil, crash
		}
		return nil, crash // ~/dev/web stops before its write
	}
	if _, err := runWith(t, yes(home), "init"); !errors.Is(err, crash) {
		t.Fatalf("init: %v, want the crash", err)
	}
	rec, err := readImportRecordFile(filepath.Join(dir, autoMemoryRecord))
	if err != nil || len(rec.Pending) != 1 {
		t.Fatalf("record = %+v, %v; want one project pending", rec, err)
	}
	applyImport = applyStore
	n := versionCount(t, dir)
	out, _ := initAnswers(t, home, true)
	if got := versionCount(t, dir) - n; got != 1 {
		t.Errorf("the second init wrote %d versions, want 1, the memory of ~/dev/web\n%s", got, out)
	}
	if strings.Contains(out, "~/dev/shop") {
		t.Errorf("output =\n%s\nwant no import of ~/dev/shop again", out)
	}
	storedMemory(t, dir, "dev/web/memories/deploy-day-web.md")
	rec, err = readImportRecordFile(filepath.Join(dir, autoMemoryRecord))
	if err != nil || len(rec.Files) != 3 || len(rec.Pending) != 0 {
		t.Errorf("record = %+v, %v; want 3 files and nothing pending", rec, err)
	}
}

func TestStoreInitReadsACopiedGitRecord(t *testing.T) {
	dir := storeEnv(t)
	home, settings, claude := autoMemoryHome(t, false)
	fakeMemcore(t)
	files := map[string]any{}
	for _, f := range []struct{ project, file, path string }{
		{"shop", "deploy_day.md", "dev/shop/memories/deploy-day.md"},
		{"shop", "ci_rules.md", "dev/shop/memories/ci-rules.md"},
		{"web", "deploy.md", "dev/web/memories/deploy-day-web.md"},
	} {
		p := filepath.Join(claude, "projects", projectFolder(filepath.Join(home, "dev", f.project)), "memory", f.file)
		sum := sha256.Sum256([]byte(readT(t, p)))
		files[p] = map[string]any{"hash": hex.EncodeToString(sum[:]), "path": f.path}
	}
	b, err := json.MarshalIndent(map[string]any{"files": files}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeT(t, dir, autoMemoryRecord, string(b))
	out, _ := initAnswers(t, home, false)
	if strings.Contains(out, "Imported") || versionCount(t, dir) != 1 {
		t.Errorf("output =\n%s\nwant no import, and only the voice skill", out)
	}
	if !autoMemoryOff(t, settings) {
		t.Error("auto-memory stays on after a complete import of the git store")
	}
}

func TestStoreInitRetriesAProjectThatStoppedBeforeItsWrite(t *testing.T) {
	dir := storeEnv(t)
	home, _, _ := autoMemoryHome(t, false)
	fakeMemcore(t)
	t.Cleanup(func() { applyImport = applyStore })
	crash := errors.New("a crash")
	applyImport = func(*sqlstore.Store, *workTree, storeChange) ([]sqlstore.Version, error) { return nil, crash }
	if _, err := runWith(t, yes(home), "init"); !errors.Is(err, crash) {
		t.Fatalf("init: %v, want the crash", err)
	}
	applyImport = applyStore
	out, _ := initAnswers(t, home, true)
	if !strings.Contains(out, "Imported 2 memories from ~/dev/shop.") {
		t.Errorf("output =\n%s\nwant the import of ~/dev/shop", out)
	}
	storedMemory(t, dir, "dev/shop/memories/deploy-day.md")
	storedMemory(t, dir, "dev/shop/memories/ci-rules.md")
}

func TestStoreInitImportsNoAutoMemoryIntoAStoreInConflict(t *testing.T) {
	dir := storeEnv(t)
	home, _, _ := autoMemoryHome(t, false)
	fakeMemcore(t)
	s := openStoreT(t, dir)
	pathConflictT(t, s)
	s.Close()
	n := versionCount(t, dir)
	_, err := runWith(t, yes(home), "init")
	if err == nil || !strings.Contains(err.Error(), "the store has 1 conflicts, so init writes nothing") {
		t.Errorf("init: %v, want the refusal of a store in conflict", err)
	}
	if got := versionCount(t, dir); got != n {
		t.Errorf("init wrote %d versions, want none", got-n)
	}
}

func TestStoreInitLeavesOutAFileWhoseBodyIsPurged(t *testing.T) {
	dir := storeEnv(t)
	home, settings, claude := autoMemoryHome(t, false)
	fakeMemcore(t)
	src := filepath.Join(claude, "projects", projectFolder(filepath.Join(home, "dev", "shop")), "memory", "ci_rules.md")
	m, err := readers.AutoMemory(strings.NewReader(readT(t, src)))
	if err != nil {
		t.Fatal(err)
	}
	body := store.Memory{Name: m.Name, Description: m.Description, Type: m.Type, Body: m.Body}.Bytes()
	s := openStoreT(t, dir)
	v, err := s.Write(sqlstore.Change{Level: "dev/shop", Kind: "memory", Name: "ci-rules", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write(sqlstore.Change{Parents: []string{v.ID}, Level: "dev/shop", Kind: "memory", Name: "ci-rules", Forgotten: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Purge(v.Body, 1); err != nil {
		t.Fatal(err)
	}
	s.Close()
	out, _ := initAnswers(t, home, false)
	if !strings.Contains(out, "Left out ci_rules.md: its body is purged in the store.") {
		t.Errorf("output =\n%s\nwant ci_rules.md left out", out)
	}
	got, _ := storedMemory(t, dir, "dev/shop/memories/deploy-day.md")
	if strings.Contains(got, "[[") || !strings.Contains(got, "See ci_rules.") {
		t.Errorf("deploy-day =\n%s\nwant the link to the purged file without its brackets", got)
	}
	if autoMemoryOff(t, settings) {
		t.Error("auto-memory is off while a file is out")
	}
}

// fakeMemcore puts an executable named memcore first on PATH, and returns its path.
func fakeMemcore(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	writeT(t, bin, "memcore", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "memcore"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(bin, "memcore")
}

// claudeHome makes a home with a Claude Code folder: settings, and one project with one memory.
func claudeHome(t *testing.T) (home, settings string) {
	t.Helper()
	home = newHome(t)
	settings = filepath.Join(home, ".claude", "settings.json")
	writeT(t, filepath.Dir(settings), "settings.json", "{\n  \"theme\": \"dark\"\n}\n")
	shop := mkdirT(t, filepath.Join(home, "dev", "shop"))
	autoMemory(t, filepath.Join(home, ".claude"), shop, "fact.md", flat("shop-fact", "Read when you test the shop.", "user", "A fact."))
	return home, settings
}

func answer(yes bool, asked *string) func(string) (bool, error) {
	return func(prompt string) (bool, error) {
		*asked = prompt
		return yes, nil
	}
}

// projectFolder names a directory the way Claude Code names its project folder.
func projectFolder(dir string) string {
	var b strings.Builder
	for _, r := range dir {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// autoMemory writes one file of auto-memory for the project of dir, under the Claude Code folder.
func autoMemory(t *testing.T, claude, dir, file, content string) string {
	t.Helper()
	p := filepath.Join(claude, "projects", projectFolder(dir), "memory", file)
	writeT(t, filepath.Dir(p), filepath.Base(p), content)
	return p
}

// flat and nested write a file of auto-memory in the flat form and in the metadata: form.
func flat(name, description, typ, body string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\ntype: " + typ + "\n---\n\n" + body + "\n"
}

func nested(name, description, typ, session, body string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\nmetadata:\n  node_type: memory\n  type: " + typ +
		"\n  originSessionId: " + session + "\n---\n\n" + body + "\n"
}
