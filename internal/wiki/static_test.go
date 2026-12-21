package wiki

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/atmin/git-ribbon/viewer"
)

func TestVendorHashes(t *testing.T) {
	readme, err := static.ReadFile("static/README.md")
	if err != nil {
		t.Fatal(err)
	}
	sections := regexp.MustCompile("(?s)## `(vendor/[^`]+)`.*?\\*\\*SHA-256:\\*\\* `([0-9a-f]{64})`").FindAllStringSubmatch(string(readme), -1)
	if len(sections) != 3 {
		t.Fatalf("the README pins %d files, want 3", len(sections))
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
	// The section of Prism holds its whole licence: the copyright notice and the permission notice of MIT.
	_, prism, ok := strings.Cut(string(readme), "## `vendor/prism.js`")
	if !ok {
		t.Fatal("the README has no section of vendor/prism.js")
	}
	if next := strings.Index(prism, "\n## "); next >= 0 {
		prism = prism[:next]
	}
	// The licence is the one fence of text of the section, and its bytes are those of the LICENSE of the tarball.
	const licenceSum = "2b947f0901a7ffcf08a89957da9783c0e9c6e72cb6ce8e959f501ab5409e4d2b"
	licence := regexp.MustCompile("(?s)```text\n(.*?)```\n").FindStringSubmatch(prism)
	if licence == nil {
		t.Fatal("the section of vendor/prism.js holds no fence of text with the licence")
	}
	if sum := sha256.Sum256([]byte(licence[1])); hex.EncodeToString(sum[:]) != licenceSum {
		t.Errorf("the licence of Prism has the SHA-256 %x, want %s", sum, licenceSum)
	}
	for _, want := range []string{
		"Copyright (c) 2012 Lea Verou",
		"Permission is hereby granted, free of charge, to any person obtaining a copy",
		"The above copyright notice and this permission notice shall be included in\nall copies or substantial portions of the Software.",
		"**Version:** 1.30.0",
		"sha512-DEvV2ZF2r2/63V+tK8hQvrR2ZGn10srHbXviTlcv7Kpzw8jWiNTqbVgjO3IY8RxrrOUF8VPMQQFysYYYv0YZxw==",
		"data-manual",
	} {
		if !strings.Contains(prism, want) {
			t.Errorf("the section of vendor/prism.js holds no %q", want)
		}
	}
}

func TestViewerHashes(t *testing.T) {
	readme, err := static.ReadFile("static/README.md")
	if err != nil {
		t.Fatal(err)
	}
	h := testServer(fakeBackend{}).Handler()
	for _, name := range ribbonFiles {
		data, err := viewer.Assets.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		pin := "`" + name + "` SHA-256: `" + hex.EncodeToString(sum[:]) + "`"
		if strings.Count(string(readme), pin) != 1 {
			t.Errorf("the README must pin %s once", pin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost:6362/-/static/"+name, nil))
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
			t.Errorf("the server did not serve %s unchanged", name)
		}
		if strings.HasSuffix(name, ".css") && regexp.MustCompile(`(?i)@import|url\s*\(`).Match(data) {
			t.Errorf("%s refers to another resource", name)
		}
	}
}

func pageFile(t *testing.T, name string) string {
	t.Helper()
	w := get(t, testServer(fakeBackend{}), "/-/static/"+name)
	if w.Code != 200 {
		t.Fatalf("%s returned %d", name, w.Code)
	}
	return w.Body.String()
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
		if !regexp.MustCompile(`^(src="/-/static/[^"]+" defer|src="/-/static/vendor/prism\.js" data-manual defer|type="module" src="/-/static/[^"]+")$`).MatchString(attrs) {
			t.Errorf("index.html loads a script that is not a file of the wiki, with defer or as a module: %s", m[0])
		}
	}
	// Prism loads with data-manual, so it highlights nothing by itself, and before wiki.js, which uses it.
	prism := strings.Index(page, `<script src="/-/static/vendor/prism.js" data-manual defer></script>`)
	if prism < 0 || strings.Count(page, "prism.js") != 1 {
		t.Error("index.html does not load Prism once, with data-manual and defer")
	}
	if wiki := strings.Index(page, `<script type="module" src="/-/static/wiki.js"></script>`); wiki < 0 || prism > wiki {
		t.Error("index.html loads Prism after wiki.js")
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
	// The comparison and the source views must keep the given text literal.
	unsafeSinks := []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function"}
	stringTimer := regexp.MustCompile(`\b(setTimeout|setInterval|setImmediate)\s*\(\s*["'\x60]`)
	for _, name := range []string{"tokens.js", "review.js", "viewer.js", "ribbon-reader.js", "ribbon-markdown.js", "ribbon-comparison.js", "ribbon-history.js", "ribbon-inspector.js", "history-reader.js", "history-model.js", "history.js", "history-view.js"} {
		module := []byte(pageFile(t, name))
		for _, bad := range unsafeSinks {
			if strings.Contains(string(module), bad) {
				t.Errorf("%s holds %s", name, bad)
			}
		}
		if loc := stringTimer.Find(module); loc != nil {
			t.Errorf("%s holds %q", name, loc)
		}
		if name != "history-reader.js" && name != "history-model.js" && name != "history.js" && name != "tokens.js" {
			continue
		}
		if regexp.MustCompile(`\b(document|window)\.\w|createElement`).Match(module) {
			t.Errorf("%s uses the DOM", name)
		}
		// Reaching the DOM through another global, or running a string as code, is the same break.
		for _, bad := range []*regexp.Regexp{
			regexp.MustCompile(`\b(globalThis|self|top|parent|frames)\s*(\.\s*document\b|\[\s*["'\x60]document["'\x60]\s*\])`),
		} {
			if loc := bad.Find(module); loc != nil {
				t.Errorf("%s holds %q", name, loc)
			}
		}
	}
	// The only HTML that the page writes is the cleaned Markdown of a document.
	if n := strings.Count(string(js), "innerHTML"); n != 1 || !strings.Contains(string(js), "innerHTML = DOMPurify.sanitize(") {
		t.Errorf("wiki.js sets innerHTML %d times, want once, with the output of DOMPurify", n)
	}
}

// TestLinksKeepScheme checks that each link of the page to a page of the wiki holds an address of the scheme, so a
// bookmark of it names no port, and that a click opens its HTTP address in this browser. The system gives an address
// of the scheme to the applet, which opens the default browser. No test of Go runs a browser, so the test reads the
// script, and scripts/wiki-check prints the check by hand.
func TestLinksKeepScheme(t *testing.T) {
	js, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`const canonical = schemeHref(a.getAttribute("href"), location.href);`,
		`el("a", { class: "gr-link", href: schemeOf(line.path) }, line.name)`,
		`el("a", { class: "gr-link", href: schemeOf(node.path), tabindex: "-1" }, icon, node.name)`,
		`el("a", { class: "gr-result", "aria-current": String(i === index), href: schemeOf(m.path), tabindex: "-1" }, ...kids)`,
		`el("a", { class: "mono gr-link", href: schemeOf(h.path) }, h.path)`,
		`document.addEventListener("click", follow);`,
		`document.addEventListener("auxclick", follow);`,
		`const to = httpHref(a.getAttribute("href"));`,
		`location.assign(to);`,
		`window.open(to, "_blank", "noopener");`,
		`el("a", { class: "gr-link", href: rawOf(p) }, "Raw")`,
		`el("a", { class: "gr-link", href: httpHref(rawOf(p)), download: p.slice(p.lastIndexOf("/") + 1) }, "Download")`,
		`historyOf("scope", page.path)`,
		`historyOf("doc", page.doc_id)`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("wiki.js holds no %s", want)
		}
	}
	page, err := static.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<a class="brand gr-link" href="memcore:///">`,
		`<nav id="memcore.crumbs" class="crumbs" aria-label="Path"></nav>
  <a id="memcore.permalink" class="permalink gr-link" href="memcore:///" aria-label="Copy link">`,
		`<a id="memcore.review" class="review gr-link" href="memcore://app/review" aria-label="Review"`,
		`<a id="memcore.search" class="search gr-link" href="memcore://app/search" aria-label="Search"`,
	} {
		if !strings.Contains(string(page), want) {
			t.Errorf("index.html holds no %s", want)
		}
	}
	if strings.Contains(string(page), "<footer") {
		t.Error("index.html holds a footer")
	}
	if strings.Contains(string(js), "href: hrefOf(") {
		t.Error("wiki.js writes a link with an HTTP address")
	}
	historyView, err := static.ReadFile("static/history-view.js")
	if err != nil {
		t.Fatal(err)
	}
	hv := string(historyView)
	for _, want := range []string{
		`const href = historyOf("version", row.version_id);`,
		`documentLink.href = href;`,
		`permalink(href);`,
	} {
		if !strings.Contains(hv, want) {
			t.Errorf("history-view.js holds no %s", want)
		}
	}
	open := strings.Index(hv, "function openDocument(")
	if open < 0 {
		t.Fatal("history-view.js holds no openDocument")
	}
	guard := strings.Index(hv[open:], `if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;`)
	pause := strings.Index(hv[open:], "e.preventDefault();")
	convert := strings.Index(hv[open:], "httpHref(href)")
	if guard < 0 || pause <= guard || convert <= pause {
		t.Error("openDocument must keep modified clicks and convert the scheme link only for navigation")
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
		`el("code", { class: "gr-code" }, "memcore import <dir>")`,
		`"Folder is empty"`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("wiki.js holds no %s", want)
		}
	}
}

// TestReviewPageWritesNothing checks the single review request and the read-only comparison.
func TestReviewPageWritesNothing(t *testing.T) {
	js := pageFile(t, "wiki.js")
	start := strings.Index(js, "pages.review = async function () {")
	if start < 0 {
		t.Fatal("wiki.js holds no pages.review")
	}
	end := strings.Index(js[start:], "\n  };\n")
	if end < 0 {
		t.Fatal("pages.review has no end")
	}
	body := js[start : start+end]
	for _, bad := range []string{`"button"`, `"form"`, `"input"`, "navigator.clipboard", "method", "innerHTML", "execCommand(", "submit(", "sendBeacon"} {
		if strings.Contains(body, bad) {
			t.Errorf("pages.review holds %s", bad)
		}
	}
	if strings.Contains(body, "fetch(") || !strings.Contains(body, "await loadReview()") {
		t.Error("pages.review fetches by itself, or does not call loadReview")
	}
	if n := strings.Count(js, `fetch("/-/api/review")`); n != 1 || strings.Count(js, `"/-/api/review"`) != 1 {
		t.Errorf("wiki.js fetches the review %d times, want once, in loadReview", n)
	}
	if !strings.Contains(js, `resp = await fetch("/-/api/review");`) {
		t.Error("loadReview fetches the review with options")
	}
	if !strings.Contains(body, "mountReview(") || !strings.Contains(js, "from \"./ribbon-comparison.js\"") {
		t.Error("Review needs the shared comparison")
	}
	if !strings.Contains(js, "(function () {\n  if (typeof document === \"undefined\") return;") {
		t.Error("wiki.js lacks its browser guard")
	}
	for _, name := range []string{"review.js", "ribbon-comparison.js", "ribbon-reader.js", "ribbon-markdown.js", "viewer.js"} {
		script := pageFile(t, name)
		for _, bad := range []string{
			"fetch(", "navigator.clipboard", "XMLHttpRequest", "sendBeacon", "WebSocket",
			`"form"`, `"input"`, "method", "location.", "history.", "execCommand(", "submit(",
		} {
			if strings.Contains(script, bad) {
				t.Errorf("%s holds %s", name, bad)
			}
		}
	}
}

func TestHistoryHeaderStyles(t *testing.T) {
	if rule, _ := cssRule(t, "main:has(.history-page)"); !strings.Contains(rule, "padding: 0") {
		t.Error("use the whole narrow viewport for History")
	}
	if rule, _ := cssRule(t, ".history-reader"); !strings.Contains(rule, "overflow: auto") {
		t.Error("keep overflow inside the inspector on small touch screens")
	}
	if _, ok := cssRule(t, ".history-page"); !ok {
		t.Error("place History under the header")
	}
	if rule, _ := cssRule(t, ".bar .crumbs"); !strings.Contains(rule, "min-width: 0") {
		t.Error("let the path shrink to keep the copy action visible")
	}
	css, err := static.ReadFile("static/wiki.css")
	if err != nil {
		t.Fatal(err)
	}
	selector := regexp.QuoteMeta(".gr-theme .bar")
	if regexp.MustCompile(selector + `\s*\{[^}]*\bheight:\s*auto`).Match(css) {
		t.Error("the mobile history header can grow beyond its normal height")
	}
	review, ok := cssRule(t, ".review")
	if !ok || !regexp.MustCompile(`white-space:\s*nowrap`).MatchString(review) {
		t.Errorf("Review and its count can wrap: %s", review)
	}
}

func TestFullWidthMetadata(t *testing.T) {
	rule, _ := cssRule(t, ".doc .frontmatter th")
	if !strings.Contains(rule, "11ch") || strings.Contains(rule, "nowrap") {
		t.Error("keep description on one line and let longer names wrap")
	}
}

func TestHistoryHeaderActions(t *testing.T) {
	page := get(t, testServer(fakeBackend{}), "/").Body.String()
	for _, name := range []string{"history", "review", "search"} {
		start := strings.Index(page, `id="memcore.`+name+`"`)
		if start < 0 {
			t.Fatalf("the header lacks %s", name)
		}
		action, _, _ := strings.Cut(page[start:], "</a>")
		if !strings.Contains(action, "<svg") || !strings.Contains(action, "aria-label=") {
			t.Errorf("%s needs an icon and an accessible name", name)
		}
	}
	js := pageFile(t, "wiki.js")
	for _, want := range []string{`"aria-current", "page"`, `"memcore.count"`, `"Parent folders"`, `"aria-label", m.path + " (folder)"`, `"Document views"`, `"File actions"`} {
		if !strings.Contains(js, want) {
			t.Errorf("wiki.js lacks %s", want)
		}
	}
	if strings.Contains(pageFile(t, "icon.svg"), "background") {
		t.Error("the logo needs a transparent background")
	}
}

func TestViewerWiring(t *testing.T) {
	page := get(t, testServer(fakeBackend{}), "/-/review").Body.String()
	for _, file := range ribbonFiles[:5] {
		if strings.Count(page, "/-/static/"+file) != 1 {
			t.Errorf("link %s once", file)
		}
	}
	js := pageFile(t, "wiki.js")
	for _, name := range []string{"mountComparison", "mountInspector", "./ribbon-inspector.js", "./ribbon-comparison.js"} {
		if !strings.Contains(js, name) {
			t.Errorf("missing %s", name)
		}
	}
	for _, name := range []string{"./viewer.js", "./timeline.js", "./comparison.js"} {
		if strings.Contains(js, name) {
			t.Errorf("unexpected import %s", name)
		}
	}
	for _, name := range []string{".review-reader", ".history-reader"} {
		rule, ok := cssRule(t, name)
		if !ok || !strings.Contains(rule, "min-width: 0") || !strings.Contains(rule, "min-height: 0") || !strings.Contains(rule, "height: ") {
			t.Errorf("unbounded %s", name)
		}
	}
}

// cssRule returns the declarations of the rule of wiki.css whose selector is exactly selector, and whether it exists.
func cssRule(t *testing.T, selector string) (string, bool) {
	t.Helper()
	data, err := static.ReadFile("static/wiki.css")
	if err != nil {
		t.Fatal(err)
	}
	return ruleIn(string(data), selector)
}

func ruleIn(css, selector string) (string, bool) {
	m := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`).FindStringSubmatch(css)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func TestWikiTheme(t *testing.T) {
	if rule, _ := cssRule(t, ".bar .crumbs :focus-visible"); !strings.Contains(rule, "outline-offset: -") {
		t.Error("show focus inside the scrollable crumbs")
	}
	if rule, _ := cssRule(t, ".menu"); !strings.Contains(rule, "box-sizing: border-box") || !strings.Contains(rule, "max-width: min(312px,") {
		t.Error("fit a menu within the reserved 320px")
	}

	page := get(t, testServer(fakeBackend{}), "/").Body.String()
	if !strings.Contains(page, "<html lang=\"en\" class=\"gr-theme\">") || !strings.Contains(page, "class=\"bar gr-nav\"") {
		t.Error("use the theme at the root and on the bar")
	}
	for _, style := range append(ribbonFiles[:5:5], "wiki.css") {
		var ok bool
		_, page, ok = strings.Cut(page, "/-/static/"+style)
		if !ok {
			t.Fatalf("missing or misplaced style %s", style)
		}
	}
	for file, classes := range map[string][]string{
		"wiki.js":         {"gr-table", "gr-code", "gr-result", "gr-action", "gr-nav", "gr-search", "gr-prose", "gr-link", "gr-notice", "gr-list", "aria-current"},
		"review.js":       {"gr-notice", "gr-code", "gr-link"},
		"history-view.js": {"gr-notice", "gr-action", "gr-link", "actions"},
	} {
		js := pageFile(t, file)
		for _, class := range classes {
			if !strings.Contains(js, class) {
				t.Errorf("%s lacks %s", file, class)
			}
		}
	}
	css := pageFile(t, "wiki.css")
	for _, bad := range []string{"#fff", "--bg:", ":root", "box-shadow", ".ribbon-", ".cmp-", "--mono:", "prefers-color-scheme"} {
		if strings.Contains(css, bad) {
			t.Errorf("wiki.css holds %s", bad)
		}
	}
	for _, name := range []string{"*", "a", "input", "button", "pre", "code", ".line", ".gr-theme"} {
		if _, ok := ruleIn(css, name); ok {
			t.Errorf("global rule for %s", name)
		}
	}
}

// TestFullWidth checks that the content uses the whole window and the theme spacing.
func TestFullWidth(t *testing.T) {
	rule, ok := cssRule(t, "main")
	if !ok {
		t.Fatal("wiki.css holds no rule for main")
	}
	if !strings.Contains(rule, "var(--gr-theme-space)") {
		t.Error("main needs theme spacing")
	}
	for _, selector := range []string{"main", ".foot"} {
		rule, ok := cssRule(t, selector)
		if !ok {
			continue
		}
		if strings.Contains(rule, "max-width") {
			t.Errorf("%s has a maximum width: %s", selector, rule)
		}
		if regexp.MustCompile(`margin(-[a-z]+)?:[^;]*\bauto\b`).MatchString(rule) {
			t.Errorf("%s has an auto margin: %s", selector, rule)
		}
	}
}

// TestPermalinkCopies checks that a plain click on the icon after the crumbs copies the address of the scheme of the
// page, and that the handler keeps the click from follow. Every other click goes to follow, so the icon still opens
// a new tab, and a drag gives the address.
func TestPermalinkCopies(t *testing.T) {
	data, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(data)
	if strings.Contains(js, "schemeLink") || !strings.Contains(js, "function permalink(href) {") {
		t.Error("wiki.js sets the address of the page by schemeLink, or holds no permalink")
	}
	start := strings.Index(js, `permalinkIcon.addEventListener("click", async (e) => {`)
	if start < 0 {
		t.Fatal("wiki.js attaches no click handler to the icon")
	}
	if strings.Count(js, "permalinkIcon.addEventListener(") != 1 {
		t.Error("wiki.js attaches a listener to the icon more than once")
	}
	end := strings.Index(js[start:], "\n  });\n")
	if end < 0 {
		t.Fatal("the click handler of the icon has no end")
	}
	body := js[start : start+end]
	for _, want := range []string{
		"if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;",
		"e.preventDefault();",
		"e.stopPropagation();",
		"await navigator.clipboard.writeText(href);",
		`permalinkIcon.classList.add("copied");`,
		"1500",
		"Copy Link",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the click handler of the icon holds no %s", want)
		}
	}
	if strings.Index(body, "e.stopPropagation();") > strings.Index(body, "navigator.clipboard") {
		t.Error("the click handler of the icon copies before it stops the click")
	}
}

// TestHighlightAfterCleaning checks that the page colours code only after DOMPurify cleans the HTML and fixLinks
// fixes its links, that the fences of an article share one allowance of lines, and that no script asks Prism for HTML.
func TestHighlightAfterCleaning(t *testing.T) {
	data, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(data)
	start := strings.Index(js, "function renderDocument(text) {")
	if start < 0 {
		t.Fatal("wiki.js holds no renderDocument")
	}
	body := js[start : start+strings.Index(js[start:], "\n  }\n")]
	clean := strings.Index(body, "DOMPurify.sanitize(")
	links := strings.Index(body, "fixLinks(parsed.content);")
	colour := strings.Index(body, "highlightCode(")
	style := strings.Index(body, "classList.add(")
	if style < clean || clean < 0 || links < 0 || colour < 0 || !(clean < links && links < colour) {
		t.Errorf("renderDocument does not clean, fix the links and then highlight, in that order:\n%s", body)
	}
	start = strings.Index(js, "function highlightCode(root) {")
	if start < 0 {
		t.Fatal("wiki.js holds no highlightCode")
	}
	body = js[start : start+strings.Index(js[start:], "\n  }\n")]
	allowance := strings.Index(body, "let remaining = MAX_LINES;")
	loop := strings.Index(body, `for (const code of root.querySelectorAll("pre > code")) {`)
	if allowance < 0 || loop < 0 || allowance > loop || !strings.Contains(body, "remaining -= used;") {
		t.Errorf("highlightCode does not start one allowance of lines before the loop of fences:\n%s", body)
	}
	if !strings.Contains(body, `renderFence(el, text, code.getAttribute("data-lang") || "", globalThis.Prism, remaining)`) {
		t.Errorf("highlightCode does not render each fence through renderFence with el:\n%s", body)
	}
	// The renderer of a fence keeps its text whole, so Copy and the limits see each line feed.
	start = strings.Index(js, "      code(token) {")
	if start < 0 {
		t.Fatal("wiki.js holds no renderer code")
	}
	body = js[start : start+strings.Index(js[start:], "\n      },\n")]
	if !strings.Contains(body, "token.escaped ? token.text : esc(token.text)") || strings.Contains(body, "replace(") {
		t.Errorf("the renderer code does not keep the text of a fence whole:\n%s", body)
	}
	tokens, err := static.ReadFile("static/tokens.js")
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]string{"wiki.js": js, "tokens.js": string(tokens)} {
		for _, bad := range []string{"Prism.highlight", "prism.highlight"} {
			if strings.Contains(src, bad) {
				t.Errorf("%s holds %s", name, bad)
			}
		}
	}
}

// TestPageIdsAreNoSlugs checks that each id of the page itself starts with memcore., outside the letters of a slug of
// a heading, so the fragment of a heading never names an element of the page.
func TestPageIdsAreNoSlugs(t *testing.T) {
	page, err := static.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	ids := regexp.MustCompile(`\bid="([^"]*)"`).FindAllStringSubmatch(string(page), -1)
	ids = append(ids, regexp.MustCompile(`(?:getElementById\(|\bid: |"aria-controls": )"([^"]*)"`).FindAllStringSubmatch(string(js), -1)...)
	if len(ids) < 8 {
		t.Fatalf("found %d ids, want the ids of index.html and wiki.js", len(ids))
	}
	for _, m := range ids {
		if !strings.HasPrefix(m[1], "memcore.") && m[1] != "user-content-" {
			t.Errorf("the id %q does not start with memcore.", m[1])
		}
	}
}

// TestSourceIsRawText checks that the views of a document come from one answer: the page shows page.raw in Source,
// never fetches /-/raw/, replaces the entry of the history on a change of view, and renders again on popstate.
func TestSourceIsRawText(t *testing.T) {
	data, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(data)
	for _, want := range []string{
		`typeof page.raw === "string"`,
		`sourceView(p, page.raw)`,
		`highlightLines(raw, isMarkdown(p) ? "markdown" : languageOf(p, raw), globalThis.Prism)`,
		`lines === null ? raw : renderLines(el, lines, true)`,
		`history.replaceState(`,
		`window.addEventListener("popstate", () => {`,
		`if (name !== view) setView(name);`,
		`if (b) b.focus();`,
		`copyButton(page.raw, "The copy failed: select the text in Source, and copy it with the keys.")`,
		`current = { p, page, wrap: false };`,
		`box.classList.toggle("wrap", current.wrap);`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("wiki.js holds no %s", want)
		}
	}
	start := strings.Index(js, "async function showPath(p) {")
	if start < 0 {
		t.Fatal("wiki.js holds no showPath")
	}
	show := js[start : start+strings.Index(js[start:], "\n  }\n")]
	if n := strings.Count(show, "loadPage("); n != 1 {
		t.Errorf("showPath calls loadPage %d times, want once:\n%s", n, show)
	}
	if regexp.MustCompile(`fetch\([^)]*-/raw`).MatchString(js) || strings.Contains(js, `"/-/raw/"`) {
		t.Error("wiki.js fetches the raw text")
	}
	if strings.Contains(js, "history.pushState(") {
		t.Error("wiki.js pushes an entry to the history")
	}
	css, err := static.ReadFile("static/wiki.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		".source .ln::before { content: attr(data-line); }",
		"pre.source.gr-code.wrap { white-space: pre-wrap; overflow-wrap: anywhere; }",
		".source.wrap .line { position: relative; min-height: 1.5em; padding-left: calc(5ch + 16px); }",
		".source.wrap .ln { position: absolute; top: 0; left: 0; }",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("wiki.css holds no %s", want)
		}
	}
}
