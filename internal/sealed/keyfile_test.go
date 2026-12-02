package sealed

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// namesIn returns the names in dir.
func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read the folder: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestRootKeyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "root.key")
	for _, k := range []RootKey{referenceRootKey(), RootKeyOf(4, key32(0x60))} {
		if err := WriteRootKey(dir, k); err != nil {
			t.Fatalf("WriteRootKey: %v", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat root.key: %v", err)
		}
		if info.Mode() != 0o600 {
			t.Fatalf("root.key has the mode %v, want 0600", info.Mode())
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read root.key: %v", err)
		}
		if string(b) != k.Text()+"\n" {
			t.Fatalf("root.key holds another text than the key and one line feed")
		}
		back, err := ReadRootKey(dir)
		if err != nil {
			t.Fatalf("ReadRootKey: %v", err)
		}
		if back.Floor != k.Floor || back.Bytes() != k.Bytes() {
			t.Fatalf("ReadRootKey gives %v, want %v", back, k)
		}
		if names := namesIn(t, dir); len(names) != 1 || names[0] != "root.key" {
			t.Fatalf("the folder holds %v, want only root.key", names)
		}
	}
}

func TestReadRootKeyRefusesAnOpenFile(t *testing.T) {
	for _, mode := range []fs.FileMode{0o644, 0o640, 0o604, 0o620, 0o602} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			dir := t.TempDir()
			if err := WriteRootKey(dir, referenceRootKey()); err != nil {
				t.Fatalf("WriteRootKey: %v", err)
			}
			if err := os.Chmod(filepath.Join(dir, "root.key"), mode); err != nil {
				t.Fatalf("chmod: %v", err)
			}
			k, err := ReadRootKey(dir)
			if err == nil {
				t.Fatalf("ReadRootKey accepts the mode %04o", mode)
			}
			if k.Bytes() != ([32]byte{}) {
				t.Fatalf("ReadRootKey returns a key with an error")
			}
			checkNoInput(t, "the error", err.Error(), referenceText())
		})
	}
}

func TestReadRootKeyOfNoFile(t *testing.T) {
	_, err := ReadRootKey(t.TempDir())
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadRootKey of no file gives %v, want fs.ErrNotExist", err)
	}
}

func TestReadRootKeyRefusesAFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "root.key"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := ReadRootKey(dir); err == nil {
		t.Fatalf("ReadRootKey accepts a folder")
	}
}

func TestReadRootKeyErrorHoldsNoContent(t *testing.T) {
	ref := referenceRootKey().Bytes()
	for _, c := range refusedTexts() {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "root.key"), []byte(c.text+"\n"), 0o600); err != nil {
				t.Fatalf("write root.key: %v", err)
			}
			_, err := ReadRootKey(dir)
			if err == nil {
				t.Fatalf("ReadRootKey accepts a broken text")
			}
			for _, verb := range []string{"%v", "%+v", "%#v", "%q"} {
				out := fmt.Sprintf(verb, err)
				checkNoInput(t, "the error with "+verb, out, c.text)
				checkNoKey(t, "the error with "+verb, out, ref[:])
			}
		})
	}
}

func TestReadRootKeyRefusesALargeFile(t *testing.T) {
	text := referenceText()
	padded := func(n int) string {
		return text + strings.Repeat(" ", n-len(text))
	}
	cases := []struct {
		name    string
		content string
		ok      bool
	}{
		{"4096 bytes with white space", padded(4096), true},
		{"4097 bytes with white space", padded(4097), false},
		{"4096 bytes of white space and then junk", padded(4096) + "junk", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "root.key"), []byte(c.content), 0o600); err != nil {
				t.Fatalf("write root.key: %v", err)
			}
			k, err := ReadRootKey(dir)
			if c.ok {
				if err != nil || k.Bytes() != referenceRootKey().Bytes() {
					t.Fatalf("ReadRootKey: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ReadRootKey accepts a file of %d bytes", len(c.content))
			}
			checkNoInput(t, "the error", err.Error(), text)
		})
	}
}

func TestWriteRootKeyRefusesTheFloorZero(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []RootKey{RootKeyOf(0, key32(0x00)), {}, {Floor: 1}} {
		if err := WriteRootKey(dir, k); err == nil {
			t.Fatalf("WriteRootKey accepts %v", k)
		}
	}
	if names := namesIn(t, dir); len(names) != 0 {
		t.Fatalf("the folder holds %v, want nothing", names)
	}
}

func TestWriteRootKeyRemovesItsTemporaryFileAfterAFailure(t *testing.T) {
	dir := t.TempDir()
	// root.key is a folder that holds a file, so the rename fails after the temporary file exists.
	if err := os.Mkdir(filepath.Join(dir, "root.key"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "root.key", "x"), nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	err := WriteRootKey(dir, referenceRootKey())
	if err == nil {
		t.Fatalf("WriteRootKey over a folder gives no error")
	}
	checkNoInput(t, "the error", err.Error(), referenceText())
	if names := namesIn(t, dir); len(names) != 1 || names[0] != "root.key" {
		t.Fatalf("the folder holds %v, want only root.key", names)
	}
}

func TestWriteRootKeyOfNoFolder(t *testing.T) {
	err := WriteRootKey(filepath.Join(t.TempDir(), "none"), referenceRootKey())
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("WriteRootKey into no folder gives %v, want fs.ErrNotExist", err)
	}
}
