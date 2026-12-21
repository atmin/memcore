import { test } from "node:test";
import assert from "node:assert/strict";
import { historyModel } from "../static/history-model.js";
import { historyReader } from "../static/history-reader.js";

const doc = "d".repeat(32);
const id = (n) => String(n).repeat(64);
const row = (n, parent, doc_id = doc) => ({ doc_id, version_id: id(n), parents: parent ? [id(parent)] : [],
  action: "revision", time: "2026-01-02T00:00:00Z", path: "bin/f" + n });
const version = (n, text = "") => ({ ...row(n, n - 1), state: "readable", text });
const signal = () => new AbortController().signal;
async function setup(read, rows = [row(2, 1)], saved = {}) {
  const h = await historyModel(rows, {}, saved);
  const reader = historyReader(() => h, read);
  const owner = new AbortController();
  const source = reader.compare(h.model, owner.signal);
  return { h, source, reader, owner };
}

test("only requested endpoints load, including an unlisted parent, with outer marks in inspection", async () => {
  const calls = [];
  const rows = [row(4, 2), row(3, 0, "b".repeat(32)), row(2, 1)];
  const { h, reader, source } = await setup(async (key, s) => {
    calls.push(key);
    s.throwIfAborted();
    return { data: version(Number(key[0])) };
  }, rows, { range: { first: id(2), last: id(4) } });
  assert.equal(source.items.length, 2);
  assert.equal(reader.details(h.model, signal()), "");
  assert.equal(source.aggregate, true);
  assert.deepEqual(reader.highlights(h.model, doc, signal()), [id(2), id(4)]);
  assert.deepEqual(calls, []);
  await assert.rejects(source.read("unknown", signal()));
  assert.deepEqual(await source.read(doc, signal()), { oldName: "bin/f1@111111111111", newName: "bin/f4@444444444444", newText: "", oldText: "" });
  assert.deepEqual(calls.sort(), [id(1), id(4)]);
  const focus = { ...h.model, focus: id(4) };
  const one = reader.compare(focus, signal());
  assert.match(reader.details(focus, signal()), /bin\/f4/);
  assert.deepEqual(reader.highlights(focus, doc, signal()), [id(2), id(4)]);
  await one.read(doc, signal());
  assert.deepEqual(calls.slice(2).sort(), [id(2), id(4)]);
});

test("empty revisions and forgets keep their action and supply both empty sides for counting", async () => {
  const empty = version(1);
  const forget = { ...version(2), action: "forget", state: "forgotten" };
  const rows = [forget, empty];
  for (const [first, last] of [[1, 1], [1, 2], [2, 2]]) {
    const { source } = await setup(async (key) => ({ data: key === id(2) ? forget : empty }),
      rows, { range: { first: id(first), last: id(last) } });
    const result = await source.read(doc, signal());
    assert.equal(result.oldText, "");
    assert.equal(result.newText, "");
    assert.ok(!("notice" in result));
    assert.equal(source.items[0].status, last === 2 ? "forget" : "revision");
  }
});

test("a split group disables automatic totals", async () => {
  const { source } = await setup(assert.fail, [row(3, 1), row(2, 1)], { range: { first: id(2), last: id(3) } });
  assert.equal(source.aggregate, false);
});

test("each unavailable or mismatched side has a reason", async () => {
  for (const n of [1, 2]) {
    for (const [patch, match] of [
      [{ state: "missing" }, /arrived/], [{ state: "purged" }, /purged/], [{ state: "invalid_utf8" }, /UTF-8/],
      [{ text: undefined }, /unavailable/], [{ version_id: undefined }, /id/], [{ version_id: id(9) }, /id/],
      [{ doc_id: "other" }, /document/], [null, /arrived/],
    ]) {
      const { source } = await setup(async (key) => key !== id(n) ? { data: version(Number(key[0])) }
        : patch ? { data: { ...version(n), ...patch } } : { status: 404 });
      assert.match((await source.read(doc, signal())).reason, match);
    }
  }
});

test("retry, supersession and cancellation ignore stale reads", async () => {
  const pending = [];
  const { reader, source, owner } = await setup(() => new Promise((resolve) => pending.push(resolve)), [row(1)]);
  const read = () => source.read(doc, signal());
  const first = read();
  const second = read();
  pending[1]({ error: "temporary" });
  await assert.rejects(second, /temporary/);
  const retry = read();
  pending[2]({ data: version(1, "changed") });
  assert.equal((await retry).newText, "changed");
  pending[0]({ data: version(1) });
  await assert.rejects(first, /obsolete/i);
  const end = read();
  owner.abort();
  pending[3]({ error: "temporary" });
  await assert.rejects(end, { name: "AbortError" });
  reader.dispose();
});

test("a reversal labels colliding versions and keeps the raw equal endpoints", async () => {
  const base = version(1);
  const mid = version(2, "edit");
  const end = { ...version(3), path: base.path, version_id: "1".repeat(63) + "f" };
  const h = await historyModel([end, mid, base], { doc }, { range: { first: mid.version_id, last: end.version_id } });
  const reader = historyReader(() => h, async (id) => ({ data: id === end.version_id ? end : base }));
  const result = await reader.compare(h.model, signal()).read(doc, signal());
  assert.equal(result.oldName, base.path + "@" + base.version_id);
  assert.equal(result.newName, base.path + "@" + end.version_id);
  assert.equal(result.oldText, result.newText);
  assert.ok(!("notice" in result));
});
