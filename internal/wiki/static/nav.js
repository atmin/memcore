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
