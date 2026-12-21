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
  const notices = [];
  const reader = historyReader(() => h, read, (message) => notices.push(message));
  const owner = new AbortController();
  const source = reader.compare(h.model, owner.signal);
  return { h, source, reader, notices, owner };
}

test("only requested endpoints load, including an unlisted parent, with outer marks in inspection", async () => {
  const calls = [];
  const rows = [row(4, 2), row(3, 0, "b".repeat(32)), row(2, 1)];
  const { h, reader, source, notices } = await setup(async (key, s) => {
    calls.push(key);
    s.throwIfAborted();
    return { data: version(Number(key[0])) };
  }, rows, { range: { first: id(2), last: id(4) } });
  assert.equal(source.items.length, 2);
  assert.match(reader.details(h.model, signal()), /bin\/f3/);
  assert.deepEqual(reader.highlights(h.model, doc, signal()), [id(2), id(4)]);
  assert.deepEqual(calls, []);
  await assert.rejects(source.read("unknown", signal()));
  assert.deepEqual(await source.read(doc, signal()), { oldName: "bin/f1@111111111111", newName: "bin/f4@444444444444", newText: "", oldText: "" });
  reader.onItem(doc);
  assert.match(notices.at(-1), /endpoints/);
  assert.deepEqual(calls.sort(), [id(1), id(4)]);
  const focus = { ...h.model, focus: id(4) };
  const one = reader.compare(focus, signal());
  assert.equal(notices.at(-1), "");
  assert.deepEqual(reader.highlights(focus, doc, signal()), [id(2), id(4)]);
  await one.read(doc, signal());
  assert.deepEqual(calls.slice(2).sort(), [id(2), id(4)]);
});

test("first writes, empty returns and forgets have different explanations", async () => {
  for (const [left, right, message] of [
    [null, version(1), /first version/],
    [{ ...version(1), state: "forgotten" }, version(2), /returns/],
    [version(1), { ...version(2), state: "forgotten" }, /forgets/],
  ]) {
    const { source, notices, reader } = await setup(async (key) => ({ data: key === right.version_id ? right : left }), [right]);
    const result = await source.read(doc, signal());
    assert.equal(result.oldText, "");
    assert.equal(result.newText, "");
    assert.ok(!("notice" in result));
    reader.onItem(doc);
    assert.match(notices.at(-1), message);
    reader.onItem(null);
    assert.equal(notices.at(-1), "");
  }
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

test("retry, supersession, late errors and disposal cannot revive stale explanations", async () => {
  const pending = [];
  const { reader, source, notices, owner } = await setup(() => new Promise((resolve) => pending.push(resolve)), [row(1)]);
  const read = () => source.read(doc, signal());
  const first = read();
  const second = read();
  pending[1]({ error: "temporary" });
  await assert.rejects(second, /temporary/);
  const retry = read();
  pending[2]({ data: version(1, "changed") });
  assert.equal((await retry).newText, "changed");
  reader.onItem(doc);
  pending[0]({ data: version(1) });
  await assert.rejects(first, /obsolete/i);
  assert.equal(notices.at(-1), "");
  const end = read();
  owner.abort();
  pending[3]({ error: "temporary" });
  await assert.rejects(end, { name: "AbortError" });
  reader.dispose();
  assert.equal(notices.at(-1), "");
});

test("a pin cannot select an unrelated right side", async () => {
  const h = await historyModel([row(3), row(2, 1), row(1)], { doc }, { pin: id(1), range: { first: id(2), last: id(2) } });
  const reader = historyReader(() => h, assert.fail, () => {});
  assert.throws(() => reader.compare({ ...h.model, range: { first: id(3), last: id(3) } }, signal()));
});

test("a pinned reversal labels colliding versions and explains equal endpoints", async () => {
  const base = version(1);
  const mid = version(2, "edit");
  const end = { ...version(3), path: base.path, version_id: "1".repeat(63) + "f" };
  const h = await historyModel([end, mid, base], { doc }, { pin: base.version_id,
    range: { first: end.version_id, last: end.version_id } });
  let message;
  const reader = historyReader(() => h, async (id) => ({ data: id === end.version_id ? end : base }), (s) => { message = s; });
  const result = await reader.compare(h.model, signal()).read(doc, signal());
  reader.onItem(doc);
  assert.match(message, /endpoints/);
  assert.equal(result.oldName, base.path + "@" + base.version_id);
  assert.equal(result.newName, base.path + "@" + end.version_id);
});
