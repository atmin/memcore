package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/archive"
)

// openArchive opens an archive in a new temporary folder of the store, and closes it at the end of the test.
func openArchive(t *testing.T) (*archive.Archive, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "memcore")
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, dir
}

// passOK runs one archive pass, and fails the test on an error.
func passOK(t *testing.T, a *archive.Archive, claude, codex string) archiveReport {
	t.Helper()
	r, err := archivePass(a, claude, codex)
	if err != nil {
		t.Fatalf("archive pass: %v", err)
	}
	return r
}

// archived returns the transcripts that id selects, with their lines, and fails the test on an error.
func archived(t *testing.T, a *archive.Archive, id string) map[string][]archive.Line {
	t.Helper()
	ts, err := a.Transcripts(id)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]archive.Line{}
	for _, tr := range ts {
		lines, err := a.Lines(tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		out[tr.Key] = lines
	}
	return out
}

// textsOf returns the text of each line.
func textsOf(lines []archive.Line) []string {
	var out []string
	for _, l := range lines {
		out = append(out, l.Text)
	}
	return out
}

// appendT appends text to the file at path.
func appendT(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// lockOut takes the right to read from file. It skips the test under root, who reads it anyway.
func lockOut(t *testing.T, file string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads a file without the right to read")
	}
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
}

// pathHash returns the hash under which the archive keeps the state of the source file at path.
func pathHash(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])
}

const shopFolder = "-work-shop"

// shopKey is the key of the session s1 of Claude Code in the project /work/shop.
var shopKey = "claude/" + digest(shopFolder) + "/s1.jsonl"

func TestThePassArchivesAClaudeSession(t *testing.T) {
	a, _ := openArchive(t)
	projects := t.TempDir()
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits.")+said("s1", "/work/shop", "Squash before a push."))
	r := passOK(t, a, projects, "")
	if r != (archiveReport{transcripts: 1, lines: 2}) {
		t.Errorf("the pass reports %+v, want 1 transcript and 2 lines", r)
	}
	ts, err := a.Transcripts("s1")
	if err != nil || len(ts) != 1 {
		t.Fatalf("the transcripts of s1 are %+v, %v, want one", ts, err)
	}
	want := archive.Header{Agent: "claude", Session: "s1", Dir: "/work/shop"}
	if ts[0].Key != shopKey || ts[0].Header != want {
		t.Errorf("the transcript is %+v, want the key %s and the header %+v", ts[0], shopKey, want)
	}
	lines := archived(t, a, "s1")[shopKey]
	if len(lines) != 2 || lines[0] != (archive.Line{Time: "2026-11-04T10:00:00Z", Who: "you", Text: "Use small commits."}) {
		t.Errorf("the lines are %+v", lines)
	}
}

func TestThePassArchivesACodexSession(t *testing.T) {
	a, _ := openArchive(t)
	codex := t.TempDir()
	writeT(t, codex, codexPath("c1"), codexMetaLine("c1", "/work/shop", `"exec"`)+codexSaid(1, "Review the commit."))
	writeZstd(t, codex, codexPath("z1")+".zst", codexMetaLine("z1", "/work/shop", `"vscode"`)+codexSaid(1, "An old session."))
	if r := passOK(t, a, "", codex); r != (archiveReport{transcripts: 2, lines: 2}) {
		t.Errorf("the pass reports %+v, want 2 transcripts and 2 lines", r)
	}
	ts, err := a.Transcripts("c1")
	if err != nil || len(ts) != 1 {
		t.Fatalf("the transcripts of c1 are %+v, %v, want one", ts, err)
	}
	if want := "codex/" + digest("/work/shop") + "/c1.jsonl"; ts[0].Key != want || ts[0].Source != "exec" || ts[0].Agent != "codex" {
		t.Errorf("the transcript is %+v, want the key %s and the source exec", ts[0], want)
	}
	if got := textsOf(archived(t, a, "z1")["codex/"+digest("/work/shop")+"/z1.jsonl"]); !reflect.DeepEqual(got, []string{"An old session."}) {
		t.Errorf("the compressed session holds %v", got)
	}
}

func TestThePassArchivesASubagent(t *testing.T) {
	a, _ := openArchive(t)
	projects, codex := t.TempDir(), t.TempDir()
	writeT(t, projects, shopFolder+"/s1/subagents/agent-a1.jsonl",
		`{"type":"user","timestamp":"t","isSidechain":true,"sessionId":"s1","agentId":"a1","cwd":"/work/shop","message":{"role":"user","content":"Find the config."}}`+"\n")
	writeT(t, codex, codexPath("a2"), codexMetaLine("a2", "/work/shop", codexSpawned)+codexSaid(1, "Count the files."))
	passOK(t, a, projects, codex)
	claudeKey := "claude/" + digest(shopFolder) + "/s1/subagents/agent-a1.jsonl"
	codexKey := "codex/" + digest("/work/shop") + "/s1/subagents/a2.jsonl"
	for id, want := range map[string]archive.Transcript{
		"a1": {Key: claudeKey, Header: archive.Header{Agent: "claude", Session: "a1", Parent: "s1", Dir: "/work/shop"}, Lines: 1},
		"a2": {Key: codexKey, Header: archive.Header{Agent: "codex", Session: "a2", Parent: "s1", Dir: "/work/shop"}, Lines: 1},
	} {
		ts, err := a.Transcripts(id)
		if err != nil || len(ts) != 1 {
			t.Fatalf("the transcripts of %s are %+v, %v, want one", id, ts, err)
		}
		want.ID = ts[0].ID
		if ts[0] != want {
			t.Errorf("the transcript of %s is %+v, want %+v", id, ts[0], want)
		}
		if lines := archived(t, a, id)[want.Key]; len(lines) != 1 || lines[0].Who != "parent" {
			t.Errorf("the lines of %s are %+v, want one line of the parent", id, lines)
		}
	}
}

func TestThePassSkipsAnUnchangedFile(t *testing.T) {
	a, _ := openArchive(t)
	projects := t.TempDir()
	file := filepath.Join(projects, shopFolder, "s1.jsonl")
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits."))
	passOK(t, a, projects, "")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	// The same size and the same time: the pass must not read the file, so it never sees the new text.
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use LARGE commits."))
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if r := passOK(t, a, projects, ""); r != (archiveReport{}) {
		t.Errorf("the pass reports %+v, want nothing", r)
	}
	if got := textsOf(archived(t, a, "s1")[shopKey]); !reflect.DeepEqual(got, []string{"Use small commits."}) {
		t.Errorf("the transcript holds %v, want the first text only", got)
	}
}

func TestThePassAppendsTheNewLines(t *testing.T) {
	a, _ := openArchive(t)
	projects := t.TempDir()
	file := filepath.Join(projects, shopFolder, "s1.jsonl")
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits."))
	passOK(t, a, projects, "")
	appendT(t, file, said("s1", "/work/shop", "Squash before a push.")+said("s1", "/work/shop", "Tag the release."))
	if r := passOK(t, a, projects, ""); r != (archiveReport{transcripts: 1, lines: 2}) {
		t.Errorf("the pass reports %+v, want 1 transcript and 2 lines", r)
	}
	got := archived(t, a, "s1")
	if len(got) != 1 || !reflect.DeepEqual(textsOf(got[shopKey]), []string{"Use small commits.", "Squash before a push.", "Tag the release."}) {
		t.Errorf("the transcripts are %v, want one with three lines", got)
	}
}

func TestThePassLeavesAnIncompleteLine(t *testing.T) {
	a, _ := openArchive(t)
	projects := t.TempDir()
	file := filepath.Join(projects, shopFolder, "s1.jsonl")
	last := said("s1", "/work/shop", "Tag the release.")
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits.")+last[:20])
	passOK(t, a, projects, "")
	if got := textsOf(archived(t, a, "s1")[shopKey]); !reflect.DeepEqual(got, []string{"Use small commits."}) {
		t.Fatalf("the transcript holds %v, want the complete line only", got)
	}
	if st, ok, err := a.SourceFile(pathHash(file)); err != nil || !ok || !st.Partial {
		t.Errorf("the state of the file is %+v, %v, %v, want it partial", st, ok, err)
	}
	appendT(t, file, last[20:])
	if r := passOK(t, a, projects, ""); r != (archiveReport{transcripts: 1, lines: 1}) {
		t.Errorf("the pass reports %+v, want 1 line", r)
	}
	if got := textsOf(archived(t, a, "s1")[shopKey]); !reflect.DeepEqual(got, []string{"Use small commits.", "Tag the release."}) {
		t.Errorf("the transcript holds %v, want both lines", got)
	}
}

func TestAFileThatNoLongerExtendsIsASecondTranscript(t *testing.T) {
	a, _ := openArchive(t)
	projects := t.TempDir()
	file := filepath.Join(projects, shopFolder, "s1.jsonl")
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits.")+said("s1", "/work/shop", "Squash."))
	passOK(t, a, projects, "")
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits.")+said("s1", "/work/shop", "Rebase."))
	if r := passOK(t, a, projects, ""); r != (archiveReport{transcripts: 1, lines: 2}) {
		t.Errorf("the pass reports %+v, want a second transcript of 2 lines", r)
	}
	got := archived(t, a, "s1")
	if len(got) != 2 || !reflect.DeepEqual(textsOf(got[shopKey]), []string{"Use small commits.", "Squash."}) {
		t.Fatalf("the transcripts are %v, want the first one unchanged and a second", got)
	}
	appendT(t, file, said("s1", "/work/shop", "Push."))
	passOK(t, a, projects, "")
	got = archived(t, a, "s1")
	if len(got) != 2 {
		t.Fatalf("the transcripts are %v, want two", got)
	}
	for key, lines := range got {
		if key != shopKey && !reflect.DeepEqual(textsOf(lines), []string{"Use small commits.", "Rebase.", "Push."}) {
			t.Errorf("the second transcript %s holds %v, want it extended", key, textsOf(lines))
		}
	}
	// A changed header counts as a change that no longer extends.
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/barn", "Use small commits.")+said("s1", "/work/barn", "Rebase.")+said("s1", "/work/barn", "Push."))
	passOK(t, a, projects, "")
	if got := archived(t, a, "s1"); len(got) != 3 {
		t.Errorf("after a change of the directory, the transcripts are %v, want three", got)
	}
}

func TestAFailedPassReadsTheFileAgain(t *testing.T) {
	a, _ := openArchive(t)
	projects := t.TempDir()
	file := filepath.Join(projects, shopFolder, "s1.jsonl")
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits."))
	passOK(t, a, projects, "")
	before, _, err := a.SourceFile(pathHash(file))
	if err != nil {
		t.Fatal(err)
	}
	appendT(t, file, said("s1", "/work/shop", "Squash before a push."))
	lockOut(t, file)
	if _, err := archivePass(a, projects, ""); err == nil {
		t.Fatal("the pass over an unreadable file succeeded, want an error")
	}
	if after, _, _ := a.SourceFile(pathHash(file)); after != before {
		t.Errorf("a failed pass changed the state to %+v, want %+v", after, before)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := passOK(t, a, projects, ""); r != (archiveReport{transcripts: 1, lines: 1}) {
		t.Errorf("the next pass reports %+v, want the new line", r)
	}
}

func TestTheArchiveHoldsNoPathOfASourceFile(t *testing.T) {
	a, dir := openArchive(t)
	projects, codex := t.TempDir(), t.TempDir()
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits."))
	writeT(t, codex, codexPath("c1"), codexMetaLine("c1", "/work/shop", `"vscode"`)+codexSaid(1, "Review the commit."))
	passOK(t, a, projects, codex)
	for _, file := range []string{filepath.Join(projects, shopFolder, "s1.jsonl"), filepath.Join(codex, filepath.FromSlash(codexPath("c1")))} {
		if _, ok, err := a.SourceFile(pathHash(file)); err != nil || !ok {
			t.Errorf("the archive holds no state under the hash of %s: %v", filepath.Base(file), err)
		}
	}
	a.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{projects, codex, shopFolder, "rollout-"} {
			if bytes.Contains(b, []byte(p)) {
				t.Errorf("the file %s holds the path %s of a source file", e.Name(), p)
			}
		}
	}
}

func TestThePassSkipsACodexImportOfClaude(t *testing.T) {
	a, _ := openArchive(t)
	codex := t.TempDir()
	writeT(t, codex, codexPath("i1"), codexMetaLine("i1", "/work/shop", `"vscode"`)+codexSaid(1, "Imported from Claude Code."))
	writeT(t, codex, "external_agent_session_imports.json", `{"records":[{"imported_thread_id":"i1","source":"claude"}]}`)
	if r := passOK(t, a, "", codex); r != (archiveReport{}) {
		t.Errorf("the pass reports %+v, want nothing", r)
	}
	if got := archived(t, a, "i1"); len(got) != 0 {
		t.Errorf("the archive holds %v, want no import of Claude Code", got)
	}
}

func TestThePassReadsAFileWithoutATranscriptOnce(t *testing.T) {
	a, _ := openArchive(t)
	projects, codex := t.TempDir(), t.TempDir()
	writeT(t, projects, shopFolder+"/e1.jsonl", `{"type":"user","sessionId":"e1","isMeta":true,"message":{"content":"meta"}}`+"\n")
	writeT(t, codex, codexPath("i1"), codexMetaLine("i1", "/work/shop", `"vscode"`)+codexSaid(1, "Imported from Claude Code."))
	writeT(t, codex, "external_agent_session_imports.json", `{"records":[{"imported_thread_id":"i1","source":"claude"}]}`)
	passOK(t, a, projects, codex)
	files := []string{filepath.Join(projects, shopFolder, "e1.jsonl"), filepath.Join(codex, filepath.FromSlash(codexPath("i1")))}
	for _, file := range files {
		if st, ok, err := a.SourceFile(pathHash(file)); err != nil || !ok || st.Key != "" {
			t.Errorf("the state of %s is %+v, %v, %v, want one with no key", filepath.Base(file), st, ok, err)
		}
		// A read of the file now fails, so a second pass that reads it fails.
		lockOut(t, file)
	}
	passOK(t, a, projects, codex)
}

func TestThePassRedactsASecret(t *testing.T) {
	a, dir := openArchive(t)
	projects := t.TempDir()
	// The token is built from parts, so no scanner takes this file for a leak.
	token := "Bearer\t" + "Abcd" + "1234efgh"
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/"+token, "the header is "+token))
	passOK(t, a, projects, "")
	ts, err := a.Transcripts("s1")
	if err != nil || len(ts) != 1 {
		t.Fatalf("the transcripts of s1 are %+v, %v, want one", ts, err)
	}
	if strings.Contains(ts[0].Dir, "1234efgh") || !strings.Contains(ts[0].Dir, "[secret:bearer-token]") {
		t.Errorf("the directory is %q, want the token redacted", ts[0].Dir)
	}
	if got := textsOf(archived(t, a, "s1")[ts[0].Key]); len(got) != 1 || strings.Contains(got[0], "1234efgh") || !strings.Contains(got[0], "[secret:bearer-token]") {
		t.Errorf("the text is %v, want the token redacted", got)
	}
	a.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if b := readT(t, filepath.Join(dir, e.Name())); strings.Contains(b, "1234efgh") {
			t.Errorf("the file %s holds the token", e.Name())
		}
	}
}

func TestThePassReportsABrokenCompressedFileAfterTheOthers(t *testing.T) {
	a, _ := openArchive(t)
	projects, codex := t.TempDir(), t.TempDir()
	writeT(t, codex, codexPath("z1")+".zst", "no zstd at all")
	writeT(t, projects, shopFolder+"/s1.jsonl", said("s1", "/work/shop", "Use small commits."))
	r, err := archivePass(a, projects, codex)
	var ae *archiveError
	if !errors.As(err, &ae) || ae.class != "read" {
		t.Fatalf("the pass returned %v, want an error of the class read", err)
	}
	if r != (archiveReport{transcripts: 1, lines: 1}) {
		t.Errorf("the pass reports %+v, want the other file", r)
	}
	broken := filepath.Join(codex, filepath.FromSlash(codexPath("z1")+".zst"))
	if _, ok, _ := a.SourceFile(pathHash(broken)); ok {
		t.Error("the broken file got a state, want none so the next pass reads it again")
	}
	writeZstd(t, codex, codexPath("z1")+".zst", codexMetaLine("z1", "/work/shop", `"vscode"`)+codexSaid(1, "An old session."))
	if r := passOK(t, a, projects, codex); r != (archiveReport{transcripts: 1, lines: 1}) {
		t.Errorf("the next pass reports %+v, want the repaired file", r)
	}
}

// trimmedT returns a trimmed transcript with the header h and one line of the person for each text.
func trimmedT(t *testing.T, h archive.Header, texts ...string) string {
	t.Helper()
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(h); err != nil {
		t.Fatal(err)
	}
	for _, text := range texts {
		if err := enc.Encode(archive.Line{Time: "2026-11-04T10:00:00Z", Who: "you", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

// shopHeader is the header of the session s1 of Claude Code in the project /work/shop.
var shopHeader = archive.Header{Agent: "claude", Session: "s1", Dir: "/work/shop"}

// branchFolder returns a new folder in the layout of the transcripts branch: a session and its subagent of Claude
// Code, and a session of Codex.
func branchFolder(t *testing.T) string {
	t.Helper()
	folder := t.TempDir()
	writeT(t, folder, shopKey, trimmedT(t, shopHeader, "Use small commits.", "Squash before a push."))
	writeT(t, folder, "claude/"+digest(shopFolder)+"/s1/subagents/agent-a1.jsonl",
		trimmedT(t, archive.Header{Agent: "claude", Session: "a1", Parent: "s1", Dir: "/work/shop"}, "Find the config."))
	writeT(t, folder, "codex/"+digest("/work/shop")+"/c1.jsonl",
		trimmedT(t, archive.Header{Agent: "codex", Session: "c1", Dir: "/work/shop", Source: "exec"}, "Review the commit."))
	return folder
}

// importTranscriptsT imports the transcripts of folder into the archive of the store in dir, fails the test on an
// error, and returns what the import printed.
func importTranscriptsT(t *testing.T, folder string) string {
	t.Helper()
	out, err := run(t, folder, "", "import", "--transcripts", folder)
	if err != nil {
		t.Fatalf("import --transcripts: %v\n%s", err, out)
	}
	return out
}

// storeArchive opens the archive of the store in dir, and closes it at the end of the test.
func storeArchive(t *testing.T, dir string) *archive.Archive {
	t.Helper()
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func TestImportReadsTheTranscriptsBranch(t *testing.T) {
	dir := storeEnv(t)
	out := importTranscriptsT(t, branchFolder(t))
	for label, want := range map[string]int{"transcripts with new lines": 3, "new lines": 4, "unchanged transcripts": 0, "skipped keys with a secret": 0} {
		if got := reportCount(t, out, label); got != want {
			t.Errorf("the report counts %s: %d, want %d\n%s", label, got, want, out)
		}
	}
	a := storeArchive(t, dir)
	for id, want := range map[string]archive.Transcript{
		"s1": {Key: shopKey, Header: shopHeader, Lines: 2},
		"a1": {Key: "claude/" + digest(shopFolder) + "/s1/subagents/agent-a1.jsonl", Header: archive.Header{Agent: "claude", Session: "a1", Parent: "s1", Dir: "/work/shop"}, Lines: 1},
		"c1": {Key: "codex/" + digest("/work/shop") + "/c1.jsonl", Header: archive.Header{Agent: "codex", Session: "c1", Dir: "/work/shop", Source: "exec"}, Lines: 1},
	} {
		ts, err := a.Transcripts(id)
		if err != nil || len(ts) != 1 {
			t.Fatalf("the transcripts of %s are %+v, %v, want one", id, ts, err)
		}
		want.ID = ts[0].ID
		if ts[0] != want {
			t.Errorf("the transcript of %s is %+v, want %+v", id, ts[0], want)
		}
	}
	if got := textsOf(archived(t, a, "s1")[shopKey]); !reflect.DeepEqual(got, []string{"Use small commits.", "Squash before a push."}) {
		t.Errorf("the lines of s1 are %v", got)
	}
}

func TestImportOfTranscriptsTwiceChangesNothing(t *testing.T) {
	dir := storeEnv(t)
	folder := branchFolder(t)
	importTranscriptsT(t, folder)
	out := importTranscriptsT(t, folder)
	if reportCount(t, out, "new lines") != 0 || reportCount(t, out, "unchanged transcripts") != 3 {
		t.Errorf("a second import reports\n%s\nwant no new line and three unchanged transcripts", out)
	}
	a := storeArchive(t, dir)
	if got := archived(t, a, "s1"); len(got) != 1 || len(got[shopKey]) != 2 {
		t.Errorf("after a second import, the transcripts of s1 are %v", got)
	}
}

func TestImportAfterThePassExtendedATranscriptChangesNothing(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	shopSession(t, home, "Use small commits.", "Squash before a push.", "Tag the release.")
	a := storeArchive(t, dir)
	passOK(t, a, filepath.Join(home, ".claude", "projects"), "")
	out := importTranscriptsT(t, branchFolder(t))
	if got := reportCount(t, out, "unchanged transcripts"); got != 1 {
		t.Errorf("the import reports %d unchanged transcripts, want the one that the pass extended\n%s", got, out)
	}
	got := archived(t, a, "s1")
	if len(got) != 1 || !reflect.DeepEqual(textsOf(got[shopKey]), []string{"Use small commits.", "Squash before a push.", "Tag the release."}) {
		t.Errorf("the transcripts of s1 are %v, want the one of the pass", got)
	}
}

func TestImportSkipsAKeyWithASecret(t *testing.T) {
	dir := storeEnv(t)
	folder := t.TempDir()
	// The token is built from parts, so no scanner takes this file for a leak.
	token := "Bearer\t" + "Abcd" + "1234efgh"
	writeT(t, folder, "claude/p/"+token+".jsonl", trimmedT(t, archive.Header{Agent: "claude", Session: "k1"}, "A line."))
	out := importTranscriptsT(t, folder)
	if got := reportCount(t, out, "skipped keys with a secret"); got != 1 {
		t.Errorf("the report counts %d skipped keys, want 1\n%s", got, out)
	}
	if strings.Contains(out, "1234efgh") || strings.Contains(out, "Abcd") {
		t.Errorf("the report names the key:\n%s", out)
	}
	if got := archived(t, storeArchive(t, dir), "k1"); len(got) != 0 {
		t.Errorf("the archive holds %v, want no transcript of a key with a secret", got)
	}
}

func TestThePassExtendsAnImportedTranscript(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	importTranscriptsT(t, branchFolder(t))
	shopSession(t, home, "Use small commits.", "Squash before a push.", "Tag the release.")
	a := storeArchive(t, dir)
	if r := passOK(t, a, filepath.Join(home, ".claude", "projects"), ""); r != (archiveReport{transcripts: 1, lines: 1}) {
		t.Errorf("the pass reports %+v, want one new line", r)
	}
	got := archived(t, a, "s1")
	if len(got) != 1 || !reflect.DeepEqual(textsOf(got[shopKey]), []string{"Use small commits.", "Squash before a push.", "Tag the release."}) {
		t.Errorf("the transcripts of s1 are %v, want the imported one extended", got)
	}
}

func TestThePassExtendsAnImportedSecondTranscript(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	folder := t.TempDir()
	second := strings.TrimSuffix(shopKey, ".jsonl") + ".0a1b2c3d.jsonl" // a key with a hash of git, as snapshot names it
	writeT(t, folder, shopKey, trimmedT(t, shopHeader, "Use small commits.", "Squash."))
	writeT(t, folder, second, trimmedT(t, shopHeader, "Use small commits.", "Rebase."))
	importTranscriptsT(t, folder)
	shopSession(t, home, "Use small commits.", "Rebase.", "Push.")
	a := storeArchive(t, dir)
	if r := passOK(t, a, filepath.Join(home, ".claude", "projects"), ""); r != (archiveReport{transcripts: 1, lines: 1}) {
		t.Errorf("the pass reports %+v, want one new line", r)
	}
	got := archived(t, a, "s1")
	if len(got) != 2 || !reflect.DeepEqual(textsOf(got[second]), []string{"Use small commits.", "Rebase.", "Push."}) || len(got[shopKey]) != 2 {
		t.Errorf("the transcripts of s1 are %v, want the imported second one extended", got)
	}
}

func TestImportRedactsTheHeader(t *testing.T) {
	dir := storeEnv(t)
	folder := t.TempDir()
	// The token is built from parts, so no scanner takes this file for a leak.
	token := "Bearer\t" + "Abcd" + "1234efgh"
	writeT(t, folder, "claude/p/s1.jsonl", trimmedT(t, archive.Header{Agent: "claude", Session: "s1", Parent: "p " + token, Dir: "/work/" + token}, "A line."))
	importTranscriptsT(t, folder)
	ts, err := storeArchive(t, dir).Transcripts("s1")
	if err != nil || len(ts) != 1 {
		t.Fatalf("the transcripts of s1 are %+v, %v, want one", ts, err)
	}
	for _, field := range []string{ts[0].Dir, ts[0].Parent} {
		if strings.Contains(field, "1234efgh") || !strings.Contains(field, "[secret:bearer-token]") {
			t.Errorf("a field of the header is %q, want the token redacted", field)
		}
	}
}

func TestHelpOfImportNamesTheFlag(t *testing.T) {
	home := newHome(t)
	storeEnv(t)
	for _, args := range [][]string{{"help", "import"}, {"help"}, {"orient"}} {
		out, err := run(t, home, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !strings.Contains(out, "--transcripts <dir>") {
			t.Errorf("%v names no flag --transcripts:\n%s", args, out)
		}
	}
}

func TestImportOfDocumentsIsUnchanged(t *testing.T) {
	storeEnv(t)
	tree := t.TempDir()
	writeT(t, tree, "memory/memories/fact.md", memoryText("fact", "Read when you need a fact.", "A fact."))
	out := importT(t, tree)
	if got := reportCount(t, out, "first versions"); got != 1 {
		t.Errorf("an import of a tree reports %d first versions, want 1\n%s", got, out)
	}
	if _, err := run(t, tree, "", "import", tree, "--transcripts"); err == nil {
		t.Error("an import with a tree and a flag without its folder succeeded")
	}
}

func TestImportOfTranscriptsWritesNoDocument(t *testing.T) {
	dir := storeEnv(t)
	importTranscriptsT(t, branchFolder(t))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := strings.TrimSuffix(strings.TrimSuffix(e.Name(), "-wal"), "-shm"); name != "archive.db" && name != storeLogFile {
			t.Errorf("the store folder holds %s after an import of transcripts, want only archive.db and the use log", e.Name())
		}
	}
}

func TestImportOfTranscriptsRedacts(t *testing.T) {
	dir := storeEnv(t)
	folder := t.TempDir()
	// The token is built from parts, so no scanner takes this file for a leak.
	token := "Bearer\t" + "Abcd" + "1234efgh"
	writeT(t, folder, "claude/p/s1.jsonl", trimmedT(t, archive.Header{Agent: "claude", Session: "s1"}, "the header is "+token))
	importTranscriptsT(t, folder)
	got := archived(t, storeArchive(t, dir), "s1")
	if lines := got["claude/p/s1.jsonl"]; len(lines) != 1 || strings.Contains(lines[0].Text, "1234efgh") || !strings.Contains(lines[0].Text, "[secret:bearer-token]") {
		t.Errorf("the transcripts are %v, want the token redacted", got)
	}
}

func TestImportRefusesAFolderWithoutTranscripts(t *testing.T) {
	dir := storeEnv(t)
	empty := t.TempDir()
	writeT(t, empty, "memory/memories/fact.md", memoryText("fact", "Read when you need a fact.", "A fact."))
	agents := t.TempDir()
	mkdirT(t, filepath.Join(agents, "claude", "p"))
	mkdirT(t, filepath.Join(agents, "codex"))
	writeT(t, agents, "claude/p/notes.txt", "no transcript")
	for _, folder := range []string{empty, filepath.Join(empty, "missing"), agents} {
		if out, err := run(t, empty, "", "import", "--transcripts", folder); err == nil {
			t.Errorf("an import of %s succeeded, want an error\n%s", filepath.Base(folder), out)
		}
	}
	for _, name := range []string{"memory.db", "archive.db"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("a refused import wrote %s", name)
		}
	}
}

func TestImportOfAnUnreadableFolderNamesNoSecret(t *testing.T) {
	storeEnv(t)
	folder := branchFolder(t)
	// The token is built from parts, so no scanner takes this file for a leak.
	token := "Bearer\t" + "Abcd" + "1234efgh"
	locked := mkdirT(t, filepath.Join(folder, "claude", token))
	lockOut(t, locked)
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	out, err := run(t, folder, "", "import", "--transcripts", folder)
	if err == nil {
		t.Fatalf("an import with a folder that fails to read succeeded\n%s", out)
	}
	if text := out + err.Error(); strings.Contains(text, "1234efgh") || strings.Contains(text, "Abcd") {
		t.Errorf("the import names the secret of a path:\n%s", text)
	}
}
