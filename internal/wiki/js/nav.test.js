// The tests of the pure functions of the page. node --test runs them, with no npm and no package.json.
import { test } from "node:test";
import assert from "node:assert/strict";
import { pathCrumbs, pathOf, hrefOf, schemeOf, rawOf, httpHref, schemeHref, headingSlugs, fragmentTarget, isMarkdown, viewOf, visibleRows, treeKey, reselect, fuzzyScore, fuzzyRank, strongPath, finderRows, acceptLine } from "../static/nav.js";

test("pathOf", () => {
  const cases = [
    ["/", ""],
    ["", ""],
    ["/work/memories/fact.md", "work/memories/fact.md"],
    ["//work/", "work"],
    ["/work/notes/ideas/", "work/notes/ideas"],
    ["/a%20b/c%20d.md", "a b/c d.md"],
    ["/c%23%3F%25/memories/sharp.md", "c#?%/memories/sharp.md"],
    ["/broken%E0%A4%A", "broken%E0%A4%A"],
    ["/100%/x", "100%/x"],
  ];
  for (const [input, want] of cases) assert.equal(pathOf(input), want, input);
});

test("hrefOf", () => {
  const cases = [
    ["", "/"],
    ["work/memories/fact.md", "/work/memories/fact.md"],
    ["a b/c d.md", "/a%20b/c%20d.md"],
    ["c#/memories/x.md", "/c%23/memories/x.md"],
    ["100%/x", "/100%25/x"],
    ["what?/x", "/what%3F/x"],
  ];
  for (const [input, want] of cases) assert.equal(hrefOf(input), want, input);
});

test("schemeOf", () => {
  const cases = [
    ["", "memcore:///"],
    ["work/memories/fact.md", "memcore:///work/memories/fact.md"],
    ["a b/c#.md", "memcore:///a%20b/c%23.md"],
  ];
  for (const [input, want] of cases) assert.equal(schemeOf(input), want, input);
});

test("hrefOf and pathOf invert each other", () => {
  for (const p of ["", "work", "a b/c d.md", "c#?%/memories/sharp.md"]) assert.equal(pathOf(hrefOf(p)), p, p);
});

test("httpHref", () => {
  const cases = [
    ["memcore:///work/memories/fact.md", "/work/memories/fact.md"],
    ["memcore:///", "/"],
    ["memcore://", "/"],
    ["MEMCORE:///x.md", "/x.md"],
    ["memcore:///x.md?a=b#c", "/x.md#c"],
    ["memcore:///work/memories/hostile.md#review", "/work/memories/hostile.md#review"],
    ["memcore:///x.md#%D0%B7%D0%B0", "/x.md#%D0%B7%D0%B0"],
    ["memcore:///x.md#за", "/x.md#%D0%B7%D0%B0"],
    ["memcore:///x.md#", "/x.md#"],
    ["memcore:///x.md?a=b#", "/x.md#"],
    ["memcore://app/review#top", "/-/review#top"],
    ["memcore://app", "/"],
    ["memcore://app/", "/"],
    ["memcore://APP/search", "/-/search"],
    ["memcore://app/search", "/-/search"],
    ["memcore://evil.example/x", null],
    ["memcore://localhost/x", null],
    ["https://example.com/", null],
    ["/work/memories/fact.md", null],
    ["fact.md", null],
    ["", null],
  ];
  for (const [input, want] of cases) assert.equal(httpHref(input), want, input);
});

test("schemeHref", () => {
  const base = "http://localhost:6362/work/memories/hostile.md";
  const cases = [
    ["fact.md", "memcore:///work/memories/fact.md"],
    ["../notes/a b.md", "memcore:///work/notes/a%20b.md"],
    ["/work/memories/fact.md", "memcore:///work/memories/fact.md"],
    ["/work/memories/fact.md#part", null],
    ["guide.md#review", null],
    ["http://localhost:6362/work/memories/guide.md#review", null],
    ["#review", null],
    ["fact.md#", null],
    ["fact.md?", null],
    ["http://localhost:6362/work", "memcore:///work"],
    ["/", "memcore:///"],
    ["/-/search", "memcore://app/search"],
    ["/-/", "memcore://app"],
    ["/-/search?q=x", null],
    ["#part", null],
    ["http://localhost:6363/work", null],
    ["https://example.com/", null],
    ["memcore:///work", null],
    ["mailto:a@example.com", null],
  ];
  for (const [input, want] of cases) assert.equal(schemeHref(input, base), want, input);
});

test("schemeHref and httpHref invert each other", () => {
  const base = "http://localhost:6362/";
  for (const p of ["/", "/work", "/a%20b/c%23.md", "/-/search"]) assert.equal(httpHref(schemeHref(p, base)), p, p);
});

test("isMarkdown", () => {
  const cases = [
    ["a.md", true],
    ["work/memories/fact.md", true],
    ["skills/x/SKILL.md", true],
    ["bin/run", false],
    ["bin/run.sh", false],
    ["skills/x/tool.py", false],
    ["notes/a.md.txt", false],
    ["", false],
  ];
  for (const [input, want] of cases) assert.equal(isMarkdown(input), want, input);
});

// A tree for the tests: the folder a holds the folder a/b and the document a/x.md, and a/b holds a/b/y.md.
function sampleTree() {
  const y = { path: "a/b/y.md", name: "y.md", folder: false };
  const b = { path: "a/b", name: "b/", folder: true, children: [y] };
  const x = { path: "a/x.md", name: "x.md", folder: false };
  const a = { path: "a", name: "a", folder: true, children: [b, x] };
  const z = { path: "z.md", name: "z.md", folder: false };
  const lazy = { path: "c", name: "c", folder: true };
  return [a, z, lazy];
}

const shape = (rows) => rows.map((r) => `${r.depth}:${r.node.path}`);

test("visibleRows", () => {
  const tree = sampleTree();
  const [a, , lazy] = tree, [b] = a.children;
  const cases = [
    ["a closed folder", [], ["0:a", "0:z.md", "0:c"]],
    ["an open folder", [a], ["0:a", "1:a/b", "1:a/x.md", "0:z.md", "0:c"]],
    ["a folder inside an open folder", [a, b], ["0:a", "1:a/b", "2:a/b/y.md", "1:a/x.md", "0:z.md", "0:c"]],
    ["an open folder inside a closed one", [b], ["0:a", "0:z.md", "0:c"]],
    ["an open folder that has not loaded", [lazy], ["0:a", "0:z.md", "0:c"]],
  ];
  for (const [name, open, want] of cases) assert.deepEqual(shape(visibleRows(tree, new Set(open))), want, name);
});

test("expanding an ancestor does not open its other occurrence in Parent folders", () => {
  const root = { path: "", folder: true, children: sampleTree() };
  const top = sampleTree()[0];
  const open = new Set([root, top]);
  const rows = visibleRows([root, top], open);
  assert.deepEqual(shape(rows), ["0:", "1:a", "1:z.md", "1:c", "0:a", "1:a/b", "1:a/x.md"]);
  assert.deepEqual(treeKey(rows, 1, "ArrowRight", open), { index: 1, open: "a" });
});

test("treeKey", () => {
  // The rows with a and a/b open: 0:a 1:a/b 2:a/b/y.md 1:a/x.md 0:z.md 0:c
  const tree = sampleTree();
  const open = new Set([tree[0], tree[0].children[0]]);
  const rows = visibleRows(tree, open);
  const closed = new Set();
  const rowsClosed = visibleRows(sampleTree(), closed);
  const cases = [
    ["Down at the first row", rows, open, 0, "ArrowDown", { index: 1 }],
    ["Down at the last row", rows, open, 5, "ArrowDown", { index: 5 }],
    ["Up at the first row", rows, open, 0, "ArrowUp", { index: 0 }],
    ["Up at the last row", rows, open, 5, "ArrowUp", { index: 4 }],
    ["Right on a closed folder", rowsClosed, closed, 0, "ArrowRight", { index: 0, open: "a" }],
    ["Right on an open folder", rows, open, 0, "ArrowRight", { index: 1 }],
    ["Right on a folder that has not loaded", rows, open, 5, "ArrowRight", { index: 5, open: "c" }],
    ["Right on a document", rows, open, 4, "ArrowRight", { index: 4 }],
    ["Left on an open folder", rows, open, 1, "ArrowLeft", { index: 1, close: "a/b" }],
    ["Left on a closed folder at the top", rowsClosed, closed, 0, "ArrowLeft", { index: 0 }],
    ["Left on a document", rows, open, 2, "ArrowLeft", { index: 1 }],
    ["Left on a document at the top", rows, open, 4, "ArrowLeft", { index: 4 }],
    ["Enter on a folder", rows, open, 1, "Enter", { index: 1, activate: true }],
    ["Enter on a document", rows, open, 3, "Enter", { index: 3, activate: true }],
    ["another key", rows, open, 0, "a", null],
  ];
  for (const [name, rs, op, index, key, want] of cases) assert.deepEqual(treeKey(rs, index, key, op), want, name);
  assert.equal(treeKey([], 0, "ArrowDown", open), null, "no rows");
});

test("reselect", () => {
  const tree = sampleTree();
  const before = visibleRows(tree, new Set([tree[0]])); // 0:a 1:a/b 1:a/x.md 0:z.md 0:c
  const after = visibleRows(tree, new Set([tree[0], tree[0].children[0]])); // 0:a 1:a/b 2:a/b/y.md 1:a/x.md 0:z.md 0:c
  const cases = [
    ["a row below a folder that loads", before, 2, after, 3],
    ["a row above it", before, 0, after, 0],
    ["the folder itself", before, 1, after, 1],
    ["a row that left", after, 2, before, 1],
    ["a row that left at the end", after, 5, after.slice(0, 2), 1],
    ["no rows", before, 0, [], 0],
  ];
  for (const [name, old, index, rows, want] of cases) assert.equal(reselect(old, index, rows), want, name);
});

test("fuzzyScore", () => {
  const cases = [
    ["no match", "xyz", "work/memories/fact.md", null],
    ["letters out of order", "tcaf", "fact.md", null],
    ["a match in order", "fct", "fact.md", [0, 2, 3]],
    ["case", "FACT", "work/Fact.md", [5, 6, 7, 8]],
    ["a space in the query", "f act", "fact.md", [0, 1, 2, 3]],
    ["the start of a part wins over an earlier letter", "wu", "awful/wiki-ux.md", [6, 11]],
    ["letters that follow each other win", "ab", "a-xb/ab", [5, 6]],
  ];
  for (const [name, q, p, want] of cases) {
    const got = fuzzyScore(q, p);
    assert.deepEqual(got && got.positions, want, name);
  }
  assert.deepEqual(fuzzyScore("", "a.md"), { score: 0, positions: [] }, "an empty query");
  assert.ok(fuzzyScore("fact", "memories/fact.md").score > fuzzyScore("fact", "memories/factory/a.md").score, "the last part");
});

test("fuzzyRank", () => {
  const order = (q, paths, limit = 20) => fuzzyRank(q, paths, limit).map((m) => m.path);
  assert.deepEqual(order("wux", ["wiki/ux-old/a.md", "notes/ideas/wiki-ux.md", "work/x.md"]), ["notes/ideas/wiki-ux.md", "wiki/ux-old/a.md"], "wux");
  assert.deepEqual(order("fact", ["memories/factory/a.md", "memories/fact.md"]), ["memories/fact.md", "memories/factory/a.md"], "fact");
  assert.deepEqual(order("a", ["a.md", "b/a.md", "c/a.md", "d/a.md"], 2), ["a.md", "b/a.md"], "the limit");
  assert.deepEqual(order("x", ["b/x.md", "a/x.md", "aa/x.md"]), ["a/x.md", "b/x.md", "aa/x.md"], "a tie goes to the shorter path, then the alphabet");
  assert.deepEqual(order("", ["a.md"]), [], "an empty query");
  assert.deepEqual(order("  ", ["a.md"]), [], "a query of spaces");
  const [m] = fuzzyRank("work", [{ path: "work", folder: true }], 20);
  assert.deepEqual(m, { path: "work", folder: true, score: m.score, positions: [0, 1, 2, 3] }, "a folder keeps its mark");
});

test("fuzzyRank near", () => {
  const order = (q, paths, near) => fuzzyRank(q, paths, 20, near).map((m) => m.path);
  assert.deepEqual(order("x", ["a/x.md", "b/x.md"], "b/y.md"), ["b/x.md", "a/x.md"], "the folder of the open page wins a tie");
  assert.deepEqual(order("x", ["a/x.md", "b/x.md"], ""), ["a/x.md", "b/x.md"], "no open page keeps the alphabet");
  assert.deepEqual(order("x", ["work/a/x.md", "work/b/x.md"], "work/b/c/d.md"), ["work/b/x.md", "work/a/x.md"], "more shared folders win");
  assert.deepEqual(order("x", ["b/x.md", "a/x.md"], "b"), ["b/x.md", "a/x.md"], "an open folder shares its own name");
  assert.deepEqual(order("x", ["a/x.md", "work/notes/x.md"], "work/notes/y.md"), ["work/notes/x.md", "a/x.md"], "the shared folders decide before the length");
  assert.deepEqual(order("fact", ["b/fact.md", "a/factory/x.md"], "a/y.md"), ["b/fact.md", "a/factory/x.md"], "the score decides before the folders");
});

test("strongPath", () => {
  const cases = [
    ["one word", "wiki", "notes/ideas/wiki-ux.md", true],
    ["case", "WIKI", "notes/ideas/wiki-ux.md", true],
    ["two words in another order", "ux wiki", "notes/ideas/wiki-ux.md", true],
    ["a word that the path lacks", "wiki plan", "notes/ideas/wiki-ux.md", false],
    ["letters apart", "wux", "notes/ideas/wiki-ux.md", false],
    ["an empty query", "  ", "notes/ideas/wiki-ux.md", false],
  ];
  for (const [name, q, p, want] of cases) assert.equal(strongPath(q, p), want, name);
});

test("finderRows", () => {
  const rows = (q, paths, hits, limit = 20, near = "") => finderRows(q, paths, hits, limit, near).map((r) => r.kind + " " + r.path);
  const paths = ["notes/ideas/wiki-ux.md", "plans/mermaid.md", "notes/memo-rem-aid.md", "memories/recall.md"];
  assert.deepEqual(
    rows("mermaid", paths, [{ path: "notes/diagrams.md", text: "a mermaid chart" }]),
    ["name plans/mermaid.md", "text notes/diagrams.md", "name notes/memo-rem-aid.md"],
    "a strong path, then the hits, then the paths of letters apart",
  );
  assert.deepEqual(rows("ux wiki", paths, []), ["name notes/ideas/wiki-ux.md"], "a query with its words in another order");
  assert.deepEqual(
    rows("mermaid", paths, [{ path: "plans/mermaid.md", text: "x" }, { path: "notes/memo-rem-aid.md", text: "y" }]),
    ["name plans/mermaid.md", "text notes/memo-rem-aid.md"],
    "a hit that is a strong path, and a hit that is a weak match, each give one row",
  );
  const many = Array.from({ length: 30 }, (_, i) => `a${String(i).padStart(2, "0")}/x.md`).concat(["zzz/x/x/x/x/xmd/x.md"]);
  assert.ok(!fuzzyRank("xmd", many, 20).some((m) => m.path === "zzz/x/x/x/x/xmd/x.md"), "fuzzyRank cuts the strong path");
  assert.equal(rows("xmd", many, [], 20)[0], "name zzz/x/x/x/x/xmd/x.md", "a strong path below the limit of fuzzyRank comes first");
  assert.deepEqual(rows("mermaid", paths, [{ path: "notes/diagrams.md", text: "a mermaid chart" }], 2), ["name plans/mermaid.md", "text notes/diagrams.md"], "the limit cuts last");
  assert.deepEqual(rows("", paths, [{ path: "a.md", text: "x" }]), [], "an empty query");
  const [hit] = finderRows("chart", [], [{ path: "notes/diagrams.md", text: "a mermaid chart" }], 20, "");
  assert.deepEqual(hit, { kind: "text", path: "notes/diagrams.md", folder: false, positions: [], text: "a mermaid chart" }, "a row of text keeps the text");
  const [name] = finderRows("work", [{ path: "work", folder: true }], [], 20, "");
  assert.deepEqual(name, { kind: "name", path: "work", folder: true, positions: [0, 1, 2, 3], text: "" }, "a row of a name keeps the mark of a folder");
  assert.deepEqual(
    rows("x", ["a/x.md", "b/x.md"], [], 20, "b/y.md"),
    ["name b/x.md", "name a/x.md"],
    "the folder of the open page wins a tie of strong paths",
  );
});

test("acceptLine", () => {
  const full = "a".repeat(64);
  assert.equal(acceptLine([full]), "memcore accept " + full);
  assert.equal(acceptLine(["0123456789ab"]), "memcore accept 0123456789ab");
  assert.equal(acceptLine(["0123456789ab", "ba9876543210"]), "memcore accept 0123456789ab ba9876543210");
});

test("headingSlugs", () => {
  const cases = [
    [["!!!", "section", "A", "A-1", "A"], ["section", "section-1", "a", "a-1", "a-2"]],
    [["Hello, World!"], ["hello-world"]],
    [["two  spaces"], ["two--spaces"]],
    [["snake_case and-dash"], ["snake_case-and-dash"]],
    [["Заглавие Две"], ["заглавие-две"]],
    [[""], ["section"]],
    [["Review", "review", "Review"], ["review", "review-1", "review-2"]],
    [["a-1", "a", "a"], ["a-1", "a", "a-2"]],
    [["Café 2"], ["café-2"]],
    [["٣ digits"], ["٣-digits"]],
    [["Ⅻ ½ x"], ["--x"]],
  ];
  for (const [input, want] of cases) assert.deepEqual(headingSlugs(input), want, input.join("|"));
});

test("fragmentTarget", () => {
  const cases = [
    ["", ""],
    ["#", ""],
    ["#review", "review"],
    ["#%D0%B7%D0%B0", "за"],
    ["#%25D0", "%D0"],
    ["#%E0%A4%A", ""],
    ["#%", ""],
    ["#L12", "L12"],
  ];
  for (const [input, want] of cases) assert.equal(fragmentTarget(input), want, input);
});

test("headingSlugs of many equal headings", () => {
  const texts = new Array(20000).fill("A");
  texts.push("a-1", "a-19999", "A");
  const start = Date.now();
  const slugs = headingSlugs(texts);
  assert.ok(Date.now() - start < 1000, "headingSlugs took over a second");
  assert.equal(slugs[0], "a");
  assert.equal(slugs[19999], "a-19999");
  assert.deepEqual(slugs.slice(20000), ["a-1-1", "a-19999-1", "a-20000"]);
  assert.equal(new Set(slugs).size, slugs.length);
});

test("viewOf", () => {
  const cases = [
    ["", true, false, null],
    ["?view=source", true, false, null],
    ["?view=source", false, false, null],
    ["", true, true, "rendered"],
    ["?view=source", true, true, "source"],
    ["?a=b&view=source", true, true, "source"],
    ["?view=rendered", true, true, "rendered"],
    ["?view=other", true, true, "rendered"],
    ["", false, true, "source"],
    ["?view=rendered", false, true, "source"],
  ];
  for (const [search, markdown, hasRaw, want] of cases) assert.equal(viewOf(search, markdown, hasRaw), want, `${search} ${markdown} ${hasRaw}`);
});

test("rawOf", () => {
  const cases = [
    ["work/bin/tool.sh", "memcore://app/raw/work/bin/tool.sh", "/-/raw/work/bin/tool.sh"],
    ["work/notes/a b.md", "memcore://app/raw/work/notes/a%20b.md", "/-/raw/work/notes/a%20b.md"],
    ["work/c#d.md", "memcore://app/raw/work/c%23d.md", "/-/raw/work/c%23d.md"],
    ["work/e?f.md", "memcore://app/raw/work/e%3Ff.md", "/-/raw/work/e%3Ff.md"],
    ["work/g%h.md", "memcore://app/raw/work/g%25h.md", "/-/raw/work/g%25h.md"],
    ["work/заметка.md", "memcore://app/raw/work/%D0%B7%D0%B0%D0%BC%D0%B5%D1%82%D0%BA%D0%B0.md", "/-/raw/work/%D0%B7%D0%B0%D0%BC%D0%B5%D1%82%D0%BA%D0%B0.md"],
  ];
  for (const [p, scheme, http] of cases) {
    assert.equal(rawOf(p), scheme, p);
    assert.equal(httpHref(rawOf(p)), http, p);
    assert.equal(pathOf(httpHref(rawOf(p)).slice("/-/raw".length)), p, p);
  }
});

test("the collapsed path keeps the root and every full ancestor, including hostile names", () => {
  const parts = pathCrumbs("work/<script>/#%?/test.md");
  assert.deepEqual(parts.map(({ name }) => name), ["~", "work", "<script>", "#%?", "test.md"]);
  assert.deepEqual(parts.map(({ path }) => schemeOf(path)), [
    "memcore:///", "memcore:///work", "memcore:///work/%3Cscript%3E",
    "memcore:///work/%3Cscript%3E/%23%25%3F", "memcore:///work/%3Cscript%3E/%23%25%3F/test.md",
  ]);
  assert.deepEqual(pathCrumbs(""), [{ name: "~", path: "" }]);
});
