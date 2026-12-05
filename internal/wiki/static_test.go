package wiki

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

func TestVendorHashes(t *testing.T) {
	readme, err := static.ReadFile("static/README.md")
	if err != nil {
		t.Fatal(err)
	}
	sections := regexp.MustCompile("(?s)## `(vendor/[^`]+)`.*?\\*\\*SHA-256:\\*\\* `([0-9a-f]{64})`").FindAllStringSubmatch(string(readme), -1)
	if len(sections) != 2 {
		t.Fatalf("the README pins %d files, want 2", len(sections))
	}
	for _, m := range sections {
		data, err := static.ReadFile("static/" + m[1])
		if err != nil {
			t.Errorf("read %s: %v", m[1], err)
			continue
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != m[2] {
			t.Errorf("%s has SHA-256 %s, but the README pins %s", m[1], got, m[2])
		}
	}
	entries, err := static.ReadDir("static/vendor")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(sections) {
		t.Errorf("static/vendor holds %d files, and the README pins %d", len(entries), len(sections))
	}
}

// TestNoInlineScript checks that the page holds no inline script, no handler and no inline style, which the
// Content Security Policy would refuse. Each script loads from the server: a classic script with defer, or a module
// script, which runs deferred by itself.
func TestNoInlineScript(t *testing.T) {
	data, err := static.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, m := range regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`).FindAllStringSubmatch(page, -1) {
		if strings.TrimSpace(m[2]) != "" {
			t.Errorf("index.html holds an inline script: %s", m[0])
		}
		attrs := strings.TrimSpace(m[1])
		if !regexp.MustCompile(`^(src="/-/static/[^"]+" defer|type="module" src="/-/static/[^"]+")$`).MatchString(attrs) {
			t.Errorf("index.html loads a script that is not a file of the wiki, with defer or as a module: %s", m[0])
		}
	}
	for _, bad := range []*regexp.Regexp{regexp.MustCompile(`(?i)\son[a-z]+\s*=`), regexp.MustCompile(`(?i)\sstyle\s*=`), regexp.MustCompile(`(?i)<style`), regexp.MustCompile(`(?i)javascript:`), regexp.MustCompile(`(?i)(src|href)="(https?:)?//`)} {
		if loc := bad.FindString(page); loc != "" {
			t.Errorf("index.html holds %q", loc)
		}
	}
	js, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "eval(") || strings.Contains(string(js), "new Function") {
		t.Error("wiki.js evaluates text as code")
	}
	// The only HTML that the page writes is the cleaned Markdown of a document.
	if n := strings.Count(string(js), "innerHTML"); n != 1 || !strings.Contains(string(js), "innerHTML = DOMPurify.sanitize(") {
		t.Errorf("wiki.js sets innerHTML %d times, want once, with the output of DOMPurify", n)
	}
}

// TestSchemeLinkStaysInTab checks that a plain click on the link of the scheme of a page opens its HTTP address in
// the same tab. The system gives an address of the scheme to the applet, which opens a new tab. No test of Go runs
// a browser, so the test reads the script, and scripts/wiki-check prints the check by hand.
func TestSchemeLinkStaysInTab(t *testing.T) {
	js, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`document.getElementById("scheme").addEventListener("click", stayInTab)`,
		`const to = httpHref(e.currentTarget.getAttribute("href"));`,
		`e.preventDefault();`,
		`location.assign(to);`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("wiki.js holds no %s", want)
		}
	}
}

// TestEmptyRootNamesImport checks that the root of a store with no document names import, and that another empty
// folder says that it lists nothing, instead of a blank page.
func TestEmptyRootNamesImport(t *testing.T) {
	js, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`if (!(page.lines || []).length) {`,
		`"The store holds no document. "`,
		`el("code", {}, "memcore import <dir>")`,
		`"Folder is empty"`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("wiki.js holds no %s", want)
		}
	}
}
