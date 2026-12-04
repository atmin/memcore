package commands

import (
	"encoding/json"
)

// hookJSON returns the input of a hook of Claude Code, as JSON.
func hookJSON(fields map[string]string) string {
	b, _ := json.Marshal(fields)
	return string(b)
}

// toolJSON returns the input of a hook after a tool call, as JSON. fields hold any other field, such as error.
func toolJSON(event, cwd, tool string, input map[string]string, fields map[string]any) string {
	all := map[string]any{"session_id": "s9", "cwd": cwd, "hook_event_name": event, "tool_name": tool, "tool_input": input}
	for k, v := range fields {
		all[k] = v
	}
	b, _ := json.Marshal(all)
	return string(b)
}
