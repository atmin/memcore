// The pure functions of the page of the wiki. They touch no DOM, so node --test imports them, and wiki.js imports
// them in the browser.

// pathOf returns the path of the store in an address of the wiki: no leading or trailing slash, "" for the root.
export function pathOf(pathname) {
  let p = pathname;
  try {
    p = decodeURIComponent(p);
  } catch (e) {
    // a broken escape stays as it is
  }
  return p.replace(/^\/+/, "").replace(/\/+$/, "");
}

// hrefOf returns the HTTP address of a path of the store.
export const hrefOf = (p) => "/" + p.split("/").map(encodeURIComponent).join("/");

// schemeOf returns the address of the scheme memcore of a path of the store.
export const schemeOf = (p) => "memcore:///" + p.split("/").map(encodeURIComponent).join("/");

// httpHref returns the HTTP address of a link of the scheme memcore, or null for every other link. The empty host
// names a document, and the host app names memcore itself, under the reserved prefix /-/.
export function httpHref(href) {
  const m = /^memcore:\/\/([^/?#]*)(\/[^?#]*)?/i.exec(href);
  if (!m) return null;
  const host = m[1].toLowerCase();
  const rest = (m[2] || "/").replace(/^\/+/, "");
  if (host === "") return "/" + rest;
  if (host === "app") return rest ? "/-/" + rest : "/";
  return null;
}

// schemeHref returns the address of the scheme memcore of a link of the page, resolved against the address base of
// the page, so a copy or a bookmark of the link names no port. It returns null for a link of another origin, an
// address of the scheme, a link within the page, and a link with a query. A fragment drops, as the scheme drops it.
export function schemeHref(href, base) {
  if (href.startsWith("#")) return null;
  let url;
  try {
    url = new URL(href, base);
  } catch (e) {
    return null;
  }
  if (!/^https?:$/.test(url.protocol) || url.origin !== new URL(base).origin || url.search) return null;
  const p = pathOf(url.pathname);
  if (p === "-") return "memcore://app";
  if (p.startsWith("-/")) return "memcore://app/" + p.slice(2).split("/").map(encodeURIComponent).join("/");
  return schemeOf(p);
}

// isMarkdown reports whether the document at the path p is Markdown: its path ends in .md. The page shows any other
// document, such as a script, as plain text.
export const isMarkdown = (p) => p.endsWith(".md");

// visibleRows flattens a tree into the rows on screen, each with its depth. A node is { path, name, folder,
// children }, and children is undefined until the folder loads. The set open holds the path of each open folder,
// and the rows of an open folder follow it, one level deeper.
export function visibleRows(tree, open, depth = 0, out = []) {
  for (const node of tree) {
    out.push({ node, depth });
    if (node.folder && open.has(node.path) && node.children) visibleRows(node.children, open, depth + 1, out);
  }
  return out;
}

// treeKey returns what a key does in a tree whose rows on screen are rows, with the row at index selected: the
// new index, and the path of a folder to open or to close, or activate for Enter. It returns null for any other
// key. Down and Up move the selection. Right opens a closed folder, and moves into an open one. Left closes an
// open folder, and moves to the parent of any other row.
export function treeKey(rows, index, key, open) {
  const row = rows[index];
  if (!row) return null;
  const folder = row.node.folder && !row.node.error;
  const isOpen = folder && open.has(row.node.path);
  switch (key) {
    case "ArrowDown":
      return { index: Math.min(index + 1, rows.length - 1) };
    case "ArrowUp":
      return { index: Math.max(index - 1, 0) };
    case "ArrowRight":
      if (folder && !isOpen) return { index, open: row.node.path };
      if (isOpen && rows[index + 1] && rows[index + 1].depth > row.depth) return { index: index + 1 };
      return { index };
    case "ArrowLeft":
      if (isOpen) return { index, close: row.node.path };
      for (let i = index - 1; i >= 0; i--) if (rows[i].depth < row.depth) return { index: i };
      return { index };
    case "Enter":
      return { index, activate: true };
  }
  return null;
}

// reselect returns the index in rows of the row that was selected at index in old, so a folder that loads or
// closes never moves the selection to another node. When that node left, it takes the nearest row above it that
// stayed, such as its folder.
export function reselect(old, index, rows) {
  for (let i = Math.min(index, old.length - 1); i >= 0; i--) {
    const at = rows.findIndex((r) => r.node === old[i].node);
    if (at >= 0) return at;
  }
  return Math.max(0, Math.min(index, rows.length - 1));
}

// The weights of fuzzyScore: each matched letter scores 1, with bonuses for a letter at the start of a part of the
// path, a letter right after the letter before it, and a letter in the last part.
const START = 8;
const NEXT = 5;
const LAST = 2;

// fuzzyScore matches the letters of query, in order, against path, without regard to case or to the spaces of the
// query. It returns { score, positions } for the best match, with the index in path of each matched letter, or null
// when path does not hold the letters in order. An empty query matches every path with the score 0.
export function fuzzyScore(query, path) {
  const q = query.toLowerCase().replace(/\s+/g, "");
  const p = path.toLowerCase();
  if (q === "") return { score: 0, positions: [] };
  const n = p.length;
  const last = path.lastIndexOf("/") + 1;
  const gain = (j) => 1 + (j === 0 || "/-_.".includes(p[j - 1]) ? START : 0) + (j >= last ? LAST : 0);
  // best[i][j] is the best score of the first i+1 letters of q with letter i at j, and from[i][j] the place of
  // letter i-1 in that match.
  let prev = null;
  const from = [];
  for (let i = 0; i < q.length; i++) {
    const row = new Array(n).fill(-Infinity);
    const back = new Array(n).fill(-1);
    let runMax = -Infinity;
    let runAt = -1;
    for (let j = 0; j < n; j++) {
      // runMax is the best of prev before j-1: a match with a gap before j.
      if (i > 0 && j >= 2 && prev[j - 2] > runMax) {
        runMax = prev[j - 2];
        runAt = j - 2;
      }
      if (p[j] !== q[i]) continue;
      if (i === 0) {
        row[j] = gain(j);
        continue;
      }
      const gap = runMax;
      const next = j >= 1 ? prev[j - 1] + NEXT : -Infinity;
      if (next >= gap && next > -Infinity) {
        row[j] = next + gain(j);
        back[j] = j - 1;
      } else if (gap > -Infinity) {
        row[j] = gap + gain(j);
        back[j] = runAt;
      }
    }
    from.push(back);
    prev = row;
  }
  let end = -1;
  for (let j = 0; j < n; j++) if (prev[j] > -Infinity && (end < 0 || prev[j] > prev[end])) end = j;
  if (end < 0) return null;
  const positions = [];
  for (let i = q.length - 1, j = end; i >= 0; i--) {
    positions.unshift(j);
    j = from[i][j];
  }
  return { score: prev[end], positions };
}

// fuzzyRank returns the best limit matches of query among paths, each { path, folder, score, positions }, best
// first. A path is a string, or { path, folder } as /-/api/paths gives it. A tie goes to the shorter path, and then
// to the order of the alphabet. An empty query gives no match.
export function fuzzyRank(query, paths, limit) {
  if (query.replace(/\s+/g, "") === "") return [];
  const out = [];
  for (const item of paths) {
    const path = typeof item === "string" ? item : item.path;
    const m = fuzzyScore(query, path);
    if (m) out.push({ path, folder: typeof item === "string" ? false : !!item.folder, score: m.score, positions: m.positions });
  }
  out.sort((a, b) => b.score - a.score || a.path.length - b.path.length || (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
  return out.slice(0, limit);
}
