package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/atmin/memcore"
	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/readers"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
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
// gets the voice skill. Then it imports the auto-memory of Claude Code, adds the hooks and the deny rules to its
// settings, and records them in init.json in the folder of the store. A complete import turns auto-memory off. A
// dry run asks nothing, and prints the change of the settings.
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

// setupStoreClaude imports the auto-memory of Claude Code into the store dir, and then adds the hooks and the deny
// rules of the store to the settings of Claude Code. A complete import also turns auto-memory off. A home without
// the folder of Claude Code skips it all.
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
	s, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	complete, err := importStoreAutoMemory(env, s, dir, claude)
	s.Close()
	if err != nil {
		return err
	}
	record := filepath.Join(dir, autoMemoryRecord)
	if !complete && !dryRun {
		if complete, err = acceptExclusionsIn(env, record, "the store"); err != nil {
			return err
		}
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
	add := claudeChanges(tree, storeHookPrefix(dir, h), denyRules(dir, h, "accept", "purge", "ui"), exe, complete)
	if !dryRun {
		if ask := env.Confirm; add.AutoMemory != nil && ask != nil {
			// Auto-memory may write while the person answers, and a new file would stay out of the store.
			env.Confirm = func(q string) (bool, error) {
				ok, err := ask(q)
				if !ok || err != nil {
					return ok, err
				}
				rec, err := readImportRecordFile(record)
				if err != nil {
					return false, err
				}
				blockers, err := importBlockers(rec, claude)
				if err != nil {
					return false, err
				}
				if len(blockers) > 0 {
					return false, errors.New("a file of auto-memory changed while you answered, so init changed nothing there: run init again")
				}
				return true, nil
			}
		}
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

// importRecord is the record of the import of auto-memory: automemory.json in the folder of the store, or
// .git/memcore/import.json of a memory repo, in the same format.
type importRecord struct {
	Files   map[string]importedFile   `json:"files"`             // each source file, by its absolute path
	Pending map[string]pendingProject `json:"pending,omitempty"` // each project folder whose commit may have run
}

// importedFile is the outcome of one source file at its last import.
type importedFile struct {
	Hash     string   `json:"hash"`               // the SHA-256 of the source file then
	Path     string   `json:"path,omitempty"`     // the memory in the repo, when the file imported
	Reason   string   `json:"reason,omitempty"`   // why the file stayed out, redacted
	Accepted bool     `json:"accepted,omitempty"` // the person accepted the file as it is
	Names    []string `json:"names,omitempty"`    // the names by which a link of its project may name it
	Body     string   `json:"body,omitempty"`     // the stored hash of the planned memory, for a project of the store that waits
}

// pendingProject is a project whose import may have run: the token in the message of a commit of a memory repo,
// and the outcome of each file.
type pendingProject struct {
	Token string                  `json:"token,omitempty"`
	Files map[string]importedFile `json:"files"`
}

// candidate is one source file that the import tries.
type candidate struct {
	file, stem, hash string
	content          []byte
	memory           store.Memory
	keys             []string // the names by which a link of the project may name it
	name             string   // its final name
}

var wikiLinkRE = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)

// blocker is a source file that keeps auto-memory on, with the reason.
type blocker struct {
	file, reason string
	changed      bool   // the file imported, then changed
	hash         string // the file as importBlockers read it
}

// importBlockers returns the source files that are neither imported as they are now nor accepted by the person.
func importBlockers(rec importRecord, claude string) ([]blocker, error) {
	var blockers []blocker
	files, err := filepath.Glob(filepath.Join(claude, "projects", "*", "memory", "*.md"))
	if err != nil {
		return nil, fmt.Errorf("list the auto-memory: %w", err)
	}
	for _, f := range files {
		if filepath.Base(f) == "MEMORY.md" {
			continue
		}
		content, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read the auto-memory %s: %w", f, err)
		}
		sum := sha256.Sum256(content)
		hash := hex.EncodeToString(sum[:])
		o, seen := rec.Files[f]
		switch {
		case seen && o.Hash == hash && (o.Path != "" || o.Accepted):
		case seen && o.Path != "":
			blockers = append(blockers, blocker{f, "it changed since its import", true, hash})
		case seen && o.Hash == hash && o.Reason != "":
			blockers = append(blockers, blocker{f, o.Reason, false, hash})
		default:
			blockers = append(blockers, blocker{f, "it is not imported yet", false, hash})
		}
	}
	return blockers, nil
}

// memoryPath is the path of a memory at a level.
func memoryPath(level, name string) string {
	return path.Join(store.Folder(level), "memories", name+".md")
}

// normalizeName writes a name in lower case with hyphens: each run of other characters becomes one hyphen.
func normalizeName(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if gap && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			gap = false
		} else {
			gap = true
		}
	}
	return b.String()
}

// freeName returns the first free name of these, in order:
//   - name
//   - name with the segment of its level, when the level has a segment
//   - the name before, with -2, -3 and so on
func freeName(name, segment string, taken map[string]bool) string {
	if !taken[name] {
		return name
	}
	base := name
	if segment != "" {
		base = name + "-" + segment
		if !taken[base] {
			return base
		}
	}
	for n := 2; ; n++ {
		if c := base + "-" + strconv.Itoa(n); !taken[c] {
			return c
		}
	}
}

// memoryNames returns the names of the memories in the tree. An ignored file is no memory.
func memoryNames(t store.Tree) (map[string]bool, error) {
	repo := t.Root()
	names := map[string]bool{}
	err := t.WalkDir("", func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if rel, err := filepath.Rel(repo, f); err == nil && !d.IsDir() && store.IsMemory(filepath.ToSlash(rel)) {
			names[strings.TrimSuffix(d.Name(), ".md")] = true
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list the memories: %w", err)
	}
	return names, nil
}

// occupied reports whether a file or a folder exists at the path p of the tree repo.
func occupied(repo, p string) bool {
	_, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(p)))
	return err == nil
}

// autoMemoryRecord is the record of the import of auto-memory, in the folder of the store.
const autoMemoryRecord = "automemory.json"

// applyImport writes the memories of one project. A test replaces it to stop an import after its write.
var applyImport = applyStore

// importStoreAutoMemory imports the auto-memory of Claude Code into the store s in the folder dir, one write for
// each project, by the rules of docs/install.md. It returns whether the import is complete: each source file is
// imported as it is now, or the person accepted it. The caller holds the lock init.lock.
func importStoreAutoMemory(env Env, s *sqlstore.Store, dir, claude string) (bool, error) {
	h, err := home()
	if err != nil {
		return false, err
	}
	recPath := filepath.Join(dir, autoMemoryRecord)
	rec, err := readImportRecordFile(recPath)
	if err != nil {
		return false, err
	}
	if len(rec.Pending) > 0 {
		if err := settleStorePending(s, &rec); err != nil {
			return false, err
		}
		if err := writeImportRecordFile(recPath, rec); err != nil {
			return false, err
		}
	}
	projects := filepath.Join(claude, "projects")
	folders, err := os.ReadDir(projects)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("read the projects of Claude Code: %w", err)
	}
	for _, f := range folders {
		if f.IsDir() {
			if err := importStoreProject(env, s, recPath, h, &rec, projects, f.Name()); err != nil {
				return false, err
			}
		}
	}
	blockers, err := importBlockers(rec, claude)
	if err != nil {
		return false, err
	}
	for _, b := range blockers {
		if b.changed {
			fmt.Fprintf(env.Out, "%s: %s.\n", tilde(b.file), b.reason)
		}
	}
	return len(blockers) == 0, nil
}

// importStoreProject imports the auto-memory of one project folder in one write. Before the write, the record marks
// the project pending, with the planned path and body of each file, so a stop after the write imports nothing twice.
func importStoreProject(env Env, s *sqlstore.Store, recPath, h string, rec *importRecord, projects, folder string) error {
	dir := filepath.Join(projects, folder, "memory")
	todo, err := importTodo(dir, *rec)
	if err != nil || len(todo) == 0 {
		return err
	}
	p := newProjectImport(env, folder)
	finish := func() error {
		p.record(rec)
		return writeImportRecordFile(recPath, *rec)
	}
	projectDir, level, reason := storeProjectLevel(folder, h)
	if reason != "" {
		for _, c := range todo {
			p.leave(c, reason)
		}
		return finish()
	}
	// A path in conflict may hold a head that the work tree leaves out, so a write could replace it unseen.
	if err := refuseConflicts(s, "init", nil); err != nil {
		return err
	}
	w, err := openWorkTree(s, "")
	if err != nil {
		return err
	}
	defer w.close()
	// The store refuses a purged body, so such a file stays out, and the links to it lose their brackets.
	p.refuse = func(body []byte) string {
		if _, err := s.Body(sqlstore.StoredHash("memory", body)); errors.Is(err, sqlstore.ErrPurged) {
			return "its body is purged in the store"
		}
		return ""
	}
	set, files, err := p.plan(w.dir, dir, level, *rec, todo)
	if err != nil {
		return err
	}
	if len(set) == 0 {
		return finish()
	}
	planned := p.planned(set, files, level)
	c := storeChange{reason: "init: import the auto-memory of " + tilde(projectDir), sessions: map[string][]string{}}
	for _, cand := range set {
		path := memoryPath(level, cand.name)
		o := planned[cand.file]
		o.Body = sqlstore.StoredHash("memory", files[path])
		planned[cand.file] = o
		c.writes = append(c.writes, file{path: path, content: files[path], mode: 0o644})
		c.sessions[path] = cand.memory.Sessions
	}
	if rec.Pending == nil {
		rec.Pending = map[string]pendingProject{}
	}
	rec.Pending[folder] = pendingProject{Files: planned}
	if err := writeImportRecordFile(recPath, *rec); err != nil {
		return err
	}
	// A failed write leaves the project pending, and the next run settles it.
	made, err := applyImport(s, w, c)
	if err != nil && !errors.Is(err, errNoChange) {
		return err
	}
	env.event().Made = append(env.event().Made, versionIDs(made)...)
	delete(rec.Pending, folder)
	p.outcome = planned
	for _, n := range p.notes {
		if !strings.HasPrefix(n, "Left out") {
			fmt.Fprintf(env.Out, "%s: %s\n", folder, guards.Redact(n)) // a note may quote a name or a link
		}
	}
	fmt.Fprintf(env.Out, "Imported %s from %s.\n", count(len(set), "memory"), tilde(projectDir))
	return finish()
}

// settleStorePending settles each pending project of the record: a file whose planned path holds a head with its
// planned body counts as imported, and the rest go back to the list of the next import.
func settleStorePending(s *sqlstore.Store, rec *importRecord) error {
	var conflict *sqlstore.ConflictError
	for folder, p := range rec.Pending {
		for f, o := range p.Files {
			if o.Path == "" {
				continue
			}
			level, kind, name, err := sqlstore.ParsePath(o.Path)
			if err != nil {
				continue
			}
			h, err := s.Head(level, kind, name)
			switch {
			case errors.Is(err, sqlstore.ErrNotFound), errors.As(err, &conflict):
				continue
			case err != nil:
				return err
			}
			if !h.Forgotten && h.Body == o.Body {
				rec.Files[f] = o
			}
		}
		delete(rec.Pending, folder)
	}
	return nil
}

// storeProjectLevel finds the directory of a project folder and its level, or the reason that the folder stays
// out. It runs no git.
func storeProjectLevel(folder, h string) (dir, level, reason string) {
	dirs, err := readers.ProjectDirs(folder, string(filepath.Separator))
	switch {
	case err != nil:
		return "", "", "its directory cannot be found: " + err.Error()
	case len(dirs) == 0:
		return "", "", "the folder " + folder + " names no directory"
	case len(dirs) > 1:
		for i := range dirs {
			dirs[i] = tilde(dirs[i])
		}
		return "", "", fmt.Sprintf("the folder %s names %d directories: %s", folder, len(dirs), strings.Join(dirs, ", "))
	}
	level, err = levelOf(dirs[0], h)
	if errors.Is(err, store.ErrOutsideHome) {
		return "", "", "the directory " + dirs[0] + " is outside home"
	}
	if err != nil {
		return "", "", "its level cannot be found: " + err.Error()
	}
	return dirs[0], level, ""
}

// projectImport is the import of one project folder: the outcome of each source file, and the notes.
type projectImport struct {
	env     Env
	folder  string
	outcome map[string]importedFile // each source file that the import tried, by its path
	notes   []string
	refuse  func(body []byte) string // the reason that the place of memory refuses a planned memory, or ""; may be nil
}

func newProjectImport(env Env, folder string) *projectImport {
	return &projectImport{env: env, folder: folder, outcome: map[string]importedFile{}}
}

// leave records that a source file stays out, with the reason.
func (p *projectImport) leave(c *candidate, reason string) {
	reason = guards.Redact(reason) // a message may quote the file
	p.outcome[c.file] = importedFile{Hash: c.hash, Reason: reason, Names: c.keys}
	p.notes = append(p.notes, fmt.Sprintf("Left out %s: %s.", filepath.Base(c.file), reason))
}

// record copies the outcome into the record, and prints each file that stays out.
func (p *projectImport) record(rec *importRecord) {
	for f, o := range p.outcome {
		rec.Files[f] = o
	}
	for _, n := range p.notes {
		if strings.HasPrefix(n, "Left out") {
			fmt.Fprintf(p.env.Out, "%s: %s\n", p.folder, n)
		}
	}
}

// planned returns the outcome of each file, with the planned path of each file of set.
func (p *projectImport) planned(set []*candidate, files map[string][]byte, level string) map[string]importedFile {
	planned := map[string]importedFile{}
	for f, o := range p.outcome {
		planned[f] = o
	}
	for _, c := range set {
		planned[c.file] = importedFile{Hash: c.hash, Path: memoryPath(level, c.name), Names: c.keys}
	}
	return planned
}

// importTodo returns the source files of the auto-memory folder dir that need an import.
func importTodo(dir string, rec importRecord) ([]*candidate, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the auto-memory of %s: %w", filepath.Base(filepath.Dir(dir)), err)
	}
	var todo []*candidate
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".md") || e.Name() == "MEMORY.md" {
			continue
		}
		file := filepath.Join(dir, e.Name())
		content, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read the auto-memory %s: %w", file, err)
		}
		sum := sha256.Sum256(content)
		hash := hex.EncodeToString(sum[:])
		prev, seen := rec.Files[file]
		// An imported file, or one that the person accepted, needs nothing. A file imported before and changed
		// since does not import twice: importBlockers names it.
		if seen && (prev.Path != "" || (prev.Accepted && prev.Hash == hash)) {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), ".md")
		todo = append(todo, &candidate{file: file, stem: stem, hash: hash, content: content, keys: []string{stem}})
	}
	return todo, nil
}

// plan reads each file of todo, a file of the auto-memory folder dir, and plans its memory at level of the tree
// root. It returns the files that import, and the bytes of each memory by its path. A file that stays out goes to
// the outcome.
func (p *projectImport) plan(root, dir, level string, rec importRecord, todo []*candidate) ([]*candidate, map[string][]byte, error) {
	t, err := store.OpenTree(root)
	if err != nil {
		return nil, nil, err
	}
	inRepo, err := memoryNames(t)
	if err != nil {
		return nil, nil, err
	}

	var set []*candidate
	for _, c := range todo {
		// The names come first, so a link to a file that stays out never reaches another memory of that name.
		// A file that fails to parse still gives the names read before the failure.
		m, err := readers.AutoMemory(bytes.NewReader(c.content))
		if m.Name != "" {
			c.keys = append(c.keys, m.Name, normalizeName(m.Name))
		}
		// The raw file and every decoded field come next, so no message below can quote a secret. An escape of
		// YAML, such as \u0009, can build a secret that the raw file does not show.
		decoded := strings.Join(append([]string{m.Name, m.Description, m.Type, m.Body}, m.Sessions...), "\n")
		if len(guards.Secrets(string(c.content))) > 0 || len(guards.Secrets(decoded)) > 0 {
			p.leave(c, "it holds a likely secret")
			continue
		}
		switch {
		case err != nil:
			p.leave(c, "it does not parse: "+err.Error())
			continue
		case !slices.Contains(store.Types, m.Type):
			p.leave(c, fmt.Sprintf("its type %q is not one of %s", m.Type, strings.Join(store.Types, ", ")))
			continue
		case strings.TrimSpace(m.Description) == "":
			p.leave(c, "it has no description")
			continue
		}
		name := normalizeName(m.Name)
		if name == "" {
			name = normalizeName(c.stem)
		}
		if name == "" {
			p.leave(c, "neither its name nor its file name holds a letter or a digit")
			continue
		}
		c.memory, c.name = m, name
		c.keys = []string{m.Name, c.stem, name}
		set = append(set, c)
	}

	// Each name is unique in the tree, so a name that the tree or this import holds takes a suffix.
	taken := map[string]bool{}
	for n := range inRepo {
		taken[n] = true
	}
	segment := normalizeName(path.Base(level))
	if level == "" {
		segment = ""
	}
	for _, c := range set {
		base := c.name
		c.name = freeName(base, segment, taken)
		// An ignored file is no memory, but the import writes no file over it.
		for occupied(root, memoryPath(level, c.name)) {
			taken[c.name] = true
			c.name = freeName(base, segment, taken)
		}
		taken[c.name] = true
		if c.name != c.memory.Name {
			p.notes = append(p.notes, fmt.Sprintf("Renamed %s to %s.", c.memory.Name, c.name))
		}
	}

	// The links follow the final names. A file with a fault leaves, and the links to it lose their brackets.
	// So the check repeats until no file leaves.
	var files map[string][]byte
	for {
		// A link names a file of its project by any of its names: the files imported before, and this set.
		// A link to a file left out loses its brackets, even when another project holds that name.
		final, excluded := map[string]string{}, map[string]bool{}
		for f, o := range rec.Files {
			if filepath.Dir(f) != dir {
				continue
			}
			names := append([]string{strings.TrimSuffix(filepath.Base(f), ".md")}, o.Names...)
			for _, n := range names {
				if o.Path != "" {
					final[n] = strings.TrimSuffix(path.Base(o.Path), ".md")
				} else {
					excluded[n] = true
				}
			}
		}
		for _, o := range p.outcome {
			for _, n := range o.Names {
				excluded[n] = true
			}
		}
		for _, c := range set {
			for _, k := range c.keys {
				final[k] = c.name
			}
		}
		files = map[string][]byte{}
		var unlinked []string
		for _, c := range set {
			body := wikiLinkRE.ReplaceAllStringFunc(c.memory.Body, func(link string) string {
				x := strings.TrimSpace(link[2 : len(link)-2])
				if f, ok := final[x]; ok {
					return "[[" + f + "]]"
				}
				if inRepo[x] && !excluded[x] {
					return link
				}
				unlinked = append(unlinked, fmt.Sprintf("Removed the brackets of [[%s]] in %s: no memory has that name.", x, c.name))
				return x
			})
			m := store.Memory{Name: c.name, Description: c.memory.Description, Type: c.memory.Type, Sessions: c.memory.Sessions, Body: body}
			files[memoryPath(level, c.name)] = m.Bytes()
		}
		reports, err := guards.VerifySet(root, files)
		if err != nil {
			return nil, nil, err
		}
		var kept []*candidate
		for _, c := range set {
			mp := memoryPath(level, c.name)
			if r := reports[mp]; len(r.Faults) > 0 {
				p.leave(c, r.Faults[0].Message)
				continue
			}
			// An escape of YAML, such as \u0020, can build a secret that the raw file did not show.
			if len(guards.Secrets(string(files[mp]))) > 0 {
				p.leave(c, "it holds a likely secret once its escapes are read")
				continue
			}
			if p.refuse != nil {
				if reason := p.refuse(files[mp]); reason != "" {
					p.leave(c, reason)
					continue
				}
			}
			kept = append(kept, c)
		}
		if len(kept) == len(set) {
			p.notes = append(p.notes, unlinked...)
			break
		}
		set = kept
	}
	return set, files, nil
}

// readImportRecordFile reads a record of the import of auto-memory, or returns an empty record when it does not
// exist.
func readImportRecordFile(p string) (importRecord, error) {
	rec := importRecord{Files: map[string]importedFile{}, Pending: map[string]pendingProject{}}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return rec, fmt.Errorf("read the record of the import: %w", err)
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		return rec, fmt.Errorf("read the record of the import: %w", err)
	}
	if rec.Files == nil {
		rec.Files = map[string]importedFile{}
	}
	if rec.Pending == nil {
		rec.Pending = map[string]pendingProject{}
	}
	return rec, nil
}

// writeImportRecordFile writes a record of the import of auto-memory through a temporary file.
func writeImportRecordFile(p string, rec importRecord) error {
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("write the record of the import: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("write the record of the import: %w", err)
	}
	if err := os.WriteFile(p+".tmp", append(b, '\n'), 0o644); err != nil {
		return fmt.Errorf("write the record of the import: %w", err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		return fmt.Errorf("write the record of the import: %w", err)
	}
	return nil
}

// acceptExclusionsIn lists the files that keep auto-memory on, from the record at record, and asks once at the
// terminal whether to leave them out. A yes marks each as accepted, as it is now. It returns whether the import is
// complete. where names the place of memory for the message. The caller holds the lock of the record.
func acceptExclusionsIn(env Env, record, where string) (bool, error) {
	claude, err := claudeDir()
	if err != nil {
		return false, err
	}
	rec, err := readImportRecordFile(record)
	if err != nil {
		return false, err
	}
	blockers, err := importBlockers(rec, claude)
	if err != nil {
		return false, err
	}
	if len(blockers) == 0 {
		return true, nil
	}
	fmt.Fprintf(env.Out, "These files of auto-memory are not in %s:\n", where)
	for _, b := range blockers {
		fmt.Fprintf(env.Out, "  %s: %s\n", tilde(b.file), b.reason)
	}
	if env.Confirm == nil {
		return false, errors.New("accept the files left out: no terminal to ask at")
	}
	ok, err := env.Confirm("Leave them out, and turn auto-memory off? [y/N] ")
	if err != nil || !ok {
		return false, err
	}
	// The person accepted each file as the list showed it. A file that changed or appeared since stays a blocker.
	for _, b := range blockers {
		o := rec.Files[b.file]
		o.Hash, o.Accepted = b.hash, true
		if o.Path == "" && o.Reason == "" {
			o.Reason = "accepted as it is"
		}
		rec.Files[b.file] = o
	}
	if err := writeImportRecordFile(record, rec); err != nil {
		return false, err
	}
	blockers, err = importBlockers(rec, claude)
	return len(blockers) == 0, err
}
