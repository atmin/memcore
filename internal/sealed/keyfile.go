package sealed

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// rootKeyFile is the file of the root key in the folder of the store.
const rootKeyFile = "root.key"

// maxRootKeyFile is the most bytes that ReadRootKey reads. A root key text has fewer than 80.
const maxRootKeyFile = 4096

// WriteRootKey writes the text of k and one line feed to the file root.key in dir, with the mode 0600.
// It writes a temporary file first, syncs it, renames it to root.key, and syncs the folder.
func WriteRootKey(dir string, k RootKey) error {
	text := k.Text()
	if text == "" {
		return errors.New("write root key: the floor is 0, or the key has no bytes")
	}
	if err := writeRootKey(dir, text); err != nil {
		return fmt.Errorf("write root key: %w", err)
	}
	return nil
}

func writeRootKey(dir, text string) (err error) {
	// CreateTemp creates the file with the mode 0600.
	f, err := os.CreateTemp(dir, "."+rootKeyFile+"-*")
	if err != nil {
		return err
	}
	tmp, closed, renamed := f.Name(), false, false
	defer func() {
		if !closed {
			f.Close()
		}
		if !renamed {
			os.Remove(tmp)
		}
	}()
	if _, err := f.WriteString(text + "\n"); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	closed = true
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, rootKeyFile)); err != nil {
		return err
	}
	renamed = true
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync the folder: %w", err)
	}
	return nil
}

// ReadRootKey reads the root key from the file root.key in dir.
// It refuses a file that another user can read or write: a mode with any bit of 0077.
// Its errors never hold a part of the content.
func ReadRootKey(dir string) (RootKey, error) {
	path := filepath.Join(dir, rootKeyFile)
	k, err := readRootKey(path)
	if err != nil {
		return RootKey{}, fmt.Errorf("read root key %s: %w", path, err)
	}
	return k, nil
}

func readRootKey(path string) (RootKey, error) {
	// The mode and the text come from one open file, so a file that changes between them cannot pass.
	f, err := os.Open(path)
	if err != nil {
		return RootKey{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return RootKey{}, err
	}
	if !info.Mode().IsRegular() {
		return RootKey{}, errors.New("the file is no regular file")
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return RootKey{}, fmt.Errorf("another user can use the file of the mode %04o; set the mode 0600", perm)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRootKeyFile+1))
	if err != nil {
		return RootKey{}, err
	}
	defer clear(b)
	if len(b) > maxRootKeyFile {
		return RootKey{}, fmt.Errorf("the file has more than %d bytes", maxRootKeyFile)
	}
	return ParseRootKey(string(b))
}
