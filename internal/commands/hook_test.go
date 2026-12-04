package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/store"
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

// logLines returns the lines of the use log, as text.
func logLines(t *testing.T, repo string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(store.StateDir(repo), "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// longLevel commits n memories with long descriptions at a level. When n is 30, the print of orient for
// the level passes hookBytes. It returns the paths of the memories.
func longLevel(t *testing.T, repo, level string, n int) []string {
	t.Helper()
	var paths []string
	for i := range n {
		name := fmt.Sprintf("part-%02d", i)
		p := path.Join(store.Folder(level), "memories", name+".md")
		paths = append(paths, p)
		writeT(t, repo, p, memoryText(name, fmt.Sprintf("Read when you change part %d of the shop: the checkout, the cart, the stock, the prices, the taxes, the shipping, the returns, the coupons, the reviews and the photos of each product, in each country where the shop sells.", i), "A fact."))
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "test: a level with long descriptions")
	return paths
}
