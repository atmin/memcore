// The diff of the wiki. It ports lineChanges and unified of internal/commands/lines.go, so the wiki and
// memcore review show the same changed lines. The page uses the renderer and the geometry of the split view.
// The module touches no DOM by itself, so node --test imports it.

// diffContext is the count of kept lines around each change.
const diffContext = 3;

// traceBudget is the most cells of saved rounds that diffOps keeps, as in lines.go. Past it, diffOps gives up the
// shortest list, and removes and adds the lines between the common start and end.
export const traceBudget = 1 << 22;

// splitLines splits a text into its lines, each with its newline. The last line has no newline when the text does
// not end with one.
export function splitLines(text) {
  const lines = text.split(/(?<=\n)/);
  if (lines.length && lines[lines.length - 1] === "") lines.pop();
  return lines;
}

// replaced returns the change that removes every line of a, then adds every line of b.
function replaced(a, b) {
  return [...a.map((text) => ({ kind: "-", text })), ...b.map((text) => ({ kind: "+", text }))];
}

// shortest returns the shortest list of kept, removed and added lines that turns a into b, by the algorithm of
// Myers, or null when the saved rounds would pass traceBudget.
function shortest(a, b) {
  const n = a.length;
  const m = b.length;
  if (n === 0 || m === 0) return replaced(a, b);
  const most = n + m;
  const off = most + 1;
  const v = new Array(2 * most + 3).fill(0);
  const trace = [];
  let cells = 0;
  for (let d = 0; d <= most; d++) {
    cells += 2 * d + 3;
    if (cells > traceBudget) return null;
    trace.push(v.slice(off - d - 1, off + d + 2));
    for (let k = -d; k <= d; k += 2) {
      let x = k === -d || (k !== d && v[off + k - 1] < v[off + k + 1]) ? v[off + k + 1] : v[off + k - 1] + 1;
      let y = x - k;
      while (x < n && y < m && a[x] === b[y]) {
        x++;
        y++;
      }
      v[off + k] = x;
      if (x >= n && y >= m) return backtrack(trace, a, b);
    }
  }
  return null;
}

// backtrack walks the rounds of shortest back from the ends of a and b, and returns the lines in order.
function backtrack(trace, a, b) {
  let x = a.length;
  let y = b.length;
  const ops = [];
  for (let d = trace.length - 1; d >= 0; d--) {
    const v = trace[d];
    const at = (k) => v[k + d + 1];
    const k = x - y;
    const prevK = k === -d || (k !== d && at(k - 1) < at(k + 1)) ? k + 1 : k - 1;
    const prevX = at(prevK);
    const prevY = prevX - prevK;
    while (x > prevX && y > prevY) {
      x--;
      y--;
      ops.push({ kind: " ", text: a[x] });
    }
    if (d === 0) break;
    if (x === prevX) ops.push({ kind: "+", text: b[prevY] });
    else ops.push({ kind: "-", text: a[prevX] });
    x = prevX;
    y = prevY;
  }
  return ops.reverse();
}

// diffOps returns the kept, removed and added lines that turn the lines a into the lines b. It keeps the common
// start and end, and finds the shortest list between them. Of a removed and an added line at one place, the removed
// line comes first.
export function diffOps(a, b) {
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let end = 0;
  while (end < a.length - start && end < b.length - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  const midA = a.slice(start, a.length - end);
  const midB = b.slice(start, b.length - end);
  const mid = shortest(midA, midB) || replaced(midA, midB);
  return [
    ...a.slice(0, start).map((text) => ({ kind: " ", text })),
    ...mid,
    ...a.slice(a.length - end).map((text) => ({ kind: " ", text })),
  ];
}

// wordBudget is the most tokens of changed pairs that changeBlocks compares by words. Past it, the pairs that remain
// keep whole-line marks. The first pair that does not fit also ends the word comparison of the later pairs, even a
// smaller one that would fit.
export const wordBudget = 4096;

// tokensOf splits a line into runs of letters, marks and digits, runs of whitespace, and runs of other characters. The
// marks after whitespace or other characters stay with them, not with the word that follows.
function tokensOf(text) {
  return text.match(/[\p{L}\p{M}\p{N}]+|\s+\p{M}*|[^\p{L}\p{M}\p{N}\s]+\p{M}*/gu) || [];
}

// runsOf joins the tokens into runs { text, changed }, and merges the neighbours of one kind.
function runsOf(tokens, flags) {
  const runs = [];
  tokens.forEach((text, i) => {
    const last = runs[runs.length - 1];
    if (last && last.changed === flags[i]) last.text += text;
    else runs.push({ text, changed: flags[i] });
  });
  return runs;
}

// wordRuns compares the words of two lines, with diffOps on their tokens. It returns { old, new, tokens }: the runs of
// each line, which join back to the line, and the count of tokens of both. It returns null, before the comparison,
// when the tokens pass the budget.
export function wordRuns(oldLine, newLine, budget = wordBudget) {
  const a = tokensOf(oldLine);
  const b = tokensOf(newLine);
  const tokens = a.length + b.length;
  if (tokens > budget) return null;
  const oldFlags = [];
  const newFlags = [];
  for (const op of diffOps(a, b)) {
    if (op.kind !== "+") oldFlags.push(op.kind === "-");
    if (op.kind !== "-") newFlags.push(op.kind === "+");
  }
  return { old: runsOf(a, oldFlags), new: runsOf(b, newFlags), tokens };
}

// changeBlocks groups each uninterrupted run of edits of diffOps into a block { kind, old, new, pairs }. The intervals
// old and new are half-open { from, to } line indices, and one of them is empty for an addition or a removal. A block
// pairs its lines in order, and leaves the excess lines unpaired. A pair has the runs of its words, or null for both
// when the budget of tokens is spent. The budget is shared by all pairs, and a pair past it ends the word work.
export function changeBlocks(a, b, budget = wordBudget) {
  const ops = diffOps(a, b);
  const blocks = [];
  let o = 0;
  let n = 0;
  let left = budget;
  let spent = false;
  for (let i = 0; i < ops.length; ) {
    if (ops[i].kind === " ") {
      o++;
      n++;
      i++;
      continue;
    }
    const old = { from: o, to: o };
    const now = { from: n, to: n };
    for (; i < ops.length && ops[i].kind !== " "; i++) {
      if (ops[i].kind === "-") old.to++;
      else now.to++;
    }
    o = old.to;
    n = now.to;
    const kind = old.to === old.from ? "add" : now.to === now.from ? "del" : "change";
    const pairs = [];
    const most = Math.min(old.to - old.from, now.to - now.from);
    for (let k = 0; k < most; k++) {
      const pair = { old: old.from + k, new: now.from + k, oldRuns: null, newRuns: null };
      if (!spent) {
        const r = wordRuns(a[pair.old], b[pair.new], left);
        if (r) {
          left -= r.tokens;
          pair.oldRuns = r.old;
          pair.newRuns = r.new;
        } else {
          spent = true;
        }
      }
      pairs.push(pair);
    }
    blocks.push({ kind, old, new: now, pairs });
  }
  return blocks;
}

// hunkRange writes the lines from+1 to to of a hunk, as the unified format does.
function hunkRange(from, to) {
  if (to - from === 0) return `${from},0`;
  if (to - from === 1) return `${from + 1}`;
  return `${from + 1},${to - from}`;
}

const kinds = { " ": "same", "-": "del", "+": "add" };

// diffRows returns a row { kind, text } for each line of the unified diff from oldText to newText, with 3 kept lines
// around each change, or no row when the texts are equal. The text of a row has no newline. The kinds: file, hunk,
// add, del, same, and note for the line that marks a last line with no newline.
export function diffRows(oldName, newName, oldText, newText) {
  const ops = diffOps(splitLines(oldText), splitLines(newText));
  if (!ops.some((op) => op.kind !== " ")) return [];
  const oldAt = [0];
  const newAt = [0];
  ops.forEach((op, i) => {
    oldAt[i + 1] = oldAt[i] + (op.kind !== "+" ? 1 : 0);
    newAt[i + 1] = newAt[i] + (op.kind !== "-" ? 1 : 0);
  });
  const rows = [
    { kind: "file", text: "--- " + oldName },
    { kind: "file", text: "+++ " + newName },
  ];
  for (let i = 0; i < ops.length; ) {
    while (i < ops.length && ops[i].kind === " ") i++;
    if (i === ops.length) break;
    const start = Math.max(i - diffContext, 0);
    let last = i;
    for (let j = i; j < ops.length && j - last <= 2 * diffContext + 1; j++) {
      if (ops[j].kind !== " ") last = j;
    }
    const end = Math.min(last + diffContext + 1, ops.length);
    rows.push({ kind: "hunk", text: `@@ -${hunkRange(oldAt[start], oldAt[end])} +${hunkRange(newAt[start], newAt[end])} @@` });
    for (const op of ops.slice(start, end)) {
      const ends = op.text.endsWith("\n");
      rows.push({ kind: kinds[op.kind], text: op.kind + (ends ? op.text.slice(0, -1) : op.text) });
      if (!ends) rows.push({ kind: "note", text: "\\ No newline at end of file" });
    }
    i = end;
  }
  return rows;
}

// edge returns the measure at index i of a side, or null when it is missing or not finite.
function edge(measures, i) {
  let m;
  if (Array.isArray(measures)) m = measures[i];
  else if (typeof measures === "function") m = measures(i);
  return m && Number.isFinite(m.top) && Number.isFinite(m.bottom) ? m : null;
}

function rangeOf(measures, { from, to }) {
  const first = edge(measures, from);
  if (!first) return null;
  if (from === to) return { top: first.top, bottom: first.top };
  const last = from === to - 1 ? first : edge(measures, to - 1);
  return last && { top: first.top, bottom: last.bottom };
}

// bandPath returns SVG path data in gap coordinates after applying each column's vertical shift.
export function bandPath({ old, new: newer }, width, [oldShift, newShift] = [0, 0]) {
  const a = old.top + oldShift;
  const b = old.bottom + oldShift;
  const c = newer.top + newShift;
  const d = newer.bottom + newShift;
  const mid = width / 2;
  return `M0 ${a}C${mid} ${a} ${mid} ${c} ${width} ${c}L${width} ${d}C${mid} ${d} ${mid} ${b} 0 ${b}Z`;
}

// bandsOf returns the bands between the changed blocks, as [{ kind, block, d }] in block order. Each side gives an
// array or a lookup function. The index names a line or the end marker after the last line. Its measure gives
// { top, bottom }. An empty interval uses the top at its index. A missing or non-finite measure gives no band.
// Each d is a closed path from x 0 on the old side to x gap on the new side. A non-finite gap gives no paths.
export function bandsOf(blocks, oldMeasures, newMeasures, gap) {
  const bands = [];
  if (!Number.isFinite(gap)) return bands;
  blocks.forEach((block, index) => {
    const old = rangeOf(oldMeasures, block.old);
    const newer = rangeOf(newMeasures, block.new);
    if (old && newer) bands.push({ kind: block.kind, block: index, d: bandPath({ old, new: newer }, gap) });
  });
  return bands;
}

// splitLayout assigns a shared distance to each unchanged run, pair, and unpaired tail.
// Only change blocks need line measurements. The browser supplies each column's height separately.
export function splitLayout(blocks, [oldMeasures, newMeasures], heights) {
  const spans = [];
  const bounds = [];
  let height = 0;
  let from = [0, 0];
  function advance(to) {
    const length = Math.max(0, to[0] - from[0], to[1] - from[1]);
    if (length > 0) spans.push({ start: height, end: height + length, from, to });
    height += length;
    from = to;
  }
  blocks.forEach((block, index) => {
    const old = rangeOf(oldMeasures, block.old);
    const newer = rangeOf(newMeasures, block.new);
    if (!old || !newer) return;
    advance([old.top, newer.top]);
    const start = height;
    for (const pair of block.pairs) {
      const a = edge(oldMeasures, pair.old);
      const b = edge(newMeasures, pair.new);
      if (a && b) advance([a.bottom, b.bottom]);
    }
    advance([old.bottom, newer.bottom]);
    bounds[index] = { kind: block.kind, old, new: newer, start, end: height };
  });
  advance(heights);
  return { spans, blocks: bounds, height, heights };
}

// splitPositions maps the shared distance back to the same point in both columns.
export function splitPositions({ spans, height, heights }, distance) {
  if (distance <= 0) return [0, 0];
  if (distance >= height) return heights;
  let lo = 0;
  let hi = spans.length - 1;
  while (lo < hi) {
    const middle = Math.floor((lo + hi) / 2);
    if (spans[middle].end < distance) lo = middle + 1;
    else hi = middle;
  }
  const { start, end, from, to } = spans[lo];
  const fraction = (distance - start) / (end - start);
  return from.map((point, side) => point + (to[side] - point) * fraction);
}

const clamp = (value, limit) => Math.min(Math.max(0, limit), Math.max(0, value));

// splitOffsets gives the column translations for the visible interval in shared coordinates.
export function splitOffsets(layout, start, end) {
  const visible = end - start;
  return splitPositions(layout, start + visible / 2).map((position, side) =>
    start - clamp(position - visible / 2, layout.heights[side] - visible));
}

// splitDestination returns the shared viewport top that centers a block where possible, or null if absent.
export function splitDestination(layout, block, visible) {
  const range = layout.blocks[block];
  return range ? clamp((range.start + range.end - visible) / 2, layout.height - visible) : null;
}

// splitSelection finds the shared scroll position that shows a point in one column.
export function splitSelection(layout, side, position, visible) {
  const point = clamp(position, layout.heights[side]);
  const span = layout.spans.find(({ to }) => point <= to[side]);
  if (!span) return null;
  const length = span.to[side] - span.from[side];
  const fraction = length ? (point - span.from[side]) / length : 0;
  const center = span.start + (span.end - span.start) * fraction;
  return clamp(center - visible / 2, layout.height - visible);
}

// textRuns returns the children of the text of a line: the line without its newline, with a span for each changed run.
// The kind is del or add. The runs are null for a line with no word marks.
function textRuns(make, line, runs, kind) {
  const body = line.endsWith("\n") ? line.slice(0, -1) : line;
  if (!runs) return body === "" ? [] : [body];
  const out = [];
  let left = body.length;
  for (const run of runs) {
    const text = run.text.slice(0, left);
    left -= text.length;
    if (text === "") continue;
    out.push(run.changed ? make("span", { class: `cmp-word cmp-word-${kind}` }, text) : text);
  }
  return out;
}

// splitSide returns the column of one side: a row for each line, then an end marker. info has the kind and the runs of
// the lines that a block changes.
function splitSide(make, side, lines, info) {
  const sign = side === "old" ? "-" : "+";
  const word = side === "old" ? "del" : "add";
  const rows = lines.map((line, i) => {
    const at = info.get(i);
    const kind = at ? at.kind : "same";
    const num = make("span", { class: "cmp-num", "data-n": String(i + 1), "aria-hidden": "true" }, []);
    const label = kind === "chg" ? (side === "old" ? "Changed, old line" : "Changed, new line") : side === "old" ? "Removed line" : "Added line";
    const mark = kind === "same" ? make("span", { class: "cmp-sign", "data-sign": " ", "aria-hidden": "true" }, []) : make("span", { class: "cmp-sign", "data-sign": sign, role: "img", "aria-label": label }, []);
    const text = make("span", { class: "cmp-text" }, textRuns(make, line, at ? at.runs : null, word));
    const kids = [num, mark, text];
    if (!line.endsWith("\n")) kids.push(make("span", { class: "cmp-eof" }, "No newline at end of file"));
    const attrs = { class: `cmp-line cmp-${side} cmp-${kind}`, "data-index": String(i) };
    if (at) attrs["data-block"] = String(at.block);
    return make("div", attrs, kids);
  });
  rows.push(make("div", { class: `cmp-end cmp-${side}-end`, "data-index": String(lines.length), "aria-hidden": "true" }, []));
  return make("div", { class: `cmp-side cmp-${side}-side` }, rows);
}

// splitView returns the element and change blocks for the two columns. Each line has a data-index, the number
// and the sign are empty elements that the style draws from data attributes, so they are not copied with the text.
function splitView(make, oldName, newName, oldText, newText) {
  const a = splitLines(oldText);
  const b = splitLines(newText);
  const blocks = changeBlocks(a, b);
  const oldInfo = new Map();
  const newInfo = new Map();
  blocks.forEach((block, index) => {
    const oldKind = block.kind === "change" ? "del" : block.kind;
    const newKind = block.kind === "change" ? "add" : block.kind;
    for (let i = block.old.from; i < block.old.to; i++) oldInfo.set(i, { kind: oldKind, runs: null, block: index });
    for (let i = block.new.from; i < block.new.to; i++) newInfo.set(i, { kind: newKind, runs: null, block: index });
    for (const pair of block.pairs) {
      const o = oldInfo.get(pair.old);
      const n = newInfo.get(pair.new);
      o.kind = "chg";
      o.runs = pair.oldRuns;
      n.kind = "chg";
      n.runs = pair.newRuns;
    }
  });
  const element = make("div", { class: "cmp" }, [
    make("div", { class: "cmp-head" }, [make("span", { class: "cmp-name" }, oldName), make("span", { class: "cmp-name" }, newName)]),
    make("div", { class: "cmp-body" }, [
      splitSide(make, "old", a, oldInfo),
      make("div", { class: "cmp-gap", "aria-hidden": "true" }, []),
      splitSide(make, "new", b, newInfo),
    ]),
  ]);
  return { element, blocks };
}

// renderDiff returns the element of the diff from oldText to newText: a pre with the class diff, and a span for each
// row, with the class of its kind. make builds an element as el of wiki.js does: a string child is text, never
// HTML. With the sixth argument "split" it returns { element, blocks } for two columns.
export function renderDiff(make, oldName, newName, oldText, newText, view) {
  if (view === "split") return splitView(make, oldName, newName, oldText, newText);
  return make("pre", { class: "diff" }, diffRows(oldName, newName, oldText, newText).map((row) => make("span", { class: row.kind }, row.text + "\n")));
}
