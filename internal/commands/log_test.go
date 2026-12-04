package commands

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEveryCommandRunsOnTheStore checks that a command runs on the store with no variable set: in MEMCORE_HOME,
// or in ~/.memcore without it.
func TestEveryCommandRunsOnTheStore(t *testing.T) {
	for _, tt := range []struct {
		name string
		home func(home string) string // the value of MEMCORE_HOME, or empty to unset it
	}{
		{"MEMCORE_HOME", func(string) string { return filepath.Join(t.TempDir(), "store") }},
		{"the default folder", func(string) string { return "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := newHome(t)
			dir := tt.home(home)
			t.Setenv("MEMCORE_HOME", dir)
			if dir == "" {
				os.Unsetenv("MEMCORE_HOME")
				dir = filepath.Join(home, ".memcore")
			}
			out, err := run(t, home, "", "orient")
			if err != nil {
				t.Fatalf("orient: %v\n%s", err, out)
			}
			if first, _, _ := strings.Cut(out, "\n"); !strings.Contains(first, tilde(dir)) {
				t.Errorf("orient names no store at %s in its first line %q", tilde(dir), first)
			}
			if e := lastStoreEvent(t, dir); e.Command != "orient" {
				t.Errorf("the use log of the store ends with %+v, want orient", e)
			}
			if out, err := run(t, home, "", "version"); err != nil || out != "memcore dev\n" {
				t.Errorf("version: %v, output %q", err, out)
			}
			if e := lastStoreEvent(t, dir); e.Command != "version" {
				t.Errorf("the use log of the store ends with %+v, want version", e)
			}
		})
	}
}

// TestTheGitCommandsAreUnknown checks that the commands of the git store are gone.
func TestTheGitCommandsAreUnknown(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	for _, name := range []string{"push", "inbox", "drop", "recover", "snapshot"} {
		t.Run(name, func(t *testing.T) {
			if err := Run(Env{Dir: home, In: strings.NewReader(""), Out: &strings.Builder{}, Err: &strings.Builder{}}, name, nil); !errors.Is(err, ErrUnknown) {
				t.Errorf("%s returns %v, want ErrUnknown", name, err)
			}
			if out, err := run(t, home, "", "help", name); err == nil {
				t.Errorf("help %s returns no error:\n%s", name, out)
			}
		})
	}
}

// TestNoHelpNamesTheGitStore checks that the help of each command describes only the store. The text of version
// names the commit of the source of memcore, which is no part of the store.
func TestNoHelpNamesTheGitStore(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	gitWords := regexp.MustCompile(`\b(commit|commits|committed|fold|folds|push|pushes|pushed|inbox)\b|memory repo`)
	texts := map[string]string{}
	list, err := run(t, home, "", "help")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, list)
	}
	texts["the list"] = list
	versionText := ""
	for _, c := range Table() {
		if c.Name == "version" {
			versionText = c.Text()
			continue
		}
		out, err := run(t, home, "", "help", c.Name)
		if err != nil {
			t.Fatalf("help %s: %v\n%s", c.Name, err, out)
		}
		texts[c.Name] = out
	}
	for name, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			if versionText != "" && strings.HasSuffix(line, versionText) {
				continue
			}
			if w := gitWords.FindString(line); w != "" {
				t.Errorf("the help of %s names %q: %q", name, w, line)
			}
		}
	}
}
