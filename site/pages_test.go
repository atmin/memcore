package site

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestPagesStagesScripts checks that the workflow of GitHub Pages deploys each script of the site: each file
// of site/ without an extension.
func TestPagesStagesScripts(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "pages.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var stage string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "cp site/") {
			stage = line
		}
	}
	if stage == "" {
		t.Fatal("pages.yml copies nothing from site/")
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || strings.Contains(e.Name(), ".") {
			continue
		}
		n++
		if !strings.Contains(stage+" ", " site/"+e.Name()+" ") {
			t.Errorf("pages.yml does not deploy site/%s: %s", e.Name(), strings.TrimSpace(stage))
		}
	}
	if n < 2 {
		t.Errorf("site/ holds %d scripts, want install and uninstall", n)
	}
}

// TestIndexPage checks that the page describes the store and its commands: memory in a local SQLite store,
// synced through a bucket, set up with memcore init, and an uninstall that stops the resident memcore.
func TestIndexPage(t *testing.T) {
	b, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	for _, want := range []string{
		"SQLite",
		"bucket",
		"<pre>memcore init</pre>",
		"<pre>memcore init --undo &amp;&amp; memcore ui --stop &amp;&amp; memcore ui --uninstall &amp;&amp; brew uninstall atmin/tap/memcore</pre>",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html holds no %q", want)
		}
	}
	if w := regexp.MustCompile(`(?i)\bgit\b|memory repo|remote|window`).FindString(page); w != "" {
		t.Errorf("index.html names %q", w)
	}
}
