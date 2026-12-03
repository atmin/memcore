package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
// rest, and then returns the counts with an error of the class read.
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
				failed = &archiveError{"read", ce.err}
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
