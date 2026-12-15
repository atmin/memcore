import { documentEvents, groupEvents, nearestEvent, dragState, keyAction, timelinePair, timelineStep } from "./timeline.js";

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

const shortID = (id) => id.slice(0, 12);
const eventName = (event) => `${event.day}, ${event.time}, ${shortID(event.row.version_id)}`;

function showCaption(el, label, event, id) {
  const name = el("strong", {}, label);
  if (!event) return [name, el("span", { class: "timeline-caption-note mono", title: id ?? "" }, id ? shortID(id) : "No earlier version")];
  return [name, el("span", { class: "timeline-caption-note" },
    el("time", { datetime: event.row.time }, `${event.day}, ${event.time}`), " · ",
    el("code", { title: id }, shortID(id))), el("span", { class: "timeline-caption-path" }, event.row.path)];
}

// mountDocumentTimeline owns the track's controls and pointer preview. Its host supplies the comparison and reads.
export function mountDocumentTimeline(el, model, { choose, togglePin, previewing, describe }) {
  const points = documentEvents(model.versions);
  const positions = new Map(points.map((event) => [event.row.version_id, event]));
  const indices = new Map(points.map((event, index) => [event.row.version_id, index + 1]));
  const clocks = new Set(model.versions.filter((row) => timelinePair(model, row.version_id).clockDiscrepancy).map((row) => row.version_id));
  const showYear = new Set(points.map(({ day }) => day.slice(-4))).size > 1;
  const input = el("section", { class: "timeline-controls", "aria-label": "Document timeline" });
  const dates = el("div", { class: "timeline-dates", "aria-hidden": "true" });
  const segment = el("div", { class: "timeline-segment", "aria-hidden": "true", hidden: "" });
  const markers = el("div", { class: "timeline-markers" });
  const rail = el("div", { class: "timeline-rail", role: "group", "aria-label": "Version markers" }, segment, markers);
  const choices = el("div", { class: "timeline-choices", role: "group", "aria-label": "Changes at this position", hidden: "" });
  const earlier = el("button", { type: "button" }, "Earlier");
  const later = el("button", { type: "button" }, "Later");
  const count = el("span", { class: "timeline-count" });
  const reason = el("span", { class: "timeline-reason" });
  const before = el("div", {});
  const after = el("div", {});
  const pinButton = el("button", { type: "button" }, "Pin left");
  const notes = el("p", { class: "timeline-notes", hidden: "" });
  input.append(dates, rail, choices,
    el("div", { class: "timeline-step" }, el("div", { class: "timeline-buttons" }, earlier, count, later), reason),
    el("div", { class: "timeline-captions" }, el("div", { class: "timeline-caption" }, before, pinButton),
      el("div", { class: "timeline-caption" }, after)), notes);

  let pair;
  let pin;
  let enabled = points;
  let choicesFor;
  let choiceControls = [];
  let markerControls = [];
  let width = -1;
  let drag;
  let origin;
  let frame;
  let x;
  let suppressClick = false;
  const markerSpacing = matchMedia("(pointer: coarse)").matches ? 46 : 36;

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
    segment.hidden = !left || !right;
    if (left && right) {
      segment.style.left = `${Math.min(left.position, right.position) * 100}%`;
      segment.style.width = `${Math.abs(left.position - right.position) * 100}%`;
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
    before.replaceChildren(...showCaption(el, pin ? "Earlier · Pinned" : "Earlier", left, shown.leftID));
    after.replaceChildren(...showCaption(el, shown.head ? "Later · Head" : "Later", right, id));
    const flags = [];
    if (shown.right.from?.length) flags.push(`From ${shown.right.from[0]}.`);
    if (shown.right.executable !== undefined) flags.push(shown.right.executable ? "Executable flag set." : "Executable flag cleared.");
    if (shown.clockDiscrepancy) flags.push("The first parent has a later write time.");
    if (shown.otherParents.length) flags.push(`Other parents ${shown.otherParents.map(shortID).join(", ")}.`);
    notes.textContent = flags.join(" ");
    notes.hidden = !flags.length;
  }

  function drawTrack(measured) {
    if (measured === width) return;
    width = measured;
    const focus = document.activeElement;
    const oldControl = markerControls.find((control) => control.button === focus) ?? (choices.contains(focus) ? choicesFor : null);
    const oldID = focus?.dataset?.version ?? oldControl?.group.events[0].row.version_id;
    closeChoices();
    markerControls = groupEvents(points, width, markerSpacing).map((group) => {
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
    });
    markers.replaceChildren(...markerControls.map(({ button }) => button));
    const ticks = [];
    let lastDay;
    let lastPosition = -Infinity;
    for (const point of points) {
      if (lastDay === point.day || (point.position - lastPosition) * width < (showYear ? 96 : 66)) continue;
      const tick = el("span", { title: point.day }, showYear ? point.day : point.day.slice(0, -5));
      tick.style.left = `${point.position * 100}%`;
      ticks.push(tick);
      lastDay = point.day;
      lastPosition = point.position;
    }
    dates.replaceChildren(...ticks);
    paintPair(drag?.preview ? timelinePair(model, drag.preview, pin) : pair);
    markerControls.find((control) => control.ids.has(oldID))?.button.focus({ preventScroll: true });
  }

  function pointAt(clientX) {
    const rect = rail.getBoundingClientRect();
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

  function pointerDown(e) {
    if (e.button !== 0 || !e.isPrimary || e.altKey || e.ctrlKey || e.shiftKey || e.metaKey) return;
    suppressClick = false;
    drag = dragState(drag, { type: "start", pointer: e.pointerId });
    origin = { x: e.clientX, y: e.clientY };
  }

  function pointerMove(e) {
    if (drag?.pointer !== e.pointerId) return;
    const dx = Math.abs(e.clientX - origin.x);
    const dy = Math.abs(e.clientY - origin.y);
    if (!rail.hasPointerCapture(e.pointerId)) {
      if (dx < 5 || (e.pointerType === "touch" && dx < dy)) return;
      rail.setPointerCapture(e.pointerId);
    }
    x = e.clientX;
    if (frame === undefined) frame = requestAnimationFrame(repaintDrag);
  }

  function finishPointer(e) {
    if (drag?.pointer !== e.pointerId) return;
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
  rail.addEventListener("pointerdown", pointerDown);
  window.addEventListener("pointermove", pointerMove);
  window.addEventListener("pointerup", finishPointer);
  window.addEventListener("pointercancel", finishPointer);
  window.addEventListener("blur", cancelPointer);
  rail.addEventListener("lostpointercapture", (e) => {
    if (e.target === rail) finishPointer(e);
  });
  rail.addEventListener("click", (e) => {
    if (!suppressClick || !e.detail) return;
    suppressClick = false;
    e.preventDefault();
    e.stopPropagation();
  }, true);
  const resize = new ResizeObserver(([entry]) => drawTrack(entry.contentRect.width));
  resize.observe(rail);

  return {
    element: input,
    set(next, fixed) {
      const focused = document.activeElement;
      pair = next;
      if (pin !== fixed) {
        pin = fixed;
        enabled = pin ? points.filter((event) => allowed(event.row.version_id)) : points;
      }
      if (width < 0) drawTrack(rail.getBoundingClientRect().width);
      else paintPair(next);
      if (!next) return;
      const id = next.right.version_id;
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
      window.removeEventListener("pointermove", pointerMove);
      window.removeEventListener("pointerup", finishPointer);
      window.removeEventListener("pointercancel", finishPointer);
      window.removeEventListener("blur", cancelPointer);
      if (frame !== undefined) cancelAnimationFrame(frame);
      const pointer = drag?.pointer;
      drag = null;
      if (pointer != null && rail.hasPointerCapture(pointer)) rail.releasePointerCapture(pointer);
    },
  };
}
