import { test } from "node:test";
import assert from "node:assert/strict";
import { timelineModel, timelinePair, timelinePin, timelineStep } from "../static/timeline.js";

const memory = "a".repeat(32);
const plan = "b".repeat(32);
const reused = "c".repeat(32);
const oldPath = "work/app/memories/release.md";
const newPath = "work/memories/release.md";
const planPath = "work/plans/staging.md";
const id = (n) => n.toString(16).padStart(64, "0");
const on = (day) => `2026-12-${day}T12:00:00Z`;

function version(n, doc_id, time, path, parents = []) {
  return Object.freeze({ version_id: id(n), doc_id, time, path, parents: Object.freeze(parents.map(id)) });
}

test("the December scope follows the memory's parent across an interleaved forget and a move", () => {
  const first = version(1, memory, on(11), oldPath);
  const move = version(3, memory, on(13), newPath, [1]);
  const edit = version(4, memory, on(14), newPath, [3]);
  const firstPlan = version(2, plan, on(11), planPath);
  const forget = version(5, plan, on(12), planPath, [2]);
  const replacement = version(6, reused, on(14), oldPath);
  const rows = Object.freeze([edit, replacement, move, forget, first, firstPlan]);
  const scope = timelineModel(rows, false);

  assert.deepEqual(scope.versions, [firstPlan, first, forget, move, replacement, edit]);
  assert.deepEqual(rows, [edit, replacement, move, forget, first, firstPlan]);
  assert.deepEqual([...scope.documents.keys()].sort(), [memory, plan, reused]);
  assert.deepEqual(scope.documents.get(memory), [first, move, edit]);
  assert.deepEqual(scope.documents.get(plan), [firstPlan, forget]);
  assert.deepEqual(scope.documents.get(reused), [replacement]);
  for (const [name, selected, earlier, state] of [
    ["move across levels", move, first, "known"],
    ["forget the plan", forget, firstPlan, "known"],
    ["first version at a reused path", replacement, null, "none"],
  ]) {
    const pair = timelinePair(scope, selected.version_id);
    assert.equal(pair.right, selected, name);
    assert.equal(pair.left, earlier, name);
    assert.equal(pair.leftID, earlier?.version_id ?? null, name);
    assert.equal(pair.leftState, state, name);
  }
  assert.equal(timelinePair(scope, edit.version_id).head, null);
  assert.equal(timelinePair(scope, edit.version_id.slice(0, 12)), null);

  const narrow = timelineModel(Object.freeze([edit, move, forget]), false);
  const pair = timelinePair(narrow, move.version_id);
  assert.equal(pair.leftID, first.version_id);
  assert.equal(pair.left, null);
  assert.equal(pair.leftState, "unlisted");
  assert.equal(pair.right, move);
});

test("ordering reverses the server order with full precision and keeps a clock discrepancy", () => {
  const a = version(5, memory, "2026-12-11T12:00:00.000000001Z", oldPath);
  const b = version(9, plan, a.time, planPath);
  const c = version(7, memory, "2026-12-11T12:00:00.000000002Z", oldPath, [5]);
  const d = version(8, memory, a.time, oldPath, [7]);
  const scopeRows = Object.freeze([c, a, d, b]);
  const documentRows = Object.freeze([d, c, a]);

  assert.deepEqual(timelineModel(scopeRows, false).versions, [b, d, a, c]);
  assert.deepEqual(scopeRows, [c, a, d, b]);
  const model = timelineModel(documentRows, true);
  assert.deepEqual(model.versions, [a, c, d]);
  assert.deepEqual(documentRows, [d, c, a]);
  const reversed = timelinePair(model, d.version_id);
  assert.equal(reversed.left.time, c.time);
  assert.equal(reversed.right.time, d.time);
  assert.equal(reversed.clockDiscrepancy, true);
  const pinned = timelinePair(model, d.version_id, timelinePin(model, c.version_id));
  assert.equal(pinned.left, a);
  assert.equal(pinned.clockDiscrepancy, true, "The first parent still has a later time.");
  assert.equal(timelinePair(model, c.version_id).clockDiscrepancy, false);

  const equal = version(10, memory, c.time, newPath, [7]);
  assert.equal(timelinePair(timelineModel([equal, c, a], true), equal.version_id).clockDiscrepancy, false);
});

test("merges keep the first stored parent and complete documents identify every head", () => {
  const base = version(1, memory, on(11), oldPath);
  const left = version(3, memory, on(13), oldPath, [1]);
  const right = version(4, memory, on(13), oldPath, [1]);
  const otherHead = version(6, memory, on(14), oldPath, [1]);
  const merge = version(7, memory, on(14), newPath, [2, 3, 4]);
  const model = timelineModel([otherHead, merge, left, right, base], true);
  const pair = timelinePair(model, merge.version_id);

  assert.equal(pair.leftID, id(2));
  assert.equal(pair.left, null);
  assert.equal(pair.leftState, "missing");
  assert.deepEqual(pair.otherParents, [left.version_id, right.version_id]);
  assert.deepEqual(merge.parents, [id(2), id(3), id(4)]);
  for (const [name, selected, head] of [
    ["merge head", merge, true],
    ["independent head", otherHead, true],
    ["side before the merge", left, false],
    ["first version", base, false],
  ]) {
    assert.equal(timelinePair(model, selected.version_id).head, head, name);
  }
  for (const [name, history, selected] of [
    ["unknown first parent", model, merge],
    ["no first parent", model, base],
    ["incomplete scope", timelineModel([left, base], false), left],
  ]) {
    assert.equal(timelinePin(history, selected.version_id), null, name);
  }

  const marked = { ...merge, missing_parent: true };
  for (const [name, firstParent, state] of [
    ["scope may omit a first parent even when another parent is missing", null, "unlisted"],
    ["scope can know the first parent with the same missing parent mark", version(2, memory, on(12), oldPath, [1]), "known"],
    ["a different document cannot provide the earlier text", version(2, plan, on(12), planPath), "mismatch"],
  ]) {
    const rows = firstParent ? [marked, firstParent] : [marked];
    const scope = timelineModel(rows, false);
    const picked = timelinePair(scope, marked.version_id);
    assert.equal(picked.right, marked, name);
    assert.equal(picked.leftState, state, name);
    assert.equal(picked.leftID, id(2), name);
    assert.equal(picked.left, state === "known" ? firstParent : null, name);
    if (state === "mismatch") assert.equal(timelinePin(timelineModel(rows, true), marked.version_id), null, name);
  }
});

test("pinning follows known ancestry and skips disabled changes", () => {
  const first = version(1, memory, on(11), oldPath);
  const pin = version(2, memory, on(13), oldPath, [1]);
  const active = version(3, memory, on(13), newPath, [2]);
  const sibling = version(4, memory, on(14), oldPath, [1]);
  const gap = version(5, memory, on(14), newPath, [22]);
  const later = version(6, memory, on(14), newPath, [3, 4]);
  const siblingHead = version(7, memory, "2026-12-14T16:00:00Z", oldPath, [1]);
  const rows = Object.freeze([siblingHead, later, gap, sibling, active, pin, first]);
  const model = timelineModel(rows, true);
  const pinned = timelinePin(model, active.version_id);
  assert.equal(pinned.id, pin.version_id);
  assert.deepEqual(pinned.enabled, new Set([active.version_id, later.version_id]));
  assert.equal(timelinePair(model, siblingHead.version_id).head, true);
  for (const [name, selected, allowed, earlier] of [
    ["selected child", active, true, pin],
    ["merge descendant", later, true, pin],
    ["ancestor of pin", first, false, null],
    ["pin itself", pin, false, null],
    ["merged sibling", sibling, false, null],
    ["unmerged sibling head", siblingHead, false, null],
    ["missing link", gap, false, null],
  ]) {
    const pair = timelinePair(model, selected.version_id, pinned);
    assert.equal(pair !== null, allowed, name);
    if (allowed) assert.equal(pair.left, earlier, name);
  }
  for (const [name, selected, step, mode, expected] of [
    ["skip disabled rows forward", active, 1, pinned, later],
    ["skip disabled rows backward", later, -1, pinned, active],
    ["stop before the disabled sibling head", later, 1, pinned, later],
    ["stop at the first descendant", active, -1, pinned, active],
    ["unpin enables the sibling", active, 1, null, sibling],
  ]) {
    assert.equal(timelineStep(model, selected.version_id, step, mode), expected.version_id, name);
  }

  const scope = timelineModel(rows, false);
  for (const [name, history, fixed] of [
    ["unpin uses the first parent", model, null],
    ["leaving Document clears the pin", scope, pinned],
  ]) {
    assert.equal(timelinePair(history, later.version_id, fixed).left, active, name);
  }
});
