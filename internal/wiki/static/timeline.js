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
  };
}

// stillSelected also checks the signal, so a reply from an old visit to the same pair cannot take over.
export function stillSelected(read, current) {
  return !!current && !read.signal?.aborted && read.leftID === current.leftID && read.rightID === current.rightID &&
    read.view === current.view && read.mode === current.mode && read.role === current.role;
}
