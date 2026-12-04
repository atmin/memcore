package store

import (
	"strings"
	"testing"
)

func TestFolder(t *testing.T) {
	tests := []struct{ level, folder string }{
		{"", ""},
		{"dev/app", "dev/app"},
		{"bin", "+bin"},
		{"Bin", "+Bin"},
		{"dev/notes", "dev/+notes"},
		{"+tmp", "++tmp"},
		{".git", "+.git"},
		{"README.md", "+README.md"},
		{"work/skills/web", "work/+skills/web"},
		{".config", ".config"},
	}
	for _, tt := range tests {
		if got := Folder(tt.level); got != tt.folder {
			t.Errorf("Folder(%q) = %q, want %q", tt.level, got, tt.folder)
		}
		if got, ok := LevelOf(tt.folder); !ok || got != tt.level {
			t.Errorf("LevelOf(%q) = %q, %v; want %q, true", tt.folder, got, ok, tt.level)
		}
	}
	for _, folder := range []string{"bin", "Notes", ".git", "+foo", "dev/+app", "dev/memories"} {
		if got, ok := LevelOf(folder); ok {
			t.Errorf("LevelOf(%q) = %q, true; want no level", folder, got)
		}
	}
}

func topicDoc(name, description string) string {
	return "---\nname: " + name + "\ndescription: \"" + description + "\"\n---\n\nAn old body.\n"
}

func TestRenderTopicFromBytes(t *testing.T) {
	ix := Index{Level: "dev", Topic: "dev/memories/stedo", Lines: []Line{
		{Kind: KindTopics, Name: "cost/", Path: "dev/memories/stedo/cost/README.md", Text: "Read when you measure a query."},
		{Kind: KindMemories, Name: "b", Path: "dev/memories/stedo/b.md", Text: "Read when you test b."},
	}}
	const want = "---\nname: stedo\ndescription: Read when you query Stedo.\n---\n\n# memories/stedo in ~/dev\n\n## Topics\n\n" +
		"- [cost/](cost/README.md): Read when you measure a query.\n" +
		"\n## Memories\n\n- [b](b.md): Read when you test b.\n"
	tests := []struct {
		name, readme, want string
	}{
		{"a frontmatter in another form", topicDoc("stedo", "Read when you query Stedo."), want},
		{"no frontmatter", "No frontmatter.\n", strings.SplitN(want, "\n\n", 2)[1]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := RenderTopicFrom([]byte(tt.readme), ix)
			if err != nil || got != tt.want {
				t.Errorf("RenderTopicFrom = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	if _, err := RenderTopicFrom([]byte("---\nname: bad\ndescription: [unclosed\n---\n"), ix); err == nil {
		t.Error("RenderTopicFrom of a malformed frontmatter: no error, want one")
	}
}
