package commands

import (
	"testing"
	"time"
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
