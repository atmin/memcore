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
	for _, name := range []string{"viewer.js", "viewer.css"} {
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
		if name == "viewer.css" && regexp.MustCompile(`(?i)@import|url\s*\(`).Match(data) {
			t.Error("viewer.css refers to another resource")
		}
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
	// These modules receive a factory from the page. Each run enters it as text.
	unsafeSinks := []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function"}
	stringTimer := regexp.MustCompile(`\b(setTimeout|setInterval|setImmediate)\s*\(\s*["'\x60]`)
	for _, name := range []string{"tokens.js", "diff.js", "history.js", "history-view.js", "timeline.js", "timeline-view.js"} {
		module, err := static.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range unsafeSinks {
			if strings.Contains(string(module), bad) {
				t.Errorf("%s holds %s", name, bad)
			}
		}
		if loc := stringTimer.Find(module); loc != nil {
			t.Errorf("%s holds %q", name, loc)
		}
		if name == "history-view.js" || name == "timeline-view.js" {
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
		`el("a", { href: schemeOf(line.path) }, line.name)`,
		`el("a", { href: schemeOf(node.path), tabindex: "-1" }, node.name)`,
		`el("a", { href: schemeOf(m.path), tabindex: "-1" }, ...kids)`,
		`el("a", { class: "mono", href: schemeOf(h.path) }, h.path)`,
		`document.addEventListener("click", follow);`,
		`document.addEventListener("auxclick", follow);`,
		`const to = httpHref(a.getAttribute("href"));`,
		`location.assign(to);`,
		`window.open(to, "_blank", "noopener");`,
		`el("a", { href: rawOf(p) }, "Raw")`,
		`el("a", { href: httpHref(rawOf(p)), download: p.slice(p.lastIndexOf("/") + 1) }, "Download")`,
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
		`<a class="brand" href="memcore:///">`,
		`<nav id="memcore.crumbs" class="crumbs" aria-label="Path"></nav>
  <a id="memcore.permalink" class="permalink" href="memcore:///" aria-label="Copy link">`,
		`<a id="memcore.review" class="review" href="memcore://app/review">`,
		`<a class="search" href="memcore://app/search">`,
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
		`titlePath.href = schemeOf(path);`,
		`const href = historyOf("doc", row.doc_id);`,
		`permalink(historyOf("version", row.version_id));`,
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
		`el("code", {}, "memcore import <dir>")`,
		`"Folder is empty"`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("wiki.js holds no %s", want)
		}
	}
}

// TestReviewPageWritesNothing checks the single review request, the read-only review page and the local comparison.
// The comparison uses the renderer and the pure split geometry from diff.js and holds its own view buttons.
func TestReviewPageWritesNothing(t *testing.T) {
	data, err := static.ReadFile("static/wiki.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(data)
	if !strings.Contains(js, `import { bandPath, renderDiff, splitDestination, splitLayout, splitOffsets, splitSelection } from "./diff.js";`) || strings.Count(js, `"./diff.js"`) != 1 {
		t.Error(`wiki.js does not import only the renderer and split geometry from ./diff.js`)
	}
	start := strings.Index(js, "pages.review = async function () {")
	if start < 0 {
		t.Fatal("wiki.js holds no pages.review")
	}
	end := strings.Index(js[start:], "\n  };\n")
	if end < 0 {
		t.Fatal("pages.review has no end")
	}
	body := js[start : start+end]
	for _, bad := range []string{`"button"`, `"form"`, `"input"`, "navigator.clipboard", "method", "innerHTML", "addEventListener"} {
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
	if !strings.Contains(body, "appendReviewChange(item, el, w)") || strings.Contains(body, "renderDiff(") || strings.Contains(body, "comparison(") {
		t.Error("pages.review does not use appendReviewChange, or calls renderDiff or comparison itself")
	}
	// The helper lives before the browser IIFE, which Node imports without a DOM. The IIFE starts with a guard.
	iife := strings.Index(js, "\n(function () {\n")
	if iife < 0 || !strings.HasPrefix(js[iife:], "\n(function () {\n  if (typeof document === \"undefined\") return;\n") {
		t.Fatal("the IIFE of wiki.js does not start with the guard for a missing document")
	}
	helper := js[:iife]
	change := regexp.MustCompile(`(?ms)^export function appendReviewChange\(item, el, w\) \{.*?^\}`).FindString(helper)
	if !strings.Contains(change, `for (const note of w.notes) item.append(el("p", { class: "muted" }, note));`) {
		t.Error("appendReviewChange does not append the notes as text")
	}
	if !strings.Contains(change, "if (w.diff) item.append(comparison(el, w.old_name, w.new_name, w.old, w.new).element)") {
		t.Error("appendReviewChange does not render the comparison only when the diff is available")
	}
	for _, want := range []string{
		"export function comparison(el, oldName, newName, oldText, newText) {",
		"export function viewFor(", "export function keyStep(", "export function nextBlock(", "export function shouldFocus(",
		"export const SPLIT_MIN_WIDTH = 720;",
		"renderDiff(", "fits(", "new ResizeObserver(", "document.fonts", "loadingdone", "document.createElementNS(", "scrollIntoView(",
		"requestAnimationFrame(paint)", "cancelAnimationFrame(frame)",
		`"Side by side"`, `"Unified"`, "aria-pressed", "dispose",
	} {
		if !strings.Contains(helper, want) {
			t.Errorf("the helper of wiki.js holds no %s", want)
		}
	}
	if !regexp.MustCompile(`import \{[^}]*\bfits\b[^}]*\} from "./tokens.js";`).MatchString(js) {
		t.Error("wiki.js does not import fits from tokens.js")
	}
	// The split view may schedule its paint. The helper holds nothing that writes, sends or waits.
	split := regexp.MustCompile(`(?ms)^function mountSplit\(.*?^\}`).FindString(helper)
	for _, bad := range []string{
		"fetch(", "navigator.clipboard", "innerHTML", "outerHTML", "insertAdjacentHTML", "XMLHttpRequest", "sendBeacon", "WebSocket",
		`"form"`, `"input"`, "method", "setTimeout", "setInterval", "requestAnimationFrame", "eval(", "new Function", "location.", "history.",
	} {
		check := helper
		if bad == "history." {
			check = strings.Replace(check, `from "./history.js";`, "", 1)
		}
		if bad == "requestAnimationFrame" {
			check = strings.Replace(check, split, strings.Replace(split, "requestAnimationFrame(paint)", "", 1), 1)
		}
		if strings.Contains(check, bad) {
			t.Errorf("the helper of wiki.js holds %s", bad)
		}
	}
	// Only the page creates SVG elements, in one place, with the namespace of SVG.
	if n := strings.Count(js, "createElementNS("); n == 0 || n != strings.Count(js, "createElementNS(SVG_NS, ") ||
		strings.Count(js, `const SVG_NS = "http://www.w3.org/2000/svg";`) != 1 || strings.Contains(js, `createElement("svg`) {
		t.Error("wiki.js creates an SVG element other than through createElementNS(SVG_NS, ...), or has no single SVG_NS")
	}
}

func TestHistoryHeaderStyles(t *testing.T) {
	crumbs, ok := cssRule(t, ".bar:has(.history-crumb) .crumbs, body:has(.history-page) .crumbs")
	if !ok || !regexp.MustCompile(`max-height:\s*44px`).MatchString(crumbs) || !regexp.MustCompile(`overflow:\s*auto`).MatchString(crumbs) {
		t.Errorf("history breadcrumbs do not scroll within the header: %s", crumbs)
	}
	css, err := static.ReadFile("static/wiki.css")
	if err != nil {
		t.Fatal(err)
	}
	selector := regexp.QuoteMeta(".bar:has(.history-crumb), body:has(.history-page) .bar")
	if regexp.MustCompile(selector + `\s*\{[^}]*\bheight:\s*auto`).Match(css) {
		t.Error("the mobile history header can grow beyond its normal height")
	}
	review, ok := cssRule(t, ".review")
	if !ok || !regexp.MustCompile(`white-space:\s*nowrap`).MatchString(review) {
		t.Errorf("Review and its count can wrap: %s", review)
	}
}

// TestComparisonStyles checks the rules of the style for the bands: the SVG fills the inner gap out of layout, the
// outlines are thin and crisp, and each colour of an outline has a value in the light and in the dark theme.
func TestComparisonStyles(t *testing.T) {
	gap, ok := cssRule(t, ".cmp-gap")
	if !ok || !regexp.MustCompile(`position:\s*relative`).MatchString(gap) {
		t.Errorf(".cmp-gap is not a positioned box for the SVG: %s", gap)
	}
	svg, ok := cssRule(t, ".cmp-bands")
	if !ok {
		t.Fatal("wiki.css holds no rule for .cmp-bands")
	}
	for _, want := range []string{`position:\s*absolute`, `inset:\s*0`, `width:\s*100%`, `height:\s*100%`, `pointer-events:\s*none`} {
		if !regexp.MustCompile(want).MatchString(svg) {
			t.Errorf(".cmp-bands lacks %s: %s", want, svg)
		}
	}
	data, err := static.ReadFile("static/wiki.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(data)
	dark := strings.Index(css, "@media (prefers-color-scheme: dark)")
	if dark < 0 {
		t.Fatal("wiki.css holds no dark theme")
	}
	for _, kind := range []string{"add", "del", "change"} {
		rule, ok := cssRule(t, ".cmp-band-"+kind)
		if !ok {
			t.Errorf("wiki.css holds no rule for .cmp-band-%s", kind)
			continue
		}
		for _, want := range []string{`fill:\s*var\(--`, `stroke:\s*var\(--`, `stroke-width:\s*1px`, `vector-effect:\s*non-scaling-stroke`} {
			if !regexp.MustCompile(want).MatchString(rule) {
				t.Errorf(".cmp-band-%s lacks %s: %s", kind, want, rule)
			}
		}
		// The variable of the outline is set in the light theme before the dark block, and again in it.
		m := regexp.MustCompile(`stroke:\s*var\((--[a-z-]+)\)`).FindStringSubmatch(rule)
		if m == nil {
			continue
		}
		if !strings.Contains(css[:dark], m[1]+":") || !strings.Contains(css[dark:], m[1]+":") {
			t.Errorf("the outline %s has no value in both themes", m[1])
		}
	}
	for _, selector := range []string{".cmp-active", ".cmp-focus:focus-visible"} {
		if _, ok := cssRule(t, selector); !ok && !strings.Contains(css, selector+",") && !strings.Contains(css, selector+" ") {
			t.Errorf("wiki.css holds no rule for %s", selector)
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
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`).FindStringSubmatch(string(data))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// TestFullWidth checks that the content of the wiki uses the whole window: main has no maximum width and no auto
// margin, and starts 24 px from the left: the second of two or three values of its padding. A footer, when the page
// has one, follows the same rule.
func TestFullWidth(t *testing.T) {
	rule, ok := cssRule(t, "main")
	if !ok {
		t.Fatal("wiki.css holds no rule for main")
	}
	if !regexp.MustCompile(`padding:\s*\S+\s+24px(\s+\S+)?\s*;`).MatchString(rule) {
		t.Errorf("main has no left padding of 24px: %s", rule)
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
	if clean < 0 || links < 0 || colour < 0 || !(clean < links && links < colour) {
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
		".source.wrap { white-space: pre-wrap; overflow-wrap: anywhere; }",
		".source.wrap .line { position: relative; min-height: 1.5em; padding-left: calc(5ch + 16px); }",
		".source.wrap .ln { position: absolute; top: 0; left: 0; }",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("wiki.css holds no %s", want)
		}
	}
}
