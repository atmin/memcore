package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeWikiApp makes the application of the wiki testable on one machine, with the switch set. A fake osacompile
// writes a bundle as the real one does, with the source as its script, and fakes of codesign and xdg-mime record
// their arguments. The fake memcore records its arguments and the variables of the store. It returns the home, the
// folder of the records, and the folder of the store.
func fakeWikiApp(t *testing.T, system string) (home, calls, store string) {
	t.Helper()
	home, _ = fakeApp(t, system, 0)
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	store = sqlEnv(t)
	t.Setenv("MEMCORE_PORT", "")
	calls = t.TempDir()
	bin := t.TempDir()
	exe := filepath.Join(bin, "memcore")
	writeExec(t, exe, "#!/bin/sh\nprintf '%s\\n' \"$*\" \"${MEMCORE_STORE-unset}\" \"${MEMCORE_HOME-unset}\" \"${MEMCORE_PORT-unset}\" \"$PATH\" > \"$HOME/ran\"\n")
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
	exe0, osa0, sign0, mime0 := appExecutable, osacompile, codesign, xdgMime
	appExecutable = func() (string, error) { return exe, nil }
	osacompile, codesign, xdgMime = osa, sign, mime
	t.Cleanup(func() { appExecutable, osacompile, codesign, xdgMime = exe0, osa0, sign0, mime0 })
	return home, calls, store
}

func TestBundleClaimsScheme(t *testing.T) {
	home, calls, _ := fakeWikiApp(t, "darwin")
	if out, err := run(t, home, "", "ui", "--install"); err != nil {
		t.Fatalf("ui --install: %v\n%s", err, out)
	}
	app := filepath.Join(home, "Applications", "memcore.app")
	plist := readT(t, filepath.Join(app, "Contents", "Info.plist"))
	for _, want := range []string{
		"<key>CFBundleExecutable</key><string>applet</string>",
		"<key>CFBundleURLSchemes</key>\n\t\t\t<array><string>memcore</string></array>",
		"<key>CFBundleTypeRole</key><string>Viewer</string>",
		"<key>LSUIElement</key><true/>",
		"<key>CFBundleIconFile</key><string>memcore</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("Info.plist holds no %s:\n%s", want, plist)
		}
	}
	if got := plistID([]byte(plist)); got != appID {
		t.Errorf("Info.plist names %q, want %s", got, appID)
	}
	script := readT(t, filepath.Join(app, "Contents", "Resources", "Scripts", "main.scpt"))
	for _, want := range []string{"on run", "on open location", "Contents/Resources/launch"} {
		if !strings.Contains(script, want) {
			t.Errorf("the script of the applet holds no %q:\n%s", want, script)
		}
	}
	if icns := readT(t, filepath.Join(app, "Contents", "Resources", "memcore.icns")); !strings.HasPrefix(icns, "icns") {
		t.Error("memcore.icns is no icon")
	}
	// codesign signs the bundle in its temporary folder, before the move into place.
	if got := readT(t, filepath.Join(calls, "codesign")); !strings.HasPrefix(got, "--force --sign - "+filepath.Dir(app)+"/") || !strings.HasSuffix(got, "/memcore.app\n") || strings.Count(got, "\n") != 1 {
		t.Errorf("codesign got %q, want one ad hoc signature of the new memcore.app", got)
	}
	// A second install replaces the applet, and --uninstall removes it.
	if out, err := run(t, home, "", "ui", "--install"); err != nil {
		t.Fatalf("a second ui --install: %v\n%s", err, out)
	}
	if entries, _ := os.ReadDir(filepath.Dir(app)); len(entries) != 1 {
		t.Errorf("%s holds %d entries, want only memcore.app", filepath.Dir(app), len(entries))
	}
	if out, err := run(t, home, "", "ui", "--uninstall"); err != nil || !strings.Contains(out, "Removed") {
		t.Errorf("ui --uninstall = %q, %v", out, err)
	}
	if _, err := os.Stat(app); !os.IsNotExist(err) {
		t.Errorf("memcore.app stays after ui --uninstall: %v", err)
	}
}

func TestDesktopClaimsScheme(t *testing.T) {
	home, calls, _ := fakeWikiApp(t, "linux")
	if out, err := run(t, home, "", "ui", "--install"); err != nil {
		t.Fatalf("ui --install: %v\n%s", err, out)
	}
	data := filepath.Join(home, ".local", "share")
	launch := filepath.Join(data, "memcore", "launch")
	entry := readT(t, filepath.Join(data, "applications", "memcore.desktop"))
	for _, want := range []string{"\nExec=" + desktopExec(launch) + " %u\n", "\nMimeType=x-scheme-handler/memcore;\n"} {
		if !strings.Contains(entry, want) {
			t.Errorf("the desktop entry holds no %q:\n%s", want, entry)
		}
	}
	if got, want := readT(t, filepath.Join(calls, "xdg-mime")), "default memcore.desktop x-scheme-handler/memcore\n"; got != want {
		t.Errorf("xdg-mime got %q, want %q", got, want)
	}
	// The fake xdg-mime writes nothing, so the test writes the lists that a real one, or an old one, writes.
	lists := map[string]string{
		filepath.Join(home, ".config", "mimeapps.list"):      "[Default Applications]\ntext/html=firefox.desktop\nx-scheme-handler/memcore=memcore.desktop\n\n[Added Associations]\nx-scheme-handler/memcore=memcore.desktop;other.desktop;\n\n[Removed Associations]\nx-scheme-handler/memcore=third.desktop\n",
		filepath.Join(data, "applications", "mimeapps.list"): "[Default Applications]\nx-scheme-handler/memcore=memcore.desktop\n",
	}
	want := map[string]string{
		filepath.Join(home, ".config", "mimeapps.list"):      "[Default Applications]\ntext/html=firefox.desktop\n\n[Added Associations]\nx-scheme-handler/memcore=other.desktop;\n\n[Removed Associations]\nx-scheme-handler/memcore=third.desktop\n",
		filepath.Join(data, "applications", "mimeapps.list"): "[Default Applications]\n",
	}
	for path, text := range lists {
		writeT(t, filepath.Dir(path), filepath.Base(path), text)
	}
	out, err := run(t, home, "", "ui", "--uninstall")
	if err != nil || !strings.Contains(out, "Removed") {
		t.Errorf("ui --uninstall = %q, %v", out, err)
	}
	if _, err := os.Stat(launch); !os.IsNotExist(err) {
		t.Errorf("the launcher stays after ui --uninstall: %v", err)
	}
	for path, text := range want {
		if got := readT(t, path); got != text {
			t.Errorf("ui --uninstall left %s as\n%s\nwant\n%s", path, got, text)
		}
		if !strings.Contains(out, "Removed the link of memcore from "+tilde(path)) {
			t.Errorf("ui --uninstall reports no change of %s:\n%s", path, out)
		}
	}
}

// TestWindowClaimsNoScheme checks that the application of the window, without the switch, claims no scheme: the
// window cannot open an address.
func TestWindowClaimsNoScheme(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		home, _ := fakeApp(t, system, 0)
		t.Setenv("CLAUDECODE", "")
		t.Setenv("CLAUDE_CODE_SESSION_ID", "")
		t.Setenv(storeSwitch, "")
		if out, err := run(t, home, "", "ui", "--install"); err != nil {
			t.Fatalf("%s: ui --install: %v\n%s", system, err, out)
		}
		file := filepath.Join(home, "Applications", "memcore.app", "Contents", "Info.plist")
		if system == "linux" {
			file = filepath.Join(home, ".local", "share", "applications", "memcore.desktop")
		}
		if text := readT(t, file); strings.Contains(text, "memcore</string></array>") || strings.Contains(text, "MimeType") {
			t.Errorf("%s: the application of the window claims the scheme:\n%s", system, text)
		}
	}
}

// keepsStore installs the application of the wiki with the variables of the store set, runs its launcher with an
// address and a bare environment, and checks what the fake memcore got.
func keepsStore(t *testing.T, system string, launcher func(home string) string) {
	t.Helper()
	for _, tt := range []struct {
		name, port string
		home       bool
	}{
		{"the switch alone", "", false},
		{"every variable", "6363", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home, _, store := fakeWikiApp(t, system)
			wantHome, wantPort := "unset", "unset"
			if tt.home {
				store = filepath.Join(t.TempDir(), "my store's folder")
				t.Setenv("MEMCORE_HOME", store)
				wantHome = store
			} else {
				t.Setenv("MEMCORE_HOME", "")
			}
			if tt.port != "" {
				t.Setenv("MEMCORE_PORT", tt.port)
				wantPort = tt.port
			}
			if out, err := run(t, home, "", "ui", "--install"); err != nil {
				t.Fatalf("ui --install: %v\n%s", err, out)
			}
			path := launcher(home)
			text := readT(t, path)
			for name, want := range map[string]bool{"MEMCORE_STORE": true, "MEMCORE_HOME": tt.home, "MEMCORE_PORT": tt.port != ""} {
				if strings.Contains(text, "export "+name+"=") != want {
					t.Errorf("the launcher sets %s: %v, want %v\n%s", name, !want, want, text)
				}
			}
			cmd := exec.Command("/bin/sh", path, "memcore:///dev/a b.md")
			cmd.Env = []string{"HOME=" + home}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("run the launcher: %v\n%s", err, out)
			}
			ran := strings.Split(strings.TrimSuffix(readT(t, filepath.Join(home, "ran")), "\n"), "\n")
			want := []string{"ui memcore:///dev/a b.md", "sqlite", wantHome, wantPort, os.Getenv("PATH")}
			if strings.Join(ran, "\n") != strings.Join(want, "\n") {
				t.Errorf("the launcher ran memcore with %q, want %q", ran, want)
			}
		})
	}
}

func TestAppletKeepsStore(t *testing.T) {
	keepsStore(t, "darwin", func(home string) string {
		return filepath.Join(home, "Applications", "memcore.app", "Contents", "Resources", "launch")
	})
}

func TestLauncherKeepsStore(t *testing.T) {
	keepsStore(t, "linux", func(home string) string {
		return filepath.Join(home, ".local", "share", "memcore", "launch")
	})
}
