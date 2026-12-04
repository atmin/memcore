package commands

import (
	"encoding/json"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// The lines below follow the format of Codex in the plan codex-transcripts. They are written by hand.

// codexMetaLine returns the session_meta line of a Codex session. source is raw JSON.
func codexMetaLine(id, dir, source string) string {
	return `{"timestamp":"2026-11-23T14:37:50.269Z","ordinal":0,"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + dir + `","source":` + source + `}}` + "\n"
}

// codexSaid returns a line of a Codex session in which the person, or the parent of a subagent, says text.
func codexSaid(ordinal int, text string) string {
	b, _ := json.Marshal(map[string]any{
		"timestamp": "2026-11-23T14:38:00.000Z", "ordinal": ordinal, "type": "event_msg",
		"payload": map[string]any{"type": "item_completed", "item": map[string]any{
			"type": "UserMessage", "content": []any{map[string]any{"type": "text", "text": text}},
		}},
	})
	return string(b) + "\n"
}

const codexSpawned = `{"subagent":{"thread_spawn":{"parent_thread_id":"s1","depth":1,"agent_path":"/root/finder"}}}`

// codexPath returns the path of a session file of Codex under the sessions folder.
func codexPath(id string) string {
	return "sessions/2026/11/23/rollout-2026-11-23T14-37-50-" + id + ".jsonl"
}

// writeZstd writes content to dir/rel, compressed with zstd, as Codex compresses an old session.
func writeZstd(t *testing.T, dir, rel, content string) {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	writeT(t, dir, rel, string(enc.EncodeAll([]byte(content), nil)))
}
