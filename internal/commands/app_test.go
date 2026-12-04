package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeApp makes the application of the window testable on one machine: the system, the executable that the
// launcher runs, and an lsregister that records its arguments in a file. It returns the home and that file.
func fakeApp(t *testing.T, system string, lsExit int) (home, lsCalls string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MEMCORE_APP_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	// A runner of GitHub Actions sets XDG_CONFIG_HOME, so the test clears it and keeps the lists in its home.
	t.Setenv("XDG_CONFIG_HOME", "")
	bin := t.TempDir()
	// The fake memcore records its arguments and PATH, with shell builtins only.
	exe := filepath.Join(bin, "memcore")
	writeExec(t, exe, "#!/bin/sh\nprintf '%s\\n' \"$*\" \"$PATH\" > \"$HOME/ran\"\n")
	lsCalls = filepath.Join(bin, "lsregister-calls")
	ls := filepath.Join(bin, "lsregister")
	writeExec(t, ls, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+shellQuote(lsCalls)+"\nexit "+string(rune('0'+lsExit))+"\n")
	os0, ls0, exe0 := appOS, lsregister, appExecutable
	appOS, lsregister = system, ls
	appExecutable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { appOS, lsregister, appExecutable = os0, ls0, exe0 })
	fakeAppTools(t, t.TempDir())
	return home, lsCalls
}

// fakeAppTools replaces osacompile, codesign and xdg-mime, so a test of the application runs the same on every
// system. The fake osacompile writes a bundle as the real one does, with the source as its script. Each fake
// records its arguments in a file of its name in calls.
func fakeAppTools(t *testing.T, calls string) {
	t.Helper()
	bin := t.TempDir()
	osa := filepath.Join(bin, "osacompile")
	writeExec(t, osa, `#!/bin/sh
printf '%s\n' "$*" >> `+shellQuote(filepath.Join(calls, "osacompile"))+`
[ "$1" = -o ] || exit 2
mkdir -p "$2/Contents/MacOS" "$2/Contents/Resources/Scripts" || exit 1
printf 'applet\n' > "$2/Contents/MacOS/applet"
printf '<plist><dict><key>CFBundleExecutable</key><string>applet</string></dict></plist>\n' > "$2/Contents/Info.plist"
cp "$3" "$2/Contents/Resources/Scripts/main.scpt"
`)
	sign := filepath.Join(bin, "codesign")
	writeExec(t, sign, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+shellQuote(filepath.Join(calls, "codesign"))+"\n")
	mime := filepath.Join(bin, "xdg-mime")
	writeExec(t, mime, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+shellQuote(filepath.Join(calls, "xdg-mime"))+"\n")
	osa0, sign0, mime0 := osacompile, codesign, xdgMime
	osacompile, codesign, xdgMime = osa, sign, mime
	t.Cleanup(func() { osacompile, codesign, xdgMime = osa0, sign0, mime0 })
}

func writeExec(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestUIUninstall(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	for _, system := range []string{"darwin", "linux"} {
		t.Run(system, func(t *testing.T) {
			home, lsCalls := fakeApp(t, system, 0)
			if out, err := run(t, home, "", "ui", "--install"); err != nil {
				t.Fatalf("ui --install: %v\n%s", err, out)
			}
			// A file of another program in the data folder stays.
			other := filepath.Join(home, ".local", "share", "applications", "other.desktop")
			writeT(t, filepath.Dir(other), "other.desktop", "[Desktop Entry]\n")
			out, err := run(t, home, "", "ui", "--uninstall")
			if err != nil {
				t.Fatalf("ui --uninstall: %v\n%s", err, out)
			}
			var gone []string
			switch system {
			case "darwin":
				app := filepath.Join(home, "Applications", "memcore.app")
				gone = []string{app}
				if got, want := readT(t, lsCalls), "-f "+app+"\n-u "+app+"\n"; got != want {
					t.Errorf("lsregister got %q, want %q", got, want)
				}
			case "linux":
				data := filepath.Join(home, ".local", "share")
				gone = []string{filepath.Join(data, "memcore"), filepath.Join(data, "applications", "memcore.desktop"),
					filepath.Join(data, "icons", "hicolor", "256x256", "apps", "memcore.png")}
			}
			for _, p := range gone {
				if _, err := os.Stat(p); err == nil {
					t.Errorf("%s stays", p)
				}
				if !strings.Contains(out, "Removed "+tilde(p)) {
					t.Errorf("the output names no %s:\n%s", tilde(p), out)
				}
			}
			if _, err := os.Stat(other); err != nil {
				t.Errorf("the desktop entry of another program is gone: %v", err)
			}
			out, err = run(t, home, "", "ui", "--uninstall")
			if err != nil || !strings.Contains(out, "nothing to remove") {
				t.Errorf("a second ui --uninstall: %v\n%s", err, out)
			}
		})
	}
}

func TestUIFlags(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	home, _ := fakeApp(t, "darwin", 0)
	for _, args := range [][]string{{"ui", "--install", "--uninstall"}, {"ui", "--install", "--serve"}, {"ui", "--uninstall", "x"}} {
		if _, err := run(t, home, "", args...); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%q: %v, want a usage error", args, err)
		}
	}
	t.Run("another system", func(t *testing.T) {
		home, _ := fakeApp(t, "windows", 0)
		if _, err := run(t, home, "", "ui", "--install"); err == nil || !strings.Contains(err.Error(), "macOS and Linux") {
			t.Errorf("ui --install on windows: %v", err)
		}
	})
}

func TestDesktopExec(t *testing.T) {
	for _, tt := range []struct{ path, want string }{
		{"/home/a/.local/share/memcore/launch", `"/home/a/.local/share/memcore/launch"`},
		{"/home/a b/launch", `"/home/a b/launch"`},
		{`/home/a"b/launch`, `"/home/a\\"b/launch"`},
		{"/home/a$b/launch", `"/home/a\\$b/launch"`},
		{"/home/a`b/launch", "\"/home/a\\\\`b/launch\""},
		{`/home/a\b/launch`, `"/home/a\\\\b/launch"`},
		{"/home/100%/launch", `"/home/100%%/launch"`},
	} {
		if got := desktopExec(tt.path); got != tt.want {
			t.Errorf("desktopExec(%q) = %s, want %s", tt.path, got, tt.want)
		}
	}
}

func TestPlistID(t *testing.T) {
	for _, tt := range []struct{ name, plist, want string }{
		{"the Info.plist of memcore", fmt.Sprintf(infoPlist, appID, "1.0.0", ""), appID},
		{"a comment", "<plist><dict><!-- <key>CFBundleIdentifier</key><string>re.memco.memcore</string> --></dict></plist>", ""},
		{"a nested dict", "<plist><dict><key>A</key><dict><key>CFBundleIdentifier</key><string>re.memco.memcore</string></dict></dict></plist>", ""},
		{"a key between", "<plist><dict><key>CFBundleIdentifier</key><key>B</key><string>re.memco.memcore</string></dict></plist>", ""},
		{"not XML", "{}", ""},
	} {
		if got := plistID([]byte(tt.plist)); got != tt.want {
			t.Errorf("%s: plistID = %q, want %q", tt.name, got, tt.want)
		}
	}
}
