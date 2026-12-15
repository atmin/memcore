// The page of the wiki. It reads the path of its own address, asks the server for the content of that path, and
// renders it. A document whose path ends in .md is Markdown: marked renders it, the renderer escapes raw HTML, and
// DOMPurify cleans the result. Any other document, such as a script, shows as plain text. The Content Security
// Policy of the server stops any script that passes the cleaning. The page is a module script: it runs after the
// vendored scripts with defer, and nav.js holds its pure functions.
import { pathOf, hrefOf, schemeOf, rawOf, httpHref, schemeHref, headingSlugs, fragmentTarget, isMarkdown, viewOf, visibleRows, treeKey, reselect, finderRows, acceptLine } from "./nav.js";
import { bandPath, renderDiff, splitDestination, splitLayout, splitOffsets, splitSelection } from "./diff.js";
import { languageOf, fenceLanguage, highlightLines, renderLines, renderFence, MAX_LINES, fits } from "./tokens.js";
import { historyOf, historyRoute, historyLookup, historyPathResult } from "./history.js";
import { mountHistory, readHistory } from "./history-view.js";

export const SPLIT_MIN_WIDTH = 720;
const SVG_NS = "http://www.w3.org/2000/svg";

export function viewFor({ fits, width, choice = "split" }) {
  return fits && width >= SPLIT_MIN_WIDTH && choice === "split" ? "split" : "unified";
}

function hasModifiers(e) {
  return e.ctrlKey || e.metaKey || e.altKey || e.shiftKey;
}

function hasSelection(selection) {
  return selection && !selection.isCollapsed;
}

export function keyStep(e, selection) {
  if (e.target !== e.currentTarget || e.defaultPrevented || e.isComposing || hasModifiers(e) || hasSelection(selection)) return 0;
  if (e.key === "ArrowDown") return 1;
  if (e.key === "ArrowUp") return -1;
  return 0;
}

export function nextBlock(count, current, step) {
  if (!count) return -1;
  if (current === -1) return step > 0 ? 0 : count - 1;
  return Math.max(0, Math.min(count - 1, current + step));
}

export function shouldFocus(e, selection) {
  if (e.button !== 0 || e.defaultPrevented || hasModifiers(e) || hasSelection(selection)) return false;
  return !e.target.closest?.("a, button, input, select, textarea, [contenteditable], [tabindex]:not(.cmp-focus)");
}

function measureAt(rows, offset) {
  const measured = new Map();
  return (index) => {
    const row = rows[index];
    if (!row) return null;
    if (!measured.has(index)) {
      const { top, bottom } = row.getBoundingClientRect();
      measured.set(index, { top: top - offset, bottom: bottom - offset });
    }
    return measured.get(index);
  };
}

// mountSplit draws both columns in the existing scroll container and keeps the active block local.
function mountSplit(content, { element, blocks }) {
  element.classList.add("cmp-focus");
  element.setAttribute("tabindex", "0");
  element.setAttribute("role", "group");
  element.setAttribute("aria-label", "Side-by-side comparison");
  const columns = [...element.querySelectorAll(".cmp-side")];
  const sides = columns.map((col) => [...col.querySelectorAll(".cmp-line"), col.querySelector(".cmp-end")]);
  const changedRows = new Map();
  for (const row of sides.flat()) {
    const id = row.getAttribute("data-block");
    if (id === null) continue;
    const block = Number(id);
    if (!changedRows.has(block)) changedRows.set(block, []);
    changedRows.get(block).push(row);
  }
  const body = element.querySelector(".cmp-body");
  const gap = element.querySelector(".cmp-gap");
  const svg = document.createElementNS(SVG_NS, "svg");
  svg.setAttribute("class", "cmp-bands");
  svg.setAttribute("aria-hidden", "true");
  gap.append(svg);
  content.replaceChildren(element);

  const detail = element.closest(".history-detail");
  const panel = detail && getComputedStyle(detail).overflowY === "auto" ? detail : null;
  const bar = document.querySelector(".bar");
  const paths = new Map();
  let layout;
  let width;
  let aligned = false;
  let shifts = [0, 0];
  let active = -1;
  let disposed = false;
  let dirty = false;
  let frame;
  let pointer = null;
  let pointerRange;
  let selection;

  function viewport() {
    const first = Math.max(0, bar?.getBoundingClientRect().bottom ?? 0);
    if (!panel) return [first, window.innerHeight];
    const top = panel.getBoundingClientRect().top + panel.clientTop;
    return [Math.max(first, top), Math.min(window.innerHeight, top + panel.clientHeight)];
  }

  function measure(visible) {
    const box = svg.getBoundingClientRect();
    const rects = columns.map((col) => col.getBoundingClientRect());
    if (!(box.width > 0) || !(box.height > 0)) {
      layout = undefined;
      aligned = false;
      paths.clear();
      svg.removeAttribute("viewBox");
      svg.replaceChildren();
      return;
    }
    const heights = rects.map((rect) => rect.height);
    width = box.width;
    layout = splitLayout(blocks, sides.map((rows, side) => measureAt(rows, rects[side].top)), heights);
    aligned = visible > 0 && Math.max(...heights) > visible;
    const height = aligned ? layout.height : (body.style.height ? Math.max(...heights) : box.height);
    body.style.height = aligned ? `${height}px` : "";
    svg.setAttribute("viewBox", `0 0 ${width} ${height}`);
    const next = [];
    layout.blocks.forEach(({ kind }, block) => {
      let path = paths.get(block);
      if (!path) {
        path = document.createElementNS(SVG_NS, "path");
        path.setAttribute("class", `cmp-band cmp-band-${kind}`);
        path.setAttribute("data-block", String(block));
        path.classList.toggle("cmp-active", active === block);
      }
      next.push([block, path]);
    });
    paths.clear();
    for (const [block, path] of next) paths.set(block, path);
    svg.replaceChildren(...paths.values());
  }

  function paint() {
    frame = undefined;
    if (disposed) return;
    const [first, last] = viewport();
    const changed = dirty;
    dirty = false;
    if (changed) measure(panel?.clientHeight ?? last - first);
    if (!layout) return;
    let offsets = [0, 0];
    if (aligned) {
      let { top } = body.getBoundingClientRect();
      const found = selection;
      selection = undefined;
      if (found) top = revealSelection(found, top, first, last);
      const start = Math.min(layout.height, Math.max(0, first - top));
      const end = Math.max(start, Math.min(layout.height, last - top));
      if (!changed && start === end) return;
      offsets = splitOffsets(layout, start, end);
    }
    if (!changed && offsets.every((offset, side) => offset === shifts[side])) return;
    shifts = offsets;
    for (const [side, column] of columns.entries()) {
      column.style.transform = shifts[side] ? `translateY(${shifts[side]}px)` : "";
    }
    for (const [block, path] of paths) path.setAttribute("d", bandPath(layout.blocks[block], width, shifts));
  }

  function schedule() {
    if (!disposed && frame === undefined) frame = requestAnimationFrame(paint);
  }

  function remeasure() {
    dirty = true;
    schedule();
  }

  function scroll() {
    if (aligned) schedule();
  }

  function selectedRange() {
    const current = document.getSelection();
    return current?.rangeCount && !current.isCollapsed ? current.getRangeAt(0) : null;
  }

  function selectionChanged() {
    const range = selectedRange();
    selection = undefined;
    if (!aligned || !range || pointer !== null || range === pointerRange) return;
    const column = range.startContainer.parentElement?.closest(".cmp-side");
    const side = columns.indexOf(column);
    if (side < 0 || !column.contains(range.endContainer)) return;
    selection = { range, side };
    schedule();
  }

  // The browser can find text at its current position before the columns catch up to the native scroll.
  // Reveal that match once in shared coordinates, then leave subsequent scrolling alone.
  function revealSelection({ range, side }, top, first, last) {
    if (range !== selectedRange() || last <= first) return top;
    const { top: from, bottom: to } = range.getBoundingClientRect();
    const center = (from + to) / 2 - shifts[side];
    const start = Math.min(layout.height, Math.max(0, first - top));
    const end = Math.max(start, Math.min(layout.height, last - top));
    const shifted = center + splitOffsets(layout, start, end)[side];
    if (shifted >= first && shifted < last) return top;
    const destination = splitSelection(layout, side, center - top, last - first);
    if (destination === null) return top;
    (panel || window).scrollBy(0, top + destination - first);
    return body.getBoundingClientRect().top;
  }

  function pointerDown(e) {
    if (e.isPrimary && e.button === 0) pointer = e.pointerId;
  }

  function pointerEnd(e) {
    if (pointer !== e.pointerId) return;
    pointer = null;
    pointerRange = selectedRange();
  }

  function markBlock(block, selected) {
    for (const row of changedRows.get(block) || []) row.classList.toggle("cmp-active", selected);
    paths.get(block)?.classList.toggle("cmp-active", selected);
  }

  function keydown(e) {
    const step = keyStep(e, document.getSelection());
    if (!step || !changedRows.size) return;
    e.preventDefault();
    markBlock(active, false);
    active = nextBlock(changedRows.size, active, step);
    markBlock(active, true);
    const [first, last] = viewport();
    const destination = aligned ? splitDestination(layout, active, last - first) : null;
    if (destination === null) changedRows.get(active)[0].scrollIntoView({ block: "nearest", inline: "nearest" });
    else (panel || window).scrollBy(0, body.getBoundingClientRect().top + destination - first);
  }

  function click(e) {
    if (shouldFocus(e, document.getSelection())) element.focus({ preventScroll: true });
  }

  const geometry = new ResizeObserver(remeasure);
  for (const column of columns) geometry.observe(column);
  geometry.observe(gap);
  const fonts = document.fonts;
  fonts?.addEventListener("loadingdone", remeasure);
  panel?.addEventListener("scroll", scroll, { passive: true });
  window.addEventListener("scroll", scroll, { passive: true });
  window.addEventListener("resize", remeasure);
  window.addEventListener("pointerup", pointerEnd);
  window.addEventListener("pointercancel", pointerEnd);
  document.addEventListener("selectionchange", selectionChanged);
  element.addEventListener("pointerdown", pointerDown);
  element.addEventListener("keydown", keydown);
  element.addEventListener("click", click);
  remeasure();

  return () => {
    disposed = true;
    if (frame !== undefined) cancelAnimationFrame(frame);
    geometry.disconnect();
    fonts?.removeEventListener("loadingdone", remeasure);
    panel?.removeEventListener("scroll", scroll);
    window.removeEventListener("scroll", scroll);
    window.removeEventListener("resize", remeasure);
    window.removeEventListener("pointerup", pointerEnd);
    window.removeEventListener("pointercancel", pointerEnd);
    document.removeEventListener("selectionchange", selectionChanged);
    element.removeEventListener("pointerdown", pointerDown);
    element.removeEventListener("keydown", keydown);
    element.removeEventListener("click", click);
  };
}

export function comparison(el, oldName, newName, oldText, newText) {
  const bothFit = [oldText, newText].every((text) => {
    const { linesFit, bytesFit } = fits(text);
    return linesFit && bytesFit;
  });
  const side = el("button", { type: "button", "aria-pressed": "false", disabled: "" }, "Side by side");
  const unified = el("button", { type: "button", "aria-pressed": "true" }, "Unified");
  const controls = el("div", { class: "docbar cmp-controls" }, side, unified);
  const content = el("div");
  const element = el("div", { class: "cmp-comparison" }, controls, content);
  const state = { fits: bothFit, width: 0, choice: "split" };
  let view;
  let disposeSplit;
  let disposed = false;

  function update() {
    const next = viewFor(state);
    side.disabled = !state.fits || !(state.width >= SPLIT_MIN_WIDTH);
    if (next === view) return;
    disposeSplit?.();
    disposeSplit = undefined;
    view = next;
    side.setAttribute("aria-pressed", String(view === "split"));
    unified.setAttribute("aria-pressed", String(view === "unified"));
    if (view === "split") {
      disposeSplit = mountSplit(content, renderDiff(el, oldName, newName, oldText, newText, "split"));
    } else {
      content.replaceChildren(renderDiff(el, oldName, newName, oldText, newText));
    }
  }

  function chooseSplit() {
    if (side.disabled) return;
    state.choice = "split";
    update();
  }

  function chooseUnified() {
    state.choice = "unified";
    update();
  }

  side.addEventListener("click", chooseSplit);
  unified.addEventListener("click", chooseUnified);
  let widthObserver;
  if (state.fits && typeof ResizeObserver !== "undefined") {
    widthObserver = new ResizeObserver(([entry]) => {
      if (disposed) return;
      state.width = entry.contentRect.width;
      update();
    });
    // The controls span the comparison. A change of view leaves their size alone.
    widthObserver.observe(controls);
  } else {
    update();
  }

  function dispose() {
    if (disposed) return;
    disposed = true;
    widthObserver?.disconnect();
    disposeSplit?.();
    side.removeEventListener("click", chooseSplit);
    unified.removeEventListener("click", chooseUnified);
  }

  return { element, dispose };
}

export function appendReviewChange(item, el, w) {
  for (const note of w.notes) item.append(el("p", { class: "muted" }, note));
  if (w.diff) item.append(comparison(el, w.old_name, w.new_name, w.old, w.new).element);
}

(function () {
  if (typeof document === "undefined") return;
  const main = document.getElementById("memcore.main");

  // el builds an element with attributes and children. A string child is text, never HTML.
  function el(tag, attrs, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) e.setAttribute(k, v);
    for (const k of kids.flat()) if (k !== null && k !== undefined) e.append(k);
    return e;
  }

  const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);

  marked.use({
    gfm: true,
    renderer: {
      html(token) {
        return esc(token.text);
      },
      // A fence keeps its language in data-lang, since the cleaning removes the class of marked. Its text stays
      // whole, each line feed included, and is escaped once: marked marks a text that it escaped already.
      code(token) {
        return `<pre><code data-lang="${esc(fenceLanguage(token.lang))}">${token.escaped ? token.text : esc(token.text)}</code></pre>\n`;
      },
    },
  });

  const PURIFY = {
    FORBID_TAGS: ["style", "form", "input", "button", "textarea", "select", "iframe", "object", "embed"],
    FORBID_ATTR: ["style", "class", "id"],
    // The default rule of DOMPurify, with the scheme memcore.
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

  // fixLinks writes each link to a page of the wiki as a link of the scheme, so a copy or a bookmark of it names no
  // port, and drops each image of another origin. follow opens a link of the scheme over HTTP.
  function fixLinks(root) {
    for (const a of root.querySelectorAll("a[href]")) {
      if (httpHref(a.getAttribute("href")) !== null) continue;
      const canonical = schemeHref(a.getAttribute("href"), location.href);
      if (canonical !== null) {
        a.setAttribute("href", canonical);
        continue;
      }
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
    const article = el("div", {}, parsed.content);
    highlightCode(article);
    anchorHeadings(article);
    box.append(article);
    return box;
  }

  // anchorHeadings gives each heading of root the id user-content-<slug>, and an empty link to #<slug>. Each id of
  // the page itself starts with memcore., and the dot keeps it apart from every slug, so the browser finds no
  // element of the page for the fragment of a heading.
  function anchorHeadings(root) {
    const heads = [...root.querySelectorAll("h1, h2, h3, h4, h5, h6")];
    const slugs = headingSlugs(heads.map((h) => h.textContent));
    heads.forEach((h, i) => {
      h.setAttribute("id", "user-content-" + slugs[i]);
      h.append(el("a", { class: "anchor", href: "#" + slugs[i], "aria-label": "Link to this heading" }));
    });
  }

  // selectedLine is the line that reveal marked last, or null.
  let selectedLine = null;

  // reveal scrolls to the target of the fragment of the address: the heading user-content-<fragment> of the
  // document, or else the line <fragment> of the source, which it marks. It looks each up by id, never by a selector,
  // and takes only a heading or a line of main, so a fragment never reaches the header.
  function reveal() {
    if (selectedLine) selectedLine.classList.remove("selected");
    selectedLine = null;
    const target = fragmentTarget(location.hash);
    if (!target) return;
    const heading = document.getElementById("user-content-" + target);
    if (heading && main.contains(heading) && /^H[1-6]$/.test(heading.tagName)) {
      heading.scrollIntoView();
      return;
    }
    const line = document.getElementById(target);
    if (line && main.contains(line) && line.classList.contains("line")) {
      line.classList.add("selected");
      selectedLine = line;
      line.scrollIntoView();
    }
  }

  // sameFragment takes a plain click on a link to this path and query whose fragment equals the current one. The
  // browser fires no hashchange then, so the page reveals the target itself. Every other click goes to the browser.
  function sameFragment(e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = e.target instanceof Element ? e.target.closest("a[href]") : null;
    if (!a) return;
    const href = a.getAttribute("href");
    let url;
    try {
      url = new URL(httpHref(href) ?? href, location.href);
    } catch (err) {
      return;
    }
    if (url.origin !== location.origin || url.pathname !== location.pathname || url.search !== location.search) return;
    if (!url.hash || url.hash !== location.hash) return;
    e.preventDefault();
    reveal();
  }

  // highlightCode colours the code of each fence in root, after the cleaning and fixLinks. The fences of one article
  // share MAX_LINES line spans, so a fence past them stays one text node. Each run enters the page as text. Each
  // fence gets a button that copies its whole code.
  function highlightCode(root) {
    let remaining = MAX_LINES;
    for (const code of root.querySelectorAll("pre > code")) {
      const text = code.textContent;
      const { nodes, used } = renderFence(el, text, code.getAttribute("data-lang") || "", globalThis.Prism, remaining);
      remaining -= used;
      code.replaceChildren(...nodes);
      code.parentElement.append(copyButton(text, "The copy failed: select the code, and copy it with the keys."));
    }
  }

  // copyButton returns a button Copy, which copies the whole text, and shows Copied for 1500 ms. On a failure, it
  // keeps its label, and its title is failure, which says what to select. A fence and the bar of a document use it.
  function copyButton(text, failure) {
    const b = el("button", { type: "button", class: "copy" }, "Copy");
    let timer = 0;
    b.addEventListener("click", async () => {
      clearTimeout(timer);
      b.textContent = "Copy";
      try {
        await navigator.clipboard.writeText(text);
      } catch (e) {
        b.setAttribute("title", failure);
        return;
      }
      b.removeAttribute("title");
      b.textContent = "Copied";
      timer = setTimeout(() => {
        b.textContent = "Copy";
      }, 1500);
    });
    return b;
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
            " reads a tree of Markdown files into it."));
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
      list.append(el("li", {}, el("a", { href: schemeOf(line.path) }, line.name), line.text ? " " + line.text : ""));
    }
    return box;
  }

  // loadPage asks for the content at p. The response includes its HTTP status and the page or a message.
  async function loadPage(p) {
    let resp;
    try {
      resp = await fetch("/-/api/page?path=" + encodeURIComponent(p));
    } catch (e) {
      return { error: "The wiki does not answer: memcore ui starts it." };
    }
    if (resp.status === 404) return { status: 404, error: `No document and no folder at ${p}.` };
    if (!resp.ok) return { status: resp.status, error: `The wiki failed: ${await resp.text()}` };
    return { status: resp.status, page: await resp.json() };
  }

  // nodesOf returns the nodes of a tree for the lines of a folder.
  const nodesOf = (lines) => (lines || []).map((l) => ({ path: l.path, name: l.name, folder: !!l.folder }));

  // loadChildren loads the lines of the folder of node once. A folder whose page fails gets one row with the cause.
  async function loadChildren(node) {
    if (node.children || node.loading) return;
    node.loading = true;
    const { page, error } = await loadPage(node.path);
    node.loading = false;
    node.children = error ? [{ path: node.path + "/", name: error, error: true }] : nodesOf(page.lines);
  }

  // menu is the open menu of a crumb: { box, anchor }, or null.
  let menu = null;
  let rowIds = 0;

  function closeMenu(focusAnchor) {
    if (!menu) return;
    const { box, anchor } = menu;
    menu = null;
    box.remove();
    anchor.setAttribute("aria-expanded", "false");
    document.removeEventListener("mousedown", outside, true);
    if (focusAnchor) anchor.focus();
  }

  function outside(e) {
    if (menu && !menu.box.contains(e.target) && !menu.anchor.contains(e.target)) closeMenu(false);
  }

  // openMenu opens a tree under the crumb anchor, with the nodes that load gives. A click on the crumb of an open
  // menu closes it.
  async function openMenu(anchor, load) {
    if (menu && menu.anchor === anchor) {
      closeMenu(true);
      return;
    }
    closeMenu(false);
    const box = el("div", { class: "menu", role: "tree", tabindex: "-1", "aria-label": anchor.textContent });
    const r = anchor.getBoundingClientRect();
    box.style.left = Math.max(0, Math.min(r.left, window.innerWidth - 320)) + "px";
    box.style.top = r.bottom + 4 + "px";
    const state = { tree: [], open: new Set(), index: 0, rows: [] };
    menu = { box, anchor };
    anchor.setAttribute("aria-expanded", "true");
    document.body.append(box);
    document.addEventListener("mousedown", outside, true);
    box.append(el("div", { class: "row muted" }, "Loading."));
    box.focus();

    const render = () => {
      const old = state.rows;
      state.rows = visibleRows(state.tree, state.open);
      state.index = reselect(old, state.index, state.rows);
      box.replaceChildren(...state.rows.map((row, i) => rowOf(row, i)));
      const sel = box.children[state.index];
      if (sel) {
        box.setAttribute("aria-activedescendant", sel.id);
        sel.scrollIntoView({ block: "nearest" });
      }
    };
    const toggle = async (node) => {
      if (state.open.has(node.path)) {
        state.open.delete(node.path);
        render();
        return;
      }
      state.open.add(node.path);
      if (!node.children) {
        render();
        await loadChildren(node);
      }
      if (menu && menu.box === box) render();
    };
    const rowOf = (row, i) => {
      const { node, depth } = row;
      const isOpen = node.folder && state.open.has(node.path);
      const attrs = { class: "row", role: "treeitem", id: "memcore.tree-row-" + rowIds++, "aria-level": String(depth + 1), "aria-selected": String(i === state.index) };
      if (node.folder) attrs["aria-expanded"] = String(isOpen);
      if (node.error) attrs.class += " muted";
      const twisty = el("span", { class: isOpen ? "twisty open" : "twisty", "aria-hidden": "true" }, node.folder ? "›" : "");
      if (node.folder) {
        twisty.addEventListener("click", (e) => {
          e.preventDefault();
          state.index = i;
          toggle(node);
        });
      }
      const name = node.error ? el("span", {}, node.name) : el("a", { href: schemeOf(node.path), tabindex: "-1" }, node.name);
      const line = el("div", attrs, twisty, name);
      line.style.paddingLeft = 6 + depth * 16 + "px";
      if (node.folder && isOpen && node.loading) line.append(el("span", { class: "muted" }, " Loading."));
      line.addEventListener("mousedown", () => {
        state.index = i;
        for (const c of box.children) c.setAttribute("aria-selected", String(c === line));
        box.setAttribute("aria-activedescendant", line.id);
      });
      return line;
    };

    box.addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        e.preventDefault();
        closeMenu(true);
        return;
      }
      if (e.key === "Tab") {
        closeMenu(false);
        return;
      }
      const act = treeKey(state.rows, state.index, e.key, state.open);
      if (!act) return;
      e.preventDefault();
      state.index = act.index;
      const node = state.rows[act.index] && state.rows[act.index].node;
      if (act.activate) {
        if (node && !node.error) location.assign(hrefOf(node.path));
        return;
      }
      if (act.open || act.close) toggle(node);
      else render();
    });

    state.tree = await load();
    if (menu && menu.box === box) render();
  }

  // crumbButton returns a crumb that opens a tree of the folder p: its first row opens the page of the folder, and
  // the lines of the folder follow.
  function crumbButton(text, p) {
    const b = el("button", { type: "button", class: "crumb", "aria-haspopup": "tree", "aria-expanded": "false" }, text);
    const load = async () => {
      const self = { path: p, name: p ? p.split("/").pop() + "/" : "~", self: true };
      const { page, error } = await loadPage(p);
      if (error) return [self, { path: p + "/", name: error, error: true }];
      return [self, ...nodesOf(page.lines)];
    };
    b.addEventListener("click", () => openMenu(b, load));
    b.addEventListener("keydown", (e) => {
      if (e.key === "ArrowDown" && !menu) {
        e.preventDefault();
        openMenu(b, load);
      }
    });
    return b;
  }

  // crumbs shows the path as a crumb for each folder above it, and the name of a document as text.
  function crumbs(p, isDocument) {
    closeMenu(false);
    const nav = document.getElementById("memcore.crumbs");
    nav.replaceChildren(crumbButton("~", ""));
    const parts = p ? p.split("/") : [];
    parts.forEach((part, i) => {
      const sub = parts.slice(0, i + 1).join("/");
      nav.append(el("span", { class: "sep" }, "/"), isDocument && i === parts.length - 1 ? el("span", { class: "leaf" }, part) : crumbButton(part, sub));
    });
  }

  // moreCrumb adds a last crumb › to the folder page, when its lines hold a folder. It opens a tree of those
  // folders only.
  function moreCrumb(page) {
    const folders = nodesOf(page.lines).filter((n) => n.folder);
    if (!folders.length) return;
    const b = el("button", { type: "button", class: "crumb more", "aria-haspopup": "tree", "aria-expanded": "false", "aria-label": "Folders below" }, "›");
    b.addEventListener("click", () => openMenu(b, async () => folders));
    document.getElementById("memcore.crumbs").append(b);
  }

  // isMac reports whether the page runs on macOS or iOS, where Cmd+K opens the box. Other systems use Ctrl+K.
  function isMac() {
    const p = (navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || "";
    return /mac|iphone|ipad/i.test(p);
  }

  // finder is the open box of Cmd+K: { back, input, before }, or null.
  let finder = null;

  // closeFinder closes the box, and gives the focus back to the element that had it, unless the focus moved on.
  function closeFinder(focusBefore = true) {
    if (!finder) return;
    const { back, before } = finder;
    finder = null;
    back.remove();
    if (focusBefore && before && before.isConnected) before.focus();
  }

  // marked returns the path as text, with the matched letters in bold.
  function markedPath(path, positions) {
    const out = [];
    const at = new Set(positions);
    let run = "";
    let bold = false;
    for (let i = 0; i <= path.length; i++) {
      const b = at.has(i);
      if (i === path.length || b !== bold) {
        if (run) out.push(bold ? el("b", {}, run) : run);
        run = "";
        bold = b;
      }
      if (i < path.length) run += path[i];
    }
    return out;
  }

  // openFinder opens the box that finds a document or a folder by the words or the letters of its path, or a
  // document by the words of its text. It asks for the paths once for each opening, and shows the rows of the names
  // at each key. 150 ms after the last key, it asks for the documents whose text matches, and shows the best 20 rows
  // of finderRows.
  async function openFinder() {
    if (finder) {
      finder.input.select();
      return;
    }
    closeMenu(false);
    const input = el("input", { type: "text", class: "finder-input", placeholder: "Go to a document or a folder", "aria-label": "Go to a document or a folder", autocomplete: "off", spellcheck: "false", role: "combobox", "aria-expanded": "true", "aria-controls": "memcore.finder-list", "aria-autocomplete": "list" });
    const list = el("ul", { id: "memcore.finder-list", class: "finder-list", role: "listbox", "aria-label": "Paths" });
    const note = el("p", { class: "finder-note muted" });
    const box = el("div", { class: "finder", role: "dialog", "aria-modal": "true", "aria-label": "Go to" }, input, note, list);
    const back = el("div", { class: "finder-back" }, box);
    finder = { back, input, before: document.activeElement };
    document.body.append(back);
    input.focus();

    let paths = null;
    let failure = "";
    let matches = [];
    let index = 0;
    // hits are the hits of the search of the text, for the query asked; asked counts the keys, so an older answer
    // drops.
    let hits = [];
    let hitsFor = null;
    let asked = 0;
    let timer = 0;
    const open = pathOf(location.pathname);
    const near = open === "-" || open.startsWith("-/") ? "" : open;
    const show = () => {
      // The selected row keeps its path when the rows change, such as when the hits of the text arrive.
      const kept = matches[index] && matches[index].path;
      list.replaceChildren();
      matches = [];
      input.removeAttribute("aria-activedescendant");
      const q = input.value;
      if (failure) {
        note.textContent = failure;
        return;
      }
      if (!q.trim()) {
        note.textContent = "Type words of a document, or letters of a path in order, such as wux for notes/ideas/wiki-ux.md.";
        return;
      }
      if (paths === null) {
        note.textContent = "Loading.";
        return;
      }
      matches = finderRows(q, paths, hitsFor === q ? hits : [], 20, near);
      const at = kept ? matches.findIndex((m) => m.path === kept) : -1;
      index = at >= 0 ? at : Math.min(index, Math.max(0, matches.length - 1));
      note.textContent = matches.length ? "" : "No match";
      list.append(...matches.map((m, i) => {
        // A row of text shows the path, and the text of the hit below it.
        const kids = m.kind === "text"
          ? [el("span", { class: "finder-path" }, markedPath(m.path, m.positions)), el("span", { class: "finder-text muted" }, m.text)]
          : [markedPath(m.path, m.positions), m.folder ? "/" : ""];
        const a = el("a", { href: schemeOf(m.path), tabindex: "-1" }, ...kids);
        return el("li", { id: "memcore.finder-row-" + i, role: "option", "aria-selected": String(i === index) }, a);
      }));
      const sel = list.children[index];
      if (sel) {
        input.setAttribute("aria-activedescendant", sel.id);
        sel.scrollIntoView({ block: "nearest" });
      }
    };
    // search asks for the documents whose text matches the query, with the last word as a prefix. It drops an
    // answer when a key came after its question.
    const search = async (q) => {
      const n = asked;
      let found = [];
      try {
        const resp = await fetch("/-/api/search?q=" + encodeURIComponent(q) + "&prefix=1");
        if (resp.ok) found = (await resp.json()).hits;
      } catch (e) {
        // the box keeps the names when the search fails
      }
      if (n !== asked || !finder || finder.back !== back) return;
      hits = found;
      hitsFor = q;
      show();
    };
    input.addEventListener("input", () => {
      // A key starts a new query, so the selection goes back to the first row.
      index = 0;
      matches = [];
      asked++;
      clearTimeout(timer);
      show();
      const q = input.value;
      if (q.trim()) timer = setTimeout(() => search(q), 150);
    });
    input.addEventListener("keydown", (e) => {
      switch (e.key) {
        case "ArrowDown":
          index = Math.min(index + 1, Math.max(0, matches.length - 1));
          break;
        case "ArrowUp":
          index = Math.max(index - 1, 0);
          break;
        case "Enter":
          if (matches[index]) location.assign(hrefOf(matches[index].path));
          break;
        case "Escape":
          closeFinder();
          break;
        case "Tab":
          // The box is modal, and its input holds the focus.
          break;
        default:
          return;
      }
      e.preventDefault();
      if (finder && finder.back === back && e.key !== "Enter") show();
    });
    // The focus never stays behind the box: when it moves to an element outside the box, the box closes. A blur of
    // the window keeps the box.
    input.addEventListener("focusout", (e) => {
      if (finder && finder.back === back && e.relatedTarget && !box.contains(e.relatedTarget)) closeFinder(false);
    });
    back.addEventListener("mousedown", (e) => {
      if (e.target === back) {
        e.preventDefault();
        closeFinder();
      }
    });
    show();

    let resp;
    try {
      resp = await fetch("/-/api/paths");
      if (!resp.ok) failure = `The paths failed: ${await resp.text()}`;
      else paths = (await resp.json()).paths;
    } catch (e) {
      failure = "The wiki does not answer: memcore ui starts it.";
    }
    if (finder && finder.back === back) show();
  }

  // Cmd+K on macOS, and Ctrl+K on other systems, opens the box. The page takes no other key, so Cmd+P still prints.
  document.addEventListener("keydown", (e) => {
    if (e.key.toLowerCase() !== "k" || e.altKey || e.shiftKey) return;
    if (isMac() ? !e.metaKey || e.ctrlKey : !e.ctrlKey || e.metaKey) return;
    e.preventDefault();
    openFinder();
  });

  // permalinkIcon is the icon after the crumbs. It links to the address of the scheme memcore of the page, so a drag
  // of it to the bookmarks gives that address.
  const permalinkIcon = document.getElementById("memcore.permalink");

  // permalink sets the icon after the crumbs to the address href of the page.
  function permalink(href) {
    permalinkIcon.setAttribute("href", href);
    permalinkIcon.setAttribute("title", "Copy " + href);
    permalinkIcon.classList.remove("copied");
  }

  // A plain click on the icon copies the address, and shows the check for 1500 ms. It never reaches follow. Every
  // other click goes to follow, so a click with Cmd or Ctrl opens the page in a new tab.
  let copiedTimer = 0;
  permalinkIcon.addEventListener("click", async (e) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    e.stopPropagation();
    const href = permalinkIcon.getAttribute("href");
    clearTimeout(copiedTimer);
    permalinkIcon.classList.remove("copied");
    try {
      await navigator.clipboard.writeText(href);
    } catch (err) {
      permalinkIcon.setAttribute("title", `The copy failed: Copy Link of the context menu copies ${href}`);
      return;
    }
    permalinkIcon.setAttribute("title", "Copy " + href);
    permalinkIcon.classList.add("copied");
    copiedTimer = setTimeout(() => permalinkIcon.classList.remove("copied"), 1500);
  });

  // follow opens the HTTP address of a link of the scheme memcore in this browser. A plain click opens it in the same
  // tab, and a click with Cmd or Ctrl, or with the middle button, in a new tab. The system would give the address of
  // the scheme to memcore.app, which opens the default browser. The href keeps the scheme, so a drag, a copy or a
  // bookmark of the link gives it. A click with Shift or Alt goes to the browser as it is.
  function follow(e) {
    if (e.defaultPrevented) return;
    const a = e.target instanceof Element ? e.target.closest("a[href]") : null;
    if (!a) return;
    const to = httpHref(a.getAttribute("href"));
    if (to === null || e.shiftKey || e.altKey) return;
    if (e.button === 0 && !e.metaKey && !e.ctrlKey) {
      e.preventDefault();
      location.assign(to);
    } else if (e.button === 1 || (e.button === 0 && (e.metaKey || e.ctrlKey))) {
      e.preventDefault();
      window.open(to, "_blank", "noopener");
    }
  }

  function fail(text) {
    main.replaceChildren(el("p", { class: "muted" }, text));
  }

  function historyCrumb(href) {
    document.getElementById("memcore.crumbs").append(el("a", { class: "history-crumb", href }, "History"));
  }

  function loadPathHistory(p) {
    return readHistory("?path=" + encodeURIComponent(p)).then(historyPathResult);
  }

  async function appendHistoryMatches(loading) {
    const box = el("section", { class: "history-matches", hidden: "" });
    main.append(box);
    const { docs, error } = await loading;
    if (!box.isConnected) return;
    if (error) {
      box.append(el("p", { class: "muted", role: "status" }, error));
      box.hidden = false;
      return;
    }
    if (!docs.length) return;
    box.append(el("h2", {}, "History at this path"), el("ul", { class: "lines" },
      docs.map((id) => el("li", {}, el("a", { href: historyOf("doc", id) }, "doc:" + id)))));
    box.hidden = false;
  }

  async function showPath(p) {
    permalink(schemeOf(p));
    document.title = p ? p + " - memcore" : "memcore";
    const { status, page, error } = await loadPage(p);
    if (error) {
      crumbs(p, false);
      fail(error);
      if (historyLookup(status)) appendHistoryMatches(loadPathHistory(p));
      return;
    }
    if (page.kind === "folder") {
      crumbs(p, false);
      moreCrumb(page);
      historyCrumb(historyOf("scope", page.path));
      main.replaceChildren(renderFolder(page));
      return;
    }
    crumbs(p, true);
    current = { p, page, wrap: false };
    if (page.doc_id) historyCrumb(historyOf("doc", page.doc_id));
    else if (historyLookup(status, page)) current.historyMatches = loadPathHistory(p);
    renderView();
  }

  // current holds the path and the answer of the open document, so a change of view needs no request. It also
  // holds the state of Wrap, so a render of the source keeps it.
  let current = null;

  // renderView shows the open document in the view of the address. A document with no raw text shows its text, as
  // rendered Markdown or as plain text, with no bar. A document with raw text gets a bar above it.
  function renderView() {
    const { p, page } = current;
    const view = viewOf(location.search, isMarkdown(p), typeof page.raw === "string");
    if (view === null) {
      if (isMarkdown(p)) main.replaceChildren(renderDocument(page.text || ""));
      else main.replaceChildren(el("pre", { class: "source" }, page.text || ""));
      if (current.historyMatches) appendHistoryMatches(current.historyMatches);
      reveal();
      return;
    }
    const bar = el("div", { class: "docbar" });
    if (isMarkdown(p)) bar.append(viewButton("Rendered", "rendered", view), viewButton("Source", "source", view));
    const body = view === "source" ? sourceView(p, page.raw) : renderDocument(page.text || "");
    if (view === "source") bar.append(wrapButton(body));
    // Raw and Download read the document at the time of the click. Copy gives the raw text of the kept answer.
    bar.append(
      el("a", { href: rawOf(p) }, "Raw"),
      el("a", { href: httpHref(rawOf(p)), download: p.slice(p.lastIndexOf("/") + 1) }, "Download"),
      copyButton(page.raw, "The copy failed: select the text in Source, and copy it with the keys.")
    );
    main.replaceChildren(bar, body);
    if (current.historyMatches) appendHistoryMatches(current.historyMatches);
    reveal();
  }

  // wrapButton returns the button Wrap, which breaks the long lines of the source box, also inside a long token.
  // It shows the state of Wrap of the open document, and changes it.
  function wrapButton(box) {
    const b = el("button", { type: "button", "aria-pressed": String(current.wrap) }, "Wrap");
    box.classList.toggle("wrap", current.wrap);
    b.addEventListener("click", () => {
      current.wrap = !current.wrap;
      box.classList.toggle("wrap", current.wrap);
      b.setAttribute("aria-pressed", String(current.wrap));
    });
    return b;
  }

  // viewButton returns the button of the view name, pressed when it is the view shown. A click on the view shown
  // does nothing, so it keeps the fragment and the selected line.
  function viewButton(label, name, view) {
    const b = el("button", { type: "button", "aria-pressed": String(name === view), "data-view": name }, label);
    b.addEventListener("click", () => {
      if (name !== view) setView(name);
    });
    return b;
  }

  // setView shows the view name. It keeps the path and the other parameters of the address, drops the fragment, and
  // replaces the current entry of the history, so Back leaves the document.
  function setView(name) {
    const params = new URLSearchParams(location.search);
    if (name === "source") params.set("view", "source");
    else params.delete("view");
    const query = params.toString();
    history.replaceState(history.state, "", location.pathname + (query ? "?" + query : ""));
    renderView();
    // The render replaced the bar, so the focus moves to the button of the new view.
    const b = [...main.querySelectorAll(".docbar button")].find((x) => x.getAttribute("data-view") === name);
    if (b) b.focus();
  }

  // sourceView returns the raw text of the document at p in numbered lines, highlighted as Markdown or by the path
  // and the shebang. A text over the limits shows whole as one text node, with no numbers.
  function sourceView(p, raw) {
    const lines = highlightLines(raw, isMarkdown(p) ? "markdown" : languageOf(p, raw), globalThis.Prism);
    return el("pre", { class: "source" }, el("code", {}, lines === null ? raw : renderLines(el, lines, true)));
  }

  // reviewLoad holds the one fetch of /-/api/review of the page, so the count of the header and the review page show
  // the same answer.
  let reviewLoad = null;

  // loadReview asks the server once for what waits for a review. It returns { review }, or { error } with the cause as
  // the page shows it.
  function loadReview() {
    if (!reviewLoad) {
      reviewLoad = (async () => {
        let resp;
        try {
          resp = await fetch("/-/api/review");
        } catch (e) {
          return { error: "The wiki does not answer: memcore ui starts it." };
        }
        if (!resp.ok) return { error: `The review failed: ${await resp.text()}` };
        return { review: await resp.json() };
      })();
    }
    return reviewLoad;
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
    permalink("memcore://app/search");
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
      el("ul", { class: "hits" }, hits.map((h) => el("li", {}, el("a", { class: "mono", href: schemeOf(h.path) }, h.path), el("div", { class: "muted" }, h.text))))
    );
  };

  // pages.review shows what waits for the accept of the person, as memcore review prints it: each held version with
  // its diff against the accepted version, and the other blocks. It writes nothing: it gives the line of accept to
  // copy to a terminal, where only the person runs it.
  pages.review = async function () {
    document.title = "Review - memcore";
    permalink("memcore://app/review");
    const head = el("h1", {}, "Review");
    main.replaceChildren(head, el("p", { class: "muted" }, "Loading."));
    const { review, error } = await loadReview();
    if (error) {
      main.replaceChildren(head, el("p", { class: "muted" }, error));
      return;
    }
    const { waiting, notices } = review;
    if (!waiting.length && !notices.length) {
      main.replaceChildren(head, el("p", { class: "muted" }, "Nothing waits for a review."));
      return;
    }
    const box = [head];
    if (waiting.length) {
      box.push(el("p", {}, "Only you run accept, at a terminal."));
      if (waiting.length > 1) box.push(el("p", {}, el("code", { class: "accept" }, acceptLine(waiting.map((w) => w.version)))));
    }
    for (const w of waiting) {
      const item = el("section", { class: "held" }, el("h2", { class: "mono" }, w.header));
      if (w.path) item.append(el("p", {}, el("a", { class: "mono", href: schemeOf(w.path) }, w.path)));
      appendReviewChange(item, el, w);
      item.append(el("p", {}, el("code", { class: "accept" }, acceptLine([w.version]))));
      box.push(item);
    }
    for (const n of notices) box.push(el("pre", { class: "source" }, n));
    main.replaceChildren(...box);
  };

  // reviewCount writes the count of held versions into the link of the header: Review (<n>) when one or more are
  // held. A failed fetch leaves Review.
  async function reviewCount() {
    const { review } = await loadReview();
    const n = review ? review.waiting.length : 0;
    if (n > 0) document.getElementById("memcore.review").textContent = `Review (${n})`;
  }

  document.addEventListener("DOMContentLoaded", () => {
    reviewCount();
    document.addEventListener("click", sameFragment);
    document.addEventListener("click", follow);
    document.addEventListener("auxclick", follow);
    window.addEventListener("hashchange", reveal);
    // Back and Forward between two entries of one document, such as a view and a line of it, show the view of the
    // address again, and write nothing to the history.
    window.addEventListener("popstate", () => {
      if (current) renderView();
    });
    if (historyRoute(location.pathname)) {
      mountHistory({ el, main, crumbs, permalink, comparison, reveal });
      return;
    }
    const p = pathOf(location.pathname);
    if (p === "-" || p.startsWith("-/")) {
      const name = p.slice(2);
      crumbs("", false);
      permalink("memcore://app/" + name);
      if (pages[name]) pages[name]();
      else fail(`No page at memcore://app/${name}.`);
      return;
    }
    showPath(p);
  });
})();
