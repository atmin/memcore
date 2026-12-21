import { httpHref } from "./nav.js";
import { historyOf, historyRoute, historyBodyIssue, historySource, latestRequest } from "./history.js";
import { historyModel, selectedPairs } from "./history-model.js";
import { historyReader } from "./history-reader.js";

const api = "/-/api/history";

export async function readHistory(query, signal) {
  try {
    const response = await fetch(api + query, { signal });
    if (!response.ok) return { status: response.status, error: (await response.text()).trim() || "The wiki could not read history." };
    return { data: await response.json() };
  } catch (err) {
    return { error: "The wiki could not read history." };
  }
}

const readVersion = (id, signal) => readHistory("/version?id=" + encodeURIComponent(id), signal);

const single = (id) => ({ first: id, last: id });
const terms = { entry: "version", entries: "versions", item: "document", items: "documents" };

function compatible(saved, model) {
  return saved.key === model.key && saved.range?.first === model.range?.first &&
    saved.range?.last === model.range?.last && saved.focus === model.focus;
}

function initialState(route, path, entry, saved) {
  const scope = route.kind === "scope" ? route.value : null;
  const doc = route.kind === "doc" ? route.value : null;
  if (saved?.path === path && saved.format === 2 && scope === saved.scope &&
      (route.kind === "version" ? /^[0-9a-f]{32}$/.test(saved.doc) : doc === saved.doc)) return saved;
  return { format: 2, path, entry, scope, doc, recursive: false };
}

// popstate already belongs to the destination. Cache the outgoing position under its own entry.
export function mountHistory(view) {
  const cached = new Map();
  let page, entryNumber = 0;
  history.scrollRestoration = "manual";

  function open(focus, supplied) {
    const route = historyRoute(location.pathname);
    if (!route) return;
    if (page) {
      cached.set(page.entry, page.snapshot());
      page.dispose();
    }
    const saved = supplied ?? history.state?.memcoreHistory;
    const entry = Number.isSafeInteger(saved?.entry) ? saved.entry : 0;
    entryNumber = Math.max(entryNumber, entry);
    const initial = initialState(route, location.pathname, entry, cached.get(entry) ?? saved);
    page = historyPage(view, route, initial, openDocument, focus);
  }

  function openDocument(e, href, row) {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    page.save();
    const path = httpHref(href);
    const next = { format: 2, path, entry: ++entryNumber, doc: row.doc_id, scope: null, range: single(row.version_id) };
    history.pushState({ memcoreHistory: next }, "", path);
    open(true, next);
  }

  window.addEventListener("popstate", () => {
    const saved = history.state?.memcoreHistory;
    if (page.path === location.pathname && !saved) page.save();
    else if (page.path !== location.pathname || page.entry !== saved.entry) open(true);
  });
  window.addEventListener("pagehide", () => page.save());
  open(false);
}

function historyPage({ el, main, crumbs, permalink, mountInspector, reveal }, route, initial, openDocument, focus) {
  const listRequests = latestRequest(), sourceRequests = latestRequest();
  let state = initial;
  let inspector, data, currentRow, pairs;
  let disposed = false;
  const heading = el("h1", { class: "history-heading", tabindex: "-1" }, "History");
  const recursive = el("input", { type: "checkbox" });
  const choice = el("label", {}, recursive, "Include child levels");
  const documentLink = el("a", { class: "gr-link" }, "Document history");
  const button = (text) => el("button", { type: "button", class: "gr-action" }, text);
  const version = button("Version");
  const actions = el("div", { class: "version-actions" }, choice, documentLink, version);
  const slot = el("div", { class: "history-reader" });
  const back = button("Back to diff");
  const body = el("div", { class: "version-body" });
  const source = el("div", { class: "history-source", hidden: "" }, el("div", { class: "gr-nav" }, back), body);
  const message = el("div", { class: "gr-notice", role: "status" });
  const box = el("section", { class: "history-page" }, heading, message, slot, source);
  const reader = historyReader(() => data, readVersion);
  main.replaceChildren(box);
  crumbs(state.scope ?? "", false);
  document.title = "History - memcore";

  function snapshot() {
    return { ...state, position: inspector?.position() ?? state.position };
  }
  function save() {
    const saved = snapshot();
    if (!disposed) history.replaceState({ ...history.state, memcoreHistory: saved }, "");
    return saved;
  }
  function release() {
    sourceRequests.cancel();
    const old = inspector;
    inspector = null;
    reader.dispose();
    old?.dispose();
  }
  function dispose() {
    disposed = true;
    listRequests.cancel();
    release();
  }

  async function showSource(row) {
    const signal = sourceRequests.start();
    body.textContent = "Loading version.";
    const { data: v, error } = await readVersion(row.version_id, signal);
    if (signal.aborted) return;
    if (!v) body.textContent = error;
    else if (v.version_id !== row.version_id || v.doc_id !== row.doc_id) body.textContent = "The wiki returned another version.";
    else if (v.state === "forgotten") body.textContent = "This version forgets the document. It has no body.";
    else if (v.state !== "readable" || typeof v.text !== "string") body.textContent = "This version’s body " + historyBodyIssue(v.state);
    else if (!v.text) body.textContent = "This version has empty text.";
    else {
      body.replaceChildren(historySource(el, v.path, v.text, globalThis.Prism));
      reveal();
    }
  }

  function showTab() {
    const visible = !!(state.version && currentRow);
    source.hidden = !visible;
    slot.classList.toggle("inactive", visible);
    sourceRequests.cancel();
    body.replaceChildren();
    if (visible) {
      back.focus({ preventScroll: true });
      showSource(currentRow);
    }
  }

  function target(row) {
    const changed = currentRow !== row;
    currentRow = row;
    if (row && state.version !== row.version_id) state.version = false;
    version.disabled = !row;
    version.hidden = !data?.model.range;
    documentLink.hidden = !row || !!state.doc;
    if (row) {
      const href = historyOf("version", row.version_id);
      documentLink.href = href;
      permalink(href);
    } else {
      documentLink.removeAttribute("href");
      permalink(state.doc ? historyOf("doc", state.doc) : historyOf("scope", state.scope ?? ""));
    }
    if (changed || !row) showTab();
  }

  function select(query) {
    const { key, range, focus } = query;
    state = { ...state, key, range, focus, position: null };
    pairs = range ? selectedPairs(data, query) : new Map();
    // A failed baseline read clears the reader's active item. A sole pair still identifies the right version.
    target(pairs.size === 1 ? pairs.values().next().value.right : null);
  }

  function options(initialPosition) {
    return {
      terms, actions, prism: globalThis.Prism, initialPosition,
      compare: reader.compare, details: reader.details, highlights: reader.highlights,
      onSelection(query) {
        if (disposed) return;
        select(query);
        save();
      },
      onItem(id) {
        if (disposed || !data) return;
        const row = pairs.get(id)?.right;
        if (row || pairs.size !== 1) target(row);
      },
    };
  }

  async function load(restoreFocus) {
    const signal = listRequests.start();
    data = null;
    release();
    target(null);
    slot.hidden = choice.hidden = true;
    message.textContent = "Loading history.";
    try {
      const requested = route.kind === "version" ? route.value : null;
      if (requested && !state.doc) {
        const result = await readVersion(requested, signal);
        if (signal.aborted) return;
        if (!result.data) throw new Error(result.error);
        if (result.data.version_id !== requested || !/^[0-9a-f]{32}$/.test(result.data.doc_id)) throw new Error("The wiki returned another version.");
        state.doc = result.data.doc_id;
      }
      const params = new URLSearchParams(state.doc ? { doc: state.doc } : { scope: state.scope });
      if (!state.doc && state.recursive) params.set("recursive", "1");
      const reply = await readHistory("?" + params, signal);
      if (signal.aborted) return;
      if (!reply.data) throw new Error(reply.error);
      const rows = reply.data.rows;
      if (state.doc && rows.some((row) => row.doc_id !== state.doc)) throw new Error("The wiki returned another document.");
      const loaded = await historyModel(rows, state, state, requested);
      if (signal.aborted) return;
      data = loaded;
      if (state.doc && rows.length) crumbs((data.byID.get(requested) ?? rows[0]).path, true);
      choice.hidden = !!state.doc || !reply.data.can_recurse;
      recursive.checked = !!state.recursive;
      const position = compatible(state, data.model) ? state.position : undefined;
      message.replaceChildren();
      select(data.model);
      if (rows.length) {
        slot.hidden = false;
        inspector = mountInspector(slot, data.model, options(position));
      } else {
        message.append("No changes.");
        if (!choice.hidden) message.append(actions);
      }
      save();
      if (restoreFocus && source.hidden) heading.focus({ preventScroll: true });
    } catch (error) {
      if (signal.aborted) return;
      const retry = button("Retry");
      retry.addEventListener("click", () => load(true));
      message.replaceChildren(error.message, " ", retry);
    }
  }

  recursive.addEventListener("change", () => {
    state = { ...state, recursive: recursive.checked, version: false };
    load(true);
  });
  documentLink.addEventListener("click", (e) => openDocument(e, documentLink.href, currentRow));
  version.addEventListener("click", () => {
    state.version = currentRow.version_id;
    showTab();
    save();
  });
  back.addEventListener("click", () => {
    state.version = false;
    showTab();
    version.focus({ preventScroll: true });
    save();
  });
  load(focus);
  return { entry: initial.entry, path: initial.path, snapshot, save, dispose };
}
