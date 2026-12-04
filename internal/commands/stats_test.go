package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/store"
)

// statsNow is the time of the call in the tests of stats.
var statsNow = time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

// ago returns the time of a log line d before statsNow.
func ago(d time.Duration) string {
	return statsNow.Add(-d).Format(time.RFC3339)
}

// setClock makes clock return now for one test.
func setClock(t *testing.T, now time.Time) {
	t.Helper()
	old := clock
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = old })
}

// writeLog replaces the use log of a memory repo with lines.
func writeLog(t *testing.T, repo string, lines ...string) {
	t.Helper()
	text := strings.Join(lines, "\n")
	if text != "" {
		text += "\n"
	}
	if err := os.WriteFile(filepath.Join(store.StateDir(repo), "log.jsonl"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestContextAverages(t *testing.T) {
	for _, c := range []struct {
		name             string
		w                week
		wordsPerPrint    int
		printsPerSession float64
	}{
		{"no print", week{}, 0, 0},
		{"a print of 1.5 words rounds up", week{printed: 3, prints: 2, printers: 1}, 2, 2},
		{"a session that prints twice", week{printed: 1347, prints: 3, printers: 2}, 449, 1.5},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.w.wordsPerPrint(); got != c.wordsPerPrint {
				t.Errorf("words per print = %d, want %d", got, c.wordsPerPrint)
			}
			if got := c.w.printsPerSession(); got != c.printsPerSession {
				t.Errorf("prints per session = %.1f, want %.1f", got, c.printsPerSession)
			}
		})
	}
}

// facts builds the facts of commits for a test: a subject, then changes as "<status> <path>".
func factOf(subject string, changes ...string) fact {
	f := fact{subject: subject}
	for _, c := range changes {
		status, p, _ := strings.Cut(c, " ")
		f.changes = append(f.changes, fileStatus{status, p})
	}
	return f
}
