// The tests of the pure functions of the page. node --test runs them, with no npm and no package.json.
import { test } from "node:test";
import assert from "node:assert/strict";
import { pathOf, hrefOf, schemeOf, httpHref, isMarkdown } from "../static/nav.js";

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
    ["memcore:///x.md?a=b#c", "/x.md"],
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
