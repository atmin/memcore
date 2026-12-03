package commands

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
)

// filesLock is the lock of the folder files in the folder of the store: one writer of the files at a time.
const filesLock = "files.lock"

// filesLockWait is how long syncFiles waits for the lock of the files. Tests lower it.
var filesLockWait = 10 * time.Second

// beforeOpenFiles runs between the check of the folder files and its open. Tests change the folder there.
var beforeOpenFiles = func() {}

// storeFile is a file that the folder files holds: the bytes and the mode of an accepted version.
type storeFile struct {
	body []byte
	mode fs.FileMode
}

// syncFiles brings the folder files of the store in dir, and the links in ~/.local/bin, up to the accepted
// versions of s. The folder holds each accepted skill and script at its path. It replaces each file that differs,
// and removes each entry that no accepted version has, a symbolic link too. A path in a conflict of accepted
// versions, a forget and a body that is purged or has not arrived get no file. Each accepted executable script
// gets a link in ~/.local/bin. syncFiles removes its own link of a script that is gone, and keeps a file or a link
// that it did not make. It holds the lock files.lock from its read of the store to its last write, and waits for
// it. It refuses a folder files that is a symbolic link, and writes nothing then. Two executable scripts with one
// name get no link, and syncFiles returns an error that names both after it writes the rest.
func syncFiles(s *sqlstore.Store, dir string) error {
	if err := syncFilesOf(s, dir); err != nil {
		return fmt.Errorf("bring the folder %s up to date: %w", filepath.Join(dir, filesFolder), err)
	}
	return nil
}

func syncFilesOf(s *sqlstore.Store, dir string) error {
	unlock, err := waitStoreFile(dir, filesLock, filesLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	want, scripts, err := acceptedFiles(s)
	if err != nil {
		return err
	}
	links, dupErr := scriptLinks(scripts)
	folder := filepath.Join(dir, filesFolder)
	root, err := openFilesRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := removeUnwanted(root, want); err != nil {
		return err
	}
	for _, rel := range slices.Sorted(maps.Keys(want)) {
		if err := writeStoreFile(root, rel, want[rel]); err != nil {
			return fmt.Errorf("write %s: %w", rel, err)
		}
	}
	if err := linkScripts(folder, links); err != nil {
		return err
	}
	return dupErr
}

// openFilesRoot opens the folder files at folder as an *os.Root, and creates it when it is missing. It refuses a
// symbolic link and a file. It checks that the folder it opened is the folder it checked, so a swap between the
// check and the open writes nothing.
func openFilesRoot(folder string) (*os.Root, error) {
	if err := os.Mkdir(folder, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create the folder: %w", err)
	}
	info, err := os.Lstat(folder)
	switch {
	case err != nil:
		return nil, fmt.Errorf("read the folder: %w", err)
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, fmt.Errorf("%s is a symbolic link, and memcore writes only into a folder of its own: the person removes the link", folder)
	case !info.IsDir():
		return nil, fmt.Errorf("%s is no folder: the person removes it", folder)
	}
	beforeOpenFiles()
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, fmt.Errorf("open the folder: %w", err)
	}
	opened, err := root.Stat(".")
	if err == nil && !os.SameFile(info, opened) {
		err = fmt.Errorf("%s changed between its check and its open, so memcore writes nothing: the next run checks it again", folder)
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

// acceptedFiles returns the file of each accepted skill and script of s by its path, and the path of each
// accepted executable script by its name. It leaves out a forget, a body that is purged or has not arrived, and
// each version of a conflict of accepted versions.
func acceptedFiles(s *sqlstore.Store) (map[string]storeFile, map[string][]string, error) {
	vs, err := s.Accepted()
	if err != nil {
		return nil, nil, err
	}
	cs, err := s.AcceptedConflicts()
	if err != nil {
		return nil, nil, err
	}
	conflicted := map[string]bool{}
	for _, c := range cs {
		for _, v := range c.Heads {
			conflicted[v.ID] = true
		}
	}
	files := map[string]storeFile{}
	scripts := map[string][]string{}
	for _, v := range vs {
		if v.Forgotten || conflicted[v.ID] || v.Kind != "skill" && v.Kind != "script" {
			continue
		}
		rel, err := sqlstore.PathOf(v.Level, v.Kind, v.Name)
		if err != nil {
			return nil, nil, fmt.Errorf("the path of the accepted version %s: %w", v.ID, err)
		}
		b, err := renderDoc(s, v)
		if _, ok := unreadable(err); ok {
			continue
		} else if err != nil {
			return nil, nil, err
		}
		mode := fs.FileMode(0o644)
		if v.Exec {
			mode = 0o755
		}
		files[rel] = storeFile{body: b, mode: mode}
		if v.Kind == "script" && v.Exec {
			scripts[path.Base(rel)] = append(scripts[path.Base(rel)], rel)
		}
	}
	return files, scripts, nil
}

// scriptLinks returns the path of each script name that one script holds. Two or more scripts with one name get
// no link, and the error names them.
func scriptLinks(scripts map[string][]string) (map[string]string, error) {
	links := map[string]string{}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(scripts)) {
		paths := scripts[name]
		if len(paths) == 1 {
			links[name] = paths[0]
			continue
		}
		slices.Sort(paths)
		errs = append(errs, fmt.Errorf("%d scripts have the name %s, %s, so none of them gets a link: a script name is unique in the store", len(paths), name, strings.Join(paths, " and ")))
	}
	return links, errors.Join(errs...)
}

// removeUnwanted removes each entry of root that want does not hold as a regular file: a file of no accepted
// version, a symbolic link, and then each folder that holds nothing.
func removeUnwanted(root *os.Root, want map[string]storeFile) error {
	var folders []string
	err := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case p == ".":
			return nil
		case d.IsDir():
			folders = append(folders, p)
			return nil
		case d.Type().IsRegular():
			if _, ok := want[p]; ok {
				return nil
			}
		}
		if err := root.Remove(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("clean the folder: %w", err)
	}
	slices.Reverse(folders) // WalkDir lists a folder before its contents
	for _, f := range folders {
		if err := root.Remove(f); err != nil && !isNotEmpty(err) {
			return fmt.Errorf("remove the empty folder %s: %w", f, err)
		}
	}
	return nil
}

// isNotEmpty reports whether err is the error of a remove of a folder that holds an entry.
func isNotEmpty(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST)
}

// writeStoreFile writes f at the path rel of root, through a temporary file and a rename, unless the file there
// holds its bytes and its mode already.
func writeStoreFile(root *os.Root, rel string, f storeFile) error {
	if info, err := root.Lstat(rel); err == nil && info.Mode().IsRegular() && info.Mode().Perm() == f.mode {
		if have, err := root.ReadFile(rel); err == nil && bytes.Equal(have, f.body) {
			return nil
		}
	}
	folder := path.Dir(rel) + "/"
	if folder == "./" {
		folder = ""
	}
	if folder != "" {
		if err := root.MkdirAll(strings.TrimSuffix(folder, "/"), 0o755); err != nil {
			return err
		}
	}
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	tmp := folder + ".tmp-" + hex.EncodeToString(random) // short, so a long name of a file fits its folder too
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(f.body)
	if err == nil {
		err = file.Chmod(f.mode)
	}
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		if rerr := root.Remove(tmp); rerr != nil {
			return fmt.Errorf("%w; remove the temporary file: %w", err, rerr)
		}
		return err
	}
	return nil
}

// linkScripts links each script of links, by its name, onto ~/.local/bin, to its file in the folder files. It
// replaces its own link that points elsewhere, and keeps a file or a link that it did not make. Then it removes
// each of its own links that links does not hold.
func linkScripts(folder string, links map[string]string) error {
	bin, err := binDir()
	if err != nil {
		return err
	}
	if len(links) > 0 {
		if err := os.MkdirAll(bin, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", bin, err)
		}
	}
	target := func(rel string) string { return filepath.Join(folder, filepath.FromSlash(rel)) }
	for _, name := range slices.Sorted(maps.Keys(links)) {
		link, want := filepath.Join(bin, name), target(links[name])
		if have, err := os.Readlink(link); err == nil {
			if filepath.Clean(have) == want || !ownLink(folder, have) {
				continue // the link is right, or a foreign link stays
			}
			if err := os.Remove(link); err != nil {
				return fmt.Errorf("replace the link of the script %s: %w", name, err)
			}
		} else if _, err := os.Lstat(link); err == nil {
			continue // a foreign file stays
		}
		if err := os.Symlink(want, link); err != nil {
			return fmt.Errorf("link the script %s: %w", name, err)
		}
	}
	entries, err := os.ReadDir(bin)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list %s: %w", bin, err)
	}
	for _, e := range entries {
		link := filepath.Join(bin, e.Name())
		have, err := os.Readlink(link)
		if err != nil || !ownLink(folder, have) {
			continue
		}
		if rel, ok := links[e.Name()]; ok && filepath.Clean(have) == target(rel) {
			continue
		}
		if err := os.Remove(link); err != nil {
			return fmt.Errorf("remove the link %s of a script that is gone: %w", link, err)
		}
	}
	return nil
}

// ownLink reports whether a link target points into the folder files, after any .. resolves.
func ownLink(folder, target string) bool {
	t := filepath.Clean(target)
	return filepath.IsAbs(t) && strings.HasPrefix(t, folder+string(filepath.Separator))
}

// waitStoreFile takes an exclusive flock on the file name in the folder of the store dir, as lockStoreFile does,
// and retries until wait has passed.
func waitStoreFile(dir, name string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		unlock, ok, err := lockStoreFile(dir, name)
		if err != nil {
			return nil, err
		}
		if ok {
			return unlock, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("take the lock %s: another memcore held it for %s", filepath.Join(dir, name), wait)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
