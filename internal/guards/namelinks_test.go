package guards

import "testing"

func TestNameLinks(t *testing.T) {
	resolve := func(name string) (string, bool) {
		if name == "fact" {
			return "/work/memories/fact.md", true
		}
		return "", false
	}
	tests := []struct{ in, want string }{
		{"See [[fact]].", "See [fact](</work/memories/fact.md>)."},
		{"See [[ fact ]] and [[fact]].", "See [fact](</work/memories/fact.md>) and [fact](</work/memories/fact.md>)."},
		{"See [[nobody]].", "See [[nobody]]."},
		{"Code `[[fact]]` stays.", "Code `[[fact]]` stays."},
		{"```\n[[fact]]\n```\n", "```\n[[fact]]\n```\n"},
	}
	for _, tt := range tests {
		if got := NameLinks(tt.in, resolve); got != tt.want {
			t.Errorf("NameLinks(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
