package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/readers"
	"github.com/klauspost/compress/zstd"
)

// transcriptsRef is the branch of the snapshots, which memcore never checks out and never pushes.
const transcriptsRef = "refs/heads/transcripts"

// snapshotState is the state of snapshots, .git/memcore/snapshot.json.
type snapshotState struct {
	Time  string                 `json:"time,omitempty"` // the time of the last snapshot
	Files map[string]sourceState `json:"files"`          // each source file at its last snapshot, by its absolute path
}

// sourceState is a source file as the last snapshot read it.
type sourceState struct {
	Size    int64 `json:"size"`
	ModTime int64 `json:"mtime"`             // in nanoseconds
	Partial bool  `json:"partial,omitempty"` // its last line had no newline
}

// source is one transcript to snapshot: its file, and the names of its path on the branch.
type source struct {
	file     string
	folder   string   // the project folder, as Claude Code names it
	rest     []string // the names below the folder: the session file, or the session, subagents and the file
	subagent bool
	codex    bool // a session file of Codex, whose path on the branch comes from its content
}

// branchPath is the path of a transcript on the branch. The project folder becomes its digest. Claude Code
// writes each character of a directory that is not a letter or a digit as -. So no check of the name can
// find every secret in it. The header of the transcript keeps the directory, redacted.
func (s source) branchPath() string {
	parts := []string{"claude", digest(s.folder)}
	for _, r := range s.rest {
		if r == "subagents" {
			parts = append(parts, r)
		} else {
			parts = append(parts, safeName(r))
		}
	}
	return path.Join(parts...)
}

// transcriptFiles lists the transcripts under src: <folder>/<session>.jsonl, and <folder>/<session>/subagents/<file>.jsonl.
func transcriptFiles(src string) ([]source, error) {
	folders, err := os.ReadDir(src)
	if err != nil {
		return nil, fmt.Errorf("read the transcripts in %s: %w", src, err)
	}
	var sources []source
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		dir := filepath.Join(src, folder.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("read the transcripts in %s: %w", dir, err)
		}
		for _, e := range entries {
			switch {
			case e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".jsonl"):
				sources = append(sources, source{file: filepath.Join(dir, e.Name()), folder: folder.Name(), rest: []string{e.Name()}})
			case e.IsDir():
				subs, err := os.ReadDir(filepath.Join(dir, e.Name(), "subagents"))
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return nil, fmt.Errorf("read the subagents of %s: %w", e.Name(), err)
				}
				for _, sub := range subs {
					if sub.Type().IsRegular() && strings.HasSuffix(sub.Name(), ".jsonl") {
						sources = append(sources, source{
							file: filepath.Join(dir, e.Name(), "subagents", sub.Name()), folder: folder.Name(),
							rest: []string{e.Name(), "subagents", sub.Name()}, subagent: true,
						})
					}
				}
			}
		}
	}
	return sources, nil
}

// codexBranchPath is the path of a transcript of Codex on the branch. Codex moves and renames a session file, so
// the path comes from the content. The directory becomes its digest, because a directory can hide a secret from
// the scanner. A main session is codex/<project>/<session id>.jsonl, and a subagent is
// codex/<project>/<parent id>/subagents/<session id>.jsonl.
func codexBranchPath(sess readers.CodexSession) string {
	project := digest(sess.Dir)
	if sess.Parent == "" {
		return path.Join("codex", project, safeName(sess.ID+".jsonl"))
	}
	return path.Join("codex", project, safeName(sess.Parent), "subagents", safeName(sess.ID+".jsonl"))
}

// codexFiles lists the session files of Codex: each .jsonl or .jsonl.zst file under <dir>/sessions at any depth,
// and in <dir>/archived_sessions. A missing folder gives no file.
func codexFiles(dir string) ([]source, error) {
	var sources []source
	sessions := filepath.Join(dir, "sessions")
	err := filepath.WalkDir(sessions, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == sessions && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if d.Type().IsRegular() && isCodexSession(d.Name()) {
			sources = append(sources, source{file: p, codex: true})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the sessions of Codex in %s: %w", sessions, err)
	}
	archived := filepath.Join(dir, "archived_sessions")
	entries, err := os.ReadDir(archived)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the sessions of Codex in %s: %w", archived, err)
	}
	for _, e := range entries {
		if e.Type().IsRegular() && isCodexSession(e.Name()) {
			sources = append(sources, source{file: filepath.Join(archived, e.Name()), codex: true})
		}
	}
	return sources, nil
}

// isCodexSession reports whether a file name is a session of Codex, plain or compressed.
func isCodexSession(name string) bool {
	return strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst")
}

// openCodex opens a session file of Codex. It reads a .jsonl.zst file through a zstd decoder, and Close closes both.
func openCodex(file string) (io.ReadCloser, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, fmt.Errorf("read the session %s: %w", file, err)
	}
	if !strings.HasSuffix(file, ".zst") {
		return f, nil
	}
	dec, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("decompress %s: %w", file, err)
	}
	return zstdFile{dec, f}, nil
}

// zstdFile is a compressed file that a zstd decoder reads.
type zstdFile struct {
	dec  *zstd.Decoder
	file *os.File
}

func (z zstdFile) Read(p []byte) (int, error) { return z.dec.Read(p) }

func (z zstdFile) Close() error {
	z.dec.Close()
	return z.file.Close()
}

// codexImports returns the ids of the sessions that Codex imported from Claude Code, from
// <dir>/external_agent_session_imports.json. A missing file gives an empty set.
func codexImports(dir string) (map[string]bool, error) {
	ids := map[string]bool{}
	b, err := os.ReadFile(filepath.Join(dir, "external_agent_session_imports.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return ids, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the imports of Codex: %w", err)
	}
	var file struct {
		Records []struct {
			ImportedThreadID string `json:"imported_thread_id"`
		} `json:"records"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, fmt.Errorf("read the imports of Codex: %w", err)
	}
	for _, r := range file.Records {
		if r.ImportedThreadID != "" {
			ids[r.ImportedThreadID] = true
		}
	}
	return ids, nil
}

// safeName returns the name of a file for the transcripts branch. A name that may hold a secret becomes
// redacted- and its digest. So it shows nothing of the secret, and two names stay apart.
func safeName(name string) string {
	if len(guards.Secrets(name)) == 0 {
		return name
	}
	safe := "redacted-" + digest(name)
	if strings.HasSuffix(name, ".jsonl") {
		safe += ".jsonl"
	}
	return safe
}

// digest returns 32 hex digits of the hash of a name.
func digest(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])[:32]
}

// count writes a number with its noun, as "1 transcript", "2 transcripts" or "2 memories".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	if stem, ok := strings.CutSuffix(noun, "y"); ok {
		return fmt.Sprintf("%d %sies", n, stem)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
