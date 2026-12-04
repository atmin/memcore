package commands

import (
	"strings"
	"testing"
	"time"
)

// shortPoll shortens the pause of wait for one test.
func shortPoll(t *testing.T) {
	t.Helper()
	was := waitPoll
	waitPoll = 10 * time.Millisecond
	t.Cleanup(func() { waitPoll = was })
}

// waitT runs wait, and fails the test on an error.
func waitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := run(t, dir, "", append([]string{"wait"}, args...)...)
	if err != nil {
		t.Fatalf("wait %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}
