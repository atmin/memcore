package commands

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/atmin/memcore/internal/store"
)

// exportT exports the store into a new folder, fails the test on an error, and returns the folder.
func exportT(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "export")
	out, err := run(t, t.TempDir(), "", "export", dst)
	if err != nil {
		t.Fatalf("export: %v\n%s", err, out)
	}
	return dst
}

// exportedFiles returns the path of every file under dir, with its mode.
func exportedFiles(t *testing.T, dir string) map[string]fs.FileMode {
	t.Helper()
	out := map[string]fs.FileMode{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = info.Mode()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// splitFrontmatter returns the frontmatter of a text with its two --- lines, and the text after it. A text
// without a closed frontmatter returns an empty frontmatter.
func splitFrontmatter(text string) (string, string) {
	if !store.HasFrontmatter(text) {
		return "", text
	}
	lines := strings.SplitAfter(text, "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \r\n") == "---" {
			return strings.Join(lines[:i+1], ""), strings.Join(lines[i+1:], "")
		}
	}
	return "", text
}

// sameDocument reports how an exported file differs from its source by the rule of criterion 7 of the import
// plan: for a memory, a plan and a note, the same keys and values of the frontmatter, with an empty session
// list equal to none, and the same text after it; for every other file, the same bytes.
func sameDocument(kind string, src, dst []byte) string {
	if !slices.Contains([]string{"memory", "plan", "note"}, kind) {
		if !bytes.Equal(src, dst) {
			return "the bytes differ"
		}
		return ""
	}
	srcFM, srcText := splitFrontmatter(string(src))
	dstFM, dstText := splitFrontmatter(string(dst))
	if srcText != dstText {
		return "the text after the frontmatter differs"
	}
	if srcFM == "" && dstFM == "" {
		return ""
	}
	a, _, aerr := store.ParseFrontmatter(strings.NewReader(srcFM))
	b, _, berr := store.ParseFrontmatter(strings.NewReader(dstFM))
	if aerr != nil || berr != nil {
		return "a frontmatter does not parse"
	}
	for _, fm := range []*store.Frontmatter{&a, &b} {
		if l, ok := fm.Lists["sessions"]; ok && len(l) == 0 {
			delete(fm.Lists, "sessions")
			fm.Keys = slices.DeleteFunc(fm.Keys, func(k string) bool { return k == "sessions" })
		}
	}
	switch {
	case !reflect.DeepEqual(slices.Sorted(slices.Values(a.Keys)), slices.Sorted(slices.Values(b.Keys))):
		return "the keys differ"
	case !maps.Equal(a.Values, b.Values):
		return "the values differ"
	case !maps.EqualFunc(a.Lists, b.Lists, slices.Equal[[]string]):
		return "the lists differ"
	}
	return ""
}

// exportTree is eachKind with a memory without the key sessions, a memory whose frontmatter has name last
// and sessions first, and a note whose frontmatter starts with a blank line.
var exportTree = append(slices.Clone(eachKind),
	treeFile{"memories/plain.md", "", "memory", "plain", false, "---\nname: plain\ndescription: Read when you need a plain memory.\ntype: user\n---\n\nplain\n"},
	treeFile{"dev/memories/order.md", "dev", "memory", "order", false, "---\nsessions: [claude:3, codex:4]\ndescription: Read when you order keys.\ntype: project\nname: order\n---\nno blank line\n"},
	treeFile{"notes/blank.md", "", "note", "blank", false, "---\n\nname: blank\ndescription: Read when a frontmatter starts with a blank line.\nsessions:\n  - claude:5\n---\n\nblank\n"},
)

func TestExportOfAnImportedTree(t *testing.T) {
	storeEnv(t)
	tree := writeTree(t, exportTree)
	importT(t, tree)

	dst := exportT(t)

	got := exportedFiles(t, dst)
	if len(got) != len(exportTree) {
		t.Errorf("the export holds %d files, want %d: %v", len(got), len(exportTree), slices.Sorted(maps.Keys(got)))
	}
	for _, f := range exportTree {
		mode, ok := got[f.path]
		if !ok {
			t.Errorf("the export has no file %s", f.path)
			continue
		}
		want := fs.FileMode(0o644)
		if f.exec {
			want = 0o755
		}
		if mode.Perm() != want {
			t.Errorf("%s has the mode %v, want %v", f.path, mode.Perm(), want)
		}
		b, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(f.path)))
		if err != nil {
			t.Fatal(err)
		}
		if diff := sameDocument(f.kind, []byte(f.body), b); diff != "" {
			t.Errorf("%s: %s:\n%s\nwant by the rule of the source:\n%s", f.path, diff, b, f.body)
		}
		if f.kind == "memory" || f.kind == "plan" || f.kind == "note" {
			fm, _, err := store.ParseFrontmatter(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			if fm.Keys[0] != "name" {
				t.Errorf("%s: the frontmatter starts with %s, want name", f.path, fm.Keys[0])
			}
			if i := slices.Index(fm.Keys, "sessions"); i >= 0 && i != len(fm.Keys)-1 {
				t.Errorf("%s: sessions is the key %d of %v, want the last", f.path, i, fm.Keys)
			}
		}
	}
	release := readT(t, filepath.Join(dst, "dev/app/plans/release.md"))
	if strings.Contains(release, "sessions") {
		t.Errorf("the export writes the empty session list of release:\n%s", release)
	}
}

func TestImportOfAnExportedTreeWritesNothing(t *testing.T) {
	dir := storeEnv(t)
	importT(t, writeTree(t, exportTree))
	n := versionCount(t, dir)
	dst := exportT(t)

	out := importT(t, dst)

	wantCounts(t, out, map[string]int{"first versions": 0, "new versions": 0, "unchanged files": len(exportTree),
		"skipped files": 0, "kept documents": 0})
	if got := versionCount(t, dir); got != n {
		t.Errorf("the store holds %d versions after the import of the export, want %d", got, n)
	}
}

func TestExportRefusesAFolderWithAFile(t *testing.T) {
	storeEnv(t)
	importT(t, writeTree(t, eachKind))
	dst := t.TempDir()
	writeT(t, dst, "notes/keep.md", "keep\n")

	out, err := run(t, dst, "", "export", dst)

	if err == nil {
		t.Fatalf("export into a folder with a file succeeded:\n%s", out)
	}
	if got := exportedFiles(t, dst); !reflect.DeepEqual(slices.Sorted(maps.Keys(got)), []string{"notes/keep.md"}) {
		t.Errorf("the folder holds %v after the refused export, want only notes/keep.md", slices.Sorted(maps.Keys(got)))
	}
}

func TestExportRefusesAConflict(t *testing.T) {
	dir := storeEnv(t)
	importT(t, writeTree(t, eachKind))
	s := openStoreT(t, dir)
	other, err := s.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "glossary", Body: []byte("# Another glossary\n")})
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "export")

	out, err := run(t, t.TempDir(), "", "export", dst)

	if err == nil {
		t.Fatalf("export of a store with a conflict succeeded:\n%s", out)
	}
	if !strings.Contains(err.Error(), other.ID) || !strings.Contains(err.Error(), "conflict of paths") {
		t.Errorf("the error %q names neither the conflict of paths nor its head %s", err, other.ID)
	}
	if _, err := os.Stat(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused export made its folder, or the check failed: %v", err)
	}
}
