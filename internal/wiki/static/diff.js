// The diff of the review page. It ports the diff of memcore review, lineChanges and unified of
// internal/commands/lines.go, so the page and the command show the same changed lines. The page calls only
// renderDiff, so a diff library can replace this module later. Such a library is vendored under static/vendor,
// pinned by SHA-256, and served from the origin of the wiki, as DOMPurify is. The module touches no DOM by itself,
// so node --test imports it.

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

// renderDiff returns the element of the diff from oldText to newText: a pre with the class diff, and a span for each
// row, with the class of its kind. make builds an element as el of wiki.js does: a string child is text, never
// HTML. This is the one entry of the page.
export function renderDiff(make, oldName, newName, oldText, newText) {
  return make("pre", { class: "diff" }, diffRows(oldName, newName, oldText, newText).map((row) => make("span", { class: row.kind }, row.text + "\n")));
}
