import { httpHref, schemeOf } from "./nav.js";
import { HISTORY_PAGE_SIZE, historyOf, historyRoute, historyGroups, historyWindow, historyComparison, historyBodyIssue, historySource, latestRequest } from "./history.js";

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

const actions = {
  "first version": "Created", revision: "Revised", move: "Moved", "mode change": "Mode changed",
  forget: "Forgotten", return: "Returned", change: "Changed",
};

function describe(row) {
  return [actions[row.action] || row.action, row.parents.length > 1 && "Merge", row.held && "Held", row.missing_parent && "Missing parent"].filter(Boolean).join(" · ");
}

function rowButton(el, row, time, select) {
  const b = el("button", { type: "button", class: "history-row", "aria-current": "false" },
    el("time", { class: "history-time", datetime: row.time }, time),
    el("span", { class: "history-dot", "aria-hidden": "true" }),
    el("span", {},
      el("span", { class: "history-name", title: row.path }, row.path),
      el("span", { class: "history-label" }, [describe(row), row.reason].filter(Boolean).join(" · "))));
  b.addEventListener("click", () => select(row));
  return b;
}

function versionHeading(el, row) {
  const groups = historyGroups([row]);
  const flags = [];
  if (row.from?.length) flags.push(el("p", { class: "history-location" }, "From ", el("span", { class: "mono" }, row.from[0])));
  if (row.executable !== undefined) flags.push(el("p", { class: "history-location" }, row.executable ? "Executable flag set." : "Executable flag cleared."));
  return [
    el("p", { class: "history-action" }, describe(row), " · ", row.version_id.slice(0, 12)),
    el("h2", { class: "history-detail-title" }, row.path),
    ...flags,
    row.reason && el("p", { class: "history-reason" }, row.reason),
    el("time", { class: "history-local-date", datetime: row.time }, groups[0].day + ", " + groups[0].events[0].time),
  ].filter(Boolean);
}

// mountHistory opens only history routes within this page. Other links keep the wiki's browser navigation.
export function mountHistory(view) {
  let page;
  let mountedPath;
  const cached = {};
  history.scrollRestoration = "manual";

  function open(focus) {
    const route = historyRoute(location.pathname);
    if (!route) return;
    page?.dispose();
    mountedPath = location.pathname;
    page = historyPage(view, route, cached, openDocument, focus);
  }

  function openDocument(e, href, row, tab) {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    page.save();
    history.pushState({ memcoreHistory: { selected: row.version_id, tab, fromScope: true } }, "", httpHref(href));
    open(true);
  }

  window.addEventListener("popstate", () => {
    if (location.pathname !== mountedPath) open(true);
  });
  window.addEventListener("pagehide", () => page?.save());
  open(false);
}

function historyPage({ el, main, crumbs, permalink, comparison, reveal }, route, cached, openDocument, focus) {
  const stored = history.state?.memcoreHistory || {};
  const state = {
    selected: stored.selected || (route.kind === "version" ? route.value : null),
    shown: stored.shown || HISTORY_PAGE_SIZE,
    recursive: !!stored.recursive,
    tab: stored.tab === "version" ? "version" : "diff",
    fromScope: !!stored.fromScope,
  };
  const isScope = route.kind === "scope";
  const listRequests = latestRequest();
  const detailRequests = latestRequest();
  const narrow = matchMedia("(max-width: 760px)");
  let rows = [];
  let selected;
  let detail;
  let disposeComparison;
  let scrollTimer;
  let ready = false;
  const buttons = new Map();

  const titlePath = el("a", { class: "history-title-path", hidden: "" });
  const count = el("strong", {}, "");
  const recursive = el("input", { type: "checkbox" });
  const choice = el("label", { hidden: "" }, recursive, "Include child levels");
  const back = el("button", { type: "button", hidden: "" }, "Back");
  const events = el("div", { class: "history-events" });
  const earlier = el("button", { type: "button", class: "history-earlier", hidden: "" }, "Show earlier");
  const list = el("section", { class: "history-list", "aria-label": "Version list" },
    el("div", { class: "history-tools" }, count, choice, back), events, earlier);
  const info = el("div", {});
  const diffTab = el("button", { type: "button" }, "Diff");
  const versionTab = el("button", { type: "button" }, "Version");
  const preview = el("div", { class: "history-preview" });
  const links = el("div", { class: "docbar history-links" });
  const panel = el("section", { class: "history-detail", "aria-label": "Selected version", hidden: "" },
    info, el("div", { class: "docbar history-tabs", "aria-label": "Version view" }, diffTab, versionTab), preview, links);
  const layout = el("div", { class: "history-layout" }, list, panel);
  const box = el("section", { class: "history-page" },
    el("header", { class: "history-heading" }, el("h1", {}, "History"), titlePath), layout);
  main.replaceChildren(box);
  document.title = "History - memcore";
  permalink(historyOf(route.kind, route.value));
  if (isScope) setPath(route.value);
  else crumbs("", false);

  function setPath(path) {
    crumbs(path, !isScope);
    titlePath.href = schemeOf(path);
    titlePath.textContent = path || "~";
    titlePath.hidden = false;
  }

  function save() {
    if (!ready) return;
    history.replaceState({ ...history.state, memcoreHistory: { ...state, scroll: window.scrollY } }, "");
  }

  function scroll() {
    clearTimeout(scrollTimer);
    scrollTimer = setTimeout(save, 160);
  }

  function notice(text) {
    return el("p", { class: "muted history-notice", role: "status" }, text);
  }

  function placeDetail() {
    if (narrow.matches && selected) buttons.get(selected.version_id)?.parentElement.append(panel);
    else layout.append(panel);
  }

  function drawRows(visible) {
    buttons.clear();
    const days = historyGroups(visible).map(({ day, events }) => el("section", { class: "history-day" },
      el("h2", { class: "history-date" }, day),
      events.map(({ row, time }) => {
        const b = rowButton(el, row, time, select);
        b.setAttribute("aria-current", String(row === selected));
        buttons.set(row.version_id, b);
        return el("div", { class: "history-event" }, b);
      })));
    events.replaceChildren(...days);
    earlier.hidden = visible.length >= rows.length;
    placeDetail();
  }

  function drawPreview() {
    disposeComparison?.();
    disposeComparison = undefined;
    diffTab.setAttribute("aria-pressed", String(state.tab === "diff"));
    versionTab.setAttribute("aria-pressed", String(state.tab === "version"));
    if (!detail?.result) {
      preview.replaceChildren(notice("Loading version."));
      return;
    }
    const { data: version, error } = detail.result;
    if (!version) {
      preview.replaceChildren(notice(error || "The wiki could not read this version."));
      return;
    }
    if (state.tab === "version") {
      if (version.state === "readable") {
        preview.replaceChildren(version.text === "" ? notice("This version has empty text.") : historySource(el, version.path, version.text, globalThis.Prism));
        reveal();
      } else {
        preview.replaceChildren(notice(version.state === "forgotten" ? "This version forgets the document. It has no body." : `This version's body ${historyBodyIssue(version.state)}`));
      }
      return;
    }
    const diff = historyComparison(version, detail.parent);
    if (diff.waiting) {
      preview.replaceChildren(notice("Loading first parent."));
      if (!detail.parent) loadParent(detail, version.parents[0]);
    } else if (diff.error) {
      preview.replaceChildren(notice(diff.error));
    } else if (diff.notice) {
      preview.replaceChildren(notice(diff.notice));
    } else {
      const { element, dispose } = comparison(el, diff.oldName, diff.newName, diff.oldText, diff.newText);
      disposeComparison = dispose;
      preview.replaceChildren(element);
    }
  }

  async function loadParent(request, id) {
    request.parent = { waiting: true };
    const { data: version, status, error } = await readVersion(id, request.signal);
    if (request.signal.aborted) return;
    request.parent = { version, status, error };
    if (state.tab === "diff") drawPreview();
  }

  async function select(row, result) {
    if (selected === row) return;
    buttons.get(selected?.version_id)?.setAttribute("aria-current", "false");
    selected = row;
    state.selected = row.version_id;
    buttons.get(row.version_id)?.setAttribute("aria-current", "true");
    permalink(historyOf("version", row.version_id));
    info.replaceChildren(...versionHeading(el, row));
    links.replaceChildren();
    if (isScope) {
      const href = historyOf("doc", row.doc_id);
      const link = el("a", { href }, "Document history");
      link.addEventListener("click", (e) => openDocument(e, href, row, state.tab));
      links.append(link);
    }
    panel.hidden = false;
    panel.scrollTop = 0;
    placeDetail();
    if (ready && narrow.matches) buttons.get(row.version_id)?.scrollIntoView({ block: "nearest" });
    const request = { signal: detailRequests.start(), result };
    detail = request;
    drawPreview();
    save();
    if (result) return;
    request.result = await readVersion(row.version_id, request.signal);
    if (!request.signal.aborted) drawPreview();
  }

  function showEarlier() {
    const at = state.shown;
    state.shown += HISTORY_PAGE_SIZE;
    drawRows(rows.slice(0, state.shown));
    buttons.get(rows[at]?.version_id)?.focus();
    save();
  }

  function showTab(tab) {
    if (state.tab === tab) return;
    state.tab = tab;
    drawPreview();
    save();
  }

  async function loadList(restore) {
    const signal = listRequests.start();
    detailRequests.cancel();
    disposeComparison?.();
    disposeComparison = undefined;
    selected = undefined;
    panel.hidden = true;
    ready = false;
    earlier.hidden = true;
    events.replaceChildren(notice("Loading history."));

    let version;
    let selector = route.value;
    if (route.kind === "version") {
      version = await readVersion(selector, signal);
      if (signal.aborted) return;
      if (!version.data) {
        events.replaceChildren(notice(version.error));
        return;
      }
      selector = version.data.doc_id;
    }
    const params = new URLSearchParams({ [isScope ? "scope" : "doc"]: selector });
    if (isScope && state.recursive) params.set("recursive", "1");
    const query = "?" + params;
    const cacheKey = isScope ? "scope" : "document";
    const read = cached[cacheKey]?.query === query ? cached[cacheKey].read : await readHistory(query, signal);
    if (signal.aborted) return;
    if (!read.data) {
      events.replaceChildren(notice(read.error));
      return;
    }
    cached[cacheKey] = { query, read };
    rows = read.data.rows;
    recursive.checked = state.recursive;
    choice.hidden = !read.data.can_recurse;
    back.hidden = !state.fromScope;
    count.textContent = `${rows.length} ${rows.length === 1 ? "version" : "versions"}`;
    if (!isScope && rows.length) setPath(rows[0].path);
    if (!rows.length) {
      state.selected = null;
      events.replaceChildren(notice("No versions."));
      permalink(historyOf(route.kind, route.value));
      ready = true;
      save();
      return;
    }
    const found = historyWindow(rows, state.selected, state.shown);
    state.shown = found.limit;
    drawRows(found.visible);
    select(found.selected, version?.data?.version_id === found.selected.version_id ? version : undefined);
    const button = buttons.get(found.selected.version_id);
    if (restore && focus) (state.fromScope ? back : button).focus({ preventScroll: true });
    if (restore && Number.isFinite(stored.scroll)) window.scrollTo(0, stored.scroll);
    else if (restore && state.selected) button.scrollIntoView({ block: "nearest" });
    ready = true;
    save();
  }

  recursive.addEventListener("change", () => {
    state.recursive = recursive.checked;
    save();
    loadList(false);
  });
  back.addEventListener("click", () => {
    save();
    history.back();
  });
  earlier.addEventListener("click", showEarlier);
  diffTab.addEventListener("click", () => showTab("diff"));
  versionTab.addEventListener("click", () => showTab("version"));
  narrow.addEventListener("change", placeDetail);
  window.addEventListener("scroll", scroll, { passive: true });
  loadList(true);

  return {
    save,
    dispose() {
      listRequests.cancel();
      detailRequests.cancel();
      disposeComparison?.();
      clearTimeout(scrollTimer);
      narrow.removeEventListener("change", placeDetail);
      window.removeEventListener("scroll", scroll);
    },
  };
}
