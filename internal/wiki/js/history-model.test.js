import { test } from "node:test";
import assert from "node:assert/strict";
import { historyModel, selectedPairs, describe, pinFor, validSelection } from "../static/history-model.js";

const id = (n) => String(n).padStart(64, "0");
const doc = "d".repeat(32);
const row = (n, parents = [], doc_id = doc) => ({ version_id: id(n), doc_id, parents: parents.map(id),
  action: "revision", time: "2026-12-01T00:01:00Z", path: "bin/new" });
const range = (a, b = a) => ({ first: id(a), last: id(b) });
const a = { ...row(1, [9]), path: "bin/old", from: ["else/bin/base"] };
const b = row(2, [], "b".repeat(32));
const c = { ...row(3, [1, 8]), from: ["bin/old"], action: "move", executable: false, held: true,
  missing_parent_ids: [id(8)], clock_discrepancy: true, reason: "move it" };

test("fresh, requested, invalid and inspected selections keep server order and local days", async () => {
  const rows = Object.freeze([c, b, a]);
  const h = await historyModel(rows);
  assert.deepEqual(h.model.range, range(3));
  assert.ok(h.model.key.length < 150);
  assert.notEqual(h.model.key, (await historyModel([{ ...c, missing_parent_ids: [] }, b, a])).model.key);
  assert.deepEqual(h.model.entries.map((e) => e.id), [id(1), id(2), id(3)]);
  const date = new Date(c.time);
  assert.equal(h.model.entries[0].day, date.getDate() === 30 ? "2026-11-30" : "2026-12-01");
  assert.ok(h.model.entries[0].label.includes(id(1)));
  assert.equal((await historyModel([])).model.range, null);
  assert.deepEqual((await historyModel(rows, {}, {}, id(1))).model.range, range(1));
  await assert.rejects(historyModel(rows, {}, {}, id(4)));
  for (const saved of [{ range: range(3, 1) }, { range: range(1, 4) }, { range: range(1), focus: id(2) }]) {
    assert.equal(validSelection(h, saved), false);
    assert.deepEqual((await historyModel(rows, {}, saved)).model.range, range(3));
  }
  const saved = { range: range(1, 3), focus: id(2) };
  assert.equal((await historyModel(rows, {}, saved)).model.focus, id(2));
  for (const changed of [await historyModel([b, a]), await historyModel(rows, { recursive: true }), await historyModel(rows, { scope: "a" })]) {
    assert.notEqual(changed.model.key, h.model.key);
  }
  const details = describe(h, c);
  for (const part of ["move", "bin/old", "bin/new", "cleared", "Held", "merge", "Missing", "later", id(8)]) assert.ok(details.includes(part), part);
  assert.ok(!details.includes("Head"));
});

test("ancestry across interleaved rows, clock reversals and reused paths determines the endpoints", async () => {
  for (const rows of [[c, b, a], [a, b, c]]) {
    const h = await historyModel(rows);
    const query = { range: { first: rows[2].version_id, last: rows[0].version_id } };
    const pairs = selectedPairs(h, query);
    assert.deepEqual([...pairs.keys()], [doc, b.doc_id]);
    const pair = pairs.get(doc);
    assert.equal(pair.leftID, id(9));
    assert.equal(pair.right, c);
    assert.equal(pair.item.previousPath, "else/bin/base");
    assert.equal(pair.item.path, b.path);
    assert.ok(!("additions" in pair.item));
    assert.equal(selectedPairs(h, { ...query, focus: id(3) }).get(doc).leftID, id(1));
  }
});

test("competing children, unrelated starts and gaps compare separately", async () => {
  for (const rows of [[row(4, [1]), c, b, a], [row(4, [7]), c], [row(4, [9]), a]]) {
    const h = await historyModel(rows);
    const pairs = selectedPairs(h, { range: { first: rows.at(-1).version_id, last: id(4) } });
    assert.equal(pairs.size, rows.length);
    for (const v of rows.filter((v) => v.doc_id === doc)) {
      const pair = pairs.get(doc + "/" + v.version_id);
      assert.equal(pair.leftID, v.parents[0]);
      assert.match(pair.item.note, /competing|gap/);
    }
  }
});

test("only descendants through any known parent can use a pin", async () => {
  const rows = [row(5, [4, 3]), row(4, [9]), c, a];
  const h = await historyModel(rows, { doc });
  assert.match(describe(h, rows[0]), /Head/);
  assert.equal(pinFor(h, id(1)), null);
  assert.equal(pinFor(await historyModel(rows), id(3)), null);
  assert.deepEqual([...pinFor(h, id(3)).enabled], [id(3), id(5)]);
  const pinned = await historyModel(rows, { doc }, { range: range(5), pin: id(1) });
  assert.deepEqual(pinned.model.entries.map((e) => e.id), [id(3), id(5)]);
  assert.notEqual(h.model.key, pinned.model.key);
  assert.equal(validSelection(pinned, { range: range(3, 5) }), false);
  assert.equal((await historyModel(rows, { doc }, { range: range(4), pin: id(1) })).pin, null);
  assert.equal(selectedPairs(pinned, pinned.model).get(doc).leftID, id(1));
});

import { levelPath, inScope } from "../static/history-model.js";

test("canonical levels keep escaped components and drop the kind path", () => {
  for (const [path, level] of [
    ["memories/fact.md", ""], ["conventions.md", ""], ["work/glossary.md", "work"],
    ["+bin/notes/topic/idea.md", "+bin"], ["work/+notes/memories/topic/README.md", "work/+notes"],
    ["work/+bin/skills/check/scripts/lint.sh", "work/+bin"], ["work/+README.md/conventions.md", "work/+README.md"],
    ["work/README.md", null], ["/memories/fact.md", null], ["work//notes/a.md", null],
  ]) assert.equal(levelPath(path), level, path);
  for (const [path, scope, recursive, want] of [
    ["memories/fact.md", "", false, true], ["work/memories/fact.md", "", false, false],
    ["work/memories/fact.md", "", true, true], ["work/child/memories/fact.md", "work", false, false],
    ["work/child/memories/fact.md", "work", true, true], ["workbench/memories/fact.md", "work", true, false],
    ["work/notes/ideas/sub/fact.md", "work/notes/ideas", false, true],
    ["work/notes/ideas-other/fact.md", "work/notes/ideas", false, false],
  ]) assert.equal(inScope(path, scope, recursive), want, `${path} in ${scope}`);
});

test("long paths and reasons stay in details without widening the title", async () => {
  const long = { ...a, path: "bin/" + "a".repeat(120) + ".js", reason: "change ".repeat(100) };
  const h = await historyModel([long]);
  assert.ok(h.model.entries[0].subject.length <= 20);
  assert.match(h.model.entries[0].subject, /….*\.js$/);
  assert.ok(describe(h, long).includes(long.path));
  assert.ok(describe(h, long).includes(long.reason));
});

test("a merge through the second parent does not guess the missing first parent's path", async () => {
  const merge = { ...row(3, [2, 1]), path: "other/bin/new", missing_parent_ids: [id(2)] };
  const h = await historyModel([merge, a]);
  const { item } = selectedPairs(h, h.model).get(doc);
  assert.doesNotMatch(item.note, /outside this scope/);
  assert.equal(item.previousPath, undefined);
});
