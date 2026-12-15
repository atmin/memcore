import { HISTORY_PAGE_SIZE, historyGroups } from "./history.js";

// timelineModel reads the server's newest-first list in reverse without changing any row or list.
// For a complete document, known parents precede their children. A scope uses the server's exact time order.
export function timelineModel(rows, complete = false) {
  const versions = rows.slice().reverse();
  const byID = new Map(versions.map((row) => [row.version_id, row]));
  const documents = new Map();
  const children = new Map();
  for (const row of versions) {
    if (!documents.has(row.doc_id)) documents.set(row.doc_id, []);
    documents.get(row.doc_id).push(row);
    if (!complete) continue;
    for (const id of row.parents) {
      if (byID.get(id)?.doc_id !== row.doc_id) continue;
      if (!children.has(id)) children.set(id, []);
      children.get(id).push(row.version_id);
    }
  }
  return { versions, byID, documents, children, complete };
}

// timelinePair uses the first stored parent even when its row is outside the list.
export function timelinePair(model, selected, pin = null) {
  const right = model.byID.get(selected);
  if (!model.complete) pin = null;
  if (!right || (pin && !pin.enabled.has(selected))) return null;

  const firstID = right.parents[0] ?? null;
  const first = model.byID.get(firstID);
  const leftID = pin?.id ?? firstID;
  const earlier = model.byID.get(leftID);
  const left = earlier?.doc_id === right.doc_id ? earlier : null;
  let leftState = "none";
  if (left) leftState = "known";
  else if (earlier) leftState = "mismatch";
  else if (leftID !== null) leftState = model.complete ? "missing" : "unlisted";
  return {
    right, leftID, left, leftState, otherParents: right.parents.slice(1),
    head: model.complete ? !model.children.has(selected) : null,
    // The server sends UTC. Removing Z keeps the exact fraction and orders a whole second before its fraction.
    clockDiscrepancy: first?.doc_id === right.doc_id && first.time.slice(0, -1) > right.time.slice(0, -1),
  };
}

// timelinePin fixes the known left version. Only its known descendants can be selected.
export function timelinePin(model, selected, savedID) {
  if (!model.complete) return null;
  const right = model.byID.get(selected);
  const id = savedID ?? right?.parents[0];
  const left = model.byID.get(id);
  if (!right || !left || right.doc_id !== left.doc_id) return null;
  const enabled = new Set([id]);
  const pending = [id];
  while (pending.length) {
    for (const child of model.children.get(pending.pop()) ?? []) {
      if (enabled.has(child)) continue;
      enabled.add(child);
      pending.push(child);
    }
  }
  enabled.delete(id);
  return enabled.has(selected) ? { id, enabled } : null;
}

// timelineStep visits the next enabled version in the given direction. At the end it keeps the selection.
export function timelineStep(model, selected, step, pin = null) {
  const at = model.versions.findIndex((row) => row.version_id === selected);
  if (at < 0) return null;
  if (step !== -1 && step !== 1) return selected;
  if (!model.complete) pin = null;
  for (let i = at + step; i >= 0 && i < model.versions.length; i += step) {
    const id = model.versions[i].version_id;
    if (!pin || pin.enabled.has(id)) return id;
  }
  return selected;
}

// documentEvents places versions at equal steps in document order, even when their clocks disagree.
export function documentEvents(rows, timeZone) {
  let index = 0;
  return historyGroups(rows, timeZone).flatMap(({ day, events }) => events.map(({ row, time }) => ({
    row, day, time, position: rows.length < 2 ? 0.5 : index++ / (rows.length - 1),
  })));
}

const kindFolders = new Set(["memories", "plans", "notes", "skills", "bin"]);
const kindFiles = new Set(["conventions.md", "glossary.md"]);

// levelPath keeps the escaped level components of a document path, as ParsePath does for the store.
export function levelPath(path) {
  if (!path) return null;
  const parts = path.split("/");
  if (parts.some((part) => !part || part === "." || part === "..")) return null;
  const kind = parts.findIndex((part) => kindFolders.has(part));
  if (kind >= 0 && kind < parts.length - 1) return parts.slice(0, kind).join("/");
  if (kindFiles.has(parts.at(-1))) return parts.slice(0, -1).join("/");
  return null;
}

export function inTimelineScope(path, scope, recursive) {
  const level = levelPath(path);
  if (level === null || scope == null) return false;
  if (scope.split("/").some((part) => kindFolders.has(part))) return path.startsWith(scope + "/");
  return level === scope || (recursive && (scope === "" || level.startsWith(scope + "/")));
}

const dayMillis = 86400000;

// levelAxis places all changes on one axis of local calendar days. Clock changes do not change day spacing.
export function levelAxis(rows, timeZone) {
  const calendar = new Intl.DateTimeFormat("en-GB", { year: "numeric", month: "numeric", day: "numeric", timeZone });
  let first = Infinity;
  let last = -Infinity;
  const events = historyGroups(rows, timeZone).flatMap(({ day, events }) => {
    const parts = Object.fromEntries(calendar.formatToParts(new Date(events[0].row.time)).map(({ type, value }) => [type, value]));
    const ordinal = Date.UTC(+parts.year, +parts.month - 1, +parts.day) / dayMillis;
    first = Math.min(first, ordinal);
    last = Math.max(last, ordinal);
    return events.map(({ row, time }) => ({ row, day, time, ordinal }));
  });
  return { first, last, events: events.map(({ ordinal, ...event }) => ({ ...event, position: first === last ? 0.5 : (ordinal - first) / (last - first) })) };
}

// levelTicks includes the ends of the period and steps over intervening dates as the axis narrows.
export function levelTicks({ first, last, events }, width) {
  if (!events.length) return [];
  const date = new Intl.DateTimeFormat("en-GB", { year: "numeric", month: "short", day: "numeric", timeZone: "UTC" });
  if (first === last) return [{ day: date.format(first * dayMillis), position: 0.5 }];
  const span = last - first;
  const spacing = new Date(first * dayMillis).getUTCFullYear() === new Date(last * dayMillis).getUTCFullYear() ? 66 : 96;
  const step = Math.max(1, Math.ceil(span / Math.max(1, Math.floor(width / spacing))));
  const ticks = [first];
  for (let day = first + step; (last - day) * width / span >= spacing; day += step) ticks.push(day);
  ticks.push(last);
  return ticks.map((day) => ({ day: date.format(day * dayMillis), position: (day - first) / span }));
}

// levelLanes follow the most recent changes. A move out leaves the last path in the scope as the label.
export function levelLanes(model, scope, recursive) {
  const ids = new Set(model.versions.slice().reverse().map(({ doc_id }) => doc_id));
  return [...ids].map((docID) => {
    const rows = model.documents.get(docID);
    let path;
    for (let i = rows.length - 1; i >= 0 && !path; i--) {
      const row = rows[i];
      path = [row.path, ...(row.from || [])].find((candidate) => inTimelineScope(candidate, scope, recursive));
    }
    return { docID, path: path || rows.at(-1).path, rows };
  });
}

export function laneWindow(lanes, docID, shown = HISTORY_PAGE_SIZE) {
  const index = Math.max(0, lanes.findIndex((lane) => lane.docID === docID));
  const limit = Math.max(shown, Math.ceil((index + 1) / HISTORY_PAGE_SIZE) * HISTORY_PAGE_SIZE);
  return { visible: lanes.slice(0, limit), limit };
}

export const stackTimeline = (width) => width < 720;

// groupEvents gives dots that cannot fit separately one control. Positions measure the usable track width.
export function groupEvents(events, width, spacing = 36) {
  const count = Math.max(1, Math.floor(width / spacing));
  const bins = new Map();
  for (const event of events) {
    const bucket = Math.min(count - 1, Math.floor(event.position * count));
    if (!bins.has(bucket)) bins.set(bucket, []);
    bins.get(bucket).push(event);
  }
  const center = (points) => (points[0].position + points.at(-1).position) / 2;
  const groups = [];
  for (const points of bins.values()) {
    const position = center(points);
    const prior = groups.at(-1);
    if (prior && (position - prior.position) * width < spacing) {
      for (const point of points) prior.events.push(point);
      prior.position = center(prior.events);
    } else {
      groups.push({ events: points, position });
    }
  }
  return groups;
}

export function nearestEvent(events, position) {
  position = Math.max(0, Math.min(1, position));
  let nearest = null;
  let distance = Infinity;
  for (const event of events) {
    const d = Math.abs(event.position - position);
    if (d >= distance) continue;
    nearest = event;
    distance = d;
  }
  return nearest;
}

export function dragState(drag, action) {
  const { type, pointer, selected } = action;
  if (type === "start" && drag?.pointer == null) return { pointer, preview: null, commit: null };
  if (!drag || drag.pointer !== pointer) return drag;
  if (type === "move") return { pointer, preview: selected, commit: null };
  if (type === "release") return { pointer: null, preview: null, commit: selected ?? drag.preview };
  if (type === "cancel") return { pointer: null, preview: null, commit: null };
  return drag;
}

export function keyAction(event, active, editable) {
  if (!active || editable || event.defaultPrevented || event.isComposing || event.altKey || event.ctrlKey || event.shiftKey || event.metaKey) return null;
  if (event.key === "ArrowLeft") return -1;
  if (event.key === "ArrowRight") return 1;
  return null;
}

// entryFor keeps navigation state in the browser entry. Metadata and bodies stay outside it.
export function entryFor(state, scroll = state.scroll) {
  const view = state.view === "timeline" ? "timeline" : "list";
  const mode = state.mode === "level" ? "level" : "document";
  return {
    view, mode, selected: state.selected ?? null, activeDoc: state.activeDoc ?? null,
    originScope: state.originScope ?? null, originSelected: state.originSelected ?? null,
    recursive: !!state.recursive, shown: state.shown || HISTORY_PAGE_SIZE,
    tab: state.tab === "version" ? "version" : "diff", pin: view === "timeline" && mode === "document" ? state.pin ?? null : null,
    fromScope: !!state.fromScope, scroll: Number.isFinite(scroll) ? scroll : null,
    trackScroll: state.trackScroll || 0, originShown: state.originShown || HISTORY_PAGE_SIZE,
    originScroll: state.originScroll ?? null, originTrackScroll: state.originTrackScroll || 0,
    documentShown: state.documentShown || HISTORY_PAGE_SIZE, entry: state.entry ?? 0,
  };
}

export function timelineQuery(state) {
  if (state.mode === "document") {
    return state.activeDoc ? { key: "document", query: "?" + new URLSearchParams({ doc: state.activeDoc }) } : null;
  }
  if (state.originScope == null) return null;
  const params = new URLSearchParams({ scope: state.originScope });
  if (state.recursive) params.set("recursive", "1");
  return { key: "scope", query: "?" + params };
}

// stillSelected also checks the signal, so a reply from an old visit to the same pair cannot take over.
export function stillSelected(read, current) {
  return !!current && !read.signal?.aborted && read.leftID === current.leftID && read.rightID === current.rightID &&
    read.view === current.view && read.mode === current.mode && read.role === current.role;
}
