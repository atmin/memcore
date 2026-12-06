// The tests of the diff of the review page. node --test runs them, with no npm and no package.json. The cases of
// diff-cases.json are shared with internal/commands/lines_test.go, so the page shows the diff of memcore review.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { diffOps, diffRows, renderDiff, splitLines } from "../static/diff.js";

const shared = JSON.parse(readFileSync(new URL("./diff-cases.json", import.meta.url), "utf8"));

// unifiedText joins the rows as memcore review prints them.
const unifiedText = (rows) => rows.map((r) => r.text + "\n").join("");

test("diffRows matches unified on each shared case", () => {
  const [oldName, newName] = shared.names;
  for (const c of shared.cases) assert.equal(unifiedText(diffRows(oldName, newName, c.old, c.new)), c.want, c.name);
});

test("diffRows gives each line its kind", () => {
  const rows = diffRows("a", "b", "x\ny", "x\n--- z\n");
  assert.deepEqual(rows.map((r) => r.kind), ["file", "file", "hunk", "same", "del", "note", "add"]);
  assert.equal(rows[6].text, "+--- z");
});

// budgetCase builds the case past the budget, as lines_test.go does: 2,100 lines x<i> against 2,100 lines y<i>,
// with one kept line at the start, one in the middle and one at the end.
function budgetCase() {
  const a = ["start\n"];
  const b = ["start\n"];
  for (let i = 0; i < 2100; i++) {
    if (i === 1050) {
      a.push("middle\n");
      b.push("middle\n");
    }
    a.push(`x${i}\n`);
    b.push(`y${i}\n`);
  }
  a.push("end\n");
  b.push("end\n");
  return { a, b };
}

test("diffOps past the budget removes and then adds every line between the common ends", () => {
  const { a, b } = budgetCase();
  const ops = diffOps(a, b);
  const mid = a.length - 2;
  assert.deepEqual(ops[0], { kind: " ", text: "start\n" });
  assert.deepEqual(ops.slice(1, 1 + mid), a.slice(1, -1).map((text) => ({ kind: "-", text })));
  assert.deepEqual(ops.slice(1 + mid, 1 + 2 * mid), b.slice(1, -1).map((text) => ({ kind: "+", text })));
  assert.deepEqual(ops[ops.length - 1], { kind: " ", text: "end\n" });
  assert.equal(ops.length, 2 + 2 * mid);
});

test("splitLines keeps each newline", () => {
  assert.deepEqual(splitLines(""), []);
  assert.deepEqual(splitLines("a\nb"), ["a\n", "b"]);
  assert.deepEqual(splitLines("a\n\n"), ["a\n", "\n"]);
});

// fake builds plain objects as el of wiki.js builds elements: a string child is text.
const fake = (tag, attrs, ...kids) => ({ tag, attrs, kids: kids.flat() });

test("renderDiff builds a pre of spans, each line as text", () => {
  const pre = renderDiff(fake, "a@1", "a@2", "x\n", "x\n<script>alert(1)</script>\n");
  assert.equal(pre.tag, "pre");
  assert.deepEqual(pre.attrs, { class: "diff" });
  assert.deepEqual(pre.kids.map((s) => [s.tag, s.attrs.class, s.kids]), [
    ["span", "file", ["--- a@1\n"]],
    ["span", "file", ["+++ a@2\n"]],
    ["span", "hunk", ["@@ -1 +1,2 @@\n"]],
    ["span", "same", [" x\n"]],
    ["span", "add", ["+<script>alert(1)</script>\n"]],
  ]);
});

test("renderDiff of equal texts is an empty pre", () => {
  assert.deepEqual(renderDiff(fake, "a", "b", "x\n", "x\n").kids, []);
});
