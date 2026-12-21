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

// A narrow header lists the same ancestors in one menu.
export function pathCrumbs(path) {
  const parts = [{ name: "~", path: "" }];
  if (path) {
    for (const name of path.split("/")) {
      const parent = parts.at(-1).path;
      parts.push({ name, path: parent ? parent + "/" + name : name });
    }
  }
  return parts;
}

// hrefOf returns the HTTP address of a path of the store.
export const hrefOf = (p) => "/" + p.split("/").map(encodeURIComponent).join("/");

// schemeOf returns the address of the scheme memcore of a path of the store.
export const schemeOf = (p) => "memcore:///" + p.split("/").map(encodeURIComponent).join("/");

// rawOf returns the address of the scheme memcore of the raw text of the document at the path p, each part escaped
// as schemeOf escapes it.
export const rawOf = (p) => "memcore://app/raw/" + p.split("/").map(encodeURIComponent).join("/");

// httpHref returns the HTTP address of a link of the scheme memcore, or null for every other link. The empty host
// names a document, and the host app names memcore itself, under the reserved prefix /-/. The query drops, and the
// fragment stays, escaped as an address escapes it.
export function httpHref(href) {
  const m = /^memcore:\/\/([^/?#]*)(\/[^?#]*)?(?:\?[^#]*)?(#.*)?$/is.exec(href);
  if (!m) return null;
  const host = m[1].toLowerCase();
  const rest = (m[2] || "/").replace(/^\/+/, "");
  // An empty fragment stays, as the URL of a browser keeps it.
  const fragment = !m[3] ? "" : m[3] === "#" ? "#" : new URL("http://h/" + m[3]).hash;
  if (host === "") return "/" + rest + fragment;
  if (host === "app") return (rest ? "/-/" + rest : "/") + fragment;
  return null;
}

// schemeHref returns the address of the scheme memcore of a link of the page, resolved against the address base of
// the page, so a copy or a bookmark of the link names no port. It returns null for a link of another origin, an
// address of the scheme, a link within the page, and a link with a query or a fragment. Such a link stays HTTP.
export function schemeHref(href, base) {
  if (href.startsWith("#")) return null;
  let url;
  try {
    url = new URL(href, base);
  } catch (e) {
    return null;
  }
  // url.search and url.hash are empty for an empty query or fragment, so the serialized URL decides.
  if (!/^https?:$/.test(url.protocol) || url.origin !== new URL(base).origin || /[?#]/.test(url.href)) return null;
  const p = pathOf(url.pathname);
  if (p === "-") return "memcore://app";
  if (p.startsWith("-/")) return "memcore://app/" + p.slice(2).split("/").map(encodeURIComponent).join("/");
  return schemeOf(p);
}

// isMarkdown reports whether the document at the path p is Markdown: its path ends in .md. The page shows any other
// document, such as a script, as plain text.
export const isMarkdown = (p) => p.endsWith(".md");

// viewOf returns the view of a document for the query search of the address: rendered or source. A document with
// no raw text has no views, and gives null. A Markdown document shows rendered, and source for view=source. Any
// other document shows source.
export function viewOf(search, markdown, hasRaw) {
  if (!hasRaw) return null;
  if (!markdown) return "source";
  return new URLSearchParams(search).get("view") === "source" ? "source" : "rendered";
}

// visibleRows flattens a tree into the rows on screen, each with its depth. A node is { path, name, folder,
// children }, and children is undefined until the folder loads. The set open holds each open folder node,
// and the rows of an open folder follow it, one level deeper.
export function visibleRows(tree, open, depth = 0, out = []) {
  for (const node of tree) {
    out.push({ node, depth });
    if (node.folder && open.has(node) && node.children) visibleRows(node.children, open, depth + 1, out);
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
  const isOpen = folder && open.has(row.node);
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
// first. A path is a string, or { path, folder } as /-/api/paths gives it. Of equal scores, the path that shares more
// leading folders with near, the path of the open page, comes first. Then a tie goes to the shorter path, and then to
// the order of the alphabet. An empty query gives no match.
export function fuzzyRank(query, paths, limit, near = "") {
  if (query.replace(/\s+/g, "") === "") return [];
  const out = [];
  for (const item of paths) {
    const { path, folder } = itemOf(item);
    const m = fuzzyScore(query, path);
    if (m) out.push({ path, folder, score: m.score, positions: m.positions });
  }
  out.sort((a, b) => b.score - a.score || tieOrder(a, b, near));
  return out.slice(0, limit);
}

// itemOf returns { path, folder } of a path, which is a string or { path, folder }.
const itemOf = (item) => (typeof item === "string" ? { path: item, folder: false } : { path: item.path, folder: !!item.folder });

// sharedFolders returns how many leading folders the path of item shares with near. The folders of a folder are its
// parts, and the folders of a document are the parts before its name. Each part of near counts, so an open folder
// shares its own name.
function sharedFolders(item, near) {
  if (!near) return 0;
  const parts = item.path.split("/");
  const folders = item.folder ? parts : parts.slice(0, -1);
  const nearParts = near.split("/");
  let n = 0;
  while (n < folders.length && n < nearParts.length && folders[n] === nearParts[n]) n++;
  return n;
}

// tieOrder orders two items of an equal score: more folders shared with near first, then the shorter path, then the
// order of the alphabet.
function tieOrder(a, b, near) {
  return sharedFolders(b, near) - sharedFolders(a, near) || a.path.length - b.path.length || (a.path < b.path ? -1 : a.path > b.path ? 1 : 0);
}

// queryWords returns the words of a query: its parts between spaces, in lower case.
const queryWords = (query) => query.toLowerCase().split(/\s+/).filter(Boolean);

// strongPath reports whether path holds each word of query as a substring, without regard to case. An empty query
// gives false.
export function strongPath(query, path) {
  const words = queryWords(query);
  const p = path.toLowerCase();
  return words.length > 0 && words.every((w) => p.includes(w));
}

// finderRows returns the rows of the box of Cmd+K, each { kind, path, folder, positions, text }, at most limit of
// them. paths are the paths of /-/api/paths, hits are the hits of /-/api/search, and near is the path of the open
// page. The rows come in three groups. First come the paths that strongPath accepts, by the score of fuzzyScore, a
// path with no score last, and then by the ties of fuzzyRank. Then come the hits, in their order. Last come the
// matches of fuzzyRank. A path that an earlier row holds gives no second row. The kind of a row is name for a path
// and text for a hit, and only a hit has a text.
export function finderRows(query, paths, hits, limit, near = "") {
  if (query.replace(/\s+/g, "") === "") return [];
  const strong = [];
  for (const item of paths) {
    const it = itemOf(item);
    if (!strongPath(query, it.path)) continue;
    const m = fuzzyScore(query, it.path);
    strong.push({ ...it, score: m ? m.score : -Infinity, positions: m ? m.positions : wordPositions(query, it.path) });
  }
  strong.sort((a, b) => (b.score === a.score ? 0 : b.score - a.score) || tieOrder(a, b, near));
  const rows = [];
  const seen = new Set();
  const add = (row) => {
    if (seen.has(row.path)) return;
    seen.add(row.path);
    rows.push(row);
  };
  for (const m of strong) add({ kind: "name", path: m.path, folder: m.folder, positions: m.positions, text: "" });
  for (const h of hits) add({ kind: "text", path: h.path, folder: false, positions: [], text: h.text || "" });
  for (const m of fuzzyRank(query, paths, Infinity, near)) add({ kind: "name", path: m.path, folder: m.folder, positions: m.positions, text: "" });
  return rows.slice(0, limit);
}

// wordPositions returns the index in path of each letter of the first place of each word of query, sorted and each
// once, without regard to case.
function wordPositions(query, path) {
  const p = path.toLowerCase();
  const at = new Set();
  for (const w of queryWords(query)) {
    const i = p.indexOf(w);
    for (let j = 0; j < w.length && i >= 0; j++) at.add(i + j);
  }
  return [...at].sort((a, b) => a - b);
}

// acceptLine returns the command that accepts the versions, for the person to copy to a terminal.
export const acceptLine = (versions) => ["memcore accept", ...versions].join(" ");

// headingSlugs returns a slug for each heading text, in order, each different from the others. A slug keeps the
// letters and decimal digits of the text in lower case, its spaces as -, and its - and _. An empty slug is section.
// A slug that came before gets the first free suffix -1, -2 and so on. Each base remembers its next suffix, so many
// equal headings take linear time.
export function headingSlugs(texts) {
  const taken = new Set();
  const next = new Map();
  return texts.map((text) => {
    const base = text.toLowerCase().replace(/[^\p{L}\p{Nd} _-]/gu, "").replace(/ /g, "-") || "section";
    let n = next.get(base) || 0;
    let slug = n ? `${base}-${n}` : base;
    while (taken.has(slug)) slug = `${base}-${++n}`;
    next.set(base, n + 1);
    taken.add(slug);
    return slug;
  });
}

// fragmentTarget returns the fragment of hash with no #, decoded once. An empty fragment, or one with a broken
// escape, gives "".
export function fragmentTarget(hash) {
  const raw = hash.replace(/^#/, "");
  try {
    return decodeURIComponent(raw);
  } catch (e) {
    return "";
  }
}
