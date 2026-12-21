// The tests of the lines of the code of the page. node --test runs them, with no npm and no package.json.
import { test } from "node:test";
import assert from "node:assert/strict";
import { languageOf, fenceLanguage, fits, highlightLines, tokenLines, renderLines, renderFence, MAX_BYTES, MAX_LINES } from "../static/tokens.js";

test("languageOf by the extension", () => {
  const cases = [
    ["bin/run.sh", "bash"],
    ["bin/run.bash", "bash"],
    ["bin/run.zsh", "bash"],
    ["bin/main.go", "go"],
    ["skills/x/run.py", "python"],
    ["skills/x/app.js", "javascript"],
    ["skills/x/app.mjs", "javascript"],
    ["skills/x/app.ts", "typescript"],
    ["skills/x/data.json", "json"],
    ["skills/x/data.yaml", "yaml"],
    ["skills/x/data.yml", "yaml"],
    ["skills/x/Cargo.toml", "toml"],
    ["skills/x/query.sql", "sql"],
    ["skills/x/page.css", "css"],
    ["skills/x/page.html", "markup"],
    ["skills/x/feed.xml", "markup"],
    ["skills/x/icon.svg", "markup"],
    ["skills/x/change.diff", "diff"],
    ["skills/x/change.patch", "diff"],
    ["skills/x/main.rs", "rust"],
    ["skills/x/SKILL.md", "markdown"],
    ["skills/x/RUN.SH", "bash"],
    ["skills/x/notes.txt", ""],
    ["bin/check", ""],
  ];
  for (const [p, want] of cases) assert.equal(languageOf(p, "echo\n"), want, p);
  // A known extension wins over a shebang, and a name with no known extension reads the shebang.
  assert.equal(languageOf("bin/run.sh", "#!/usr/bin/env python3\n"), "bash");
  assert.equal(languageOf("skills/x/notes.txt", "#!/usr/bin/env python3\n"), "python");
  assert.equal(languageOf("bin/.profile", "#!/bin/sh\n"), "bash");
});

test("languageOf by the shebang", () => {
  const cases = [
    ["#!/bin/sh\necho", "bash"],
    ["#!/bin/bash\necho", "bash"],
    ["#!/bin/zsh\necho", "bash"],
    ["#!/usr/bin/python\nprint()", "python"],
    ["#!/usr/bin/python3\nprint()", "python"],
    ["#!/usr/bin/env node\nconsole.log()", "javascript"],
    ["#!/usr/bin/env bash\necho", "bash"],
    ["#! /bin/sh\necho", "bash"],
    ["#!/usr/bin/env sh\r\necho", "bash"],
    ["#!/usr/bin/env ruby\nputs", ""],
    ["#!/usr/bin/perl\nprint", ""],
    ["#!/usr/bin/env\n", ""],
    ["echo\n#!/bin/sh\n", ""],
    ["", ""],
  ];
  for (const [text, want] of cases) assert.equal(languageOf("bin/check", text), want, text);
});

test("fenceLanguage", () => {
  const cases = [
    ["go", "go"],
    ['Go title="x"', "go"],
    ["  Python  ", "python"],
    ["", ""],
    [undefined, ""],
  ];
  for (const [info, want] of cases) assert.equal(fenceLanguage(info), want, String(info));
});

// fakePrism returns a Prism with the grammars of names, whose tokenize records each call and gives the text whole.
function fakePrism(...names) {
  const prism = { calls: 0, languages: { extend() {} } };
  for (const n of names) prism.languages[n] = { rule: /x/ };
  prism.tokenize = (text, grammar) => {
    prism.calls++;
    assert.equal(typeof grammar, "object");
    return [text];
  };
  return prism;
}

// make is a fake factory of elements: { tag, attrs, kids }.
const make = (tag, attrs, ...kids) => ({ tag, attrs: attrs || {}, kids: kids.flat() });

// textOf joins the text of nodes of make.
const textOf = (nodes) => nodes.map((n) => (typeof n === "string" ? n : textOf(n.kids))).join("");

test("tokenLines of nested tokens and aliases", () => {
  const tokens = [
    "a ",
    { type: "keyword", content: "func", alias: "important" },
    " ",
    { type: "string", content: ["\"x", { type: "escape", content: "\\n", alias: ["char", "Bad Name", "x\"y"] }, "\""] },
    "\n\n",
    { type: "comment", content: "/* one\ntwo */", alias: "<script>" },
    { type: "__proto__", content: "z" },
    "\n",
  ];
  assert.deepEqual(tokenLines(tokens), [
    [
      { text: "a ", classes: [] },
      { text: "func", classes: ["t-keyword", "t-important"] },
      { text: " ", classes: [] },
      { text: "\"x", classes: ["t-string"] },
      { text: "\\n", classes: ["t-string", "t-escape", "t-char"] },
      { text: "\"", classes: ["t-string"] },
    ],
    [],
    [{ text: "/* one", classes: ["t-comment"] }],
    [
      { text: "two */", classes: ["t-comment"] },
      { text: "z", classes: [] },
    ],
    [],
  ]);
});

test("renderLines with numbers", () => {
  const lines = tokenLines(["one <script>\n", { type: "keyword", content: "two" }, "\n"]);
  const nodes = renderLines(make, lines, true);
  assert.equal(nodes.length, 3);
  assert.equal(textOf(nodes), "one <script>\ntwo\n");
  nodes.forEach((n, i) => {
    const num = String(i + 1);
    assert.deepEqual(n.attrs, { class: "line", id: "L" + num });
    assert.deepEqual(n.kids[0], { tag: "a", attrs: { class: "ln gr-link", href: "#L" + num, "aria-hidden": "true", tabindex: "-1", "data-line": num }, kids: [] });
  });
  assert.deepEqual(nodes[0].kids.slice(1), ["one <script>", "\n"]);
  assert.deepEqual(nodes[1].kids.slice(1), [{ tag: "span", attrs: { class: "t-keyword" }, kids: ["two"] }, "\n"]);
  assert.deepEqual(nodes[2].kids.slice(1), []);
});

test("renderLines with no numbers", () => {
  const text = "a\n\nb";
  const nodes = renderLines(make, tokenLines([text]), false);
  assert.equal(textOf(nodes), text);
  for (const n of nodes) assert.deepEqual(n.attrs, { class: "line" });
  assert.ok(nodes.every((n) => n.kids.every((k) => typeof k === "string")));
});

test("highlightLines uses a grammar only when it is an own object", () => {
  const prism = fakePrism("go");
  assert.deepEqual(highlightLines("x\ny", "go", prism), [[{ text: "x", classes: [] }], [{ text: "y", classes: [] }]]);
  assert.equal(prism.calls, 1);
  for (const language of ["constructor", "extend", "toString", "__proto__", "missing", ""]) {
    assert.deepEqual(highlightLines("x", language, prism), [[{ text: "x", classes: [] }]], language);
  }
  assert.equal(prism.calls, 1);
  assert.deepEqual(highlightLines("x", "go", undefined), [[{ text: "x", classes: [] }]]);
});

test("the limit of the bytes", () => {
  assert.equal(MAX_BYTES, 262144);
  const cases = [
    ["a".repeat(262143), true],
    ["a".repeat(262144), true],
    ["a".repeat(262145), false],
    ["Ж".repeat(131072), true],
    ["Ж".repeat(131072) + "a", false],
  ];
  for (const [text, tokenized] of cases) {
    const prism = fakePrism("go");
    const lines = highlightLines(text, "go", prism);
    assert.equal(prism.calls, tokenized ? 1 : 0, `${text.length} units`);
    assert.equal(lines.length, 1);
    assert.equal(lines[0][0].text, text);
    assert.equal(fits(text).bytesFit, tokenized);
  }
});

test("the limit of the lines", () => {
  assert.equal(MAX_LINES, 10000);
  const cases = [
    ["a\n".repeat(9998) + "a", 9999, true],
    ["a\n".repeat(9999) + "a", 10000, true],
    ["a\n".repeat(10000) + "a", 10001, false],
    ["a\n".repeat(9999), 10000, true],
    ["a\n".repeat(10000), 10001, false],
    ["", 1, true],
    ["\n", 2, true],
  ];
  for (const [text, lines, fit] of cases) {
    const prism = fakePrism("go");
    assert.deepEqual(fits(text), { lines, linesFit: fit, bytesFit: true });
    const got = highlightLines(text, "go", prism);
    if (fit) {
      assert.equal(got.length, lines);
      assert.equal(prism.calls, 1);
    } else {
      assert.equal(got, null);
      assert.equal(prism.calls, 0);
    }
  }
});

test("fits makes no array of the lines", () => {
  const text = "\n".repeat(1024 * 1024);
  const split = String.prototype.split;
  const match = String.prototype.match;
  let calls = 0;
  String.prototype.split = function (...args) {
    calls++;
    return split.apply(this, args);
  };
  String.prototype.match = function (...args) {
    calls++;
    return match.apply(this, args);
  };
  let f;
  let lines;
  const prism = fakePrism("go");
  try {
    f = fits(text);
    lines = highlightLines(text, "go", prism);
  } finally {
    String.prototype.split = split;
    String.prototype.match = match;
  }
  assert.equal(calls, 0);
  assert.deepEqual(f, { lines: 1024 * 1024 + 1, linesFit: false, bytesFit: false });
  assert.equal(lines, null);
  assert.equal(prism.calls, 0);
});

test("renderFence shares the lines of an article", () => {
  const prism = fakePrism("go");
  let made = 0;
  const counting = (...args) => {
    made++;
    return make(...args);
  };
  let remaining = 10000;
  const fences = ["a\n".repeat(5999) + "a", "b\n".repeat(3999) + "b", "c"];
  const out = [];
  for (const text of fences) {
    const before = { made, calls: prism.calls };
    const { nodes, used } = renderFence(counting, text, "go", prism, remaining);
    out.push({ nodes, used, made: made - before.made, calls: prism.calls - before.calls });
    remaining -= used;
    assert.equal(textOf(nodes), text);
  }
  assert.deepEqual(out.map((o) => o.used), [6000, 4000, 0]);
  assert.deepEqual(out.map((o) => o.calls), [1, 1, 0]);
  assert.equal(out[2].made, 0);
  assert.deepEqual(out[2].nodes, ["c"]);
  assert.equal(remaining, 0);
});

test("renderFence of a fence over the lines", () => {
  const prism = fakePrism("go");
  const text = "a\n".repeat(10000);
  const { nodes, used } = renderFence(make, text, "go", prism, Infinity);
  assert.deepEqual(nodes, [text]);
  assert.equal(used, 0);
  assert.equal(prism.calls, 0);
});

test("renderLines of a line of many tokens", () => {
  // A JSON array of 70,000 zeros is 140,001 bytes on one line, and Prism gives a token for each number and mark.
  const tokens = ["["];
  for (let i = 0; i < 70000; i++) tokens.push({ type: "number", content: "0" }, i < 69999 ? { type: "punctuation", content: "," } : "]");
  const lines = tokenLines(tokens);
  assert.equal(lines.length, 1);
  const nodes = renderLines(make, lines, true);
  assert.equal(nodes[0].kids.length, 140002);
  assert.equal(textOf(nodes), "[" + "0,".repeat(69999) + "0]");
});

test("languageOf reads a bounded first line", () => {
  assert.equal(languageOf("bin/check", "#!/usr/bin/env python3 " + "x ".repeat(1e6)), "python");
  assert.equal(languageOf("bin/check", "#!" + " ".repeat(300) + "/bin/sh\n"), "");
});

test("renderFence counts the last line feed of a fence", () => {
  // marked keeps a blank last line of a fence as a line feed at the end of its text, which is one more line.
  const prism = fakePrism("go");
  const under = "a\n".repeat(9999);
  const fit = renderFence(make, under, "go", prism, Infinity);
  assert.equal(fit.used, 10000);
  assert.equal(textOf(fit.nodes), under);
  const over = "a\n".repeat(10000);
  const plain = renderFence(make, over, "go", prism, Infinity);
  assert.deepEqual(plain, { nodes: [over], used: 0 });
});

test("a source over the bytes alone shows numbered plain lines", () => {
  // Source calls renderLines(el, lines, true) for every text that highlightLines does not refuse.
  const text = ("a".repeat(99) + "\n").repeat(2700);
  assert.deepEqual(fits(text), { lines: 2701, linesFit: true, bytesFit: false });
  const prism = fakePrism("go");
  const lines = highlightLines(text, "go", prism);
  assert.equal(prism.calls, 0);
  const nodes = renderLines(make, lines, true);
  assert.equal(nodes.length, 2701);
  assert.equal(textOf(nodes), text);
  assert.deepEqual(nodes[2699].attrs, { class: "line", id: "L2700" });
  assert.equal(nodes[2699].kids[0].attrs["data-line"], "2700");
  assert.ok(nodes.every((n) => n.kids.slice(1).every((k) => typeof k === "string")));
});
