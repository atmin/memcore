import { httpHref, schemeOf } from "./nav.js";
import { historyOf, historyRoute, historyBodyIssue, historySource, latestRequest } from "./history.js";
import { historyModel, levelPath, pinFor, selectedPairs, validSelection } from "./history-model.js";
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

function originOf({ range, focus, key, position }) {
  return { range, focus, key, position };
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
    const state = cached.get(entry) ?? saved;
    const path = location.pathname;
    const restored = state?.path === path && state.format === 1 && !state.pending;
    const initial = restored ? state : {
      format: 1, entry, path, scope: route.kind === "scope" ? route.value : null,
      doc: route.kind === "doc" ? route.value : null, recursive: false,
    };
    page = historyPage(view, route, initial, openDocument, focus, !restored);
  }

  function openDocument(e, href, row) {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    const origin = page.save();
    const path = httpHref(href);
    const next = { format: 1, path, entry: ++entryNumber, doc: row.doc_id, scope: origin.scope,
      recursive: origin.recursive, origin: originOf(origin), range: single(row.version_id), version: origin.version };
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

function historyPage({ el, main, crumbs, permalink, mountInspector, reveal }, route, initial, openDocument, focus, fresh) {
  const listRequests = latestRequest(), sourceRequests = latestRequest();
  let state = initial;
  let inspector, data, rows, currentRow, pairs;
  let disposed = false;
  const heading = el("h1", { tabindex: "-1" }, "History");
  const titlePath = el("a", { class: "history-path gr-link" });
  const recursive = el("input", { type: "checkbox" });
  const choice = el("label", {}, recursive, "Include child levels");
  const documentLink = el("a", { class: "gr-link" }, "Document history");
  const button = (text) => el("button", { type: "button", class: "gr-action" }, text);
  const scope = button("Level"), doc = button("Document"), pin = button("Pin left");
  const diff = button("Diff"), version = button("Version");
  const tools = el("div", { class: "history-tools gr-nav" }, heading, titlePath, scope, doc, documentLink, choice, pin, diff, version);
  const explanation = el("div", { class: "gr-notice", role: "status" });
  const restriction = el("div", { class: "gr-notice" });
  const slot = el("div", { class: "history-reader" });
  const source = el("div", { class: "history-source", hidden: "" });
  const stack = el("div", { class: "history-stack" }, slot, source);
  const message = el("div", { class: "gr-notice", role: "status" });
  const box = el("section", { class: "history-page" }, tools, restriction, explanation, message, stack);
  const reader = historyReader(() => data, readVersion, (text) => { explanation.textContent = text; });
  main.replaceChildren(box);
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
    source.textContent = "Loading version.";
    const { data: v, error } = await readVersion(row.version_id, signal);
    if (signal.aborted) return;
    if (!v) source.textContent = error;
    else if (v.version_id !== row.version_id || v.doc_id !== row.doc_id) source.textContent = "The wiki returned another version.";
    else if (v.state === "forgotten") source.textContent = "This version forgets the document. It has no body.";
    else if (v.state !== "readable" || typeof v.text !== "string") source.textContent = "This version’s body " + historyBodyIssue(v.state);
    else if (!v.text) source.textContent = "This version has empty text.";
    else {
      source.replaceChildren(historySource(el, v.path, v.text, globalThis.Prism));
      reveal();
    }
  }

  function showTab() {
    const visible = !!(state.version && currentRow);
    source.hidden = !visible;
    slot.classList.toggle("inactive", visible);
    explanation.hidden = visible;
    version.setAttribute("aria-pressed", String(visible));
    diff.setAttribute("aria-pressed", String(!visible));
    sourceRequests.cancel();
    source.replaceChildren();
    if (visible) showSource(currentRow);
  }

  function target(row) {
    const changed = currentRow !== row;
    currentRow = row;
    const path = row?.path ?? state.scope ?? "";
    titlePath.href = schemeOf(path);
    titlePath.textContent = path || "~";
    titlePath.hidden = !row && !!state.doc;
    crumbs(path, !!row);
    doc.setAttribute("aria-pressed", String(!!state.doc));
    scope.setAttribute("aria-pressed", String(!state.doc));
    doc.disabled = !row || !!state.doc;
    version.disabled = !row;
    scope.disabled = !state.doc || (state.scope == null && levelPath(row?.path) == null);
    documentLink.hidden = !row || !!state.doc;
    if (row) {
      const href = historyOf("doc", row.doc_id);
      documentLink.href = href;
      permalink(historyOf("version", row.version_id));
    } else {
      documentLink.removeAttribute("href");
      permalink(state.doc ? historyOf("doc", state.doc) : historyOf("scope", state.scope ?? ""));
    }
    if (changed || !row) showTab();
  }

  function select(query) {
    const { key, range, focus } = query;
    state = { ...state, key, range, focus, pin: data.pin?.id, position: null };
    pairs = range ? selectedPairs(data, query) : new Map();
    const one = range && range.first === range.last;
    pin.hidden = !data.pin && !(one && pinFor(data, range.first));
    pin.textContent = data.pin ? "Unpin" : "Pin left";
    restriction.textContent = data.pin ? "The left version is pinned. Choose one descendant at a time." : "";
    reader.onItem(null);
    target(data.byID.get(focus || (one && range.first)));
  }

  function options(initialPosition) {
    return {
      terms, prism: globalThis.Prism, initialPosition,
      compare: reader.compare, details: reader.details, highlights: reader.highlights,
      allowSelection: (query) => validSelection(data, query),
      onSelection(query) {
        if (disposed) return;
        select(query);
        save();
      },
      onItem(id) {
        if (disposed || !data) return;
        reader.onItem(id);
        const row = pairs.get(id)?.right;
        if (row || state.range?.first !== state.range?.last && !state.focus) target(row);
      },
    };
  }

  async function load(next, restoreFocus, preferred, direct = false) {
    const signal = listRequests.start();
    data = null;
    release();
    state = { ...next, pending: direct && route.kind === "version" };
    currentRow = null;
    target(null);
    stack.hidden = choice.hidden = pin.hidden = true;
    restriction.textContent = "";
    message.textContent = "Loading history.";
    try {
      let requested;
      if (direct && route.kind === "version") {
        requested = route.value;
        const result = await readVersion(requested, signal);
        if (signal.aborted) return;
        if (!result.data) throw new Error(result.error);
        if (result.data.version_id !== requested || !/^[0-9a-f]{32}$/.test(result.data.doc_id)) throw new Error("The wiki returned another version.");
        state = { ...state, doc: result.data.doc_id };
      }
      const params = new URLSearchParams(state.doc ? { doc: state.doc } : { scope: state.scope });
      if (!state.doc && state.recursive) params.set("recursive", "1");
      const reply = await readHistory("?" + params, signal);
      if (signal.aborted) return;
      if (!reply.data) throw new Error(reply.error);
      rows = reply.data.rows;
      if (state.doc && rows.some((row) => row.doc_id !== state.doc)) throw new Error("The wiki returned another document.");
      if (preferred && rows.some((v) => v.version_id === preferred)) state = { ...state, range: single(preferred), focus: null };
      const loaded = await historyModel(rows, state, state, requested);
      if (signal.aborted) return;
      state.pending = false;
      data = loaded;
      choice.hidden = !!state.doc || !reply.data.can_recurse;
      recursive.checked = !!state.recursive;
      const position = compatible(state, data.model) ? state.position : undefined;
      message.textContent = rows.length ? "" : "No changes.";
      stack.hidden = !rows.length;
      select(data.model);
      inspector = mountInspector(slot, data.model, options(position));
      save();
      if (restoreFocus) heading.focus({ preventScroll: true });
    } catch (error) {
      if (signal.aborted) return;
      message.textContent = error.message;
    }
  }

  async function changePin() {
    const signal = listRequests.start();
    const key = state.key, range = state.range;
    const next = state.pin ? null : pinFor(data, range.first)?.id;
    const updated = await historyModel(rows, state, { ...state, pin: next });
    if (signal.aborted || state.key !== key || state.range !== range) return;
    data = updated;
    select(data.model);
    inspector.update(data.model);
    save();
  }

  function switchScope(doc, originScope, include, preferred) {
    const origin = state.doc ? state.origin : originOf(snapshot());
    load({ format: 1, entry: state.entry, path: state.path, doc, scope: originScope, recursive: include,
      origin, ...(doc ? { range: single(preferred) } : origin), version: state.version }, true, preferred);
  }
  recursive.addEventListener("change", () => switchScope(null, state.scope, recursive.checked));
  doc.addEventListener("click", () => switchScope(currentRow.doc_id, state.scope, state.recursive, currentRow.version_id));
  scope.addEventListener("click", () => switchScope(null, state.scope ?? levelPath(currentRow.path), state.recursive, currentRow?.version_id));
  pin.addEventListener("click", changePin);
  documentLink.addEventListener("click", (e) => openDocument(e, documentLink.href, currentRow));
  for (const [control, show] of [[version, true], [diff, false]]) {
    control.addEventListener("click", () => {
      state.version = show;
      showTab();
      save();
    });
  }
  load(initial, focus, null, fresh);
  return { entry: initial.entry, path: initial.path, snapshot, save, dispose };
}
