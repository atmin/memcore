package bucket_test

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/bucket/buckettest"
)

func newFolder(t *testing.T, dir string) *bucket.Folder {
	t.Helper()
	f, err := bucket.NewFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// tree returns each file, folder and link under dir, with the content of a file and the target of a link.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[rel] = "link to " + target
		case d.IsDir():
			out[rel] = "folder"
		default:
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[rel] = "file " + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bucket")
	f := newFolder(t, dir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("NewFolder made no folder: %v", err)
	}
	buckettest.Run(t, f)

	keeps, err := f.KeepsVersions(t.Context())
	if err != nil || keeps {
		t.Errorf("KeepsVersions() = %v, %v, want false, nil", keeps, err)
	}
	objects, err := f.List(t.Context(), "")
	if err != nil || len(objects) != 0 {
		t.Errorf("after the suite, List() = %v, %v, want no object", objects, err)
	}
}

func TestFolderSkipsALeftoverTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	f := newFolder(t, dir)
	ctx := t.Context()
	if err := os.Mkdir(filepath.Join(dir, "live"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "live", ".a.leftover"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", "live/"} {
		objects, err := f.List(ctx, prefix)
		if err != nil || len(objects) != 0 {
			t.Errorf("List(%q) = %v, %v, want no object", prefix, objects, err)
		}
	}
	if err := f.Put(ctx, "live/a", []byte("whole")); err != nil {
		t.Fatal(err)
	}
	objects, err := f.List(ctx, "live/")
	want := []bucket.Object{{Key: "live/a", Size: 5}}
	if err != nil || len(objects) != 1 || objects[0] != want[0] {
		t.Errorf("List(live/) = %v, %v, want %v", objects, err, want)
	}
}

func TestFolderFollowsNoSymlinkOutOfItsFolder(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("a link of a folder", func(t *testing.T) {
		dir := t.TempDir()
		f := newFolder(t, dir)
		if err := os.Symlink(outside, filepath.Join(dir, "live")); err != nil {
			t.Fatal(err)
		}
		before := tree(t, outside)
		checkNoEscape(t, f, "live/x", "live/")
		if after := tree(t, outside); !maps.Equal(before, after) {
			t.Errorf("the folder outside changed from %v to %v", before, after)
		}
	})

	t.Run("a link of a name", func(t *testing.T) {
		dir := t.TempDir()
		f := newFolder(t, dir)
		if err := os.Mkdir(filepath.Join(dir, "live"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "x"), filepath.Join(dir, "live", "x")); err != nil {
			t.Fatal(err)
		}
		before := tree(t, outside)
		ctx := t.Context()
		if body, err := f.Get(ctx, "live/x"); err == nil {
			t.Errorf("Get(live/x) = %q, want an error", body)
		}
		if after := tree(t, outside); !maps.Equal(before, after) {
			t.Errorf("the folder outside changed from %v to %v", before, after)
		}
	})
}

// checkNoEscape checks that each method fails on a key and a prefix under a link out of the folder.
func checkNoEscape(t *testing.T, f *bucket.Folder, key, prefix string) {
	t.Helper()
	ctx := t.Context()
	if err := f.Put(ctx, key, []byte("inside")); err == nil {
		t.Errorf("Put(%s) passed, want an error", key)
	}
	if body, err := f.Get(ctx, key); err == nil {
		t.Errorf("Get(%s) = %q, want an error", key, body)
	}
	for _, p := range []string{prefix, ""} {
		if objects, err := f.List(ctx, p); err == nil {
			t.Errorf("List(%q) = %v, want an error", p, objects)
		}
	}
	if err := f.Delete(ctx, key); err == nil {
		t.Errorf("Delete(%s) passed, want an error", key)
	}
}

func TestFolderRefusesABadKeyWithoutAFile(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "bucket")
	f := newFolder(t, dir)
	if err := os.WriteFile(filepath.Join(parent, "escape"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, parent)
	ctx := t.Context()
	for _, key := range []string{"../escape", "bucket/../../escape", "live", "live/a/b", "Live/a", "/live/a", ""} {
		if err := f.Put(ctx, key, []byte("new")); err == nil {
			t.Errorf("Put(%q) passed, want an error", key)
		}
		if body, err := f.Get(ctx, key); err == nil {
			t.Errorf("Get(%q) = %q, want an error", key, body)
		}
		if err := f.Delete(ctx, key); err == nil {
			t.Errorf("Delete(%q) passed, want an error", key)
		}
	}
	for _, prefix := range []string{"../", "live", "live/a/", "/", "./"} {
		if objects, err := f.List(ctx, prefix); err == nil {
			t.Errorf("List(%q) = %v, want an error", prefix, objects)
		}
	}
	if after := tree(t, parent); !maps.Equal(before, after) {
		t.Errorf("the files changed from %v to %v", before, after)
	}
}

func TestFolderThatIsGoneIsAnError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bucket")
	f := newFolder(t, dir)
	ctx := context.Background()
	if err := f.Put(ctx, "live/a", []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get(ctx, "live/a"); err == nil || errors.Is(err, bucket.ErrNotFound) {
		t.Errorf("Get() = %v, want an error that is not ErrNotFound", err)
	}
	if err := f.Delete(ctx, "live/a"); err == nil || errors.Is(err, bucket.ErrNotFound) {
		t.Errorf("Delete() = %v, want an error that is not ErrNotFound", err)
	}
	if err := f.Put(ctx, "live/a", []byte("a")); err == nil {
		t.Error("Put() passed, want an error")
	}
	if objects, err := f.List(ctx, ""); err == nil {
		t.Errorf("List() = %v, want an error", objects)
	}
	if _, err := f.KeepsVersions(ctx); err == nil {
		t.Error("KeepsVersions() passed, want an error")
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a method made the folder again: %v", err)
	}
}

func TestListRemovesAnOldTemporaryFile(t *testing.T) {
	for _, prefix := range []string{"", "live/", "archive/", "keys/"} {
		t.Run(prefix, func(t *testing.T) {
			dir := t.TempDir()
			f := newFolder(t, dir)
			folder := "live"
			if prefix != "" {
				folder = prefix[:len(prefix)-1]
			}
			if err := f.Put(t.Context(), folder+"/a", []byte("whole")); err != nil {
				t.Fatal(err)
			}
			tmp := filepath.Join(dir, folder, ".a.0123456789abcdef")
			if err := os.WriteFile(tmp, []byte("abandoned put"), 0o600); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(tmp, old, old); err != nil {
				t.Fatal(err)
			}
			// An old hidden file with another name is no temporary file of Put.
			keep := filepath.Join(dir, folder, ".notes")
			if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(keep, old, old); err != nil {
				t.Fatal(err)
			}
			objects, err := f.List(t.Context(), prefix)
			if err != nil || len(objects) != 1 || objects[0].Key != folder+"/a" {
				t.Errorf("List(%q) = %v, %v, want only the whole object", prefix, objects, err)
			}
			if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the old temporary file remains: %v", err)
			}
			if body, err := os.ReadFile(keep); err != nil || string(body) != "keep" {
				t.Errorf("List changed another hidden file: %q, %v", body, err)
			}
		})
	}
}

func TestListKeepsAYoungTemporaryFile(t *testing.T) {
	for _, prefix := range []string{"", "live/"} {
		t.Run(prefix, func(t *testing.T) {
			dir := t.TempDir()
			f := newFolder(t, dir)
			if err := os.Mkdir(filepath.Join(dir, "live"), 0o700); err != nil {
				t.Fatal(err)
			}
			tmp := filepath.Join(dir, "live", ".a.0123456789abcdef")
			if err := os.WriteFile(tmp, []byte("active put"), 0o600); err != nil {
				t.Fatal(err)
			}
			young := time.Now().Add(-30 * time.Minute)
			if err := os.Chtimes(tmp, young, young); err != nil {
				t.Fatal(err)
			}
			if objects, err := f.List(t.Context(), prefix); err != nil || len(objects) != 0 {
				t.Errorf("List(%q) = %v, %v, want no object", prefix, objects, err)
			}
			if body, err := os.ReadFile(tmp); err != nil || string(body) != "active put" {
				t.Errorf("List changed the young temporary file: %q, %v", body, err)
			}
		})
	}
}
