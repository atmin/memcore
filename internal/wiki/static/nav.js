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
