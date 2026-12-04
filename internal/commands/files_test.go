package commands

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
)

// filesStore turns the SQLite store on in a new home, and returns the home, the folder of the store and the open
// store.
func filesStore(t *testing.T) (string, string, *sqlstore.Store) {
	t.Helper()
	home := newHome(t)
	dir := storeEnv(t)
	return home, dir, openStoreT(t, dir)
}

// storeFilePath returns the path of the file rel in the folder files of the store in dir.
func storeFilePath(dir, rel string) string {
	return filepath.Join(dir, filesFolder, filepath.FromSlash(rel))
}

// wantFile checks that the folder files of the store in dir holds rel with body and mode.
func wantFile(t *testing.T, dir, rel, body string, mode fs.FileMode) {
	t.Helper()
	p := storeFilePath(dir, rel)
	info, err := os.Lstat(p)
	if err != nil {
		t.Errorf("the file %s: %v", rel, err)
		return
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != mode {
		t.Errorf("the file %s has the mode %v, want a regular file with %v", rel, info.Mode(), mode)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != body {
		t.Errorf("the file %s holds %q, %v; want %q", rel, b, err, body)
	}
}

// wantNoFile checks that the folder files of the store in dir holds no entry at rel.
func wantNoFile(t *testing.T, dir, rel string) {
	t.Helper()
	if _, err := os.Lstat(storeFilePath(dir, rel)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder files holds %s: %v", rel, err)
	}
}

// binLink returns the path of the entry name in ~/.local/bin of home.
func binLink(home, name string) string {
	return filepath.Join(home, ".local", "bin", name)
}

// wantLink checks that ~/.local/bin of home holds a link name to the file rel of the store in dir.
func wantLink(t *testing.T, home, dir, name, rel string) {
	t.Helper()
	if have, err := os.Readlink(binLink(home, name)); err != nil || have != storeFilePath(dir, rel) {
		t.Errorf("the link %s points to %q, %v; want %s", name, have, err, storeFilePath(dir, rel))
	}
}

// wantNoLink checks that ~/.local/bin of home holds no entry name.
func wantNoLink(t *testing.T, home, name string) {
	t.Helper()
	if _, err := os.Lstat(binLink(home, name)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("~/.local/bin holds %s: %v", name, err)
	}
}

// syncFilesT runs syncFiles, and fails the test on an error.
func syncFilesT(t *testing.T, s *sqlstore.Store, dir string) {
	t.Helper()
	if err := syncFiles(s, dir); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptWritesTheFileOfAScript(t *testing.T) {
	_, dir, s := filesStore(t)
	v := writeCheck(t, s)

	acceptT(t, v.ID[:12])

	wantFile(t, dir, "bin/check", checkOne, 0o755)
}

func TestImportWritesTheFiles(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)

	importT(t, writeTree(t, []treeFile{{"bin/check", "", "script", "check", true, checkOne}}))

	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantLink(t, home, dir, "check", "bin/check")
}

func TestAcceptWritesTheFolderOfASkill(t *testing.T) {
	home, dir, s := filesStore(t)
	const skill = "---\nname: check\ndescription: Read when you check.\n---\n\nCheck it.\n"
	const run = "#!/bin/sh\necho check\n"
	doc := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "check/SKILL.md", Body: []byte(skill)})
	sh := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "check/run.sh", Exec: true, Body: []byte(run)})

	acceptT(t, doc.ID, sh.ID)

	wantFile(t, dir, "skills/check/SKILL.md", skill, 0o644)
	wantFile(t, dir, "skills/check/run.sh", run, 0o755)
	wantNoLink(t, home, "run.sh")
}

func TestAcceptLinksAnExecutableScript(t *testing.T) {
	home, dir, s := filesStore(t)
	v := writeCheck(t, s)

	acceptT(t, v.ID)

	wantLink(t, home, dir, "check", "bin/check")
	if b, err := os.ReadFile(binLink(home, "check")); err != nil || string(b) != checkOne {
		t.Errorf("the link reads %q, %v; want the script", b, err)
	}
}

func TestAHelperHasAFileAndNoLink(t *testing.T) {
	home, dir, s := filesStore(t)
	const lib = "f() { :; }\n"
	v := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev", Kind: "script", Name: "lib.sh", Body: []byte(lib)})

	acceptT(t, v.ID)

	wantFile(t, dir, "dev/bin/lib.sh", lib, 0o644)
	wantNoLink(t, home, "lib.sh")
}

func TestNoFileAndNoLinkBeforeAnAccept(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	s := openStoreT(t, dir)
	writeCheck(t, s)
	if out, err := run(t, home, "", "orient"); err != nil {
		t.Fatalf("orient: %v\n%s", err, out)
	}
	wantNoFile(t, dir, "bin/check")
	wantNoLink(t, home, "check")

	syncT(t, dir)

	wantNoFile(t, dir, "bin/check")
	wantNoLink(t, home, "check")
}

func TestAnAcceptedForgetRemovesTheFileAndTheLink(t *testing.T) {
	home, dir, s := filesStore(t)
	v := writeCheck(t, s)
	acceptT(t, v.ID)
	gone := writeVersionT(t, s, forgetChange(v))
	syncFilesT(t, s, dir)
	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantLink(t, home, dir, "check", "bin/check")

	acceptT(t, gone.ID)

	wantNoFile(t, dir, "bin/check")
	wantNoFile(t, dir, "bin")
	wantNoLink(t, home, "check")
}

func TestAChangedFileIsReplaced(t *testing.T) {
	_, dir, s := filesStore(t)
	v := writeCheck(t, s)
	acceptT(t, v.ID)
	p := storeFilePath(dir, "bin/check")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storeFilePath(dir, "bin/extra"), []byte("extra\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	syncFilesT(t, s, dir)

	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantNoFile(t, dir, "bin/extra")
}

func TestAForeignFileInTheBinFolderStays(t *testing.T) {
	home, dir, s := filesStore(t)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binLink(home, "check"), []byte("mine\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "other")
	if err := os.Symlink(elsewhere, binLink(home, "other")); err != nil {
		t.Fatal(err)
	}
	v := writeCheck(t, s)

	acceptT(t, v.ID)
	acceptT(t, writeVersionT(t, s, forgetChange(v)).ID)

	if b, err := os.ReadFile(binLink(home, "check")); err != nil || string(b) != "mine\n" {
		t.Errorf("the foreign file check holds %q, %v", b, err)
	}
	if have, err := os.Readlink(binLink(home, "other")); err != nil || have != elsewhere {
		t.Errorf("the foreign link other points to %q, %v", have, err)
	}
	wantNoFile(t, dir, "bin/check")
}

func TestTwoScriptsWithOneNameAreRefused(t *testing.T) {
	home, dir, s := filesStore(t)
	root := writeCheck(t, s)
	dev := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev", Kind: "script", Name: "check", Exec: true, Body: []byte(checkTwo)})

	out, err := run(t, t.TempDir(), "", "accept", root.ID, dev.ID)

	if err == nil || !strings.Contains(err.Error(), "2 scripts have the name check, bin/check and dev/bin/check") {
		t.Errorf("accept of two scripts with one name returned %v\n%s", err, out)
	}
	if ids := unaccepted(t, s); len(ids) != 0 {
		t.Errorf("the heads %v wait, want both accepted", ids)
	}
	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantFile(t, dir, "dev/bin/check", checkTwo, 0o755)
	wantNoLink(t, home, "check")
}

func TestAPathInAnAcceptedConflictHasNoFile(t *testing.T) {
	home, dir, s := filesStore(t)
	acceptedConflict(t, s)
	for _, body := range []string{"echo one\n", "echo two\n"} {
		acceptVersionsT(t, s, writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "script", Name: "run", Exec: true, Body: []byte("#!/bin/sh\n# Run when you run.\n" + body)}))
	}

	syncFilesT(t, s, dir)

	for _, name := range []string{"check", "run"} {
		wantNoFile(t, dir, "bin/"+name)
		wantNoLink(t, home, name)
	}
}

func TestAPurgeRemovesTheFileAndTheLink(t *testing.T) {
	t.Run("this machine", func(t *testing.T) {
		home, dir, s := filesStore(t)
		v := writeCheck(t, s)
		acceptT(t, v.ID)

		purgeVersion(t, v)

		wantNoFile(t, dir, "bin/check")
		wantNoLink(t, home, "check")
	})
	t.Run("a fetch", func(t *testing.T) {
		home, dir, s := filesStore(t)
		k := syncKey(1, 0x21)
		folder, b := syncFolder(t, k)
		connectT(t, dir, folder)
		v := writeCheck(t, s)
		acceptT(t, v.ID)
		wantFile(t, dir, "bin/check", checkOne, 0o755)
		// Another machine purged the body, and delivered the purge.
		putRows(t, b, k, sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: v.Body, Time: 1}}})

		syncT(t, dir)

		wantNoFile(t, dir, "bin/check")
		wantNoLink(t, home, "check")
	})
}

func TestAPurgeOfTheSecondFetchRemovesTheFile(t *testing.T) {
	home, dir, s := filesStore(t)
	k := syncKey(1, 0x21)
	folder, b := syncFolder(t, k)
	connectT(t, dir, folder)
	v := writeCheck(t, s)
	acceptT(t, v.ID)
	locker := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "locker", Body: []byte(memoryText("locker", "Read when you open the invented locker.", "An invented phrase."))})
	injected := false
	withBucket(t, &hookedBucket{Bucket: b, list: func(prefix string) error {
		if _, err := s.Body(locker.Body); prefix == "live/" && !injected && errors.Is(err, sqlstore.ErrPurged) {
			// Another machine purged the body of the script between the two fetches of the purge.
			injected = true
			putRows(t, b, k, sqlstore.RowSet{Purges: []sqlstore.Purge{{Hash: v.Body, Time: 1}}})
		}
		return nil
	}})

	purgeVersion(t, locker)

	if !injected {
		t.Fatal("the second fetch listed no live object")
	}
	wantNoFile(t, dir, "bin/check")
	wantNoLink(t, home, "check")
}

func TestALinkInsideTheFilesFolderIsNotFollowed(t *testing.T) {
	_, dir, s := filesStore(t)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, filesFolder), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, storeFilePath(dir, "bin")); err != nil {
		t.Fatal(err)
	}
	v := writeCheck(t, s)

	acceptT(t, v.ID)

	if info, err := os.Lstat(storeFilePath(dir, "bin")); err != nil || !info.IsDir() {
		t.Errorf("the folder bin is %v, %v; want a folder", info, err)
	}
	wantFile(t, dir, "bin/check", checkOne, 0o755)
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("the folder outside holds %v, %v; want nothing", entries, err)
	}
}

func TestAFilesFolderThatIsALinkIsRefused(t *testing.T) {
	home, dir, s := filesStore(t)
	outside := t.TempDir()
	writeT(t, outside, "keep", "keep\n")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, filesFolder)); err != nil {
		t.Fatal(err)
	}
	v := writeCheck(t, s)

	out, err := run(t, t.TempDir(), "", "accept", v.ID)

	if err == nil || !strings.Contains(err.Error(), "is a symbolic link") {
		t.Errorf("accept with a folder files that is a link returned %v\n%s", err, out)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 || entries[0].Name() != "keep" {
		t.Errorf("the folder outside holds %v, %v; want only keep", entries, err)
	}
	wantNoLink(t, home, "check")
}

func TestTwoWritersOfTheFilesLeaveTheLaterState(t *testing.T) {
	_, dir, s := filesStore(t)
	v1 := writeCheck(t, s)
	acceptVersionsT(t, s, v1)
	unlock, ok, err := lockStoreFile(dir, filesLock)
	if err != nil || !ok {
		t.Fatalf("take the lock: %v, %v", ok, err)
	}
	done := make(chan error, 1)
	go func() { done <- syncFiles(s, dir) }()
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("syncFiles ended with %v while another writer held the lock", err)
	default:
	}
	acceptVersionsT(t, s, nextCheck(t, s, v1))

	unlock()

	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantFile(t, dir, "bin/check", checkTwo, 0o755)
}

func TestJoinWritesTheFiles(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	first := filepath.Join(t.TempDir(), "first")
	s := openStoreT(t, first)
	acceptVersionsT(t, s, writeCheck(t, s))
	folder := newFolderPath(t)
	initT(t, first, folder)
	dir := filepath.Join(t.TempDir(), "second")

	joinT(t, dir, rootKeyOf(t, first).Text()+"\n", folder)

	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantLink(t, home, dir, "check", "bin/check")
}

func TestExportRefusesTheFilesFolder(t *testing.T) {
	_, dir, s := filesStore(t)
	acceptT(t, writeCheck(t, s).ID)
	for _, dest := range []string{filepath.Join(dir, filesFolder), filepath.Join(dir, filesFolder, "export")} {
		out, err := run(t, t.TempDir(), "", "export", dest)
		if err == nil || !strings.Contains(err.Error(), "which memcore writes from the store") {
			t.Errorf("export into %s returned %v\n%s", dest, err, out)
		}
	}
	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantNoFile(t, dir, "export")
}

func TestSyncBringsTheFilesUpToDate(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	s := openStoreT(t, dir)
	acceptVersionsT(t, s, writeCheck(t, s))
	wantNoFile(t, dir, "bin/check")

	syncT(t, dir)

	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantLink(t, home, dir, "check", "bin/check")
}

func TestAFailureOfTheFilesIsLogged(t *testing.T) {
	newHome(t)
	storeEnv(t)
	dir := connectedStore(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, filesFolder)); err != nil {
		t.Fatal(err)
	}

	out, err := runSyncT(t, dir)

	if err == nil {
		t.Errorf("a sync whose files failed returned no error\n%s", out)
	}
	lines := syncLogLines(t, dir)
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "; failed files") || strings.Contains(lines[0], "stopped") {
		t.Errorf("sync.log holds %q, want one line that ends with the class files", lines)
	}
}

func TestAFilesFolderSwappedForALinkIsRefused(t *testing.T) {
	_, dir, s := filesStore(t)
	outside := t.TempDir()
	folder := filepath.Join(dir, filesFolder)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	acceptVersionsT(t, s, writeCheck(t, s))
	old := beforeOpenFiles
	beforeOpenFiles = func() {
		// Another process swaps the checked folder for a link between the check and the open.
		if err := os.Rename(folder, folder+".old"); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(outside, folder); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { beforeOpenFiles = old })

	err := syncFiles(s, dir)

	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("syncFiles after a swap returned %v, want a refusal", err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("the folder outside holds %v, %v; want nothing", entries, err)
	}
}

func TestALongFileNameIsWritten(t *testing.T) {
	_, dir, s := filesStore(t)
	name := "check/" + strings.Repeat("a", 240) + ".md"
	v := writeVersionT(t, s, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: name, Body: []byte("A long name.\n")})

	acceptT(t, v.ID)

	wantFile(t, dir, "skills/"+name, "A long name.\n", 0o644)
}

// failingWriter fails each write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the output is closed") }

func TestAnAcceptWhosePrintFailsBringsTheFiles(t *testing.T) {
	home, dir, s := filesStore(t)
	v := writeCheck(t, s)
	acceptT(t, v.ID)
	gone := writeVersionT(t, s, forgetChange(v))

	err := Run(Env{Dir: t.TempDir(), Out: failingWriter{}, Err: failingWriter{}}, "accept", []string{gone.ID})

	if err == nil {
		t.Error("an accept whose print failed returned no error")
	}
	wantNoFile(t, dir, "bin/check")
	wantNoLink(t, home, "check")
}

func TestASyncWithoutABucketBringsTheFiles(t *testing.T) {
	home, dir, s := filesStore(t)
	acceptVersionsT(t, s, writeCheck(t, s))

	if out, err := runSyncT(t, dir); err != nil {
		t.Errorf("a sync without a bucket returned %v, want no error\n%s", err, out)
	}

	wantFile(t, dir, "bin/check", checkOne, 0o755)
	wantLink(t, home, dir, "check", "bin/check")
}
