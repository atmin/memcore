package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// walkAllowed lists the functions that may read a directory without a Tree, as path::symbol, with the reason.
var walkAllowed = map[string]string{
	// The reader itself.
	"internal/store/tree.go": "the reader of the working tree",
	// The folders of Claude Code, which lie outside the memory repo.
	"internal/commands/sqlsetup.go::importStoreAutoMemory": "lists the project folders of Claude Code",
	"internal/commands/sqlsetup.go::importTodo":            "lists the auto-memory of a project of Claude Code",
	"internal/commands/sqlsetup.go::importBlockers":        "lists the auto-memory files of Claude Code",
	"internal/commands/snapshot.go::transcriptFiles":       "lists the transcripts of Claude Code",
	// The folder of Codex, which lies outside the memory repo.
	"internal/commands/snapshot.go::codexFiles": "lists the session files of Codex",
	"internal/readers/claude.go::ProjectDirs":   "finds the directories that a project folder of Claude Code names",
	// Other directories.
	"internal/commands/sqlimport.go::importTree":       "walks a tree for the SQLite store, with no git, by the ignore list of init",
	"internal/commands/sqlarchive.go::listTranscripts": "walks a folder of transcripts for the archive, which lies outside the memory repo",
	"internal/commands/sqlexport.go::checkEmpty":       "checks the folder that an export writes into",
	"internal/commands/sqlfiles.go::removeUnwanted":    "cleans the folder files of the SQLite store, which memcore writes",
	"internal/commands/sqlfiles.go::linkScripts":       "reads ~/.local/bin, to remove the links of the SQLite store",
	// The reads of a named path, which find the spelling of a path that a caller names.
	"internal/commands/reads.go::spelling":  "reads a named path, to find its spelling on disk",
	"internal/commands/paths.go::exactCase": "reads a named path, to check its case on disk",
}

// walk is a call that reads a directory, in a declaration of a file.
type walk struct {
	symbol string // path::name of the declaration that holds the call
	call   string // such as os.ReadDir
	pos    token.Position
}

// walksIn returns the calls that read a directory in each declaration of a file, rel its path in the repo. A
// package-level variable counts as a declaration, by its name.
func walksIn(fset *token.FileSet, file *ast.File, rel string) []walk {
	calls := map[string][]string{"os": {"ReadDir"}, "filepath": {"WalkDir", "Walk", "Glob"}, "fs": {"WalkDir"}}
	var found []walk
	inspect := func(symbol string, node ast.Node) {
		ast.Inspect(node, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && slices.Contains(calls[pkg.Name], sel.Sel.Name) {
					found = append(found, walk{rel + "::" + symbol, pkg.Name + "." + sel.Sel.Name, fset.Position(sel.Pos())})
				}
			}
			return true
		})
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			inspect(d.Name.Name, d)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if v, ok := spec.(*ast.ValueSpec); ok && len(v.Names) > 0 {
					inspect(v.Names[0].Name, v)
				}
			}
		}
	}
	return found
}

// TestNoWalkWithoutTree keeps every walk of a tree of documents on Tree. A walk
// outside the allowed list fails the test.
func TestNoWalkWithoutTree(t *testing.T) {
	t.Run("a function and a package-level variable", func(t *testing.T) {
		src := "package x\n\nfunc a() { os.ReadDir(\".\") }\n\nvar scan = func(repo string) { filepath.WalkDir(repo, nil) }\n"
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "x.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, w := range walksIn(fset, file, "x.go") {
			got = append(got, w.symbol+" "+w.call)
		}
		if want := []string{"x.go::a os.ReadDir", "x.go::scan filepath.WalkDir"}; !slices.Equal(got, want) {
			t.Errorf("walks = %q, want %q", got, want)
		}
	})

	root := filepath.Join("..", "..")
	used := map[string]bool{}
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				return err
			}
			for _, w := range walksIn(fset, file, rel) {
				switch {
				case walkAllowed[rel] != "":
					used[rel] = true
				case walkAllowed[w.symbol] != "":
					used[w.symbol] = true
				default:
					t.Errorf("%s: %s in %s walks without the reader: use store.Tree", w.pos, w.call, w.symbol)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for entry := range walkAllowed {
		if !used[entry] {
			t.Errorf("the allowed list names %s, which walks no directory: remove the entry", entry)
		}
	}
}
