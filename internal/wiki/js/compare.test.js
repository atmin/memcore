import { test } from "node:test";
import assert from "node:assert/strict";
import { appendReviewChange, createDiffViewer } from "../static/comparison.js";

function el(tag, attrs, ...kids) {
  return { tag, attrs, kids, append(child) { kids.push(child); } };
}

for (const [name, change] of [
  ["shows only notes when the body is unavailable", { diff: false, notes: ["The old body is unavailable.", "<b>Waiting for the body</b>"] }],
  ["shows notes and a comparison when the body is readable", { diff: true, notes: ["It sets the executable flag."], old_name: "a", new_name: "b", old: "a\n", new: "b\n" }],
]) {
  test(`a review change ${name}`, () => {
    const item = el("section");
    const calls = [];
    appendReviewChange(item, el, change, (container, pair) => {
      assert.equal(item.kids.at(-1), container);
      assert.equal(container.attrs.class, "wiki-diff");
      assert.deepEqual(container.kids, []);
      calls.push(pair);
    });
    const notes = item.kids.slice(0, change.notes.length);
    assert.deepEqual(notes.map((p) => [p.tag, p.kids]), change.notes.map((note) => ["p", [note]]));
    assert.equal(item.kids.length, change.notes.length + Number(change.diff));
    assert.deepEqual(calls, change.diff ? [{ oldName: "a", newName: "b", oldText: "a\n", newText: "b\n" }] : []);
  });
}

test("Review gives each attached comparison just its literal names and texts", () => {
  const calls = [];
  const item = el("section");
  const showDiff = createDiffViewer((container, pair, options) => {
    assert.equal(item.kids.at(-1), container);
    assert.deepEqual(container.kids, []);
    assert.deepEqual(Object.keys(options).sort(), ["scroller", "stickyInset"]);
    assert.equal(options.scroller, null);
    calls.push(pair);
  }, { getBoundingClientRect: () => ({ bottom: 52 }) });
  const make = (...args) => ({ ...el(...args), closest: () => null });
  const name = '<img src=x onerror="bad()">';
  const text = "<script>bad()</script>\r\nlast line";
  for (const [old, next] of [["", text], [text, ""]]) {
    appendReviewChange(item, make, { notes: [], diff: true, old_name: name, new_name: "&<>", old, new: next }, showDiff);
  }
  assert.deepEqual(calls, [
    { oldName: name, newName: "&<>", oldText: "", newText: text },
    { oldName: name, newName: "&<>", oldText: text, newText: "" },
  ]);
});

test("showDiff uses the List panel or page, reads the live inset and returns independent handles", () => {
  let bottom = 52;
  const panel = {};
  const calls = [];
  const showDiff = createDiffViewer((container, pair, options) => {
    const view = { disposed: false, dispose() { this.disposed = true; } };
    calls.push({ container, pair, options, view });
    return view;
  }, { getBoundingClientRect: () => ({ bottom }) });
  const pair = { oldName: "a", newName: "b", oldText: "before", newText: "after" };
  for (const scroller of [panel, null]) {
    const slot = { closest(selector) {
      assert.equal(selector, ".history-layout:not(.history-layout-timeline) .history-detail");
      return scroller;
    } };
    const handle = showDiff(slot, pair);
    const call = calls.at(-1);
    assert.equal(call.container, slot);
    assert.deepEqual(call.pair, pair);
    assert.equal(call.options.scroller, scroller);
    assert.equal(call.options.stickyInset(), 52);
    assert.equal(handle, call.view);
  }
  bottom = 40;
  assert.equal(calls[0].options.stickyInset(), 40);
  calls[0].view.dispose();
  assert.equal(calls[1].view.disposed, false);
});
