package main

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// versionFlag sets the version of a build. The release workflow passes the same flag, with the tag as the version.
const versionFlag = "-X github.com/atmin/memcore/internal/commands.Version="

func TestVersionLdflags(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "memcore")
	build := exec.Command("go", "build", "-o", bin, "-ldflags", versionFlag+"v9.9.9", ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "HOME", "MEMCORE_HOME", "MEMCORE_PORT", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "CLAUDE_CODE_SESSION_ID":
			continue
		}
		env = append(env, kv)
	}
	home := t.TempDir()
	cmd := exec.Command(bin, "version")
	cmd.Env = append(env, "HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "memcore v9.9.9") {
		t.Errorf("memcore version: %v, output %q, want memcore v9.9.9", err, out)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("memcore version wrote %d entries into HOME", len(entries))
	}
}

func TestWorkingDir(t *testing.T) {
	fails := func() (string, error) { return "", errors.New("getwd: no such file or directory") }
	works := func() (string, error) { return "/work", nil }
	tests := []struct {
		name    string
		args    []string
		getwd   func() (string, error)
		want    string
		wantErr bool
	}{
		{"hook", []string{"tool"}, fails, "", false},
		{"orient", nil, fails, "", true},
		{"hook", []string{"prompt"}, fails, "", true},
		{"hook", []string{"tool"}, works, "/work", false},
		{"orient", nil, works, "/work", false},
	}
	for _, tt := range tests {
		got, err := workingDir(tt.name, tt.args, tt.getwd)
		if got != tt.want || (err != nil) != tt.wantErr {
			t.Errorf("workingDir(%q, %q) = %q, %v, want %q and an error: %v", tt.name, tt.args, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestUsage(t *testing.T) {
	var b bytes.Buffer
	usage(&b)
	out := b.String()
	if !strings.HasPrefix(out, "usage: memcore <command> [arguments]\n") {
		t.Errorf("usage = %q, want the line of the form first", out)
	}
	rows := map[string]string{}
	for _, row := range strings.Split(out, "\n") {
		if f := strings.Fields(row); len(f) > 0 {
			rows[f[0]] = row
		}
	}
	for _, name := range []string{"show", "history", "post", "wait", "help", "version", "init", "join"} {
		if _, ok := rows[name]; !ok {
			t.Errorf("the usage has no row of %s:\n%s", name, out)
		}
	}
	for _, name := range []string{"hook", "sync", "serve", "push", "inbox", "drop", "recover", "snapshot"} {
		if row, ok := rows[name]; ok {
			t.Errorf("the usage names %s: %q", name, row)
		}
	}
	if !strings.Contains(rows["show"], "Prints a document, an index, or an old version of a document from the store. It prints each head of a document in conflict.") {
		t.Errorf("the row of show = %q, want its sentences", rows["show"])
	}
}

// gitCalls returns the position of each call in file that runs git: exec.Command, exec.CommandContext or
// exec.LookPath with the argument "git", and each use of store.Git.
func gitCalls(fset *token.FileSet, file *ast.File) []token.Position {
	var found []token.Position
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok && pkg.Name == "store" && n.Sel.Name == "Git" {
				found = append(found, fset.Position(n.Pos()))
			}
		case *ast.CallExpr:
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "exec" || !slices.Contains([]string{"Command", "CommandContext", "LookPath"}, sel.Sel.Name) {
				return true
			}
			for _, arg := range n.Args {
				if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING && lit.Value == `"git"` {
					found = append(found, fset.Position(n.Pos()))
				}
			}
		}
		return true
	})
	return found
}

// TestNoCodeRunsGit checks that no Go file under cmd/ or internal/ runs git, tests included. Only
// cmd/memcore/release_test.go runs git, for the scripts of the release that push the Homebrew tap.
func TestNoCodeRunsGit(t *testing.T) {
	t.Run("the calls that run git", func(t *testing.T) {
		src := "package x\n\nfunc a() {\n\texec.CommandContext(\n\t\tctx,\n\t\t\"git\",\n\t)\n\texec.Command(\"git\", \"status\")\n" +
			"\texec.LookPath(\"git\")\n\tstore.Git(dir)\n\texec.Command(\"go\", \"git\")\n\texec.Command(\"go\")\n}\n"
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "x.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		var lines []int
		for _, p := range gitCalls(fset, file) {
			lines = append(lines, p.Line)
		}
		if want := []int{4, 8, 9, 10, 11}; !slices.Equal(lines, want) {
			t.Errorf("the calls that run git are on lines %v, want %v", lines, want)
		}
	})

	root := filepath.Join("..", "..")
	release := filepath.Join(root, "cmd", "memcore", "release_test.go")
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || path == release {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			for _, p := range gitCalls(fset, file) {
				t.Errorf("%s runs git", p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestGoModHoldsNoWindow checks that the modules of the native window left go.mod.
func TestGoModHoldsNoWindow(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"glaze", "purego"} {
		if strings.Contains(string(data), module) {
			t.Errorf("go.mod names %s:\n%s", module, data)
		}
	}
}
