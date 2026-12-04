package commands

import (
	"encoding/json"
)

// said returns a line of a Claude Code transcript in which the person says text, in dir.
func said(session, dir, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "user", "timestamp": "2026-11-04T10:00:00Z", "sessionId": session, "cwd": dir,
		"message": map[string]any{"role": "user", "content": text},
	})
	return string(b) + "\n"
}
