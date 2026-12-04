package commands

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// storeSwitch is the variable that turns on the commands of the SQLite store, when it is sqlite.
const storeSwitch = "MEMCORE_STORE"

// sqlCommand returns the command of the SQLite store with name, when the switch is on. Run calls it before
// it locates the memory repo. So such a command runs no git, writes no line of the use log of the memory repo and
// writes no ref. Its event goes to the use log of the store, and its only background work is the sync that
// autoSync starts.
func sqlCommand(name string) (func(Env, []string) error, bool) {
	if os.Getenv(storeSwitch) != "sqlite" {
		return nil, false
	}
	if name == "help" {
		return runSQLHelp, true
	}
	if name == "sync" {
		return runSQLSync, true // no list names it: each command of the store starts it
	}
	if name == "hook" {
		return runSQLHook, true // no list names it: only a hook of an agent runs it
	}
	if name == "serve" {
		return runSQLServe, true // no list names it: a command or memcore ui starts the resident memcore
	}
	for _, c := range storeCommands() {
		if c.Name == name {
			return c.Run, true
		}
	}
	return nil, false
}

// storeDir returns the folder of the SQLite store: $MEMCORE_HOME when it is set, and ~/.memcore otherwise.
func storeDir() (string, error) {
	if d := os.Getenv("MEMCORE_HOME"); d != "" {
		if !filepath.IsAbs(d) {
			return "", fmt.Errorf("MEMCORE_HOME is %q, not an absolute path", d)
		}
		return filepath.Clean(d), nil
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".memcore"), nil
}

// treeArg returns the folder that the one argument of import or export names, from the working directory.
func treeArg(env Env, name string, args []string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", usageErr(fmt.Sprintf("usage: memcore %s <dir>, with %s=sqlite", name, storeSwitch))
	}
	dir := args[0]
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.Dir, dir)
	}
	return filepath.Clean(dir), nil
}

// leftover is a pattern of ignoreText: a file or a folder that an operating system or an editor leaves.
type leftover struct {
	glob string // a pattern of path.Match for the name of the file or the folder
	dir  bool   // the pattern names only a folder
}

// leftovers are the patterns of ignoreText, the list that init writes into the .gitignore of a memory repo.
var leftovers = parseLeftovers(ignoreText)

// parseLeftovers reads the patterns of a .gitignore whose every pattern names a file or a folder at any depth.
func parseLeftovers(text string) []leftover {
	var out []leftover
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		glob, dir := strings.CutSuffix(line, "/")
		out = append(out, leftover{glob: glob, dir: dir})
	}
	return out
}

// isLeftover reports whether a file or a folder with name is a leftover of an operating system or an editor.
func isLeftover(name string, dir bool) bool {
	for _, l := range leftovers {
		if l.dir && !dir {
			continue
		}
		if ok, _ := path.Match(l.glob, name); ok {
			return true
		}
	}
	return false
}

// importReport counts what an import did, and holds each path that it skipped with the reason, and the versions
// of a kind that waits that it accepts.
type importReport struct {
	first, next, unchanged, leftovers, indexes, kept int
	skipped                                          [][2]string // the path and the reason
	accept                                           []string    // the versions of a kind that waits that the files hold
}

// skip records a path that the import does not import, with the reason.
func (r *importReport) skip(rel, reason string) {
	r.skipped = append(r.skipped, [2]string{rel, reason})
}

// filesFolder is the folder in the folder of the store that holds each accepted skill and script as a file.
const filesFolder = "files"

// checkNotFiles refuses a tree that is the folder files of the store dir or lies inside it, also through a
// symbolic link: memcore writes that folder from the store, so a file there is never the source. what names the
// command for the message.
func checkNotFiles(dir, tree, what string) error {
	files, err := resolvePath(filepath.Join(dir, filesFolder))
	if err != nil {
		return err
	}
	t, err := resolvePath(tree)
	if err != nil {
		return err
	}
	inside, err := within(files, t)
	if err != nil {
		return err
	}
	if !inside {
		// A file system that ignores case finds the folder under another spelling too.
		if inside, err = underFolder(files, t); err != nil {
			return err
		}
	}
	if inside {
		return inputErrf("%s lies in the folder %s, which memcore writes from the store: %s takes another folder", tree, filepath.Join(dir, filesFolder), what)
	}
	return nil
}

// underFolder reports whether the folder dir, or one of its existing ancestors, is the same folder as root on the
// file system, by os.SameFile. A folder root that does not exist holds nothing.
func underFolder(root, dir string) (bool, error) {
	want, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the folder %s: %w", root, err)
	}
	for p := dir; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, want) {
			return true, nil
		}
		if filepath.Dir(p) == p {
			return false, nil
		}
	}
}

// runSQLImport reads a tree into the SQLite store, accepts each skill, script and conventions file that it reads,
// brings the folder files and the links up to date, and prints the report. Only the person runs it, since it
// accepts. With --transcripts, it reads a folder of transcripts into the archive instead, and writes no document.
func runSQLImport(env Env, args []string) error {
	if err := guards.Agent(); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "--transcripts" {
		return runImportTranscripts(env, args[1:])
	}
	root, err := treeArg(env, "import", args)
	if err != nil {
		return err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return fmt.Errorf("find the folder: %w", err)
	}
	if info, err := os.Stat(root); err != nil {
		return fmt.Errorf("read the folder: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("%s is no folder", root)
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	if inside, err := within(root, dir); err != nil {
		return err
	} else if inside {
		return fmt.Errorf("the store folder %s lies inside %s, so the import would write into the tree that it reads: set MEMCORE_HOME to a folder outside it", dir, root)
	}
	if err := checkNotFiles(dir, root, "import"); err != nil {
		return err
	}
	s, err := sqlstore.Open(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	r, err := importTree(s, root)
	if err != nil {
		return err
	}
	if err := syncFiles(s, dir); err != nil {
		return fmt.Errorf("the import is stored, but: %w", err)
	}
	var out strings.Builder
	for _, sk := range r.skipped {
		fmt.Fprintf(&out, "skipped %s: %s\n", sk[0], sk[1])
	}
	fmt.Fprintf(&out, "first versions: %d\nnew versions: %d\nunchanged files: %d\nskipped files: %d\n", r.first, r.next, r.unchanged, len(r.skipped))
	fmt.Fprintf(&out, "leftovers: %d\nlevel indexes: %d\nkept documents: %d\n", r.leftovers, r.indexes, r.kept)
	_, err = fmt.Fprint(env.Out, out.String())
	return err
}

// within reports whether the path p lies at or below the folder root, which has no symbolic link. It resolves
// the symbolic links of the part of p that exists.
func within(root, p string) (bool, error) {
	rest := ""
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			p = filepath.Join(resolved, rest)
			break
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(p) == p {
			return false, fmt.Errorf("find the store folder: %w", err)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = filepath.Dir(p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false, fmt.Errorf("compare the store folder with the tree: %w", err)
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))), nil
}

// docPath is the path of a document in the store: its level, its kind and its name.
type docPath struct{ level, kind, name string }

// importTree walks root with the standard library, and imports each document. It skips the folder .git, each
// level index and each leftover, and reports every other file that it does not import. At the end it accepts each
// version of a kind that waits that a file holds: the person runs import on a tree that the person reviewed.
func importTree(s *sqlstore.Store, root string) (importReport, error) {
	var r importReport
	held := map[docPath]bool{} // the paths of the documents of the tree
	conflicts, err := conflictPaths(s)
	if err != nil {
		return r, err
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.Name() == ".git":
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			r.skip(rel, "a symbolic link")
			return nil
		case isLeftover(d.Name(), d.IsDir()):
			r.leftovers++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			r.skip(rel, "not a regular file")
			return nil
		}
		level, kind, name, err := sqlstore.ParsePath(rel)
		if errors.Is(err, sqlstore.ErrLevelIndex) {
			r.indexes++
			return nil
		}
		if err != nil {
			r.skip(rel, err.Error())
			return nil
		}
		dp := docPath{level, kind, name}
		held[dp] = true
		if reason, ok := conflicts[dp]; ok {
			r.skip(rel, reason)
			return nil
		}
		return importFile(s, &r, p, rel, dp, d)
	})
	if err != nil {
		return r, fmt.Errorf("read %s: %w", root, err)
	}
	if len(r.accept) > 0 {
		if err := s.Accept(r.accept); err != nil {
			return r, err
		}
	}
	heads, err := s.Heads()
	if err != nil {
		return r, err
	}
	var kept []string
	for _, h := range heads {
		if !h.Forgotten && !held[docPath{h.Level, h.Kind, h.Name}] && !slices.Contains(kept, h.Doc) {
			kept = append(kept, h.Doc)
		}
	}
	r.kept = len(kept)
	return r, nil
}

// conflictPaths returns each path of a head of a conflict of the store, with the conflict. A forgotten head
// counts too, so the import never ends a conflict of forgotten heads by its write.
func conflictPaths(s *sqlstore.Store) (map[docPath]string, error) {
	cs, err := s.Conflicts()
	if err != nil {
		return nil, err
	}
	out := map[docPath]string{}
	for _, c := range cs {
		for _, h := range c.Heads {
			out[docPath{h.Level, h.Kind, h.Name}] = (&sqlstore.ConflictError{Conflict: c}).Error()
		}
	}
	return out, nil
}

// importFile imports the file at p, the document at dp. With no head at its path, it writes a first version.
// With a head that holds the same stored body and the same executable flag, it writes no version. With another
// head, it writes a version with that head as its parent. It skips a path in conflict. It adds the sessions
// of the file to the document in each case. For a kind that waits, it adds the version that the file holds to the
// versions that the import accepts.
func importFile(s *sqlstore.Store, r *importReport, p, rel string, dp docPath, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	body, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	exec := info.Mode()&0o111 != 0
	sessions, err := fileSessions(dp.kind, body)
	if err != nil {
		r.skip(rel, err.Error())
		return nil
	}
	change := sqlstore.Change{Level: dp.level, Kind: dp.kind, Name: dp.name, Exec: exec, Body: body, Reason: "import"}
	head, err := s.Head(dp.level, dp.kind, dp.name)
	var conflict *sqlstore.ConflictError
	switch {
	case errors.As(err, &conflict):
		r.skip(rel, conflict.Error())
		return nil
	case errors.Is(err, sqlstore.ErrNotFound):
	case err != nil:
		return err
	case head.Body == sqlstore.StoredHash(dp.kind, body) && head.Exec == exec:
		r.unchanged++
		if sqlstore.Waits(dp.kind) {
			r.accept = append(r.accept, head.ID)
		}
		return s.AddSessions(head.Doc, sessions)
	default:
		change.Parents = []string{head.ID}
	}
	v, err := s.Write(change)
	if errors.Is(err, sqlstore.ErrRefused) || errors.Is(err, sqlstore.ErrPurged) {
		r.skip(rel, err.Error())
		return nil
	}
	if err != nil {
		return err
	}
	if len(v.Parents) == 0 {
		r.first++
	} else {
		r.next++
	}
	if sqlstore.Waits(dp.kind) {
		r.accept = append(r.accept, v.ID)
	}
	return s.AddSessions(v.Doc, sessions)
}

// fileSessions returns the session list of a memory, a plan or a note: the key sessions of its frontmatter.
// A file whose frontmatter does not parse has no session list that the import can read. Such a file is refused
// when the store would remove a key from its frontmatter, so no session is lost.
func fileSessions(kind string, body []byte) ([]string, error) {
	if !slices.Contains([]string{"memory", "plan", "note"}, kind) || !store.HasFrontmatter(string(body)) {
		return nil, nil
	}
	fm, _, err := store.ParseFrontmatter(bytes.NewReader(body))
	if err != nil {
		if sqlstore.StoredHash(kind, body) == sqlstore.BodyHash(body) {
			return nil, nil // the store keeps the body byte for byte
		}
		return nil, fmt.Errorf("the frontmatter does not parse, so its sessions could be lost: %w", err)
	}
	if v, ok := fm.Values["sessions"]; ok {
		if v == "" {
			return nil, nil
		}
		return []string{v}, nil
	}
	return slices.DeleteFunc(fm.Lists["sessions"], func(s string) bool { return s == "" }), nil
}
