package sqlstore

import (
	"errors"
	"testing"
)

// pathCases are paths of a tree with the level, the kind and the name that each maps to.
var pathCases = []struct {
	path, level, kind, name string
}{
	{"memories/person.md", "", "memory", "person"},
	{"dev/app/memories/payments/fact.md", "dev/app", "memory", "payments/fact"},
	{"dev/app/memories/payments/cards/visa.md", "dev/app", "memory", "payments/cards/visa"},
	{"dev/app/plans/release.md", "dev/app", "plan", "release"},
	{"dev/app/plans/README.md", "dev/app", "plan", "README"},
	{"memories/topic:x.md", "", "memory", "topic:x"},
	{"work/notes/2026/spike.md", "work", "note", "2026/spike"},
	{"dev/app/memories/payments/README.md", "dev/app", "topic", "memories/payments"},
	{"dev/app/memories/payments/cards/README.md", "dev/app", "topic", "memories/payments/cards"},
	{"notes/research/README.md", "", "topic", "notes/research"},
	{"skills/voice/SKILL.md", "", "skill", "voice/SKILL.md"},
	{"dev/skills/build/scripts/check.sh", "dev", "skill", "build/scripts/check.sh"},
	{"dev/skills/build/memories/x.md", "dev", "skill", "build/memories/x.md"},
	{"bin/stack", "", "script", "stack"},
	{"work/bin/helper.py", "work", "script", "helper.py"},
	{"dev/app/conventions.md", "dev/app", "conventions", ""},
	{"glossary.md", "", "glossary", ""},
	{"+bin/memories/fact.md", "bin", "memory", "fact"},
	{"dev/+Notes/notes/x.md", "dev/Notes", "note", "x"},
	{"++tmp/glossary.md", "+tmp", "glossary", ""},
	{"+memories/memories/topic/README.md", "memories", "topic", "memories/topic"},
}

func TestParsePathOfEachKind(t *testing.T) {
	for _, c := range pathCases {
		level, kind, name, err := ParsePath(c.path)
		if err != nil {
			t.Errorf("ParsePath(%q): %v", c.path, err)
			continue
		}
		if level != c.level || kind != c.kind || name != c.name {
			t.Errorf("ParsePath(%q) = %q, %q, %q, want %q, %q, %q", c.path, level, kind, name, c.level, c.kind, c.name)
		}
	}
}

func TestPathOfIsTheInverse(t *testing.T) {
	for _, c := range pathCases {
		p, err := PathOf(c.level, c.kind, c.name)
		if err != nil {
			t.Errorf("PathOf(%q, %q, %q): %v", c.level, c.kind, c.name, err)
			continue
		}
		if p != c.path {
			t.Errorf("PathOf(%q, %q, %q) = %q, want %q", c.level, c.kind, c.name, p, c.path)
		}
		level, kind, name, err := ParsePath(p)
		if err != nil || level != c.level || kind != c.kind || name != c.name {
			t.Errorf("ParsePath(PathOf(%q, %q, %q)) = %q, %q, %q, %v", c.level, c.kind, c.name, level, kind, name, err)
		}
	}
}

func TestParsePathRefuses(t *testing.T) {
	for _, c := range []struct {
		path  string
		index bool // a level index, which ParsePath refuses with ErrLevelIndex
	}{
		{"README.md", true},
		{"dev/app/README.md", true},
		{"+bin/README.md", true},
		{"memories/.md", false},
		{"dev/notes/topic/.md", false},
		{"memories/README.md", false},
		{"notes/README.md", false},
		{"memories/fact.txt", false},
		{"memories/topic", false},
		{"skills/SKILL.md", false},
		{"bin/sub/tool", false},
		{".gitignore", false},
		{".DS_Store", false},
		{"dev/app/notes.txt", false},
		{"bin/memories/fact.md", false},
		{"+tmp/memories/fact.md", false},
		{"dev/Notes/x.md", false},
		{"dev/Conventions.md", false},
		{"", false},
		{"/memories/fact.md", false},
		{"memories//fact.md", false},
		{"memories/../fact.md", false},
		{"./memories/fact.md", false},
		{"memories/fact.md/", false},
	} {
		level, kind, name, err := ParsePath(c.path)
		if err == nil {
			t.Errorf("ParsePath(%q) = %q, %q, %q, want an error", c.path, level, kind, name)
			continue
		}
		if got := errors.Is(err, ErrLevelIndex); got != c.index {
			t.Errorf("ParsePath(%q): errors.Is(%v, ErrLevelIndex) = %v, want %v", c.path, err, got, c.index)
		}
	}
}

func TestPathOfRefuses(t *testing.T) {
	for _, c := range []struct{ level, kind, name string }{
		{"", "memory", ""},
		{"", "plan", ""},
		{"", "note", ""},
		{"", "topic", ""},
		{"", "skill", ""},
		{"", "script", ""},
		{"", "conventions", "conventions"},
		{"dev", "glossary", "glossary"},
		{"", "memory", "README"},
		{"", "note", "topic/README"},
		{"", "memory", "topic/"},
		{"", "memory", "/fact"},
		{"", "memory", "a//b"},
		{"", "memory", "../fact"},
		{"", "topic", "memories"},
		{"", "topic", "plans/topic"},
		{"", "topic", "skills/voice"},
		{"", "skill", "SKILL.md"},
		{"", "script", "sub/tool"},
		{"", "unknown", "fact"},
		{"dev//app", "memory", "fact"},
		{"/dev", "memory", "fact"},
		{"dev/..", "memory", "fact"},
		{"..", "memory", "fact"},
	} {
		if p, err := PathOf(c.level, c.kind, c.name); err == nil {
			t.Errorf("PathOf(%q, %q, %q) = %q, want an error", c.level, c.kind, c.name, p)
		}
	}
}
