// The tests of the comparison of the review page: the changed blocks and the changed words of diff.js. node --test
// runs them, with no npm and no package.json. The shared cases of diff-cases.json give the texts, so the blocks agree
// with the unified output of memcore review.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import * as diff from "../static/diff.js";
import { bandsOf, changeBlocks, diffOps, renderDiff, splitLines, wordBudget, wordRuns } from "../static/diff.js";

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

// marks returns fake measures for n lines of height h, and an end marker with no height last.
const marks = (n, h = 20) => Array.from({ length: n + 1 }, (_, i) => ({ top: i * h, bottom: i === n ? i * h : (i + 1) * h }));

test("bandsOf gives a smooth cubic band for each block, from the measured edges", () => {
  const cases = [
    ["replacement", "a\nb\nc\n", "a\nB\nc\n", "change", "M0 20C15 20 15 20 30 20L30 40C15 40 15 40 0 40Z"],
    ["addition tapers to the insertion point", "a\nc\n", "a\nb\nc\n", "add", "M0 20C15 20 15 20 30 20L30 40C15 40 15 20 0 20Z"],
    ["removal tapers to the deletion point", "a\nb\nc\n", "a\nc\n", "del", "M0 20C15 20 15 20 30 20L30 20C15 20 15 40 0 40Z"],
    ["addition at the end of the text", "a\n", "a\nb\n", "add", "M0 20C15 20 15 20 30 20L30 40C15 40 15 20 0 20Z"],
    ["addition to an empty side", "", "a\nb\n", "add", "M0 0C15 0 15 0 30 0L30 40C15 40 15 0 0 0Z"],
    ["removal of the first line", "a\nb\n", "b\n", "del", "M0 0C15 0 15 0 30 0L30 0C15 0 15 20 0 20Z"],
  ];
  for (const [name, o, n, kind, d] of cases) {
    const a = splitLines(o);
    const b = splitLines(n);
    const got = bandsOf(changeBlocks(a, b), marks(a.length), marks(b.length), 30);
    assert.deepEqual(got, [{ kind, block: 0, d }], name);
  }
});

test("bandsOf joins both intervals of an unequal replacement and keeps the block order", () => {
  const a = splitLines("k\nx\ny\nz\nk\nl\n");
  const b = splitLines("k\nX\nk\nL\n");
  const got = bandsOf(changeBlocks(a, b), marks(a.length), marks(b.length), 10);
  assert.deepEqual(got.map((g) => [g.kind, g.block]), [["change", 0], ["change", 1]]);
  assert.equal(got[0].d, "M0 20C5 20 5 20 10 20L10 40C5 40 5 80 0 80Z");
});

test("bandsOf follows uneven heights of wrapped lines, and drops a band with a measure that is not finite", () => {
  const a = splitLines("a\nb\n");
  const b = splitLines("a\nB\n");
  const tall = [{ top: 0, bottom: 20 }, { top: 20, bottom: 80 }, { top: 80, bottom: 80 }];
  assert.equal(bandsOf(changeBlocks(a, b), tall, marks(2), 8)[0].d, "M0 20C4 20 4 20 8 20L8 40C4 40 4 80 0 80Z");
  for (const bad of [NaN, Infinity, undefined]) {
    const broken = marks(2);
    broken[1] = { top: bad, bottom: 40 };
    assert.deepEqual(bandsOf(changeBlocks(a, b), broken, marks(2), 8), []);
  }
  assert.deepEqual(bandsOf(changeBlocks(a, b), marks(2), marks(2), NaN), []);
  assert.deepEqual(bandsOf(changeBlocks(a, b), [], [], 8), []);
});

test("the center follows repeated unequal changes in either scroll direction", () => {
  const [a, b] = ["A\nB\nx\ny\nC\nD\nE\n", "A\ni\nj\nk\nB\nC\nv\nD\nE\n"].map(splitLines);
  const layout = diff.splitLayout(changeBlocks(a, b), [marks(a.length, 10), marks(b.length, 10)], [70, 90]);
  assert.equal(layout.height, 110);
  const samples = [
    [0, [0, 0]], [10, [10, 10]], [25, [10, 25]], [40, [10, 40]], [50, [20, 50]],
    [60, [30, 50]], [70, [40, 50]], [80, [50, 60]], [85, [50, 65]], [110, [70, 90]],
  ];
  for (const [at, positions] of [...samples, ...samples.slice().reverse()]) {
    assert.deepEqual(diff.splitPositions(layout, at), positions, `at ${at}`);
  }
  assert.deepEqual(diff.splitOffsets(layout, 15, 35), [15, 0], "the old insertion point stays at the center");
  assert.deepEqual(diff.splitOffsets(layout, 50, 70), [30, 10], "the new removal point stays at the center");
  assert.deepEqual(diff.splitOffsets(layout, 0, 20), [0, 0]);
  assert.deepEqual(diff.splitOffsets(layout, 90, 110), [40, 20]);
});

test("wrapped block edges, paired rows and end markers share the same geometry", () => {
  const [a, b] = ["old1\nold2\n", "new1\nnew2\nextra\n"].map(splitLines);
  const measured = (...heights) => {
    let top = 0;
    return [...heights, 0].map((height) => ({ top, bottom: top += height }));
  };
  const layout = diff.splitLayout(changeBlocks(a, b), [measured(10.5, 25), measured(20, 10.25, 30.5)], [35.5, 60.75]);
  assert.equal(layout.height, 75.5);
  assert.deepEqual(diff.splitPositions(layout, 20), [10.5, 20], "the first wrapped pair ends together");
  assert.deepEqual(diff.splitPositions(layout, 45), [35.5, 30.25], "the extra line begins at the old end marker");
  assert.deepEqual(diff.splitPositions(layout, 75.5), [35.5, 60.75]);
  assert.equal(diff.bandPath(layout.blocks[0], 8, [16.5, 0]), "M0 16.5C4 16.5 4 0 8 0L8 60.75C4 60.75 4 52 0 52Z");

  for (const [old, newer, sizes, lines] of [
    [[], b, [0, 60], [marks(0), marks(3)]],
    [a, [], [40, 0], [marks(2), marks(0)]],
  ]) {
    const empty = diff.splitLayout(changeBlocks(old, newer), lines, sizes);
    assert.equal(empty.height, Math.max(...sizes));
    assert.deepEqual(diff.splitPositions(empty, empty.height / 2), sizes.map((height) => height / 2));
    assert.deepEqual(diff.splitPositions(empty, empty.height), sizes);
  }
});

// fake is a factory of elements for the tests: a plain object for each element, with its children flattened.
const fake = (tag, attrs, children) => ({ tag, attrs: attrs || {}, kids: [].concat(children ?? []) });

// find returns the elements below node, and node, for which test is true, in order.
function find(node, test) {
  if (typeof node === "string") return [];
  return [...(test(node) ? [node] : []), ...node.kids.flatMap((k) => find(k, test))];
}

// textOf returns the text of the strings below node.
const textOf = (node) => (typeof node === "string" ? node : node.kids.map(textOf).join(""));

const hasClass = (name) => (el) => (el.attrs.class || "").split(" ").includes(name);

// split renders two texts in the split view with the fake factory.
const split = (o, n, oldName = "old.txt", newName = "new.txt") => renderDiff(fake, oldName, newName, o, n, "split");

test("renderDiff keeps the unified element for five arguments, and returns the element and change blocks for split", () => {
  const unified = renderDiff(fake, "a", "b", "x\n", "y\n");
  assert.equal(unified.tag, "pre");
  assert.equal(unified.attrs.class, "diff");
  const r = split("x\n", "y\n");
  assert.deepEqual(Object.keys(r).sort(), ["blocks", "element"]);
  assert.equal(r.element.tag, "div");
  assert.equal(r.element.attrs.class, "cmp");
  assert.deepEqual(r.blocks.map((block) => block.kind), ["change"]);
  assert.equal(renderDiff(fake, "a", "b", "x\n", "y\n", "other").tag, "pre");
});

test("split gives both names, a gap, and both columns with an end marker", () => {
  const { element } = split("a\nb\n", "a\nc\nd\n", "one/old.txt", "one/new.txt");
  const head = find(element, hasClass("cmp-name")).map(textOf);
  assert.deepEqual(head, ["one/old.txt", "one/new.txt"]);
  assert.equal(find(element, hasClass("cmp-gap")).length, 1);
  assert.deepEqual(find(element, hasClass("cmp-old-side")).map((s) => s.kids.length), [3]);
  assert.deepEqual(find(element, hasClass("cmp-new-side")).map((s) => s.kids.length), [4]);
  assert.deepEqual(find(element, hasClass("cmp-end")).map((e) => [e.attrs.class, e.attrs["data-index"]]), [
    ["cmp-end cmp-old-end", "2"],
    ["cmp-end cmp-new-end", "3"],
  ]);
});

test("split puts line numbers and signs outside the text, and marks the kind of each line", () => {
  const cases = [
    ["replacement", "a\nb\nc\n", "a\nB\nc\n", ["same", "chg", "same"], ["same", "chg", "same"], [" ", "-", " "], [" ", "+", " "]],
    ["addition", "a\nc\n", "a\nb\nc\n", ["same", "same"], ["same", "add", "same"], [" ", " "], [" ", "+", " "]],
    ["removal", "a\nb\nc\n", "a\nc\n", ["same", "del", "same"], ["same", "same"], [" ", "-", " "], [" ", " "]],
  ];
  for (const [name, o, n, oldKinds, newKinds, oldSigns, newSigns] of cases) {
    const { element } = split(o, n);
    for (const [side, lines, kinds, signs] of [["old", splitLines(o), oldKinds, oldSigns], ["new", splitLines(n), newKinds, newSigns]]) {
      const rows = find(element, (e) => hasClass("cmp-line")(e) && hasClass("cmp-" + side)(e));
      assert.deepEqual(rows.map((r) => r.attrs.class.split(" ")[2]), kinds.map((k) => "cmp-" + k), name + " " + side);
      assert.deepEqual(rows.map((r) => r.attrs["data-index"]), lines.map((_, i) => String(i)), name);
      assert.deepEqual(rows.map((r) => find(r, hasClass("cmp-num"))[0].attrs["data-n"]), lines.map((_, i) => String(i + 1)), name);
      assert.deepEqual(rows.map((r) => find(r, hasClass("cmp-sign"))[0].attrs["data-sign"]), signs, name);
      // The number and the sign hold no text, and the text of a line is the line without its newline.
      assert.deepEqual(rows.map((r) => textOf(find(r, hasClass("cmp-num"))[0]) + textOf(find(r, hasClass("cmp-sign"))[0])), lines.map(() => ""), name);
      assert.deepEqual(rows.map((r) => textOf(find(r, hasClass("cmp-text"))[0])), lines.map((l) => l.replace(/\n$/, "")), name);
    }
  }
});

test("split marks the changed words of a replacement on each side", () => {
  const { element } = split("let x = 1;\n", "let y = 1;\n");
  const words = (side) => find(element, (e) => hasClass("cmp-word-" + side)(e)).map(textOf);
  assert.deepEqual(words("del"), ["x"]);
  assert.deepEqual(words("add"), ["y"]);
  assert.equal(find(element, hasClass("cmp-word")).length, 2);
  // A whole addition has no word marks.
  assert.equal(find(split("", "a b\n").element, hasClass("cmp-word")).length, 0);
});

test("split keeps an empty line and tells a missing final newline in the line", () => {
  const { element } = split("a\n\nb", "a\n\nb\n");
  const text = (side) => find(element, (e) => hasClass("cmp-line")(e) && hasClass("cmp-" + side)(e)).map((r) => find(r, hasClass("cmp-text"))[0]);
  assert.deepEqual(text("old").map(textOf), ["a", "", "b"]);
  assert.deepEqual(text("old")[1].kids, []);
  assert.deepEqual(find(element, hasClass("cmp-eof")).map(textOf), ["No newline at end of file"]);
  const lastOld = find(element, hasClass("cmp-old")).filter(hasClass("cmp-line")).pop();
  assert.equal(find(lastOld, hasClass("cmp-eof")).length, 1);
  const lastNew = find(element, hasClass("cmp-new")).filter(hasClass("cmp-line")).pop();
  assert.equal(find(lastNew, hasClass("cmp-eof")).length, 0);
});

test("split of equal texts has no changed line and no band, and a final newline alone is one band", () => {
  const same = split("a\nb\n", "a\nb\n");
  assert.equal(find(same.element, (e) => /cmp-(chg|add|del)/.test(e.attrs.class || "") && hasClass("cmp-line")(e)).length, 0);
  assert.deepEqual(bandsOf(same.blocks, marks(2), marks(2), 30), []);
  const alone = split("a", "a\n");
  assert.equal(find(alone.element, hasClass("cmp-eof")).length, 1);
  assert.equal(find(alone.element, hasClass("cmp-chg")).length, 2);
  assert.deepEqual(bandsOf(alone.blocks, marks(1), marks(1), 30).map((g) => g.kind), ["change"]);
});

test("split passes hostile text to the factory only as strings", () => {
  const oldLine = "<img src=x onerror=alert(1)>";
  const newLine = "<script>alert(1)</script>";
  const names = [oldLine, "</pre><b>"];
  const { element } = split(oldLine + "\n", newLine + "\n", ...names);
  const walk = (n) => {
    if (typeof n === "string") return;
    assert.equal(typeof n.tag, "string");
    assert.ok(["div", "span"].includes(n.tag), "only harmless tags: " + n.tag);
    for (const v of Object.values(n.attrs)) assert.ok(!/[<>]/.test(v), "an attribute holds markup");
    assert.ok(Array.isArray(n.kids));
    // Every child is a string or a factory element, never a parsed fragment.
    n.kids.forEach((k) => assert.ok(typeof k === "string" || (k && typeof k.tag === "string")));
    n.kids.forEach(walk);
  };
  walk(element);
  assert.deepEqual(find(element, hasClass("cmp-name")).map(textOf), names);
  for (const [side, want] of [["old", oldLine], ["new", newLine]]) {
    const rows = find(element, (e) => hasClass("cmp-line")(e) && hasClass("cmp-" + side)(e));
    assert.equal(rows.length, 1);
    const text = find(rows[0], hasClass("cmp-text"))[0];
    assert.equal(textOf(text), want, side + " line text");
    // Direct children are strings, or word spans that hold only strings.
    for (const k of text.kids) {
      if (typeof k !== "string") assert.ok(hasClass("cmp-word")(k) && k.kids.every((c) => typeof c === "string"));
    }
  }
});

test("split labels the unpaired excess lines of an unequal replacement as removed or added", () => {
  const cases = [
    ["more old lines", "k\na\nb\nc\nk\n", "k\nX\nk\n", "old", ["same", "chg", "del", "del", "same"], [" ", "-", "-", "-", " "], ["", "Changed, old line", "Removed line", "Removed line", ""]],
    ["more new lines", "k\nX\nk\n", "k\na\nb\nc\nk\n", "new", ["same", "chg", "add", "add", "same"], [" ", "+", "+", "+", " "], ["", "Changed, new line", "Added line", "Added line", ""]],
  ];
  for (const [name, o, n, side, kinds, signs, labels] of cases) {
    const { element } = split(o, n);
    const rows = find(element, (e) => hasClass("cmp-line")(e) && hasClass("cmp-" + side)(e));
    assert.deepEqual(rows.map((r) => r.attrs.class.split(" ")[2]), kinds.map((k) => "cmp-" + k), name);
    const marks = rows.map((r) => find(r, hasClass("cmp-sign"))[0].attrs);
    assert.deepEqual(marks.map((m) => m["data-sign"]), signs, name);
    assert.deepEqual(marks.map((m) => m["aria-label"] || ""), labels, name);
  }
});

test("split keeps cmp-chg without word spans for a pair over the word budget", () => {
  const o = manyWords("a", 3000);
  const n = manyWords("b", 3000);
  const { element } = split(o + "k\n", n + "k\n");
  for (const side of ["old", "new"]) {
    const rows = find(element, (e) => hasClass("cmp-line")(e) && hasClass("cmp-" + side)(e));
    assert.ok(hasClass("cmp-chg")(rows[0]), side);
    assert.equal(find(rows[0], hasClass("cmp-word")).length, 0, side + " has no word spans");
    assert.ok(rows[0].kids.length > 0);
    assert.equal(find(rows[0], hasClass("cmp-text"))[0].kids.length, 1, side + " text is one string");
  }
});

test("split keeps the CR of a CRLF line in cmp-text", () => {
  const { element } = split("a\r\nk\n", "b\r\nk\n");
  for (const [side, want] of [["old", "a\r"], ["new", "b\r"]]) {
    const rows = find(element, (e) => hasClass("cmp-line")(e) && hasClass("cmp-" + side)(e));
    assert.equal(textOf(find(rows[0], hasClass("cmp-text"))[0]), want, side);
  }
});

// ---- The comparison of the review page: wiki.js, step 3 ----
//
// wiki.js starts its browser IIFE with `if (typeof document === "undefined") return;`, so Node imports it, and the
// import runs before any fake global exists. The tests below call the exported helpers of wiki.js: the pure ones
// (viewFor, keyStep, nextBlock, shouldFocus) directly, and comparison(el, oldName, newName, oldText, newText) with a
// small fake DOM. The fake covers only what the helper touches: a factory, listeners, classList, focus,
// scrollIntoView, rectangles, single-class selectors and observers. The real layout, focus, sizes and disposal belong
// to the browser check.
const wiki = await import("../static/wiki.js");
const SVG_NS = "http://www.w3.org/2000/svg";

test("viewFor shows Side by side only when both texts fit, the comparison is 720 px wide, and the person kept it", () => {
  assert.equal(wiki.SPLIT_MIN_WIDTH, 720);
  const v = (fit, width, choice) => wiki.viewFor({ fits: fit, width, choice });
  assert.equal(v(true, 720, "split"), "split");
  assert.equal(v(true, 719.9, "split"), "unified");
  assert.equal(v(true, 2000, "unified"), "unified");
  assert.equal(v(false, 2000, "split"), "unified");
  assert.equal(v(true, 0, "split"), "unified");
  assert.equal(v(true, NaN, "split"), "unified");
  assert.equal(wiki.viewFor({ fits: true, width: 1000 }), "split", "the default is Side by side");
});

test("keyStep reads only a plain Up or Down on the focus target, and leaves selections and shortcuts alone", () => {
  const target = {};
  const ev = (key, more = {}) => ({ key, target, currentTarget: target, defaultPrevented: false, ...more });
  const collapsed = { isCollapsed: true };
  assert.equal(wiki.keyStep(ev("ArrowDown"), collapsed), 1);
  assert.equal(wiki.keyStep(ev("ArrowUp"), collapsed), -1);
  assert.equal(wiki.keyStep(ev("ArrowDown"), null), 1, "no selection object");
  assert.equal(wiki.keyStep(ev("ArrowDown"), { isCollapsed: false }), 0, "a selection keeps its keys");
  for (const mod of ["ctrlKey", "metaKey", "altKey", "shiftKey"]) assert.equal(wiki.keyStep(ev("ArrowDown", { [mod]: true }), collapsed), 0, mod);
  assert.equal(wiki.keyStep(ev("ArrowDown", { defaultPrevented: true }), collapsed), 0);
  assert.equal(wiki.keyStep(ev("ArrowDown", { isComposing: true }), collapsed), 0);
  assert.equal(wiki.keyStep(ev("ArrowDown", { target: {} }), collapsed), 0, "a key from a child, such as a menu or a button");
  for (const key of ["ArrowLeft", "PageDown", "Tab", "Enter", " ", "j", "F10", "ContextMenu"]) assert.equal(wiki.keyStep(ev(key), collapsed), 0, key);
});

test("nextBlock steps to the next or previous change and stops at the ends", () => {
  assert.equal(wiki.nextBlock(0, -1, 1), -1);
  assert.equal(wiki.nextBlock(3, -1, 1), 0);
  assert.equal(wiki.nextBlock(3, -1, -1), 2);
  assert.equal(wiki.nextBlock(3, 0, 1), 1);
  assert.equal(wiki.nextBlock(3, 2, 1), 2);
  assert.equal(wiki.nextBlock(3, 0, -1), 0);
  assert.equal(wiki.nextBlock(3, 2, -1), 1);
});

test("shouldFocus focuses on a plain click, and never on a selection, a control or another button", () => {
  const plain = { button: 0, defaultPrevented: false, target: { closest: () => null } };
  assert.equal(wiki.shouldFocus(plain, { isCollapsed: true }), true);
  assert.equal(wiki.shouldFocus(plain, null), true);
  assert.equal(wiki.shouldFocus(plain, { isCollapsed: false }), false);
  assert.equal(wiki.shouldFocus({ ...plain, button: 2 }, null), false);
  assert.equal(wiki.shouldFocus({ ...plain, defaultPrevented: true }, null), false);
  assert.equal(wiki.shouldFocus({ ...plain, target: { closest: () => ({}) } }, null), false);
});

// FakeEl is the one fake element. disabled maps to the attribute, as in a browser.
class FakeEl {
  constructor(tag, ns) {
    Object.assign(this, { tag, ns: ns || null, attrs: {}, kids: [], parent: null, listeners: {}, focused: 0, scrolled: [], style: {} });
    const self = this;
    this.classList = {
      contains: (c) => (self.attrs.class || "").split(" ").includes(c),
      add: (...cs) => cs.forEach((c) => !self.classList.contains(c) && (self.attrs.class = ((self.attrs.class || "") + " " + c).trim())),
      remove: (...cs) => (self.attrs.class = (self.attrs.class || "").split(" ").filter((c) => c && !cs.includes(c)).join(" ")),
      toggle: (c, on) => (on ?? !self.classList.contains(c) ? self.classList.add(c) : self.classList.remove(c)),
    };
  }
  get disabled() { return "disabled" in this.attrs; }
  set disabled(v) { if (v) this.attrs.disabled = ""; else delete this.attrs.disabled; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  removeAttribute(k) { delete this.attrs[k]; }
  append(...kids) {
    for (const k of kids.flat()) {
      if (k === null || k === undefined) continue;
      if (typeof k !== "string") k.parent = this;
      this.kids.push(k);
    }
  }
  replaceChildren(...kids) { this.kids = []; this.append(...kids); }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  removeEventListener(type, fn) { this.listeners[type] = (this.listeners[type] || []).filter((f) => f !== fn); }
  focus(opts) { this.focused++; this.focusOpts = opts; }
  scrollIntoView(opts) { this.scrolled.push(opts); }
  closest(sel) {
    if (sel !== ".history-detail" && sel !== ".cmp-side") return null;
    for (let e = this; e; e = e.parent) if (e.classList.contains(sel.slice(1))) return e;
    return null;
  }
  contains(other) {
    for (let e = other; e; e = e.parent ?? e.parentElement) if (e === this) return true;
    return false;
  }
  // querySelectorAll supports a chain of single-class selectors: ".a" or ".a .b".
  querySelectorAll(sel) {
    const parts = sel.trim().split(/\s+/).map((p) => p.replace(/^\./, ""));
    const all = find(this, (e) => e !== this);
    const has = (e, c) => e.classList.contains(c);
    return all.filter((e) => {
      if (!has(e, parts[parts.length - 1])) return false;
      let up = e.parent;
      for (let i = parts.length - 2; i >= 0; i--) {
        while (up && !has(up, parts[i])) up = up.parent;
        if (!up) return false;
        up = up.parent;
      }
      return true;
    });
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  getBoundingClientRect() { return this.rectOf(this); }
}

// withEnv runs fn(env) with the fake globals of a browser, then removes them. env.top, width and height give the inner
// gap, env.lh the height of a line, env.border the border of the gap. The fake rectangles of the lines follow them, so a
// test changes the layout by changing env and firing an observer or the font event. A request or a timer throws.
function withEnv(fn) {
  const globals = ["document", "ResizeObserver", "fetch", "setTimeout", "setInterval", "window", "requestAnimationFrame", "cancelAnimationFrame", "getComputedStyle"];
  const saved = new Map(globals.map((k) => [k, Object.getOwnPropertyDescriptor(globalThis, k)]));
  const env = { top: 5, width: 30, height: 100, lh: 20, border: 2, lineReads: 0, selection: { isCollapsed: true }, observers: [], fonts: new Set() };
  let nextFrame = 0;
  const win = Object.assign(new FakeEl("window"), { scrollY: 0, innerHeight: 800, scrollBy(_x, y) {
    this.scrollY += y;
    fire(this, "scroll");
  } });
  env.win = win;
  env.frames = new Map();
  env.flush = () => {
    const frame = [...env.frames.values()];
    env.frames.clear();
    frame.forEach((f) => f());
  };
  const shift = (e) => Number(e.style.transform?.match(/translateY\((.*)px\)/)?.[1] ?? 0);
  const rect = (top, width, height) => ({ top, bottom: top + height, left: 0, width, height });
  env.rectOf = (e) => {
    const idx = Number(e.attrs["data-index"]);
    const top = env.top - win.scrollY - (env.panel?.scrollTop ?? 0);
    if (e.classList.contains("history-detail")) return rect(env.panelTop, 850, e.clientHeight);
    if (e.classList.contains("cmp-side")) return rect(top + shift(e), 100, (e.kids.length - 1) * env.lh);
    if (e.classList.contains("cmp-body")) return rect(top, 230, parseFloat(e.style.height) || env.height);
    if (e.classList.contains("cmp-gap")) return rect(top, env.width + env.border, env.height);
    if (e.tag === "svg") return rect(top, env.width, parseFloat(e.parent?.parent?.style.height) || env.height);
    if (e.classList.contains("cmp-line")) {
      env.lineReads++;
      return rect(top + shift(e.parent) + idx * env.lh, 100, env.lh);
    }
    if (e.classList.contains("cmp-end")) return rect(top + shift(e.parent) + idx * env.lh, 100, 0);
    return rect(0, 0, 0);
  };
  FakeEl.prototype.rectOf = env.rectOf;
  class FakeRO {
    constructor(cb) { this.cb = cb; this.targets = []; this.live = true; env.observers.push(this); }
    observe(t) { this.targets.push(t); }
    unobserve(t) { this.targets = this.targets.filter((x) => x !== t); }
    disconnect() { this.live = false; this.targets = []; }
  }
  env.fire = (node, size = { width: 10, height: 10 }) => {
    const hit = env.observers.filter((o) => o.live && o.targets.includes(node));
    for (const o of hit) o.cb([{ target: node, contentRect: size }], o);
    env.flush();
    return hit.length;
  };
  env.live = () => env.observers.filter((o) => o.live);
  env.fontEvent = () => {
    [...env.fonts].forEach((f) => f());
    env.flush();
  };
  const doc = env.doc = Object.assign(new FakeEl("document"), {
    createElementNS: (ns, tag) => new FakeEl(tag, ns),
    getSelection: () => env.selection,
    querySelector: (sel) => sel === ".bar" ? { getBoundingClientRect: () => rect(0, 900, env.headerHeight || 0) } : null,
    fonts: {
      addEventListener: (type, fn) => type === "loadingdone" && env.fonts.add(fn),
      removeEventListener: (type, fn) => type === "loadingdone" && env.fonts.delete(fn),
    },
  });
  const set = (k, v) => Object.defineProperty(globalThis, k, { value: v, configurable: true, writable: true });
  set("document", doc);
  set("window", win);
  set("requestAnimationFrame", (fn) => { env.frames.set(++nextFrame, fn); return nextFrame; });
  set("cancelAnimationFrame", (id) => env.frames.delete(id));
  set("getComputedStyle", (el) => ({ overflowY: el.classList.contains("history-detail") ? "auto" : "visible" }));
  set("ResizeObserver", FakeRO);
  set("fetch", () => { throw new Error("a request"); });
  set("setTimeout", () => { throw new Error("a timer"); });
  set("setInterval", () => { throw new Error("a timer"); });
  try {
    return fn(env);
  } finally {
    for (const [k, d] of saved) d ? Object.defineProperty(globalThis, k, d) : delete globalThis[k];
  }
}

// make is the factory of wiki.js, as el builds an element with setAttribute.
function make(tag, attrs, ...kids) {
  const e = new FakeEl(tag);
  for (const [k, v] of Object.entries(attrs || {})) e.setAttribute(k, v);
  e.append(...kids);
  return e;
}

const SIX = ["a\nb\nc\nd\ne\n", "A\nb\nC\nd\nE\n"]; // three blocks, at the lines 0, 2 and 4.

// mount returns the comparison of two texts, as wide as width, and the elements that the tests use.
function mount(env, [o, n] = SIX, width = 1000) {
  const r = wiki.comparison(make, "old.txt", "new.txt", o, n);
  env.panel?.append(r.element);
  const controls = r.element.querySelector(".cmp-controls");
  if (width !== null) env.fire(controls, { width, height: 400 });
  const tree = {
    ...r,
    controls,
    buttons: () => find(r.element, (e) => e.tag === "button"),
    button: (label) => find(r.element, (e) => e.tag === "button" && textOf(e) === label)[0],
    paths: () => find(r.element, (e) => e.tag === "path"),
    rows: (cls) => find(r.element, (e) => hasClass("cmp-line")(e) && (!cls || hasClass(cls)(e))),
    focus: () => find(r.element, hasClass("cmp-focus"))[0],
    columns: () => find(r.element, (e) => hasClass("cmp-old-side")(e) || hasClass("cmp-new-side")(e)),
    isSplit: () => find(r.element, hasClass("cmp")).length === 1,
    isUnified: () => find(r.element, hasClass("diff")).length === 1 && find(r.element, hasClass("cmp")).length === 0,
  };
  return tree;
}

// fire runs the listeners of node for an event, as the browser does at its target.
function fire(node, type, ev = {}) {
  const e = { type, target: node, currentTarget: node, defaultPrevented: false, button: 0, preventDefault() { this.defaultPrevented = true; }, ...ev };
  for (const fn of [...(node.listeners[type] || [])]) fn(e);
  return e;
}

const pressed = (b) => b.attrs["aria-pressed"];

for (const [name, change] of [
  ["shows only notes when the body is unavailable", { diff: false, notes: ["The old body is unavailable.", "<b>Waiting for the body</b>"] }],
  ["shows notes and a comparison when the body is readable", { diff: true, notes: ["It sets the executable flag."], old_name: "a", new_name: "b", old: "a\n", new: "b\n" }],
]) {
  test(`a review change ${name}`, () => {
    withEnv((env) => {
      const item = make("section");
      wiki.appendReviewChange(item, make, change);
      const notes = item.kids.slice(0, change.notes.length);
      assert.deepEqual(notes.map((p) => [p.tag, p.kids]), change.notes.map((note) => ["p", [note]]));
      const controls = item.querySelector(".cmp-controls");
      const buttons = find(item, (node) => node.tag === "button");
      if (change.diff) {
        assert.ok(controls);
        assert.deepEqual(buttons.map(textOf), ["Side by side", "Unified"]);
        env.fire(controls, { width: 1000, height: 400 });
        assert.equal(find(item, (node) => node.tag === "path").length, 1);
      } else {
        assert.equal(item.kids.length, change.notes.length);
        assert.equal(controls, null);
        assert.deepEqual(buttons, []);
        assert.equal(env.observers.length, 0);
      }
    });
  });
}

test("comparison returns an element and a disposer, with two local view buttons that name the shown view", () => {
  withEnv((env) => {
    const c = mount(env);
    assert.deepEqual(Object.keys(c).filter((k) => ["element", "dispose"].includes(k)).sort(), ["dispose", "element"]);
    assert.equal(typeof c.dispose, "function");
    assert.deepEqual(c.buttons().map(textOf), ["Side by side", "Unified"]);
    assert.ok(c.buttons().every((b) => b.attrs.type === "button"));
    assert.deepEqual(c.buttons().map(pressed), ["true", "false"]);
    assert.ok(c.isSplit());
    assert.ok(!c.button("Side by side").disabled && !c.button("Unified").disabled);
    assert.ok(find(c.element, (e) => ["form", "input", "a"].includes(e.tag)).length === 0);
  });
});

test("a choice of view sends no request, switches at once, and the other button stays local", () => {
  withEnv((env) => {
    const c = mount(env);
    fire(c.button("Unified"), "click");
    assert.ok(c.isUnified());
    assert.deepEqual(c.buttons().map(pressed), ["false", "true"]);
    fire(c.button("Side by side"), "click");
    assert.ok(c.isSplit());
    assert.deepEqual(c.buttons().map(pressed), ["true", "false"]);
  });
});

test("a text over either limit gets Unified only, with no split work and no observer", () => {
  withEnv((env) => {
    const lines = "a\n".repeat(10001);
    const bytes = "x".repeat(262145) + "\n";
    for (const [name, o, n] of [["old lines", lines, lines + "b\n"], ["new lines", "a\n", lines], ["old bytes", bytes, "y\n"], ["new bytes", "y\n", bytes]]) {
      const c = mount(env, [o, n], null);
      assert.ok(c.isUnified(), name);
      assert.ok(c.button("Side by side").disabled, name);
      assert.equal(pressed(c.button("Side by side")), "false", name);
      assert.equal(pressed(c.button("Unified")), "true", name);
      assert.equal(env.live().length, 0, name + ": no observer");
      assert.equal(env.fonts.size, 0, name + ": no font listener");
      assert.equal(find(c.element, (e) => e.tag === "svg").length, 0, name);
      fire(c.button("Side by side"), "click");
      assert.ok(c.isUnified(), name + ": a click on a disabled button does nothing");
      c.dispose();
    }
  });
});

test("the width of the comparison decides: 720 px is the least for Side by side", () => {
  withEnv((env) => {
    const c = mount(env, SIX, 719);
    assert.ok(c.isUnified());
    assert.ok(c.button("Side by side").disabled);
    assert.deepEqual(c.buttons().map(pressed), ["false", "true"]);
    env.fire(c.controls, { width: 720, height: 400 });
    assert.ok(c.isSplit());
    assert.ok(!c.button("Side by side").disabled);
    env.fire(c.controls, { width: 719.5, height: 400 });
    assert.ok(c.isUnified());
  });
});

test("a narrow resize shows Unified and a wide one restores the last local choice", () => {
  withEnv((env) => {
    // The default is Side by side.
    const a = mount(env);
    env.fire(a.controls, { width: 500, height: 400 });
    assert.ok(a.isUnified());
    env.fire(a.controls, { width: 1000, height: 400 });
    assert.ok(a.isSplit());
    // A choice of Unified at a wide width stays through a narrow and a wide resize.
    const b = mount(env);
    fire(b.button("Unified"), "click");
    env.fire(b.controls, { width: 400, height: 400 });
    env.fire(b.controls, { width: 1200, height: 400 });
    assert.ok(b.isUnified());
    assert.deepEqual(b.buttons().map(pressed), ["false", "true"]);
    fire(b.button("Side by side"), "click");
    assert.ok(b.isSplit());
    // A choice of Unified while narrow is kept too.
    const c = mount(env, SIX, 300);
    fire(c.button("Unified"), "click");
    env.fire(c.controls, { width: 900, height: 400 });
    assert.ok(c.isUnified());
  });
});

test("the bands are SVG paths in the gap, in the SVG namespace, from the measures relative to the SVG", () => {
  withEnv((env) => {
    const c = mount(env, ["a\nb\nc\n", "a\nB\nc\n"]);
    const [svg] = find(c.element, (e) => e.tag === "svg");
    assert.equal(svg.ns, SVG_NS);
    assert.ok(hasClass("cmp-gap")(svg.parent), "the SVG sits in the gap");
    assert.ok(hasClass("cmp-bands")(svg));
    assert.equal(svg.attrs["aria-hidden"], "true");
    // The SVG fills the inner gap by its style: its box is 30 wide, while the border box of the gap is 32.
    assert.equal(svg.attrs.viewBox, "0 0 30 100");
    assert.ok(!("width" in svg.attrs) && !("height" in svg.attrs), "the style sizes the SVG");
    const [path] = c.paths();
    assert.equal(c.paths().length, 1);
    assert.equal(path.ns, SVG_NS);
    assert.equal(path.parent, svg);
    assert.equal(path.attrs.d, "M0 20C15 20 15 20 30 20L30 40C15 40 15 40 0 40Z");
    assert.ok(hasClass("cmp-band")(path) && hasClass("cmp-band-change")(path));
    assert.equal(path.attrs["data-block"], "0");
  });
});

test("the band for a small change measures only its boundaries in a large comparison", () => {
  withEnv((env) => {
    const kept = "same\n".repeat(4999);
    env.height = 10000 * env.lh;
    const c = mount(env, [kept + "old\n" + kept, kept + "new\n" + kept]);
    assert.equal(c.paths().length, 1);
    assert.ok(env.lineReads <= 4, `read ${env.lineReads} line rectangles`);
    env.lineReads = 0;
    env.fontEvent();
    assert.equal(c.paths().length, 1);
    assert.ok(env.lineReads <= 4, `read ${env.lineReads} line rectangles after fonts loaded`);
    c.dispose();
  });
});

test("the bands taper for an addition and a removal, and no path is made from a box with no size", () => {
  withEnv((env) => {
    const add = mount(env, ["a\nc\n", "a\nb\nc\n"]);
    assert.equal(add.paths()[0].attrs.d, "M0 20C15 20 15 20 30 20L30 40C15 40 15 20 0 20Z");
    assert.ok(hasClass("cmp-band-add")(add.paths()[0]));
    const del = mount(env, ["a\nb\nc\n", "a\nc\n"]);
    assert.ok(hasClass("cmp-band-del")(del.paths()[0]));
    // A box that is hidden has no width: no path, and then paths when it has a size.
    env.width = 0;
    env.height = 0;
    const hidden = mount(env, SIX);
    assert.equal(hidden.paths().length, 0);
    env.width = 30;
    env.height = 100;
    env.fire(hidden.columns()[0]);
    assert.equal(hidden.paths().length, 3);
  });
});

test("the bands follow a resize of a column, and late fonts, and a redirect through a hidden view leaves no stale SVG", () => {
  withEnv((env) => {
    const c = mount(env, ["a\nb\nc\n", "a\nB\nc\n"]);
    const d = () => c.paths().map((p) => p.attrs.d);
    assert.deepEqual(d(), ["M0 20C15 20 15 20 30 20L30 40C15 40 15 40 0 40Z"]);
    // Wrapping changes the heights: both columns are observed.
    env.lh = 30;
    assert.ok(env.fire(c.columns()[0]) >= 1, "the old column is observed");
    assert.deepEqual(d(), ["M0 30C15 30 15 30 30 30L30 60C15 60 15 60 0 60Z"]);
    env.lh = 40;
    assert.ok(env.fire(c.columns()[1]) >= 1, "the new column is observed");
    assert.deepEqual(d(), ["M0 40C15 40 15 40 30 40L30 80C15 80 15 80 0 80Z"]);
    // A font that loads late.
    env.lh = 20;
    assert.equal(env.fonts.size, 1);
    env.fontEvent();
    assert.deepEqual(d(), ["M0 20C15 20 15 20 30 20L30 40C15 40 15 40 0 40Z"]);
    // The gap changes its width: the viewBox and the path follow.
    env.width = 50;
    env.fontEvent();
    assert.equal(find(c.element, (e) => e.tag === "svg")[0].attrs.viewBox, "0 0 50 100");
    assert.equal(d()[0], "M0 20C25 20 25 20 50 20L50 40C25 40 25 40 0 40Z");
    // Hidden, then shown: a redirect through a hidden view.
    env.width = 0;
    env.height = 0;
    env.fire(c.columns()[0], { width: 0, height: 0 });
    assert.deepEqual(d(), []);
    env.width = 30;
    env.height = 100;
    env.fire(c.columns()[0]);
    assert.deepEqual(d(), ["M0 20C15 20 15 20 30 20L30 40C15 40 15 40 0 40Z"]);
  });
});

test("a switch of view releases the observers and the font listener of the split view, and dispose releases the rest", () => {
  withEnv((env) => {
    const c = mount(env);
    const splitObservers = env.live().filter((o) => !o.targets.includes(c.controls));
    assert.ok(splitObservers.length >= 1);
    assert.equal(env.fonts.size, 1);
    fire(c.button("Unified"), "click");
    assert.ok(splitObservers.every((o) => !o.live), "the observers of the columns are disconnected");
    assert.equal(env.fonts.size, 0);
    assert.equal(env.live().length, 1, "only the observer of the width stays");
    assert.ok(env.live()[0].targets.includes(c.controls));
    fire(c.button("Side by side"), "click");
    assert.equal(env.fonts.size, 1, "one font listener, not two");
    assert.ok(env.live().length >= 2);
    // A narrow resize leaves the split view in the same way.
    env.fire(c.controls, { width: 300, height: 400 });
    assert.equal(env.fonts.size, 0);
    assert.equal(env.live().length, 1);
    env.fire(c.controls, { width: 1000, height: 400 });
    assert.equal(env.fonts.size, 1);
    const kept = c.paths().map((p) => p.attrs.d);
    c.dispose();
    assert.equal(env.live().length, 0, "every observer is disconnected");
    assert.equal(env.fonts.size, 0);
    assert.equal(c.focus().listeners.keydown.length + c.focus().listeners.click.length, 0, "the handlers are removed");
    // A stale callback after the disposer changes nothing, and does not throw.
    for (const o of env.observers) o.cb([{ target: c.controls, contentRect: { width: 300, height: 400 } }], o);
    assert.deepEqual(c.paths().map((p) => p.attrs.d), kept);
    assert.ok(c.isSplit());
    c.dispose();
  });
});

const LONG = [
  "p0\np1\np2\np3\np4\npivot\nd0\nd1\nd2\nd3\nd4\ne0\ne1\ne2\ne3\ne4\n",
  "p0\np1\np2\np3\np4\na0\na1\na2\na3\na4\na5\npivot\ne0\ne1\ne2\ne3\ne4\n",
];

test("native scrolling holds the insertion and removal points at the center and keeps the bands attached", () => {
  withEnv((env) => {
    env.height = 340;
    env.win.innerHeight = 120;
    const c = mount(env, LONG);
    const [addition, removal] = c.paths();
    const scroll = (y) => {
      env.win.scrollY = y + env.top;
      fire(env.win, "scroll");
      env.flush();
    };
    assert.equal(c.element.querySelector(".cmp-body").style.height, "440px");
    const reads = env.lineReads;
    scroll(120);
    assert.equal(addition.attrs.d, "M0 180C15 180 15 100 30 100L30 220C15 220 15 180 0 180Z");
    const oldInsertion = c.rows("cmp-old")[5];
    assert.equal(oldInsertion.getBoundingClientRect().top, 60);
    scroll(220);
    assert.equal(removal.attrs.d, "M0 240C15 240 15 280 30 280L30 280C15 280 15 340 0 340Z");
    assert.equal(c.rows("cmp-new")[12].getBoundingClientRect().top, 60);
    scroll(120);
    assert.equal(oldInsertion.getBoundingClientRect().top, 60, "the reverse scroll returns to the same point");
    assert.deepEqual(c.paths(), [addition, removal], "scrolling reuses the paths");
    assert.equal(env.lineReads, reads + 3, "only the test reads line rectangles during scroll");
    scroll(320);
    assert.equal(c.rows("cmp-old").at(-1).getBoundingClientRect().bottom, 120);
    assert.equal(c.rows("cmp-new").at(-1).getBoundingClientRect().bottom, 120);
  });
});

test("keyboard destinations use the centered distance in the active scroll container", () => {
  for (const usePanel of [false, true]) withEnv((env) => {
    env.height = 340;
    env.headerHeight = 20;
    env.win.innerHeight = 140;
    env.top = 70;
    if (usePanel) {
      env.panelTop = 30;
      env.panel = Object.assign(make("section", { class: "history-detail" }), {
        clientHeight: 110, clientTop: 0, scrollTop: 0, scrollBy(_x, y) {
          this.scrollTop += y;
          fire(this, "scroll");
        },
      });
    }
    const host = env.panel || env.win;
    const viewportTop = usePanel ? env.panelTop : env.headerHeight;
    const center = (viewportTop + env.win.innerHeight) / 2;
    const c = mount(env, LONG);
    for (const [key, block, at] of [["ArrowDown", 0, 160], ["ArrowDown", 1, 290], ["ArrowUp", 0, 160]]) {
      fire(c.focus(), "keydown", { key });
      env.flush();
      assert.equal(host.scrollY ?? host.scrollTop, env.top + at - center);
      assert.deepEqual(c.paths().filter(hasClass("cmp-active")).map((e) => e.attrs["data-block"]), [String(block)]);
    }
    if (usePanel) assert.equal(env.win.scrollY, 0);
  });
});

test("the detail comparison centers on the area below the sticky header", () => {
  withEnv((env) => {
    env.height = 340;
    env.win.innerHeight = 140;
    env.headerHeight = 52;
    env.panelTop = 27;
    env.top = 70;
    env.panel = Object.assign(make("section", { class: "history-detail" }), {
      clientHeight: 100, clientTop: 0, scrollTop: 0, scrollBy(_x, y) {
        this.scrollTop += y;
        fire(this, "scroll");
      },
    });
    const c = mount(env, LONG);
    const insertion = c.rows("cmp-old")[5];
    const center = (env.headerHeight + env.panelTop + env.panel.clientHeight) / 2;
    for (const distance of [160, 170, 160]) {
      env.panel.scrollTop = env.top + distance - center;
      fire(env.panel, "scroll");
      env.flush();
      assert.equal(insertion.getBoundingClientRect().top, center);
    }
    env.panel.scrollTop = 20;
    fire(c.focus(), "keydown", { key: "ArrowDown" });
    env.flush();
    assert.equal(env.panel.scrollTop, env.top + 160 - center);
    assert.equal(insertion.getBoundingClientRect().top, center);
    assert.equal(env.win.scrollY, 0);
  });
});

test("a find selection stays visible once, then lets the reader scroll away", () => {
  withEnv((env) => {
    env.height = 340;
    env.win.innerHeight = 120;
    const c = mount(env, LONG);
    const end = c.rows("cmp-old")[14];
    const node = { parentElement: end };
    const range = { startContainer: node, endContainer: node, getBoundingClientRect: () => end.getBoundingClientRect() };
    env.selection = { isCollapsed: false, rangeCount: 1, getRangeAt: () => range };
    env.win.scrollY = 225;
    assert.equal(end.getBoundingClientRect().top, 60, "the native find puts its text in view");
    fire(env.doc, "selectionchange");
    fire(env.win, "scroll");
    env.flush();
    assert.ok(end.getBoundingClientRect().bottom <= env.win.innerHeight);
    assert.equal(env.win.scrollY, 325);
    assert.equal(env.selection.getRangeAt(0), range, "the native selection is unchanged");
    env.win.scrollY = 25;
    fire(env.win, "scroll");
    env.flush();
    assert.equal(env.win.scrollY, 25);
    assert.ok(end.getBoundingClientRect().top > env.win.innerHeight);
  });
});

test("pointer selection remains native while alignment continues", () => {
  withEnv((env) => {
    env.height = 340;
    env.win.innerHeight = 120;
    const c = mount(env, LONG);
    const node = { parentElement: c.rows("cmp-old")[14] };
    const range = { startContainer: node, endContainer: node, getBoundingClientRect: () => node.parentElement.getBoundingClientRect() };
    fire(c.focus(), "pointerdown", { pointerId: 3, isPrimary: true });
    env.selection = { isCollapsed: false, rangeCount: 1, getRangeAt: () => range };
    fire(env.doc, "selectionchange");
    fire(env.win, "pointerup", { pointerId: 3 });
    fire(env.doc, "selectionchange");
    env.win.scrollY = 225;
    fire(env.win, "scroll");
    env.flush();
    assert.equal(env.win.scrollY, 225, "a native selection does not cause a second scroll");
    assert.ok(node.parentElement.getBoundingClientRect().top > env.win.innerHeight, "alignment still moves the column");
  });
});

test("resizing a long comparison can restore the compact layout", () => {
  withEnv((env) => {
    env.height = 340;
    env.win.innerHeight = 120;
    const c = mount(env, LONG);
    const body = c.element.querySelector(".cmp-body");
    env.win.scrollY = 125;
    fire(env.win, "scroll");
    env.flush();
    assert.equal(body.style.height, "440px");
    assert.ok(c.columns().some((column) => column.style.transform));
    env.win.innerHeight = 350;
    fire(env.win, "resize");
    env.flush();
    assert.equal(body.style.height, "");
    assert.ok(c.columns().every((column) => !column.style.transform));
    assert.equal(c.element.querySelector(".cmp-bands").attrs.viewBox, "0 0 30 340");
  });
});

test("disposing during scrolling cancels the queued frame and releases the scroll listener", () => {
  withEnv((env) => {
    env.height = 340;
    env.win.innerHeight = 120;
    const c = mount(env, LONG);
    env.win.scrollY = 100;
    fire(env.win, "scroll");
    fire(env.win, "scroll");
    assert.equal(env.frames.size, 1);
    fire(c.button("Unified"), "click");
    assert.equal(env.frames.size, 0);
    assert.equal(env.win.listeners.scroll.length, 0);
    fire(c.button("Side by side"), "click");
    fire(env.win, "scroll");
    assert.equal(env.frames.size, 1);
    c.dispose();
    assert.equal(env.frames.size, 0);
    assert.equal(env.win.listeners.scroll.length, 0);
  });
});

test("a click on the comparison focuses its labelled target, and hijacks no selection", () => {
  withEnv((env) => {
    const c = mount(env);
    const f = c.focus();
    assert.equal(f.attrs.tabindex, "0");
    assert.equal(f.attrs.role, "group");
    assert.ok((f.attrs["aria-label"] || "").length > 0, "an accessible name");
    const row = c.rows("cmp-old")[0];
    const e = fire(f, "click", { target: row });
    assert.equal(f.focused, 1);
    assert.equal(e.defaultPrevented, false, "the click keeps its default");
    env.selection = { isCollapsed: false };
    fire(f, "click", { target: row });
    assert.equal(f.focused, 1, "a selection keeps the focus where it is");
    env.selection = { isCollapsed: true };
    fire(f, "click", { target: row, button: 2 });
    assert.equal(f.focused, 1);
  });
});

test("Up and Down visit the changed blocks, select the active one, and scroll it into view", () => {
  withEnv((env) => {
    const c = mount(env);
    const f = c.focus();
    const active = () => c.rows().filter(hasClass("cmp-active")).map((r) => (hasClass("cmp-old")(r) ? "old" : "new") + r.attrs["data-index"]).sort();
    const activeBand = () => c.paths().filter(hasClass("cmp-active")).map((p) => p.attrs["data-block"]);
    assert.deepEqual(active(), [], "nothing is active before a key");
    const steps = [["ArrowDown", 0], ["ArrowDown", 1], ["ArrowDown", 2], ["ArrowDown", 2], ["ArrowUp", 1], ["ArrowUp", 0], ["ArrowUp", 0]];
    for (const [key, block] of steps) {
      const e = fire(f, "keydown", { key });
      assert.equal(e.defaultPrevented, true, key + " is handled");
      assert.deepEqual(active(), [`new${block * 2}`, `old${block * 2}`], key + " selects block " + block);
      assert.deepEqual(activeBand(), [String(block)], "the band of the block is selected");
    }
    // The first row of the changed block scrolls into view, nearest, never centred over the page.
    const scrolled = c.rows().filter((r) => r.scrolled.length);
    assert.ok(scrolled.length >= 1);
    assert.ok(scrolled.every((r) => r.scrolled.every((o) => o && o.block === "nearest")));
    const last = c.rows("cmp-old").find((r) => r.attrs["data-index"] === "0");
    assert.ok(last.scrolled.length >= 1, "the old row of the first block scrolled");
    // A resize keeps the active block, and a fresh path carries it.
    env.lh = 30;
    env.fire(c.columns()[0]);
    assert.deepEqual(activeBand(), ["0"]);
  });
});

test("keys with a modifier, a selection or another target keep their default, and a key in Unified does nothing", () => {
  withEnv((env) => {
    const c = mount(env);
    const f = c.focus();
    const quiet = (ev) => {
      const e = fire(f, "keydown", ev);
      assert.equal(e.defaultPrevented, false, JSON.stringify(Object.keys(ev)));
    };
    quiet({ key: "ArrowDown", ctrlKey: true });
    quiet({ key: "ArrowDown", metaKey: true });
    quiet({ key: "ArrowDown", altKey: true });
    quiet({ key: "ArrowDown", shiftKey: true });
    quiet({ key: "ArrowDown", target: make("button") });
    quiet({ key: "ArrowLeft" });
    quiet({ key: "Tab" });
    quiet({ key: "ContextMenu" });
    env.selection = { isCollapsed: false };
    quiet({ key: "ArrowDown" });
    assert.deepEqual(c.rows().filter(hasClass("cmp-active")), []);
    env.selection = { isCollapsed: true };
    fire(c.button("Unified"), "click");
    assert.equal(c.focus(), undefined, "the focus target is part of the split view");
  });
});

test("each comparison keeps its own active block, observers and choice", () => {
  withEnv((env) => {
    const one = mount(env);
    const two = mount(env, ["x\ny\nz\n", "X\ny\nZ\n"]);
    fire(one.focus(), "keydown", { key: "ArrowDown" });
    fire(one.focus(), "keydown", { key: "ArrowDown" });
    fire(two.focus(), "keydown", { key: "ArrowDown" });
    const idx = (c) => c.rows("cmp-old").filter(hasClass("cmp-active")).map((r) => r.attrs["data-index"]);
    assert.deepEqual(idx(one), ["2"]);
    assert.deepEqual(idx(two), ["0"]);
    fire(one.button("Unified"), "click");
    assert.ok(two.isSplit());
    env.fire(two.controls, { width: 300, height: 400 });
    assert.ok(two.isUnified());
    assert.ok(one.isUnified());
    one.dispose();
    assert.ok(env.live().some((o) => o.targets.includes(two.controls)), "the other comparison keeps its observer");
    two.dispose();
    assert.equal(env.live().length, 0);
  });
});

test("equal texts and hostile names give a comparison with no band and no markup", () => {
  withEnv((env) => {
    const same = mount(env, ["a\nb\n", "a\nb\n"]);
    assert.equal(same.paths().length, 0);
    fire(same.focus(), "keydown", { key: "ArrowDown" });
    assert.deepEqual(same.rows().filter(hasClass("cmp-active")), []);
    const r = wiki.comparison(make, "</pre><img src=x onerror=alert(1)>", "<b>", "<script>1</script>\n", "<i>2</i>\n");
    env.fire(r.element.querySelector(".cmp-controls"), { width: 1000, height: 400 });
    const walk = (n) => {
      if (typeof n === "string") return;
      assert.ok(["div", "span", "button", "svg", "path", "pre"].includes(n.tag), "only harmless tags: " + n.tag);
      n.kids.forEach(walk);
    };
    walk(r.element);
    r.dispose();
  });
});
