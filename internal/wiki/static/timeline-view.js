import { HISTORY_PAGE_SIZE } from "./history.js";
import { documentEvents, groupEvents, nearestEvent, dragState, keyAction, timelinePair, timelineStep, levelAxis, levelTicks, levelLanes, laneWindow, stackTimeline, inTimelineScope } from "./timeline.js";

export function timelineSwitch(el, change) {
  const list = el("button", { type: "button" }, "List");
  const timeline = el("button", { type: "button" }, "Timeline");
  const element = el("div", { class: "timeline-switch", role: "group", "aria-label": "History view" }, list, timeline);
  list.addEventListener("click", () => change("list"));
  timeline.addEventListener("click", () => change("timeline"));
  return {
    element,
    set(view) {
      list.setAttribute("aria-pressed", String(view === "list"));
      timeline.setAttribute("aria-pressed", String(view === "timeline"));
    },
  };
}

export function timelineModes(el, change) {
  const document = el("button", { type: "button" }, "Document");
  const level = el("button", { type: "button" }, "Level");
  const element = el("div", { class: "timeline-switch", role: "group", "aria-label": "Timeline scope", hidden: "" }, document, level);
  document.addEventListener("click", () => change("document"));
  level.addEventListener("click", () => change("level"));
  return {
    element,
    set(mode, visible, canOpenDocument, canOpenLevel) {
      element.hidden = !visible;
      document.setAttribute("aria-pressed", String(mode === "document"));
      level.setAttribute("aria-pressed", String(mode === "level"));
      document.disabled = mode !== "document" && !canOpenDocument;
      level.disabled = mode !== "level" && !canOpenLevel;
    },
  };
}

const shortID = (id) => id.slice(0, 12);
const eventName = (event) => `${event.day}, ${event.time}, ${shortID(event.row.version_id)}`;

function showCaption(el, label, event, id, path) {
  const name = el("strong", {}, label);
  if (!event) {
    const note = el("span", { class: "timeline-caption-note mono", title: id ?? "" }, id ? shortID(id) : "No earlier version");
    return path ? [name, note, el("span", { class: "timeline-caption-path" }, path)] : [name, note];
  }
  return [name, el("span", { class: "timeline-caption-note" },
    el("time", { datetime: event.row.time }, `${event.day}, ${event.time}`), " · ",
    el("code", { title: id }, shortID(id))), el("span", { class: "timeline-caption-path" }, event.row.path)];
}

export function mountDocumentTimeline(el, model, actions) {
  return mountTimelines(el, model, actions);
}

export function mountLevelTimeline(el, model, actions, level) {
  return mountTimelines(el, model, actions, level);
}

// mountTimelines owns the tracks and pointer preview. Its host supplies the comparison and reads.
function mountTimelines(el, model, { choose, togglePin, previewing, describe }, level) {
  const axis = level ? levelAxis(model.versions) : null;
  const points = axis?.events ?? documentEvents(model.versions);
  const positions = new Map(points.map((event) => [event.row.version_id, event]));
  const indices = new Map(points.map((event, index) => [event.row.version_id, index + 1]));
  const clocks = new Set(model.versions.filter((row) => timelinePair(model, row.version_id).clockDiscrepancy).map((row) => row.version_id));
  const showYear = new Set(points.map(({ day }) => day.slice(-4))).size > 1;
  const input = el("section", { class: "timeline-controls", "aria-label": level ? "Level timeline" : "Document timeline" });
  const dates = el("div", { class: "timeline-dates", "aria-hidden": "true" });
  const sharedAxis = level ? el("div", { class: "timeline-lane timeline-axis" }, el("span", { class: "timeline-axis-label" }, "Document"), dates) : null;
  const stack = level ? el("div", { class: "timeline-tracks", "aria-label": "Document tracks" }, sharedAxis) : null;
  const documents = level ? levelLanes(model, level.scope, level.recursive) : [];
  const more = el("button", { type: "button", class: "timeline-more", hidden: "" }, "Show earlier");
  const choices = el("div", { class: "timeline-choices", role: "group", "aria-label": "Changes at this position", hidden: "" });
  const earlier = el("button", { type: "button" }, "Earlier");
  const later = el("button", { type: "button" }, "Later");
  const count = el("span", { class: "timeline-count" });
  const reason = el("span", { class: "timeline-reason" });
  const before = el("div", {});
  const after = el("div", {});
  const pinButton = el("button", level ? { type: "button", hidden: "" } : { type: "button" }, "Pin left");
  const notes = el("p", { class: "timeline-notes", hidden: "" });
  const tracks = new Map();
  const single = level ? null : addTrack(points);
  const measure = level ? stack : single.rail;
  if (single) tracks.set(null, single);
  input.append(...[level ? stack : dates, single?.rail, level ? more : null, choices,
    el("div", { class: "timeline-step" }, el("div", { class: "timeline-buttons" }, earlier, count, later), reason),
    el("div", { class: "timeline-captions" }, el("div", { class: "timeline-caption" }, before, pinButton),
      el("div", { class: "timeline-caption" }, after)), notes].filter(Boolean));

  let pair;
  let pin;
  let external;
  let shownLanes = level?.shown ?? HISTORY_PAGE_SIZE;
  let drawnLanes = 0;
  let choicesFor;
  let choiceControls = [];
  let markerControls = [];
  let width = -1;
  let drag;
  let dragTrack;
  let origin;
  let frame;
  let resizeFrame;
  let measuredWidth;
  let x;
  let suppressClick = false;
  const markerSpacing = matchMedia("(pointer: coarse)").matches ? 46 : 36;

  function addTrack(events, lane = null) {
    const segment = el("div", { class: "timeline-segment", "aria-hidden": "true", hidden: "" });
    const markers = el("div", { class: "timeline-markers" });
    const rail = el("div", { class: "timeline-rail", role: "group", "aria-label": lane ? `Versions of ${lane.path}` : "Version markers" }, segment, markers);
    const track = { segment, markers, rail, events, lane };
    if (lane) track.element = el("div", { class: "timeline-lane" }, el("span", { class: "timeline-lane-label", title: lane.path }, lane.path), rail);
    rail.addEventListener("pointerdown", (event) => pointerDown(event, track));
    rail.addEventListener("lostpointercapture", (event) => {
      if (event.target === rail) finishPointer(event);
    });
    rail.addEventListener("click", (event) => {
      if (!suppressClick || !event.detail) return;
      suppressClick = false;
      event.preventDefault();
      event.stopPropagation();
    }, true);
    return track;
  }

  function allowed(id) {
    return !pin || pin.enabled.has(id);
  }

  function move(direction) {
    if (!pair) return;
    const id = timelineStep(model, pair.right.version_id, direction, pin);
    if (id !== pair.right.version_id) choose(model.byID.get(id));
  }

  function chooseEvent(id) {
    if (allowed(id)) choose(model.byID.get(id));
  }

  function roleMarks() {
    return ["earlier", "selected"].map((role) => el("span", { class: `timeline-role timeline-role-${role}`, "aria-hidden": "true", hidden: "" }));
  }

  function paintRoles(marks, left, right) {
    if (!marks.length) return;
    marks[0].hidden = !left;
    marks[1].hidden = !right;
  }

  function paintEvent({ button, event, marks }, shown) {
    const id = event.row.version_id;
    const earlier = id === shown.leftID;
    const selected = id === shown.right.version_id;
    const names = [selected && "Selected version.", earlier && (pin ? "Pinned version." : "Earlier version."), eventName(event)];
    if (clocks.has(id)) names.push("The first parent has a later write time.");
    button.setAttribute("aria-label", names.filter(Boolean).join(" "));
    button.setAttribute("aria-current", String(selected));
    button.disabled = !allowed(id);
    paintRoles(marks, earlier, selected);
  }

  function closeChoices(focus = false) {
    if (!choicesFor) return;
    const { button } = choicesFor;
    choicesFor = null;
    choiceControls = [];
    choices.hidden = true;
    choices.replaceChildren();
    button.setAttribute("aria-expanded", "false");
    if (focus) button.focus({ preventScroll: true });
  }

  function openChoices(control) {
    if (choicesFor === control) {
      closeChoices(true);
      return;
    }
    closeChoices();
    choicesFor = control;
    choiceControls = control.group.events.map((event) => {
      const id = event.row.version_id;
      const marks = roleMarks();
      const button = el("button", { type: "button", "data-version": id }, marks, eventName(event));
      button.addEventListener("click", () => {
        closeChoices(true);
        chooseEvent(id);
      });
      return { button, event, marks };
    });
    for (const choice of choiceControls) paintEvent(choice, pair);
    const buttons = choiceControls.map(({ button }) => button);
    choices.replaceChildren(...buttons);
    choices.hidden = false;
    control.button.setAttribute("aria-expanded", "true");
    buttons.find((b) => !b.disabled)?.focus({ preventScroll: true });
  }

  function paintPair(shown) {
    if (!shown) return;
    const id = shown.right.version_id;
    const left = positions.get(shown.leftID);
    const right = positions.get(id);
    for (const track of tracks.values()) {
      const current = !level || track.lane.docID === shown.right.doc_id;
      track.element?.classList.toggle("timeline-lane-current", current);
      track.segment.hidden = !current || !left || !right;
      if (current && left && right) {
        track.segment.style.left = `${Math.min(left.position, right.position) * 100}%`;
        track.segment.style.width = `${Math.abs(left.position - right.position) * 100}%`;
      }
    }
    for (const { group, button, ids, marks } of markerControls) {
      const leftMarker = ids.has(shown.leftID);
      const rightMarker = ids.has(id);
      button.classList.toggle("timeline-left", leftMarker);
      button.classList.toggle("timeline-right", rightMarker);
      button.setAttribute("aria-current", String(rightMarker));
      if (group.events.length === 1) {
        paintEvent({ button, event: group.events[0], marks }, shown);
      } else {
        const names = [`${group.events.length} changes`];
        if (leftMarker) names.push(pin ? "including the pinned version" : "including the earlier version");
        if (rightMarker) names.push("including the selected version");
        if (group.events.some(({ row }) => clocks.has(row.version_id))) names.push("including a version whose first parent has a later write time");
        button.setAttribute("aria-label", names.join(", "));
        paintRoles(marks, leftMarker, rightMarker);
      }
    }
    for (const choice of choiceControls) paintEvent(choice, shown);
    count.textContent = `${indices.get(id)} / ${points.length}`;
    count.setAttribute("aria-label", `Change ${indices.get(id)} of ${points.length}`);
    const description = describe(shown.right);
    reason.textContent = [description, shown.right.reason].filter(Boolean).join(" · ");
    const externalPath = external?.version_id === shown.leftID && external.doc_id === shown.right.doc_id ? external.path : null;
    const earlierPath = left?.row.path ?? externalPath;
    const outside = level && earlierPath && !inTimelineScope(earlierPath, level.scope, level.recursive);
    let earlierLabel = "Earlier";
    if (pin) earlierLabel += " · Pinned";
    else if (outside) earlierLabel += " · Outside scope";
    else if (level && shown.leftID && !left) earlierLabel += " · Not on this timeline";
    before.replaceChildren(...showCaption(el, earlierLabel, left, shown.leftID, externalPath));
    after.replaceChildren(...showCaption(el, shown.head ? "Later · Head" : "Later", right, id));
    const flags = [];
    if (shown.right.from?.length) flags.push(`From ${shown.right.from[0]}.`);
    if (shown.right.executable !== undefined) flags.push(shown.right.executable ? "Executable flag set." : "Executable flag cleared.");
    if (shown.clockDiscrepancy) flags.push("The first parent has a later write time.");
    if (shown.otherParents.length) flags.push(`Other parents ${shown.otherParents.map(shortID).join(", ")}.`);
    notes.textContent = flags.join(" ");
    notes.hidden = !flags.length;
  }

  function drawTrack(measured, force = false) {
    if (!force && measured === width) return;
    width = measured;
    if (level) input.classList.toggle("timeline-stacked", stackTimeline(measured));
    const trackWidth = level ? dates.getBoundingClientRect().width : measured;
    const focus = document.activeElement;
    const oldControl = markerControls.find((control) => control.button === focus) ?? (choices.contains(focus) ? choicesFor : null);
    const oldID = focus?.dataset?.version ?? oldControl?.group.events[0].row.version_id;
    closeChoices();
    markerControls = [];
    for (const track of tracks.values()) {
      const controls = groupEvents(track.events, trackWidth, markerSpacing).map(makeMarker);
      track.markers.replaceChildren(...controls.map(({ button }) => button));
      for (const control of controls) markerControls.push(control);
    }
    drawDates(trackWidth);
    paintPair(drag?.preview ? timelinePair(model, drag.preview, pin) : pair);
    markerControls.find((control) => control.ids.has(oldID))?.button.focus({ preventScroll: true });
  }

  function makeMarker(group) {
    const many = group.events.length > 1;
    const attrs = { type: "button", class: many ? "timeline-marker timeline-group" : "timeline-marker" };
    if (many) attrs["aria-expanded"] = "false";
    const marks = many ? roleMarks() : [];
    const clock = group.events.some(({ row }) => clocks.has(row.version_id));
    const flag = clock ? el("span", { class: "timeline-clock-flag", "aria-hidden": "true" }, "!") : null;
    const button = el("button", attrs, marks, many ? String(group.events.length) : null, flag);
    const control = { group, button, marks, ids: new Set(group.events.map(({ row }) => row.version_id)) };
    button.style.left = `${group.position * 100}%`;
    button.addEventListener("click", () => many ? openChoices(control) : chooseEvent(group.events[0].row.version_id));
    return control;
  }

  function drawDates(trackWidth) {
    const ticks = [];
    let lastDay;
    let lastPosition = -Infinity;
    const ticksAt = level ? levelTicks(axis, trackWidth) : points;
    for (const point of ticksAt) {
      if (!level && (lastDay === point.day || (point.position - lastPosition) * trackWidth < (showYear ? 96 : 66))) continue;
      const tick = el("span", { title: point.day }, showYear ? point.day : point.day.slice(0, -5));
      tick.style.left = `${point.position * 100}%`;
      ticks.push(tick);
      lastDay = point.day;
      lastPosition = point.position;
    }
    dates.replaceChildren(...ticks);
  }

  function drawLanes(docID) {
    const { visible, limit } = laneWindow(documents, docID, shownLanes);
    if (shownLanes !== limit) level.onShown(limit);
    shownLanes = limit;
    more.hidden = limit >= documents.length;
    if (drawnLanes === visible.length) return;
    for (const lane of visible.slice(drawnLanes)) {
      const track = addTrack(lane.rows.map((row) => positions.get(row.version_id)), lane);
      tracks.set(lane.docID, track);
      stack.append(track.element);
    }
    if (drawnLanes === 0) stack.scrollTop = level.trackScroll;
    drawnLanes = visible.length;
    drawTrack(measure.getBoundingClientRect().width, true);
  }

  function revealLane(id) {
    const lane = tracks.get(id)?.element;
    if (!lane) return;
    const bounds = stack.getBoundingClientRect();
    const row = lane.getBoundingClientRect();
    const top = bounds.top + (sharedAxis.getBoundingClientRect().height || 0);
    if (row.top < top) stack.scrollTop -= top - row.top;
    else if (row.bottom > bounds.bottom) stack.scrollTop += row.bottom - bounds.bottom;
  }

  function pointAt(clientX) {
    const { rail, events } = dragTrack;
    const rect = rail.getBoundingClientRect();
    const enabled = pin ? events.filter((event) => allowed(event.row.version_id)) : events;
    return rect.width ? nearestEvent(enabled, (clientX - rect.left) / rect.width)?.row.version_id : null;
  }

  function repaintDrag() {
    frame = undefined;
    const selected = pointAt(x);
    if (selected === drag.preview) return;
    drag = dragState(drag, { type: "move", pointer: drag.pointer, selected });
    previewing(true);
    paintPair(timelinePair(model, selected, pin));
  }

  function pointerDown(e, track) {
    if (e.button !== 0 || !e.isPrimary || e.altKey || e.ctrlKey || e.shiftKey || e.metaKey) return;
    suppressClick = false;
    drag = dragState(drag, { type: "start", pointer: e.pointerId });
    dragTrack = track;
    origin = { x: e.clientX, y: e.clientY };
  }

  function pointerMove(e) {
    if (drag?.pointer !== e.pointerId) return;
    const dx = Math.abs(e.clientX - origin.x);
    const dy = Math.abs(e.clientY - origin.y);
    const { rail } = dragTrack;
    if (!rail.hasPointerCapture(e.pointerId)) {
      if (dx < 5 || (e.pointerType === "touch" && dx < dy)) return;
      rail.setPointerCapture(e.pointerId);
    }
    x = e.clientX;
    if (frame === undefined) frame = requestAnimationFrame(repaintDrag);
  }

  function finishPointer(e) {
    if (drag?.pointer !== e.pointerId) return;
    const rail = dragTrack.rail;
    const captured = rail.hasPointerCapture(e.pointerId);
    if (frame !== undefined) cancelAnimationFrame(frame);
    frame = undefined;
    const release = captured && e.type === "pointerup";
    drag = dragState(drag, { type: release ? "release" : "cancel", pointer: e.pointerId, selected: release ? pointAt(e.clientX) : null });
    if (captured) rail.releasePointerCapture(e.pointerId);
    suppressClick = captured;
    if (drag.commit && drag.commit !== pair?.right.version_id) chooseEvent(drag.commit);
    else {
      previewing(false);
      paintPair(pair);
    }
  }

  function cancelPointer() {
    if (drag?.pointer != null) finishPointer({ type: "pointercancel", pointerId: drag.pointer });
  }

  earlier.addEventListener("click", () => move(-1));
  later.addEventListener("click", () => move(1));
  pinButton.addEventListener("click", togglePin);
  if (level) {
    more.addEventListener("click", () => {
      shownLanes += HISTORY_PAGE_SIZE;
      level.onShown(shownLanes);
      drawLanes(pair?.right.doc_id);
      if (more.hidden) later.focus({ preventScroll: true });
    });
    stack.addEventListener("scroll", () => level.onScroll(stack.scrollTop), { passive: true });
  }
  input.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && choicesFor && choices.contains(e.target)) {
      e.preventDefault();
      closeChoices(true);
      return;
    }
    const step = keyAction(e, true, !!e.target.closest("input, textarea, select, [contenteditable=true]"));
    if (step === null) return;
    e.preventDefault();
    move(step);
  });
  window.addEventListener("pointermove", pointerMove);
  window.addEventListener("pointerup", finishPointer);
  window.addEventListener("pointercancel", finishPointer);
  window.addEventListener("blur", cancelPointer);
  const resize = new ResizeObserver(([entry]) => {
    measuredWidth = entry.contentRect.width;
    if (resizeFrame !== undefined) return;
    // Stacking can change the scrollbar and the observed width. Apply it outside the observer notification.
    resizeFrame = requestAnimationFrame(() => {
      resizeFrame = undefined;
      drawTrack(measuredWidth);
    });
  });
  resize.observe(measure);

  return {
    element: input,
    set(next, fixed, earlierVersion) {
      const focused = document.activeElement;
      pair = next;
      pin = fixed;
      external = earlierVersion;
      if (level && next) drawLanes(next.right.doc_id);
      if (width < 0) drawTrack(measure.getBoundingClientRect().width);
      else paintPair(next);
      if (!next) return;
      const id = next.right.version_id;
      if (level) revealLane(next.right.doc_id);
      earlier.setAttribute("aria-disabled", String(timelineStep(model, id, -1, pin) === id));
      later.setAttribute("aria-disabled", String(timelineStep(model, id, 1, pin) === id));
      const disablePin = !pin && (!next.left || !model.complete);
      if ((focused === pinButton && disablePin) || (input.contains(focused) && focused?.disabled)) {
        const marker = markerControls.find((control) => control.ids.has(id))?.button;
        (marker && !marker.disabled ? marker : earlier).focus({ preventScroll: true });
      }
      pinButton.disabled = disablePin;
      pinButton.setAttribute("aria-pressed", String(!!pin));
      pinButton.textContent = pin ? "Unpin" : "Pin left";
    },
    focus() {
      earlier.focus({ preventScroll: true });
    },
    dispose() {
      resize.disconnect();
      if (resizeFrame !== undefined) cancelAnimationFrame(resizeFrame);
      window.removeEventListener("pointermove", pointerMove);
      window.removeEventListener("pointerup", finishPointer);
      window.removeEventListener("pointercancel", finishPointer);
      window.removeEventListener("blur", cancelPointer);
      if (frame !== undefined) cancelAnimationFrame(frame);
      const pointer = drag?.pointer;
      drag = null;
      const rail = dragTrack?.rail;
      if (pointer != null && rail.hasPointerCapture(pointer)) rail.releasePointerCapture(pointer);
    },
  };
}
