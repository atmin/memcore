package bucket

import (
	"strings"
	"testing"
)

func TestKeyForm(t *testing.T) {
	part128 := strings.Repeat("a", 128)
	part129 := strings.Repeat("a", 129)
	keys := []struct {
		key string
		ok  bool
	}{
		{"live/abc", true},
		{"a/b", true},
		{"x_1/y-2", true},
		{"0/9", true},
		{part128 + "/" + part128, true},
		{"", false},
		{"live", false},
		{"live/", false},
		{"/live", false},
		{"/live/a", false},
		{"live/a/", false},
		{"live/a/b", false},
		{"live//a", false},
		{"live/..", false},
		{"../a", false},
		{"live/.", false},
		{"live/.a", false},
		{"Live/a", false},
		{"live/A", false},
		{"live/a.b", false},
		{"live/a b", false},
		{"live/é", false},
		{"live/a\x00", false},
		{"live\\a/b", false},
		{"live/" + part129, false},
		{part129 + "/a", false},
	}
	for _, c := range keys {
		err := checkKey(c.key)
		if c.ok && err != nil {
			t.Errorf("checkKey(%q) = %v, want no error", c.key, err)
		}
		if !c.ok && err == nil {
			t.Errorf("checkKey(%q) = nil, want an error", c.key)
		}
	}

	prefixes := []struct {
		prefix string
		ok     bool
	}{
		{"", true},
		{"live/", true},
		{part128 + "/", true},
		{"live", false},
		{"/", false},
		{"/live/", false},
		{"live/a", false},
		{"live/a/", false},
		{"live//", false},
		{"../", false},
		{"./", false},
		{"Live/", false},
		{part129 + "/", false},
	}
	for _, c := range prefixes {
		err := checkPrefix(c.prefix)
		if c.ok && err != nil {
			t.Errorf("checkPrefix(%q) = %v, want no error", c.prefix, err)
		}
		if !c.ok && err == nil {
			t.Errorf("checkPrefix(%q) = nil, want an error", c.prefix)
		}
	}

	long := strings.Repeat(part128[:127]+"/", 4) // 4 parts of 128 bytes each: 512 bytes
	configPrefixes := []struct {
		prefix string
		ok     bool
	}{
		{"", true},
		{"a/", true},
		{"memcore/test-1/", true},
		{long, true},
		{long + "a/", false},
		{"a", false},
		{"a/b", false},
		{"/", false},
		{"/a/", false},
		{"a//", false},
		{"../", false},
		{"A/", false},
		{"a.b/", false},
	}
	for _, c := range configPrefixes {
		err := checkConfigPrefix(c.prefix)
		if c.ok && err != nil {
			t.Errorf("checkConfigPrefix(%q) = %v, want no error", c.prefix, err)
		}
		if !c.ok && err == nil {
			t.Errorf("checkConfigPrefix(%q) = nil, want an error", c.prefix)
		}
	}
}
