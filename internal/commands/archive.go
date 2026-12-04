package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/readers"
)

// archiveReport counts what one archive pass added: the transcripts that got lines, and the lines.
type archiveReport struct {
	transcripts int
	lines       int
}

// archiveError is an error of the archive pass with its class: open, read or store. The line of sync.log names only
// the class, because the text of an error can name a source file.
type archiveError struct {
	class string
	err   error
}

func (e *archiveError) Error() string { return e.err.Error() }
func (e *archiveError) Unwrap() error { return e.err }

// archivePass appends the new lines of each source file to the archive a. claude is a folder in the layout of
// ~/.claude/projects, and codex is the folder of Codex. An empty folder skips that agent. It skips a file whose size
// and time equal its state in the archive. It trims a changed file whole, with the redaction of a snapshot, and
// appends its lines with the new state of the file in one transaction. So a pass that fails keeps the old state, and
// the next pass reads the file again. A compressed file of Codex that fails stops no other file: the pass reads the
// rest, and then returns the counts with an error of the class read, which readEvery accepts.
func archivePass(a *archive.Archive, claude, codex string) (archiveReport, error) {
	var r archiveReport
	var sources []source
	var err error
	if claude != "" {
		if sources, err = transcriptFiles(claude); err != nil {
			return r, &archiveError{"read", err}
		}
	}
	imports := map[string]bool{}
	if codex != "" {
		more, err := codexFiles(codex)
		if err != nil {
			return r, &archiveError{"read", err}
		}
		sources = append(sources, more...)
		if imports, err = codexImports(codex); err != nil {
			return r, &archiveError{"read", err}
		}
	}
	var failed error // the first compressed file that failed
	for _, s := range sources {
		added, err := archiveFile(a, s, imports)
		var ce *compressedError
		if errors.As(err, &ce) {
			if failed == nil {
				failed = &archiveError{"read", ce}
			}
			continue
		}
		if err != nil {
			return r, err
		}
		if added > 0 {
			r.transcripts++
			r.lines += added
		}
	}
	return r, failed
}

// compressedError is the error of a compressed file of Codex, which stops no other file.
type compressedError struct{ err error }

func (e *compressedError) Error() string { return e.err.Error() }
func (e *compressedError) Unwrap() error { return e.err }

// readEvery reports whether a pass that returned err read every source file: it returned no error, or only the
// error of a compressed file of Codex.
func readEvery(err error) bool {
	var ce *compressedError
	return err == nil || errors.As(err, &ce)
}

// archiveFile appends the new lines of the source file s to the archive a, and returns how many it added. imports
// holds the sessions that Codex imported from Claude Code. A compressed file of Codex that fails gives a
// *compressedError, and gets no state, so the next pass reads it again.
func archiveFile(a *archive.Archive, s source, imports map[string]bool) (int, error) {
	compressed := s.codex && strings.HasSuffix(s.file, ".zst")
	file, err := filepath.Abs(s.file)
	if err != nil {
		return 0, &archiveError{"read", fmt.Errorf("find the source file: %w", err)}
	}
	info, err := os.Stat(file)
	if err != nil && compressed {
		return 0, &compressedError{fmt.Errorf("read a compressed session: %w", err)}
	}
	if err != nil {
		return 0, &archiveError{"read", fmt.Errorf("read a source file: %w", err)}
	}
	sum := sha256.Sum256([]byte(file))
	state := archive.SourceFile{PathHash: hex.EncodeToString(sum[:]), Size: info.Size(), MTime: info.ModTime().UnixNano()}
	prev, ok, err := a.SourceFile(state.PathHash)
	if err != nil {
		return 0, &archiveError{"store", err}
	}
	if ok && prev.Size == state.Size && prev.MTime == state.MTime {
		return 0, nil
	}
	var f io.ReadCloser
	if s.codex {
		f, err = openCodex(file)
	} else {
		f, err = os.Open(file)
	}
	if err != nil && compressed {
		return 0, &compressedError{fmt.Errorf("read a compressed session: %w", err)}
	}
	if err != nil {
		return 0, &archiveError{"read", fmt.Errorf("read a source file: %w", err)}
	}
	var trimmed bytes.Buffer
	var stats readers.TrimStats
	key := ""
	opts := readers.TrimOptions{Redact: guards.Redact, Subagent: s.subagent}
	if s.codex {
		var sess readers.CodexSession
		sess, stats, err = readers.TrimCodex(f, &trimmed, opts)
		if imports[sess.ID] {
			trimmed.Reset() // a session that Codex imported from Claude Code, whose own transcript the archive holds
		}
		key = codexBranchPath(sess)
	} else {
		stats, err = readers.Trim(f, &trimmed, opts)
		key = s.branchPath()
	}
	f.Close()
	if err != nil && compressed {
		return 0, &compressedError{fmt.Errorf("decompress a session: %w", err)}
	}
	if err != nil {
		return 0, &archiveError{"read", fmt.Errorf("trim a source file: %w", err)}
	}
	state.Partial = stats.Partial && !compressed // a compressed file has no line that is still being written
	if trimmed.Len() == 0 {
		if err := a.SetSourceFile(state); err != nil {
			return 0, &archiveError{"store", err}
		}
		return 0, nil
	}
	h, lines, err := archive.Parse(trimmed.Bytes())
	if err != nil {
		return 0, &archiveError{"read", err}
	}
	added, err := a.Append(key, h, lines, &state)
	if err != nil {
		return 0, &archiveError{"store", err}
	}
	return added, nil
}

// transcriptReport counts what an import of transcripts did.
type transcriptReport struct {
	transcripts int // the transcripts that got new lines
	lines       int // the new lines
	unchanged   int // the transcripts whose lines the archive held
	secret      int // the files whose key holds a likely secret
	broken      int // the files that are no trimmed transcript
}

// runImportTranscripts reads the transcripts of a folder in the layout of the transcripts branch into the archive
// of the store, and prints a report. It writes no document, and refuses a folder that holds no transcript.
func runImportTranscripts(env Env, args []string) error {
	root, err := treeArg(env, "import --transcripts", args)
	if err != nil {
		return err
	}
	keys, err := listTranscripts(root)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return inputErrf("%s holds no transcript in a folder claude or codex: import --transcripts takes a folder in the layout of the transcripts branch", root)
	}
	dir, err := storeDir()
	if err != nil {
		return err
	}
	a, err := archive.Open(dir)
	if err != nil {
		return err
	}
	defer a.Close()
	r, err := importTranscripts(a, root, keys)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(env.Out, "transcripts with new lines: %d\nnew lines: %d\nunchanged transcripts: %d\nskipped keys with a secret: %d\nbroken files: %d\n",
		r.transcripts, r.lines, r.unchanged, r.secret, r.broken)
	return err
}

// listTranscripts returns the key of each .jsonl file below the folders claude and codex of root: its path below
// root, with slashes. A missing folder holds none. An error names no path, because a path can hold a secret: it
// names the path below root, redacted.
func listTranscripts(root string) ([]string, error) {
	var keys []string
	for _, agent := range []string{"claude", "codex"} {
		top := filepath.Join(root, agent)
		if info, err := os.Stat(top); err != nil || !info.IsDir() {
			continue
		}
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return importReadError(root, p, err)
			}
			if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return importReadError(root, p, err)
			}
			keys = append(keys, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// importReadError returns the error of a read of the path p below root for the import of transcripts. It names the
// path below root, redacted, and the cause without its path.
func importReadError(root, p string, err error) error {
	rel, rerr := filepath.Rel(root, p)
	if rerr != nil {
		rel = "a file"
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("import the transcripts: read %s: %w", guards.Redact(filepath.ToSlash(rel)), err)
}

// importTranscripts appends each transcript of keys, the paths below root, to the archive a, under its key. It runs
// the redaction again over each text and each field of a header, and skips a key that the redaction changes.
func importTranscripts(a *archive.Archive, root string, keys []string) (transcriptReport, error) {
	var r transcriptReport
	for _, key := range keys {
		if guards.Redact(key) != key {
			r.secret++
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(key))
		b, err := os.ReadFile(p)
		if err != nil {
			return r, importReadError(root, p, err)
		}
		h, lines, err := archive.Parse(b)
		if err != nil {
			r.broken++
			continue
		}
		h = archive.Header{Agent: guards.Redact(h.Agent), Session: guards.Redact(h.Session), Parent: guards.Redact(h.Parent), Dir: guards.Redact(h.Dir), Source: guards.Redact(h.Source)}
		for i := range lines {
			lines[i].Text = guards.Redact(lines[i].Text)
		}
		added, err := a.Append(key, h, lines, nil)
		if err != nil {
			return r, fmt.Errorf("import the transcripts: %w", err)
		}
		if added > 0 {
			r.transcripts++
			r.lines += added
		} else {
			r.unchanged++
		}
	}
	return r, nil
}
