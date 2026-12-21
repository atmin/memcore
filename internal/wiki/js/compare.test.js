import { test } from "node:test";
import assert from "node:assert/strict";
import { createDiffViewer } from "../static/comparison.js";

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
