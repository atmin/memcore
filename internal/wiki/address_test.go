package wiki

import (
	"strings"
	"testing"
)

func TestAddress(t *testing.T) {
	tests := []struct {
		name, in, want, err string
	}{
		{"no address", "", "/", ""},
		{"a document", "memcore:///dev/memcore/plans/wiki.md", "/dev/memcore/plans/wiki.md", ""},
		{"a path as show takes it", "dev/memcore/plans", "/dev/memcore/plans", ""},
		{"a path with a leading slash", "/dev/memcore/plans", "/dev/memcore/plans", ""},
		{"a path of the scheme", "memcore:///dev/memcore/plans", "/dev/memcore/plans", ""},
		{"the root of the scheme", "memcore:///", "/", ""},
		{"the root with no slash", "memcore://", "/", ""},
		{"the start page", "memcore://app", "/", ""},
		{"the start page with a slash", "memcore://app/", "/", ""},
		{"a path under app", "memcore://app/search?q=wiki", "/-/search?q=wiki", ""},
		{"root history", "memcore://app/history/scope", "/-/history/scope", ""},
		{"folder history", "memcore://app/history/scope/dev/a%20b%25%3F%23/notes/%2523", "/-/history/scope/dev/a%20b%25%3F%23/notes/%2523", ""},
		{"document history", "memcore://app/history/doc/" + strings.Repeat("d", 32), "/-/history/doc/" + strings.Repeat("d", 32), ""},
		{"version history", "memcore://app/history/version/" + strings.Repeat("a", 64), "/-/history/version/" + strings.Repeat("a", 64), ""},
		{"the host app in capitals", "MEMCORE://APP/search", "/-/search", ""},
		{"a top folder named app", "app", "/app", ""},
		{"a top folder named app, with a slash", "/app/notes", "/app/notes", ""},
		{"a document with a space", "memcore:///dev/a%20b.md", "/dev/a%20b.md", ""},
		{"a path with a space", "dev/a b.md", "/dev/a%20b.md", ""},
		{"a path with a mark", "dev/c#?%.md", "/dev/c%23%3F%25.md", ""},
		{"a fragment", "memcore:///dev/a.md#part", "/dev/a.md#part", ""},
		{"another host", "memcore://dev/memcore/plans", "", "memcore:///dev/memcore/plans"},
		{"another host alone", "memcore://notes", "", "memcore:///notes"},
		{"no slashes", "memcore:dev/memcore", "", "memcore:///dev/memcore"},
		{"another scheme", "https://example.com/", "", "https://example.com/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Address(tt.in)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("Address(%q) = %q, %v, want an error that names %s", tt.in, got, err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("Address(%q) = %q, %v, want %q", tt.in, got, err, tt.want)
			}
		})
	}
}
