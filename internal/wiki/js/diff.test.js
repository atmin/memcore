// The tests of the diff of the review page. node --test runs them, with no npm and no package.json. The cases of
// diff-cases.json are shared with internal/commands/lines_test.go, so the page shows the diff of memcore review.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

const dir = execFileSync("go", ["list", "-mod=readonly", "-f", "{{.Dir}}", "github.com/atmin/git-ribbon/viewer"], {
  cwd: new URL("../../../", import.meta.url), encoding: "utf8",
}).trim();
const { diffOps, diffRows, fits } = await import(pathToFileURL(join(dir, "viewer.js")));

const shared = JSON.parse(readFileSync(new URL("./diff-cases.json", import.meta.url), "utf8"));

// unifiedText joins the rows as memcore review prints them.
const unifiedText = (rows) => rows.map((r) => r.text + "\n").join("");

test("diffRows matches unified on each shared case", () => {
  const [oldName, newName] = shared.names;
  for (const c of shared.cases) assert.equal(unifiedText(diffRows(oldName, newName, c.old, c.new)), c.want, c.name);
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

test("Side by side allows 1 MiB and 10,000 lines per text", () => {
  const mib = 1024 * 1024;
  assert.equal(fits("a".repeat(256 * 1024 + 1)).bytesFit, true);
  for (const text of ["x".repeat(mib), "é".repeat(mib / 2)]) {
    assert.equal(fits(text).bytesFit, true);
    assert.equal(fits(text + "x").bytesFit, false);
  }
  assert.equal(fits("\n".repeat(9999)).linesFit, true);
  assert.equal(fits("\n".repeat(10000)).linesFit, false);
});
