"use strict";

// The page of the wiki. It reads the path of its own address, asks the server for the content of that path, and
// renders it. A document is Markdown: marked renders it, the renderer escapes raw HTML, and DOMPurify cleans the
// result. The Content Security Policy of the server stops any script that passes the cleaning.
(function () {
  const main = document.getElementById("main");

  // el builds an element with attributes and children. A string child is text, never HTML.
  function el(tag, attrs, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) e.setAttribute(k, v);
    for (const k of kids.flat()) if (k !== null && k !== undefined) e.append(k);
    return e;
  }

  const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);

  // pathOf returns the path of the store in an address of the wiki: no leading or trailing slash, "" for the root.
  function pathOf(pathname) {
    let p = pathname;
    try {
      p = decodeURIComponent(p);
    } catch (e) {
      // a broken escape stays as it is
    }
    return p.replace(/^\/+/, "").replace(/\/+$/, "");
  }

  // hrefOf returns the HTTP address of a path of the store.
  const hrefOf = (p) => "/" + p.split("/").map(encodeURIComponent).join("/");

  // schemeOf returns the address of the scheme memcore of a path of the store.
  const schemeOf = (p) => "memcore:///" + p.split("/").map(encodeURIComponent).join("/");

  // httpHref returns the HTTP address of a link of the scheme memcore, or null for every other link. The empty host
  // names a document, and the host app names memcore itself, under the reserved prefix /-/.
  function httpHref(href) {
    const m = /^memcore:\/\/([^/?#]*)(\/[^?#]*)?/i.exec(href);
    if (!m) return null;
    const host = m[1].toLowerCase();
    const rest = (m[2] || "/").replace(/^\/+/, "");
    if (host === "") return "/" + rest;
    if (host === "app") return rest ? "/-/" + rest : "/";
    return null;
  }

  marked.use({
    gfm: true,
    renderer: {
      html(token) {
        return esc(token.text);
      },
    },
  });

  const PURIFY = {
    FORBID_TAGS: ["style", "form", "input", "button", "textarea", "select", "iframe", "object", "embed"],
    FORBID_ATTR: ["style", "class", "id"],
    // The default rule of DOMPurify, with the scheme memcore, which fixLinks then writes as an HTTP link.
    ALLOWED_URI_REGEXP: /^(?:(?:https?|mailto|tel|memcore):|[^a-z]|[a-z+.\-]+(?:[^a-z+.\-:]|$))/i,
  };

  // splitFrontmatter returns the lines of the frontmatter, and the body after it.
  function splitFrontmatter(text) {
    const m = /^---\r?\n([\s\S]*?)\r?\n---\r?\n?/.exec(text);
    if (!m) return { front: null, body: text };
    return { front: m[1], body: text.slice(m[0].length) };
  }

  // frontmatterTable shows each top-level key of the frontmatter, with the text of its value.
  function frontmatterTable(front) {
    const rows = [];
    for (const line of front.split(/\r?\n/)) {
      const m = /^([A-Za-z0-9_-]+):\s?(.*)$/.exec(line);
      if (m) rows.push([m[1], m[2]]);
      else if (rows.length) rows[rows.length - 1][1] += " " + line.trim();
    }
    return el("table", { class: "frontmatter" }, rows.map(([k, v]) => el("tr", {}, el("th", {}, k), el("td", {}, v.replace(/^"(.*)"$/, "$1")))));
  }

  // fixLinks writes each link of the scheme as an HTTP link, so a click stays in the tab, and drops each image of
  // another origin.
  function fixLinks(root) {
    for (const a of root.querySelectorAll("a[href]")) {
      const mapped = httpHref(a.getAttribute("href"));
      if (mapped !== null) a.setAttribute("href", mapped);
      let url;
      try {
        url = new URL(a.getAttribute("href"), location.href);
      } catch (e) {
        continue;
      }
      if (url.origin !== location.origin) a.setAttribute("rel", "noopener noreferrer");
    }
    for (const img of root.querySelectorAll("img")) {
      let same = false;
      try {
        same = new URL(img.getAttribute("src") || "", location.href).origin === location.origin;
      } catch (e) {
        same = false;
      }
      if (!same) img.replaceWith(document.createTextNode(`[image: ${img.getAttribute("alt") || ""}]`));
    }
  }

  // renderDocument renders the Markdown of a document: its frontmatter as a table, and its body as clean HTML.
  function renderDocument(text) {
    const box = el("article", { class: "doc" });
    const { front, body } = splitFrontmatter(text);
    if (front !== null) box.append(frontmatterTable(front));
    // The content of a template is inert, so no image loads before fixLinks drops it.
    const parsed = document.createElement("template");
    parsed.innerHTML = DOMPurify.sanitize(marked.parse(body), PURIFY);
    fixLinks(parsed.content);
    box.append(el("div", {}, parsed.content));
    return box;
  }

  const headings = {
    levels: "Levels",
    topics: "Topic folders",
    memories: "Memories",
    plans: "Plans",
    notes: "Notes",
    skills: "Skills",
    scripts: "Scripts",
    conventions: "Conventions",
    glossary: "Glossary",
  };

  // renderFolder renders the lines of a folder, grouped by their kind in the order of the server.
  function renderFolder(page) {
    const box = el("section", {});
    box.append(el("h1", {}, page.title || page.path || "~"));
    if (!(page.lines || []).length) {
      // Only the root of an empty store, and a level with only a helper, list nothing.
      box.append(page.path
        ? el("p", { class: "muted" }, "Folder is empty")
        : el("p", { class: "muted" }, "The store holds no document. ", el("code", {}, "memcore import <dir>"),
            " reads a tree of Markdown files into it, with MEMCORE_STORE=sqlite."));
      return box;
    }
    let list = null;
    let kind = null;
    for (const line of page.lines || []) {
      if (line.kind !== kind) {
        kind = line.kind;
        box.append(el("h2", {}, headings[kind] || kind));
        list = el("ul", { class: "lines" });
        box.append(list);
      }
      list.append(el("li", {}, el("a", { href: hrefOf(line.path) }, line.name), line.text ? " " + line.text : ""));
    }
    return box;
  }

  // crumbs shows the path as links to each folder above it.
  function crumbs(p) {
    const nav = document.getElementById("crumbs");
    nav.replaceChildren(el("a", { href: "/" }, "~"));
    const parts = p ? p.split("/") : [];
    parts.forEach((part, i) => {
      nav.append(" / ", el("a", { href: hrefOf(parts.slice(0, i + 1).join("/")) }, part));
    });
  }

  // schemeLink shows the address of the scheme memcore of the page, to drag to the bookmarks or to copy.
  function schemeLink(href) {
    const a = document.getElementById("scheme");
    a.setAttribute("href", href);
    a.textContent = href;
  }

  // stayInTab opens the HTTP address of the link of the scheme on a plain click, in the same tab. The system would
  // give the address of the scheme to memcore.app, which opens a new tab. The href keeps the scheme, so a drag or a
  // copy still gives it, and a click with a modifier key still goes to the system.
  function stayInTab(e) {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const to = httpHref(e.currentTarget.getAttribute("href"));
    if (to === null) return;
    e.preventDefault();
    location.assign(to);
  }

  function fail(text) {
    main.replaceChildren(el("p", { class: "muted" }, text));
  }

  async function showPath(p) {
    crumbs(p);
    schemeLink(schemeOf(p));
    document.title = p ? p + " - memcore" : "memcore";
    let resp;
    try {
      resp = await fetch("/-/api/page?path=" + encodeURIComponent(p));
    } catch (e) {
      fail("The wiki does not answer: memcore ui starts it.");
      return;
    }
    if (resp.status === 404) {
      fail(`No document and no folder at ${p}.`);
      return;
    }
    if (!resp.ok) {
      fail(`The wiki failed: ${await resp.text()}`);
      return;
    }
    const page = await resp.json();
    main.replaceChildren(page.kind === "folder" ? renderFolder(page) : renderDocument(page.text || ""));
  }

  // pages are the pages of memcore itself, under the reserved prefix: memcore://app/<name>.
  const pages = {};

  // pages.search searches the documents for the words of q in the address. Enter changes the address, so the back
  // button and a bookmark keep each search. The page has no form, because the policy allows no form action.
  pages.search = async function () {
    document.title = "Search - memcore";
    const q = new URLSearchParams(location.search).get("q") || "";
    const input = el("input", { type: "search", placeholder: 'Words that a document holds, or "a phrase"', "aria-label": "Search the documents", autofocus: "" });
    input.value = q;
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") location.assign("/-/search?q=" + encodeURIComponent(input.value));
    });
    const results = el("div", {});
    main.replaceChildren(el("h1", {}, "Search"), input, results);
    input.focus();
    schemeLink("memcore://app/search");
    if (!q.trim()) return;
    let resp;
    try {
      resp = await fetch("/-/api/search?q=" + encodeURIComponent(q));
    } catch (e) {
      results.replaceChildren(el("p", { class: "muted" }, "The wiki does not answer: memcore ui starts it."));
      return;
    }
    if (!resp.ok) {
      results.replaceChildren(el("p", { class: "muted" }, `The search failed: ${await resp.text()}`));
      return;
    }
    const { hits } = await resp.json();
    if (hits.length === 0) {
      results.replaceChildren(el("p", { class: "muted" }, "No results"));
      return;
    }
    results.replaceChildren(
      el("p", { class: "muted" }, hits.length === 1 ? "1 document" : `${hits.length} documents`),
      el("ul", { class: "hits" }, hits.map((h) => el("li", {}, el("a", { class: "mono", href: hrefOf(h.path) }, h.path), el("div", { class: "muted" }, h.text))))
    );
  };

  document.addEventListener("DOMContentLoaded", () => {
    document.getElementById("scheme").addEventListener("click", stayInTab);
    const p = pathOf(location.pathname);
    if (p === "-" || p.startsWith("-/")) {
      const name = p.slice(2);
      crumbs("");
      schemeLink("memcore://app/" + name);
      if (pages[name]) pages[name]();
      else fail(`No page at memcore://app/${name}.`);
      return;
    }
    showPath(p);
  });
})();
