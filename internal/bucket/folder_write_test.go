package bucket

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// This file is in the package bucket, because it replaces writeBody. So it cannot import buckettest.

func TestFolderPutLeavesNoHalfObject(t *testing.T) {
	failHalf := func(f *os.File, body []byte) error {
		if _, err := f.Write(body[:len(body)/2]); err != nil {
			return err
		}
		return errors.New("the disk is full")
	}
	cases := []struct {
		name string
		old  []byte // nil: no object under the key before the put
	}{
		{"a new key", nil},
		{"an existing key", []byte("the old body")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			f, err := NewFolder(dir)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			if c.old != nil {
				if err := f.Put(ctx, "live/a", c.old); err != nil {
					t.Fatal(err)
				}
			}

			saved := writeBody
			writeBody = failHalf
			t.Cleanup(func() { writeBody = saved })
			if err := f.Put(ctx, "live/a", []byte("the new and longer body")); err == nil {
				t.Fatal("Put passed with a write that failed")
			}

			got, err := os.ReadFile(filepath.Join(dir, "live", "a"))
			switch {
			case c.old == nil && !errors.Is(err, os.ErrNotExist):
				t.Errorf("after the failed put, the key holds %q, %v, want no object", got, err)
			case c.old != nil && (err != nil || !bytes.Equal(got, c.old)):
				t.Errorf("after the failed put, the key holds %q, %v, want %q", got, err, c.old)
			}
			entries, err := os.ReadDir(filepath.Join(dir, "live"))
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			want := 0
			if c.old != nil {
				want = 1
			}
			if len(names) != want {
				t.Errorf("the folder live holds %v, want no temporary file", names)
			}
		})
	}
}
