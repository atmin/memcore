package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
