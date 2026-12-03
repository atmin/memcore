package bucket

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
)

// A Folder is a bucket on a local folder. A key folder/name is the file name in the folder folder.
//
// Each method opens the folder as an os.Root, makes its file operations through that root, and closes it. So a
// symbolic link inside the folder cannot lead an operation out of it, and a Folder holds no open descriptor.
type Folder struct {
	dir string
}

// writeBody writes the body of a put to its temporary file. A test replaces it with a write that fails.
var writeBody = func(f *os.File, body []byte) error {
	_, err := f.Write(body)
	return err
}

// NewFolder returns a bucket on the folder dir, and creates the folder.
func NewFolder(dir string) (*Folder, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the bucket folder: %w", err)
	}
	return &Folder{dir: dir}, nil
}

// open opens the folder. A folder that is gone is an error, and never ErrNotFound.
func (f *Folder) open(ctx context.Context) (*os.Root, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return nil, fmt.Errorf("open the bucket folder: %w", err)
	}
	return root, nil
}

// Put writes body to a temporary file in the folder of the key, and renames it to the name. The temporary name
// starts with a dot, so it is no valid name, and List skips it. A failed write leaves the key as it was.
func (f *Folder) Put(ctx context.Context, key string, body []byte) error {
	if err := checkKey(key); err != nil {
		return err
	}
	root, err := f.open(ctx)
	if err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	defer root.Close()
	if err := put(root, key, body); err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	return nil
}

func put(root *os.Root, key string, body []byte) error {
	folder, name, _ := strings.Cut(key, "/")
	if err := root.Mkdir(folder, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	tmp := folder + "/." + name + "." + hex.EncodeToString(random)
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = writeBody(file, body)
	if err == nil {
		err = file.Sync()
	}
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, key)
	}
	if err != nil {
		if rerr := root.Remove(tmp); rerr != nil {
			return fmt.Errorf("%w; remove the temporary file: %w", err, rerr)
		}
		return err
	}
	return nil
}

// Get returns the body under key.
func (f *Folder) Get(ctx context.Context, key string) ([]byte, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	root, err := f.open(ctx)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", key, err)
	}
	defer root.Close()
	body, err := root.ReadFile(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("get %s: %w", key, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", key, err)
	}
	return body, nil
}

// List reads the folders, and returns each file with a valid name. It removes temporary files of Put older
// than one hour, and skips younger ones, which may belong to an active put.
func (f *Folder) List(ctx context.Context, prefix string) ([]Object, error) {
	if err := checkPrefix(prefix); err != nil {
		return nil, err
	}
	root, err := f.open(ctx)
	if err != nil {
		return nil, fmt.Errorf("list %q: %w", prefix, err)
	}
	defer root.Close()

	var folders []string
	if prefix != "" {
		folders = []string{strings.TrimSuffix(prefix, "/")}
	} else {
		entries, err := readDir(root, ".")
		if err != nil {
			return nil, fmt.Errorf("list %q: %w", prefix, err)
		}
		for _, e := range entries {
			// A link goes to readDir as well, which refuses a link out of the folder.
			if checkPart(e.Name()) == nil && (e.IsDir() || e.Type()&fs.ModeSymlink != 0) {
				folders = append(folders, e.Name())
			}
		}
	}

	var objects []Object
	before := time.Now().Add(-time.Hour)
	for _, folder := range folders {
		entries, err := readDir(root, folder)
		if errors.Is(err, fs.ErrNotExist) && prefix != "" {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list %q: %w", prefix, err)
		}
		for _, e := range entries {
			if checkPart(e.Name()) != nil {
				if isPutTemporary(e.Name()) {
					if err := removeOldTemporary(root, folder+"/"+e.Name(), before); err != nil {
						return nil, fmt.Errorf("list %q: %w", prefix, err)
					}
				}
				continue
			}
			// The size comes from the root, not from DirEntry.Info, which reads the path outside the root.
			key := folder + "/" + e.Name()
			info, err := root.Lstat(key)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("list %q: %w", prefix, err)
			}
			if !info.Mode().IsRegular() {
				continue
			}
			objects = append(objects, Object{Key: key, Size: info.Size()})
		}
	}
	slices.SortFunc(objects, func(a, b Object) int { return strings.Compare(a.Key, b.Key) })
	return objects, nil
}

// isPutTemporary matches the name that put makes: a dot, a valid object name, a dot, and eight random bytes.
func isPutTemporary(name string) bool {
	if !strings.HasPrefix(name, ".") {
		return false
	}
	object, random, ok := strings.Cut(name[1:], ".")
	if !ok || checkPart(object) != nil || len(random) != 16 {
		return false
	}
	_, err := hex.DecodeString(random)
	return err == nil
}

// removeOldTemporary removes an old regular file through the root. Another list or put may have removed it.
func removeOldTemporary(root *os.Root, name string, before time.Time) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the temporary file: %w", err)
	}
	if !info.Mode().IsRegular() || !info.ModTime().Before(before) {
		return nil
	}
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the old temporary file: %w", err)
	}
	return nil
}

func readDir(root *os.Root, name string) ([]fs.DirEntry, error) {
	dir, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

// Delete removes the file of key. A key without a file is no error.
func (f *Folder) Delete(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	root, err := f.open(ctx)
	if err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	defer root.Close()
	if err := root.Remove(key); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// KeepsVersions returns false: a folder keeps no old version of a file.
func (f *Folder) KeepsVersions(ctx context.Context) (bool, error) {
	root, err := f.open(ctx)
	if err != nil {
		return false, fmt.Errorf("read the versioning state: %w", err)
	}
	return false, root.Close()
}
