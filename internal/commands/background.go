package commands

import (
	"slices"
	"strings"
)

// backgroundEnv returns the environment of background work: env, a list of NAME=value, without the variables
// that name the session of an agent. The work belongs to no session, so the use log does not count it as one.
func backgroundEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains([]string{"CLAUDE_CODE_SESSION_ID", "CLAUDECODE", "CODEX_THREAD_ID"}, name) {
			out = append(out, kv)
		}
	}
	return out
}
