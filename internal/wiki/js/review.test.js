import { test } from "node:test";
import assert from "node:assert/strict";
import { mountReview } from "../static/review.js";

function el(tag, attrs, ...kids) {
  return { tag, attrs, kids, append(...more) { kids.push(...more); },
    replaceChildren(...more) { kids.splice(0, kids.length, ...more); } };
}
const text = (e) => typeof e === "string" ? e : e.kids.flat().map(text).join("");
const version = "a".repeat(12);
const held = (n) => ({ version, version_id: version + n.repeat(52), header: "<img>", notes: ["<script>"],
  diff: true, path: "bin/<a>", previous_path: "bin/b", old_name: "left@", new_name: "right@", old: "", new: "a\r\n" });

for (const count of [1, 3]) {
  test("commands use full ids even when a collision is outside Review, count " + count, () => {
    const waiting = [held("1"), held("2"), { ...held("3"), diff: false, path: "" }].slice(0, count);
    if (count > 1) waiting[1].previous_path = waiting[1].path;
    const main = el("main");
    let source, options, disposed;
    const reader = mountReview({ main, el, prism: 42, mountComparison(slot, data, config) {
      assert.ok(main.kids.includes(slot));
      source = data;
      options = config;
      return { dispose() { disposed = true; } };
    } }, { waiting, notices: ["<notice>"] });
    assert.equal(options.prism, 42);
    assert.equal(source.aggregate, false);
    assert.deepEqual(options.terms, { item: "version", items: "versions" });
    assert.deepEqual(source.items.map((i) => i.id), waiting.map((w) => w.version_id));
    assert.equal(source.items[0].previousPath, "bin/b");
    if (count > 1) assert.equal(source.items[1].previousPath, undefined);
    assert.deepEqual(source.read(waiting[0].version_id), { oldName: "left@", newName: "right@", oldText: "", newText: "a\r\n" });
    assert.throws(() => source.read(version));
    assert.ok(text(main).includes("<notice>"));
    const all = "memcore accept " + waiting.map((w) => w.version_id).join(" ");
    assert.equal(text(main).includes(all), count > 1);
    const initial = text(main);
    for (const w of waiting) {
      options.onItem(w.version_id);
      assert.ok(text(main).includes("memcore accept " + w.version_id));
      const item = source.items.find((i) => i.id === w.version_id);
      const summary = [item.note, item.reason, text(main)].join("");
      for (const fragment of ["<img>", "<script>"]) {
        assert.equal(summary.split(fragment).length, 2);
        assert.ok(!text(main).includes(fragment));
      }
      const target = main.kids.find((e) => e.tag === "section");
      const link = target.kids.find((e) => e.tag === "a");
      assert.equal(link?.attrs.href, w.path ? "memcore:///bin/%3Ca%3E" : undefined);
      if (!w.diff) {
        assert.ok(source.items.at(-1).reason);
        assert.ok(!text(main).includes("bin/<a>"));
      }
      options.onItem(null);
      assert.equal(text(main), initial);
    }
    options.onItem(waiting[0].version_id);
    reader.dispose();
    assert.ok(disposed);
    assert.equal(text(main), initial);
  });
}
