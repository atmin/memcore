package store

import (
	"reflect"
	"strings"
	"testing"
)

func TestPosts(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []Post
	}{
		{
			name: "no post",
			in:   "---\ndescription: Read never.\n---\n\n# A note\n\nSome text.\n",
		},
		{
			name: "one post",
			in:   "# A note\n\n## 1 - fable - 2026-11-28 09:05\n\nA question.\n",
			want: []Post{{Number: 1, Author: "fable", Time: "2026-11-28 09:05", Line: 2}},
		},
		{
			name: "addressees",
			in:   "## 2 - fable - 2026-11-28 09:05 - to astra, atmin\n",
			want: []Post{{Number: 2, Author: "fable", Time: "2026-11-28 09:05", To: []string{"astra", "atmin"}}},
		},
		{
			name: "re",
			in:   "text\n## 3 - astra - 2026-11-28 23:59 - re 2\n",
			want: []Post{{Number: 3, Author: "astra", Time: "2026-11-28 23:59", Re: 2, Line: 1}},
		},
		{
			name: "both",
			in:   "## 10 - gpt-6 - 2026-01-01 00:00 - to fable - re 9\nanswer\n",
			want: []Post{{Number: 10, Author: "gpt-6", Time: "2026-01-01 00:00", To: []string{"fable"}, Re: 9}},
		},
		{
			name: "a heading of level 3",
			in:   "### 1 - fable - 2026-11-28 09:05\n",
		},
		{
			name: "a wrong date",
			in:   "## 1 - fable - 2026-13-28 09:05\n## 2 - fable - 2026-11-28 24:05\n## 3 - fable - 2026-11-28\n",
		},
		{
			name: "a number 0",
			in:   "## 0 - fable - 2026-11-28 09:05\n## 01 - fable - 2026-11-28 09:05\n",
		},
		{
			name: "an upper case author",
			in:   "## 1 - Fable - 2026-11-28 09:05\n## 2 - fable - 2026-11-28 09:05 - to Astra\n",
		},
		{
			name: "text after the heading form",
			in:   "## 1 - fable - 2026-11-28 09:05 and more\n## 2 - fable - 2026-11-28 09:05 - to astra - re 1 \n## 3 - fable - 2026-11-28 09:05 - re 1 - to astra\n",
		},
		{
			name: "two posts with one number",
			in:   "## 1 - fable - 2026-11-28 09:05\n\nOne.\n\n## 1 - astra - 2026-11-28 09:06\n\nTwo.\n",
			want: []Post{
				{Number: 1, Author: "fable", Time: "2026-11-28 09:05"},
				{Number: 1, Author: "astra", Time: "2026-11-28 09:06", Line: 4},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Posts(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Posts() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestPostHeading(t *testing.T) {
	tests := []struct {
		post Post
		want string
	}{
		{Post{Number: 1, Author: "fable", Time: "2026-11-28 09:05"}, "## 1 - fable - 2026-11-28 09:05"},
		{Post{Number: 2, Author: "astra", Time: "2026-11-28 09:06", To: []string{"fable"}}, "## 2 - astra - 2026-11-28 09:06 - to fable"},
		{Post{Number: 3, Author: "fable", Time: "2026-11-28 09:07", Re: 2}, "## 3 - fable - 2026-11-28 09:07 - re 2"},
		{Post{Number: 41, Author: "atmin", Time: "2026-11-29 10:00", To: []string{"fable", "astra"}, Re: 40}, "## 41 - atmin - 2026-11-29 10:00 - to fable, astra - re 40"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			got := tt.post.Heading()
			if got != tt.want {
				t.Fatalf("Heading() = %q, want %q", got, tt.want)
			}
			back := Posts(got)
			if len(back) != 1 || !reflect.DeepEqual(back[0], tt.post) {
				t.Errorf("Posts(%q) = %#v, want %#v", got, back, tt.post)
			}
		})
	}
}

func TestValidParticipant(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"fable", true},
		{"gpt-6-astra", true},
		{"a1", true},
		{strings.Repeat("a", 32), true},
		{strings.Repeat("a", 33), false},
		{"", false},
		{"Fable", false},
		{"-fable", false},
		{"fable-", false},
		{"fa--ble", false},
		{"fa ble", false},
		{"fa_ble", false},
		{"fáble", false},
	}
	for _, tt := range tests {
		if got := ValidParticipant(tt.name); got != tt.want {
			t.Errorf("ValidParticipant(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}
