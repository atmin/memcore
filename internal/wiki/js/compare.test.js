// The tests of the comparison of the review page: the changed blocks and the changed words of diff.js. node --test
// runs them, with no npm and no package.json. The shared cases of diff-cases.json give the texts, so the blocks agree
// with the unified output of memcore review.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { changeBlocks, diffOps, splitLines, wordBudget, wordRuns } from "../static/diff.js";

const shared = JSON.parse(readFileSync(new URL("./diff-cases.json", import.meta.url), "utf8"));

// blocksOf returns the blocks of two texts, and the lines of both.
function blocksOf(oldText, newText, ...rest) {
  const a = splitLines(oldText);
  const b = splitLines(newText);
  return { a, b, blocks: changeBlocks(a, b, ...rest) };
}

// joined returns the text of a list of runs.
const joined = (runs) => runs.map((r) => r.text).join("");

// rebuild turns the lines a into the lines b by the blocks, and checks the rules of the blocks on the way: the
// intervals are in order, a block changes at least one side, a kept line separates two blocks, the lines between two
// blocks are equal on both sides, and the runs of a pair join into its lines. It returns the text it built.
function rebuild(a, b, blocks) {
  const out = [];
  let o = 0;
  let n = 0;
  let first = true;
  for (const blk of blocks) {
    assert.ok(blk.old.from <= blk.old.to && blk.new.from <= blk.new.to, "half-open intervals");
    assert.ok(blk.old.to > blk.old.from || blk.new.to > blk.new.from, "a block changes a side");
    assert.ok(first || (blk.old.from > o && blk.new.from > n), "a kept line separates the blocks");
    first = false;
    assert.deepEqual(a.slice(o, blk.old.from), b.slice(n, blk.new.from), "the lines between blocks are kept");
    out.push(...a.slice(o, blk.old.from), ...b.slice(blk.new.from, blk.new.to));
    const most = Math.min(blk.old.to - blk.old.from, blk.new.to - blk.new.from);
    assert.equal(blk.pairs.length, most, "one pair for each line of the shorter side");
    blk.pairs.forEach((p, k) => {
      assert.equal(p.old, blk.old.from + k);
      assert.equal(p.new, blk.new.from + k);
      if (p.oldRuns) assert.equal(joined(p.oldRuns), a[p.old]);
      if (p.newRuns) assert.equal(joined(p.newRuns), b[p.new]);
    });
    o = blk.old.to;
    n = blk.new.to;
  }
  assert.deepEqual(a.slice(o), b.slice(n), "the lines after the last block are kept");
  out.push(...a.slice(o));
  return out.join("");
}

// changed counts the rows of a unified diff that remove or add a line.
function changed(want, sign) {
  const rows = want === "" ? [] : want.split("\n").slice(2);
  return rows.filter((r) => r.startsWith(sign) && !r.startsWith("@@")).length;
}

test("changeBlocks rebuilds the new text from the old text on each shared case", () => {
  for (const c of shared.cases) {
    const { a, b, blocks } = blocksOf(c.old, c.new);
    assert.equal(rebuild(a, b, blocks), c.new, c.name);
    const dels = blocks.reduce((sum, k) => sum + k.old.to - k.old.from, 0);
    const adds = blocks.reduce((sum, k) => sum + k.new.to - k.new.from, 0);
    assert.equal(dels, changed(c.want, "-"), c.name + ": removed lines");
    assert.equal(adds, changed(c.want, "+"), c.name + ": added lines");
  }
});

test("changeBlocks groups the edits of diffOps in order", () => {
  for (const c of shared.cases) {
    const a = splitLines(c.old);
    const b = splitLines(c.new);
    const groups = diffOps(a, b)
      .map((op) => op.kind !== " ")
      .reduce((n, edit, i, all) => n + (edit && (i === 0 || !all[i - 1]) ? 1 : 0), 0);
    assert.equal(changeBlocks(a, b).length, groups, c.name);
  }
});

test("changeBlocks of equal and empty texts", () => {
  assert.deepEqual(blocksOf("", "").blocks, []);
  assert.deepEqual(blocksOf("a\nb\n", "a\nb\n").blocks, []);
  assert.deepEqual(blocksOf("a", "a").blocks, []);
});

test("changeBlocks of a text from empty and to empty has one empty side", () => {
  assert.deepEqual(blocksOf("", "a\nb\n").blocks, [
    { kind: "add", old: { from: 0, to: 0 }, new: { from: 0, to: 2 }, pairs: [] },
  ]);
  assert.deepEqual(blocksOf("a\nb\n", "").blocks, [
    { kind: "del", old: { from: 0, to: 2 }, new: { from: 0, to: 0 }, pairs: [] },
  ]);
});

test("changeBlocks keeps an empty interval at the place of the other side", () => {
  const { blocks } = blocksOf("k\nl\n", "k\nnew\nl\n");
  assert.deepEqual(blocks, [{ kind: "add", old: { from: 1, to: 1 }, new: { from: 1, to: 2 }, pairs: [] }]);
  const gone = blocksOf("k\nold\nl\n", "k\nl\n").blocks;
  assert.deepEqual(gone, [{ kind: "del", old: { from: 1, to: 2 }, new: { from: 1, to: 1 }, pairs: [] }]);
});

test("changeBlocks of repeated lines gives two blocks", () => {
  for (const [o, n] of [["a\nb\na\n", "b\na\nb\n"], ["x\ny\nx\ny\n", "y\nx\ny\nx\n"]]) {
    const { a, b, blocks } = blocksOf(o, n);
    assert.deepEqual(blocks, [
      { kind: "del", old: { from: 0, to: 1 }, new: { from: 0, to: 0 }, pairs: [] },
      { kind: "add", old: { from: a.length, to: a.length }, new: { from: b.length - 1, to: b.length }, pairs: [] },
    ]);
    assert.equal(rebuild(a, b, blocks), n);
  }
});

test("changeBlocks keeps adjacent edits in one block and edits around a kept line in two", () => {
  const one = blocksOf("k\na\nb\nl\n", "k\nA\nB\nl\n").blocks;
  assert.equal(one.length, 1);
  assert.deepEqual([one[0].old, one[0].new], [{ from: 1, to: 3 }, { from: 1, to: 3 }]);
  assert.deepEqual(one[0].pairs.map((p) => [p.old, p.new]), [[1, 1], [2, 2]]);

  const two = blocksOf("x\ny\nz\n", "X\ny\nZ\n").blocks;
  assert.deepEqual(two.map((k) => [k.kind, k.old, k.new]), [
    ["change", { from: 0, to: 1 }, { from: 0, to: 1 }],
    ["change", { from: 2, to: 3 }, { from: 2, to: 3 }],
  ]);
});

test("changeBlocks pairs the lines of an unequal replacement in order", () => {
  const more = blocksOf("k\na\nb\nc\nk\n", "k\nX\nk\n");
  assert.deepEqual(more.blocks.map((k) => [k.kind, k.old, k.new, k.pairs.length]), [
    ["change", { from: 1, to: 4 }, { from: 1, to: 2 }, 1],
  ]);
  assert.deepEqual(more.blocks[0].pairs[0], {
    old: 1,
    new: 1,
    oldRuns: [{ text: "a", changed: true }, { text: "\n", changed: false }],
    newRuns: [{ text: "X", changed: true }, { text: "\n", changed: false }],
  });
  assert.equal(rebuild(more.a, more.b, more.blocks), "k\nX\nk\n");

  const fewer = blocksOf("k\nX\nk\n", "k\na\nb\nc\nk\n");
  assert.deepEqual(fewer.blocks.map((k) => [k.kind, k.old, k.new, k.pairs.length]), [
    ["change", { from: 1, to: 2 }, { from: 1, to: 4 }, 1],
  ]);
  assert.equal(rebuild(fewer.a, fewer.b, fewer.blocks), "k\na\nb\nc\nk\n");
});

test("changeBlocks keeps tabs, CRLF and a missing final newline in the pairs", () => {
  const { a, b, blocks } = blocksOf("a\tb\r\nc\r\nlast", "a b\nc\r\nlast\n");
  assert.equal(rebuild(a, b, blocks), "a b\nc\r\nlast\n");
  assert.deepEqual(blocks.map((k) => [k.old, k.new]), [
    [{ from: 0, to: 1 }, { from: 0, to: 1 }],
    [{ from: 2, to: 3 }, { from: 2, to: 3 }],
  ]);
  assert.deepEqual(blocks[0].pairs[0].oldRuns, [
    { text: "a", changed: false },
    { text: "\t", changed: true },
    { text: "b", changed: false },
    { text: "\r\n", changed: true },
  ]);
  assert.deepEqual(blocks[0].pairs[0].newRuns, [
    { text: "a", changed: false },
    { text: " ", changed: true },
    { text: "b", changed: false },
    { text: "\n", changed: true },
  ]);
});

test("changeBlocks marks a change of the final newline alone", () => {
  const add = blocksOf("a\nb", "a\nb\n");
  assert.deepEqual(add.blocks, [
    {
      kind: "change",
      old: { from: 1, to: 2 },
      new: { from: 1, to: 2 },
      pairs: [
        {
          old: 1,
          new: 1,
          oldRuns: [{ text: "b", changed: false }],
          newRuns: [{ text: "b", changed: false }, { text: "\n", changed: true }],
        },
      ],
    },
  ]);
  const drop = blocksOf("a\n", "a");
  assert.deepEqual(drop.blocks[0].pairs[0].oldRuns, [{ text: "a", changed: false }, { text: "\n", changed: true }]);
  assert.deepEqual(drop.blocks[0].pairs[0].newRuns, [{ text: "a", changed: false }]);
  assert.equal(rebuild(drop.a, drop.b, drop.blocks), "a");
});

test("wordRuns splits letters, whitespace and punctuation, and marks the runs that differ", () => {
  const r = wordRuns("let x = a.b;\n", "let y = a,b;\n");
  assert.deepEqual(r.old, [
    { text: "let ", changed: false },
    { text: "x", changed: true },
    { text: " = a", changed: false },
    { text: ".", changed: true },
    { text: "b;\n", changed: false },
  ]);
  assert.deepEqual(r.new, [
    { text: "let ", changed: false },
    { text: "y", changed: true },
    { text: " = a", changed: false },
    { text: ",", changed: true },
    { text: "b;\n", changed: false },
  ]);
});

test("wordRuns treats a run of digits and letters as one word", () => {
  const r = wordRuns("v12 ok\n", "v13 ok\n");
  assert.deepEqual(r.old, [{ text: "v12", changed: true }, { text: " ok\n", changed: false }]);
  assert.deepEqual(r.new, [{ text: "v13", changed: true }, { text: " ok\n", changed: false }]);
});

test("wordRuns keeps Cyrillic words whole", () => {
  const r = wordRuns("привет мир\n", "привет свят\n");
  assert.deepEqual(r.old, [{ text: "привет ", changed: false }, { text: "мир", changed: true }, { text: "\n", changed: false }]);
  assert.deepEqual(r.new, [{ text: "привет ", changed: false }, { text: "свят", changed: true }, { text: "\n", changed: false }]);
});

test("wordRuns keeps a combining mark with its letter", () => {
  const r = wordRuns("café x\n", "cafe x\n");
  assert.deepEqual(r.old, [{ text: "café", changed: true }, { text: " x\n", changed: false }]);
  assert.deepEqual(r.new, [{ text: "cafe", changed: true }, { text: " x\n", changed: false }]);
  const astral = wordRuns("\u{1D400}a b\n", "\u{1D400}a c\n");
  assert.equal(joined(astral.old), "\u{1D400}a b\n");
  assert.equal(joined(astral.new), "\u{1D400}a c\n");
});

test("wordRuns keeps a mark with the punctuation or whitespace before it", () => {
  const p = wordRuns("☑️old\n", "☑️new\n");
  assert.deepEqual(p.old, [{ text: "☑️", changed: false }, { text: "old", changed: true }, { text: "\n", changed: false }]);
  assert.deepEqual(p.new, [{ text: "☑️", changed: false }, { text: "new", changed: true }, { text: "\n", changed: false }]);
  const s = wordRuns("a ́old\n", "a ́new\n");
  assert.deepEqual(s.old, [{ text: "a ́", changed: false }, { text: "old", changed: true }, { text: "\n", changed: false }]);
  assert.deepEqual(s.new, [{ text: "a ́", changed: false }, { text: "new", changed: true }, { text: "\n", changed: false }]);
});

test("wordRuns joins back to the lines for hostile text", () => {
  const o = "<script>alert(1)</script>\n";
  const n = "<img src=x onerror=alert(1)>\n";
  const r = wordRuns(o, n);
  assert.equal(joined(r.old), o);
  assert.equal(joined(r.new), n);
});

test("wordRuns of equal lines marks nothing, and of empty lines gives no runs", () => {
  assert.deepEqual(wordRuns("a b\n", "a b\n").old, [{ text: "a b\n", changed: false }]);
  assert.deepEqual(wordRuns("", "").old, []);
  assert.deepEqual(wordRuns("", "x").new, [{ text: "x", changed: true }]);
});

test("wordRuns counts the tokens of both lines, and gives up past the budget", () => {
  // "a b c\n" is 6 tokens: a, space, b, space, c, newline.
  const r = wordRuns("a b c\n", "x y z\n", 12);
  assert.equal(r.tokens, 12);
  assert.equal(wordRuns("a b c\n", "x y z\n", 11), null);
  assert.equal(wordRuns("a\n", "b\n", 0), null);
  assert.equal(wordBudget, 4096);
});

// manyWords returns a line of n words, two tokens each with its space, and the newline.
const manyWords = (word, n) => Array.from({ length: n }, (_, i) => `${word}${i}`).join(" ") + "\n";

test("the budget is shared across the pairs of one block", () => {
  // Each pair is 12 tokens. 30 tokens keep two pairs, and the third gets whole-line marks.
  const { blocks } = blocksOf("a b c\nd e f\ng h i\n", "x y z\nu v w\nq r s\n", 30);
  assert.equal(blocks.length, 1);
  assert.deepEqual(blocks[0].pairs.map((p) => p.oldRuns !== null && p.newRuns !== null), [true, true, false]);
  assert.deepEqual(blocks[0].pairs[2], { old: 2, new: 2, oldRuns: null, newRuns: null });
});

test("the budget is shared across the change blocks", () => {
  const o = "a b c\nk\nd e f\nl\ng h i\n";
  const n = "x y z\nk\nu v w\nl\nq r s\n";
  const { a, b, blocks } = blocksOf(o, n, 30);
  assert.equal(blocks.length, 3);
  assert.deepEqual(blocks.map((k) => k.pairs[0].oldRuns !== null), [true, true, false]);
  assert.equal(rebuild(a, b, blocks), n);
  // With room for all three, every pair has runs.
  assert.deepEqual(blocksOf(o, n, 36).blocks.map((k) => k.pairs[0].oldRuns !== null), [true, true, true]);
});

test("a pair past the remaining budget stops the word work for the pairs after it", () => {
  // The first pair takes 12 of 20. The second takes 24 and stops. The third needs only 4, and still has no runs.
  const o = "a b c\nk\na b c d e f\nl\nz\n";
  const n = "x y z\nk\ng h i j k l\nl\nw\n";
  const { blocks } = blocksOf(o, n, 20);
  assert.equal(blocks.length, 3);
  assert.deepEqual(blocks.map((k) => k.pairs[0].oldRuns !== null), [true, false, false]);
  assert.deepEqual(blocks[2].pairs[0].oldRuns, null);
});

test("a fallback for the words keeps the changed lines of the comparison", () => {
  const lines = (pre) => Array.from({ length: 40 }, (_, i) => `${pre}${i} one two\n`).join("");
  const full = blocksOf(lines("p"), lines("q") + "tail\n");
  const none = blocksOf(lines("p"), lines("q") + "tail\n", 0);
  const intervals = (blocks) => blocks.map((k) => [k.kind, k.old, k.new, k.pairs.map((p) => [p.old, p.new])]);
  assert.deepEqual(intervals(none.blocks), intervals(full.blocks));
  assert.ok(none.blocks[0].pairs.every((p) => p.oldRuns === null && p.newRuns === null));
  assert.equal(rebuild(none.a, none.b, none.blocks), lines("q") + "tail\n");
  assert.equal(rebuild(full.a, full.b, full.blocks), lines("q") + "tail\n");
});

// replacement builds the case past the line budget of diffOps, as diff.test.js does: 2,100 lines x<i> against 2,100
// lines y<i>, with one kept line at the start, one in the middle and one at the end. diffOps then removes and adds
// every line between the common ends, so the middle line is a pair of equal lines inside the replacement.
function replacement() {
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

test("a large replacement is one block, and the budget of 4096 tokens covers the first pairs only", () => {
  const { a, b } = replacement();
  const blocks = changeBlocks(a, b);
  assert.equal(blocks.length, 1);
  assert.deepEqual([blocks[0].old, blocks[0].new, blocks[0].kind], [{ from: 1, to: 2102 }, { from: 1, to: 2102 }, "change"]);
  assert.equal(blocks[0].pairs.length, 2101);
  // Each pair is 4 tokens: the word and the newline on each side. So 1,024 pairs use the 4,096 tokens.
  const withRuns = blocks[0].pairs.filter((p) => p.oldRuns !== null);
  assert.equal(withRuns.length, 1024);
  assert.ok(blocks[0].pairs.slice(0, 1024).every((p) => p.oldRuns !== null && p.newRuns !== null));
  assert.ok(blocks[0].pairs.slice(1024).every((p) => p.oldRuns === null && p.newRuns === null));
  assert.equal(joined(blocks[0].pairs[0].oldRuns), "x0\n");
  assert.deepEqual(blocks[0].pairs[0].newRuns, [{ text: "y0", changed: true }, { text: "\n", changed: false }]);
  assert.equal(rebuild(a, b, blocks), b.join(""));
});

test("the budget of 4096 tokens is shared by the blocks of a large comparison", () => {
  // 600 blocks of one pair each, a kept line between them. Each side of a pair is 6 tokens: the word, a space, p, a
  // space, q and the newline. So a pair is 12 tokens, and 341 pairs use 4,092 of the 4,096 tokens.
  const a = [];
  const b = [];
  for (let i = 0; i < 600; i++) {
    a.push(`k${i}\n`, `x${i} p q\n`);
    b.push(`k${i}\n`, `y${i} p q\n`);
  }
  const blocks = changeBlocks(a, b);
  assert.equal(blocks.length, 600);
  assert.equal(blocks.filter((k) => k.pairs[0].oldRuns !== null).length, 341);
  assert.ok(blocks.slice(0, 341).every((k) => k.pairs[0].oldRuns !== null));
  assert.ok(blocks.slice(341).every((k) => k.pairs[0].oldRuns === null && k.pairs[0].newRuns === null));
  assert.equal(rebuild(a, b, blocks), b.join(""));
});

test("a pair of very long lines gets whole-line marks and stops subsequent word comparisons", () => {
  const o = manyWords("a", 3000);
  const n = manyWords("b", 3000);
  const { a, b, blocks } = blocksOf(o + "k\nx\n", n + "k\ny\n");
  assert.equal(blocks.length, 2);
  assert.equal(blocks[0].pairs[0].oldRuns, null);
  // The long pair stops the word work, as the plan says, so the next block has none either.
  assert.equal(blocks[1].pairs[0].oldRuns, null);
  assert.equal(rebuild(a, b, blocks), n + "k\ny\n");
});
