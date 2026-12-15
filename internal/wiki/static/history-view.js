import { httpHref, schemeOf } from "./nav.js";
import { HISTORY_PAGE_SIZE, historyOf, historyRoute, historyGroups, historyWindow, historyComparison, historyBodyIssue, historySource, latestRequest } from "./history.js";
import { timelineModel, timelinePair, timelinePin, entryFor, stillSelected, levelPath, timelineQuery } from "./timeline.js";
import { mountDocumentTimeline, mountLevelTimeline, timelineModes, timelineSwitch } from "./timeline-view.js";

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
  let mountedEntry;
  let entryNumber = 0;
  const cached = {};
  history.scrollRestoration = "manual";

  function open(focus) {
    const route = historyRoute(location.pathname);
    if (!route) return;
    page?.dispose();
    mountedPath = location.pathname;
    mountedEntry = history.state?.memcoreHistory?.entry ?? 0;
    entryNumber = Math.max(entryNumber, mountedEntry);
    page = historyPage(view, route, cached, openDocument, focus);
  }

  function openDocument(e, href, row, tab) {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    page.save();
    const origin = history.state?.memcoreHistory;
    const entry = entryFor({ selected: row.version_id, activeDoc: row.doc_id, tab, fromScope: true,
      originScope: origin?.originScope, originSelected: row.version_id, recursive: origin?.recursive,
      originShown: origin?.shown, originScroll: origin?.scroll, originTrackScroll: origin?.trackScroll,
      entry: ++entryNumber });
    history.pushState({ memcoreHistory: entry }, "", httpHref(href));
    open(true);
  }

  window.addEventListener("popstate", (event) => {
    const stored = event.state?.memcoreHistory;
    if (location.pathname !== mountedPath || (stored && (stored.entry ?? 0) !== mountedEntry)) open(true);
  });
  window.addEventListener("pagehide", () => page?.save());
  open(false);
}

function historyPage({ el, main, crumbs, permalink, comparison, reveal }, route, cached, openDocument, focus) {
  const stored = history.state?.memcoreHistory || {};
  const startsInScope = route.kind === "scope";
  const state = entryFor({
    ...stored, mode: stored.mode ?? (startsInScope ? "level" : "document"),
    selected: stored.selected || (route.kind === "version" ? route.value : null),
    activeDoc: stored.activeDoc ?? (route.kind === "doc" ? route.value : null),
    originScope: stored.originScope ?? (startsInScope ? route.value : null),
  });
  const isScope = () => state.mode === "level";
  const listRequests = latestRequest();
  const detailRequests = latestRequest();
  const narrow = matchMedia("(max-width: 760px)");
  let rows = [];
  let selected;
  let detail;
  let model;
  let timeline;
  let pin = null;
  let dragging = false;
  let previewChanged = false;
  let disposeComparison;
  let scrollTimer;
  let ready = false;
  const buttons = new Map();

  const titlePath = el("a", { class: "history-title-path", hidden: "" });
  const count = el("strong", {}, "");
  const recursive = el("input", { type: "checkbox" });
  const choice = el("label", { class: "history-child-levels", hidden: "" }, recursive, "Include child levels");
  const back = el("button", { type: "button", hidden: "" }, "Back");
  const events = el("div", { class: "history-events" });
  const earlier = el("button", { type: "button", class: "history-earlier", hidden: "" }, "Show earlier");
  const tools = el("div", { class: "history-tools" }, count, choice, back);
  const list = el("section", { class: "history-list", "aria-label": "Version list" }, tools, events, earlier);
  const info = el("div", {});
  const diffTab = el("button", { type: "button" }, "Diff");
  const versionTab = el("button", { type: "button" }, "Version");
  const preview = el("div", { class: "history-preview" });
  const dragNotice = el("p", { class: "history-notice history-drag-notice muted", role: "status", hidden: "" }, "Release to select this version.");
  const links = el("div", { class: "docbar history-links" });
  const panel = el("section", { class: "history-detail", "aria-label": "Selected version", hidden: "" },
    info, el("div", { class: "docbar history-tabs", "aria-label": "Version view" }, diffTab, versionTab),
    el("div", { class: "history-preview-area" }, preview, dragNotice), links);
  const layout = el("div", { class: "history-layout" }, list, panel);
  const switcher = timelineSwitch(el, changeView);
  switcher.element.hidden = true;
  const modes = timelineModes(el, changeMode);
  const timelineHost = el("div", { hidden: "" });
  const heading = el("header", { class: "history-heading" }, el("h1", {}, "History"), titlePath, switcher.element, modes.element);
  const box = el("section", { class: "history-page" }, heading, timelineHost, layout);
  main.replaceChildren(box);
  document.title = "History - memcore";
  permalink(historyOf(route.kind, route.value));
  if (isScope()) setPath(state.originScope);
  else crumbs("", false);

  function setPath(path) {
    crumbs(path, !isScope());
    titlePath.href = schemeOf(path);
    titlePath.textContent = path || "~";
    titlePath.hidden = false;
  }

  function save() {
    if (!ready) return;
    state.scroll = window.scrollY;
    saveEntry();
  }

  function saveEntry() {
    history.replaceState({ ...history.state, memcoreHistory: entryFor(state) }, "");
  }

  function scroll() {
    clearTimeout(scrollTimer);
    scrollTimer = setTimeout(save, 160);
  }

  function notice(text) {
    return el("p", { class: "muted history-notice", role: "status" }, text);
  }

  function placeDetail() {
    const row = !timeline && narrow.matches ? buttons.get(selected?.version_id)?.parentElement : null;
    const host = row || layout;
    if (panel.parentElement !== host) host.append(panel);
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

  function setDragging(active, restore = true) {
    if (dragging === active) return;
    dragging = active;
    dragNotice.hidden = !active;
    preview.hidden = active;
    if (!active && restore && previewChanged) {
      updateTimeline();
      drawPreview();
    }
  }

  function drawPreview() {
    if (dragging) {
      previewChanged = true;
      return;
    }
    previewChanged = false;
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
    if (version.version_id !== detail.rightID || version.doc_id !== selected.doc_id) {
      preview.replaceChildren(notice("The wiki returned another version."));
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
    const diff = historyComparison(version, detail.parent, detail);
    if (diff.waiting) {
      preview.replaceChildren(notice(detail.role === "pin" ? "Loading pinned version." : "Loading first parent."));
      if (!detail.parent) loadParent(detail);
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

  async function loadParent(request) {
    request.parent = { waiting: true };
    const { data: version, status, error } = await readVersion(request.leftID, request.signal);
    if (!stillSelected(request, detailSelection())) return;
    request.parent = { version, status, error };
    if (isScope()) updateTimeline();
    if (state.tab === "diff") drawPreview();
  }

  function detailSelection() {
    if (!selected) return null;
    const pair = timeline ? timelinePair(model, selected.version_id, pin) : null;
    return {
      rightID: selected.version_id, leftID: pair?.leftID ?? selected.parents[0] ?? null,
      role: pair && pin ? "pin" : "parent", view: state.view, mode: state.mode,
      mismatch: pair?.leftState === "mismatch",
    };
  }

  function updateTimeline() {
    if (!timeline || !selected) return;
    if (dragging) {
      previewChanged = true;
      return;
    }
    timeline.set(timelinePair(model, selected.version_id, pin), pin, detail?.parent?.version);
  }

  async function readSelection(result) {
    const key = detailSelection();
    if (!key) return;
    const previous = detail;
    let parent;
    if (previous?.rightID === key.rightID) {
      if (previous.result?.data && previous.result.data.state !== "missing") result ??= previous.result;
      if (previous.leftID === key.leftID && previous.parent?.version && previous.parent.version.state !== "missing") parent = previous.parent;
    }
    const request = { ...key, signal: detailRequests.start(), result, parent };
    detail = request;
    updateTimeline();
    if (timeline && isScope() && key.leftID && !parent && !model.byID.has(key.leftID)) loadParent(request);
    drawPreview();
    if (result) return;
    const answer = await readVersion(key.rightID, request.signal);
    if (!stillSelected(request, detailSelection())) return;
    request.result = answer;
    drawPreview();
  }

  function select(row, result) {
    if (!row || (timeline && pin && !pin.enabled.has(row.version_id))) return;
    if (selected === row) {
      setDragging(false);
      return;
    }
    setDragging(false, false);
    buttons.get(selected?.version_id)?.setAttribute("aria-current", "false");
    selected = row;
    state.selected = row.version_id;
    state.activeDoc = row.doc_id;
    if (isScope()) state.originSelected = row.version_id;
    updateModes();
    buttons.get(row.version_id)?.setAttribute("aria-current", "true");
    permalink(historyOf("version", row.version_id));
    info.replaceChildren(...versionHeading(el, row));
    links.replaceChildren();
    if (isScope()) {
      const href = historyOf("doc", row.doc_id);
      const link = el("a", { href }, "Document history");
      link.addEventListener("click", (e) => openDocument(e, href, row, state.tab));
      links.append(link);
    }
    panel.hidden = false;
    panel.scrollTop = 0;
    placeDetail();
    if (!timeline && ready && narrow.matches) buttons.get(row.version_id)?.scrollIntoView({ block: "nearest" });
    readSelection(result);
    save();
  }

  function togglePin() {
    if (!selected || !timeline || isScope()) return;
    pin = pin ? null : timelinePin(model, selected.version_id);
    state.pin = pin?.id ?? null;
    setDragging(false, false);
    readSelection();
    save();
  }

  function availableScope() {
    return state.originScope ?? levelPath(selected?.path);
  }

  function updateModes() {
    modes.set(state.mode, state.view === "timeline", !!selected, availableScope() !== null);
  }

  function placeView() {
    const horizontal = state.view === "timeline" && !!model?.versions.length;
    layout.classList.toggle("history-layout-timeline", horizontal);
    list.hidden = horizontal;
    info.hidden = horizontal;
    timelineHost.hidden = !horizontal;
    switcher.set(state.view);
    updateModes();
    const choiceHost = state.view === "timeline" && isScope() ? heading : tools;
    if (choice.parentElement !== choiceHost) choiceHost.append(choice);
    if (horizontal) {
      if (!timeline) {
        const actions = { choose: select, togglePin, describe, previewing: setDragging };
        if (isScope()) {
          const mounted = mountLevelTimeline(el, model, actions, {
            scope: state.originScope, recursive: state.recursive, shown: state.shown, trackScroll: state.trackScroll,
            onShown(shown) {
              state.shown = shown;
              save();
            },
            onScroll(value) {
              if (timeline !== mounted) return;
              state.trackScroll = value;
              scroll();
            },
          });
          timeline = mounted;
        } else timeline = mountDocumentTimeline(el, model, actions);
        timelineHost.replaceChildren(timeline.element);
        heading.append(back);
      }
    } else if (timeline) {
      timeline.dispose();
      timeline = undefined;
      timelineHost.replaceChildren();
      tools.append(back);
    }
    placeDetail();
  }

  function changeView(next) {
    if (!model || next === state.view) return;
    state.view = next;
    state.pin = null;
    pin = null;
    setDragging(false, false);
    placeView();
    if (!timeline) {
      const { visible, limit } = historyWindow(rows, state.selected, state.shown);
      state.shown = limit;
      drawRows(visible);
    }
    readSelection();
    save();
  }

  function changeMode(next) {
    if (!ready || next === state.mode) return;
    if (next === "document" && !selected) return;
    if (next === "document") {
      state.originSelected = selected.version_id;
      state.originShown = state.shown;
      state.originScroll = window.scrollY;
      state.originTrackScroll = state.trackScroll;
      state.activeDoc = selected.doc_id;
      state.shown = state.documentShown;
      state.scroll = 0;
      state.trackScroll = 0;
    } else {
      if (state.originScope === null) {
        const scope = availableScope();
        if (scope === null) return;
        state.originScope = scope;
        state.originSelected = selected.version_id;
      }
      state.documentShown = state.shown;
      state.shown = state.originShown;
      state.scroll = state.originScroll ?? 0;
      state.trackScroll = state.originTrackScroll;
    }
    state.mode = next;
    state.pin = null;
    pin = null;
    saveEntry();
    loadList(true, false);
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

  async function loadList(restore, restoreFocus = focus) {
    const restoreScroll = state.scroll;
    const signal = listRequests.start();
    detailRequests.cancel();
    disposeComparison?.();
    disposeComparison = undefined;
    setDragging(false, false);
    selected = undefined;
    model = undefined;
    panel.hidden = true;
    ready = false;
    earlier.hidden = true;
    events.replaceChildren(notice("Loading history."));
    placeView();
    if (isScope()) setPath(state.originScope);

    let version;
    let request = timelineQuery(state);
    if (!request && route.kind === "version") {
      version = await readVersion(route.value, signal);
      if (signal.aborted) return;
      if (!version.data) {
        events.replaceChildren(notice(version.error));
        return;
      }
      state.activeDoc = version.data.doc_id;
      if (isScope()) state.originScope = levelPath(version.data.path);
      request = timelineQuery(state);
    }
    if (!request) {
      events.replaceChildren(notice("The wiki could not identify this history scope."));
      return;
    }
    const { query, key: cacheKey } = request;
    const read = cached[cacheKey]?.query === query ? cached[cacheKey].read : await readHistory(query, signal);
    if (signal.aborted) return;
    if (!read.data) {
      events.replaceChildren(notice(read.error));
      return;
    }
    cached[cacheKey] = { query, read };
    rows = read.data.rows;
    recursive.checked = state.recursive;
    choice.hidden = !isScope() || !read.data.can_recurse;
    back.hidden = !state.fromScope;
    count.textContent = `${rows.length} ${rows.length === 1 ? "version" : "versions"}`;
    if (!isScope() && rows.length) setPath(rows[0].path);
    model = timelineModel(rows, !isScope());
    switcher.element.hidden = false;
    if (!rows.length) {
      state.selected = null;
      events.replaceChildren(notice("No versions."));
      permalink(historyOf(route.kind, route.value));
      ready = true;
      placeView();
      save();
      return;
    }
    const target = isScope() && !model.byID.has(state.selected) ? state.originSelected : state.selected;
    const found = historyWindow(rows, target, state.shown);
    pin = state.pin ? timelinePin(model, found.selected.version_id, state.pin) : null;
    state.pin = pin?.id ?? null;
    placeView();
    if (!timeline) {
      state.shown = found.limit;
      drawRows(found.visible);
    }
    select(found.selected, version?.data?.version_id === found.selected.version_id ? version : undefined);
    const button = buttons.get(found.selected.version_id);
    if (restore && restoreFocus) {
      if (state.fromScope) back.focus({ preventScroll: true });
      else if (timeline) timeline.focus();
      else button?.focus({ preventScroll: true });
    }
    if (restore && Number.isFinite(restoreScroll)) window.scrollTo(0, restoreScroll);
    else if (restore && state.selected) button?.scrollIntoView({ block: "nearest" });
    ready = true;
    save();
  }

  recursive.addEventListener("change", () => {
    if (!isScope()) return;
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
      timeline?.dispose();
      clearTimeout(scrollTimer);
      narrow.removeEventListener("change", placeDetail);
      window.removeEventListener("scroll", scroll);
    },
  };
}
