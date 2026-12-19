import { test } from "node:test";
import assert from "node:assert/strict";
import { timelineModel, timelinePair, timelinePin, timelineStep, documentEvents, groupEvents, nearestEvent, dragState, keyAction, entryFor, stillSelected, levelPath, inTimelineScope, levelAxis, levelTicks, levelLanes, laneWindow, stackTimeline, timelineQuery } from "../static/timeline.js";
import { mountDocumentTimeline, mountLevelTimeline } from "../static/timeline-view.js";
import { mountHistory } from "../static/history-view.js";

const memory = "a".repeat(32);
const plan = "b".repeat(32);
const reused = "c".repeat(32);
const oldPath = "work/app/memories/release.md";
const newPath = "work/memories/release.md";
const planPath = "work/plans/staging.md";
const id = (n) => n.toString(16).padStart(64, "0");
const on = (day) => `2026-12-${day}T12:00:00Z`;

function version(n, doc_id, time, path, parents = []) {
  return Object.freeze({ version_id: id(n), doc_id, time, path, parents: Object.freeze(parents.map(id)) });
}

test("the December scope follows the memory's parent across an interleaved forget and a move", () => {
  const first = version(1, memory, on(11), oldPath);
  const move = version(3, memory, on(13), newPath, [1]);
  const edit = version(4, memory, on(14), newPath, [3]);
  const firstPlan = version(2, plan, on(11), planPath);
  const forget = version(5, plan, on(12), planPath, [2]);
  const replacement = version(6, reused, on(14), oldPath);
  const rows = Object.freeze([edit, replacement, move, forget, first, firstPlan]);
  const scope = timelineModel(rows, false);

  assert.deepEqual(scope.versions, [firstPlan, first, forget, move, replacement, edit]);
  assert.deepEqual(rows, [edit, replacement, move, forget, first, firstPlan]);
  assert.deepEqual([...scope.documents.keys()].sort(), [memory, plan, reused]);
  assert.deepEqual(scope.documents.get(memory), [first, move, edit]);
  assert.deepEqual(scope.documents.get(plan), [firstPlan, forget]);
  assert.deepEqual(scope.documents.get(reused), [replacement]);
  for (const [name, selected, earlier, state] of [
    ["move across levels", move, first, "known"],
    ["forget the plan", forget, firstPlan, "known"],
    ["first version at a reused path", replacement, null, "none"],
  ]) {
    const pair = timelinePair(scope, selected.version_id);
    assert.equal(pair.right, selected, name);
    assert.equal(pair.left, earlier, name);
    assert.equal(pair.leftID, earlier?.version_id ?? null, name);
    assert.equal(pair.leftState, state, name);
  }
  assert.equal(timelinePair(scope, edit.version_id).head, null);
  assert.equal(timelinePair(scope, edit.version_id.slice(0, 12)), null);

  const narrow = timelineModel(Object.freeze([edit, move, forget]), false);
  const pair = timelinePair(narrow, move.version_id);
  assert.equal(pair.leftID, first.version_id);
  assert.equal(pair.left, null);
  assert.equal(pair.leftState, "unlisted");
  assert.equal(pair.right, move);
});

test("ordering reverses the server order with full precision and keeps a clock discrepancy", () => {
  const a = version(5, memory, "2026-12-11T12:00:00.000000001Z", oldPath);
  const b = version(9, plan, a.time, planPath);
  const c = version(7, memory, "2026-12-11T12:00:00.000000002Z", oldPath, [5]);
  const d = version(8, memory, a.time, oldPath, [7]);
  const scopeRows = Object.freeze([c, a, d, b]);
  const documentRows = Object.freeze([d, c, a]);

  assert.deepEqual(timelineModel(scopeRows, false).versions, [b, d, a, c]);
  assert.deepEqual(scopeRows, [c, a, d, b]);
  const model = timelineModel(documentRows, true);
  assert.deepEqual(model.versions, [a, c, d]);
  assert.deepEqual(documentRows, [d, c, a]);
  const reversed = timelinePair(model, d.version_id);
  assert.equal(reversed.left.time, c.time);
  assert.equal(reversed.right.time, d.time);
  assert.equal(reversed.clockDiscrepancy, true);
  const pinned = timelinePair(model, d.version_id, timelinePin(model, c.version_id));
  assert.equal(pinned.left, a);
  assert.equal(pinned.clockDiscrepancy, true, "The first parent still has a later time.");
  assert.equal(timelinePair(model, c.version_id).clockDiscrepancy, false);

  const equal = version(10, memory, c.time, newPath, [7]);
  assert.equal(timelinePair(timelineModel([equal, c, a], true), equal.version_id).clockDiscrepancy, false);
});

test("merges keep the first stored parent and complete documents identify every head", () => {
  const base = version(1, memory, on(11), oldPath);
  const left = version(3, memory, on(13), oldPath, [1]);
  const right = version(4, memory, on(13), oldPath, [1]);
  const otherHead = version(6, memory, on(14), oldPath, [1]);
  const merge = version(7, memory, on(14), newPath, [2, 3, 4]);
  const model = timelineModel([otherHead, merge, left, right, base], true);
  const pair = timelinePair(model, merge.version_id);

  assert.equal(pair.leftID, id(2));
  assert.equal(pair.left, null);
  assert.equal(pair.leftState, "missing");
  assert.deepEqual(pair.otherParents, [left.version_id, right.version_id]);
  assert.deepEqual(merge.parents, [id(2), id(3), id(4)]);
  for (const [name, selected, head] of [
    ["merge head", merge, true],
    ["independent head", otherHead, true],
    ["side before the merge", left, false],
    ["first version", base, false],
  ]) {
    assert.equal(timelinePair(model, selected.version_id).head, head, name);
  }
  for (const [name, history, selected] of [
    ["unknown first parent", model, merge],
    ["no first parent", model, base],
    ["incomplete scope", timelineModel([left, base], false), left],
  ]) {
    assert.equal(timelinePin(history, selected.version_id), null, name);
  }

  const marked = { ...merge, missing_parent: true };
  for (const [name, firstParent, state] of [
    ["scope may omit a first parent even when another parent is missing", null, "unlisted"],
    ["scope can know the first parent with the same missing parent mark", version(2, memory, on(12), oldPath, [1]), "known"],
    ["a different document cannot provide the earlier text", version(2, plan, on(12), planPath), "mismatch"],
  ]) {
    const rows = firstParent ? [marked, firstParent] : [marked];
    const scope = timelineModel(rows, false);
    const picked = timelinePair(scope, marked.version_id);
    assert.equal(picked.right, marked, name);
    assert.equal(picked.leftState, state, name);
    assert.equal(picked.leftID, id(2), name);
    assert.equal(picked.left, state === "known" ? firstParent : null, name);
    if (state === "mismatch") assert.equal(timelinePin(timelineModel(rows, true), marked.version_id), null, name);
  }
});

test("pinning follows known ancestry and skips disabled changes", () => {
  const first = version(1, memory, on(11), oldPath);
  const pin = version(2, memory, on(13), oldPath, [1]);
  const active = version(3, memory, on(13), newPath, [2]);
  const sibling = version(4, memory, on(14), oldPath, [1]);
  const gap = version(5, memory, on(14), newPath, [22]);
  const later = version(6, memory, on(14), newPath, [3, 4]);
  const siblingHead = version(7, memory, "2026-12-14T16:00:00Z", oldPath, [1]);
  const rows = Object.freeze([siblingHead, later, gap, sibling, active, pin, first]);
  const model = timelineModel(rows, true);
  const pinned = timelinePin(model, active.version_id);
  assert.equal(pinned.id, pin.version_id);
  assert.deepEqual(pinned.enabled, new Set([active.version_id, later.version_id]));
  assert.deepEqual(timelinePin(model, later.version_id, pin.version_id), pinned, "Restore the earlier pin after stepping.");
  assert.equal(timelinePin(model, siblingHead.version_id, pin.version_id), null, "The restored right version must descend from the pin.");
  assert.equal(timelinePin(model, later.version_id, id(99)), null, "The restored pin must still be known.");
  assert.equal(timelinePair(model, siblingHead.version_id).head, true);
  for (const [name, selected, allowed, earlier] of [
    ["selected child", active, true, pin],
    ["merge descendant", later, true, pin],
    ["ancestor of pin", first, false, null],
    ["pin itself", pin, false, null],
    ["merged sibling", sibling, false, null],
    ["unmerged sibling head", siblingHead, false, null],
    ["missing link", gap, false, null],
  ]) {
    const pair = timelinePair(model, selected.version_id, pinned);
    assert.equal(pair !== null, allowed, name);
    if (allowed) assert.equal(pair.left, earlier, name);
  }
  for (const [name, selected, step, mode, expected] of [
    ["skip disabled rows forward", active, 1, pinned, later],
    ["skip disabled rows backward", later, -1, pinned, active],
    ["stop before the disabled sibling head", later, 1, pinned, later],
    ["stop at the first descendant", active, -1, pinned, active],
    ["unpin enables the sibling", active, 1, null, sibling],
  ]) {
    assert.equal(timelineStep(model, selected.version_id, step, mode), expected.version_id, name);
  }

  const scope = timelineModel(rows, false);
  for (const [name, history, fixed] of [
    ["unpin uses the first parent", model, null],
    ["leaving Document clears the pin", scope, pinned],
  ]) {
    assert.equal(timelinePair(history, later.version_id, fixed).left, active, name);
  }
});

test("the document track keeps order across reversed and equal local times", () => {
  const first = version(1, memory, "2026-10-25T01:30:00Z", oldPath);
  const second = version(2, memory, "2026-10-25T00:30:00Z", newPath, [1]);
  const last = version(3, memory, "2026-10-25T01:45:00Z", newPath, [2]);
  const rows = timelineModel([last, second, first], true).versions;
  const events = documentEvents(rows, "Europe/Sofia");
  assert.deepEqual(events, [
    { row: first, day: "25 Oct 2026", time: "03:30", position: 0 },
    { row: second, day: "25 Oct 2026", time: "03:30", position: 0.5 },
    { row: last, day: "25 Oct 2026", time: "03:45", position: 1 },
  ]);
  assert.equal(documentEvents([first], "Europe/Sofia")[0].position, 0.5);
  assert.deepEqual(documentEvents([]), []);
});

test("a narrow track groups crowded dots and a drag can still reach individual changes", () => {
  const rows = Array.from({ length: 5 }, (_, i) => version(i + 1, memory, on(11), oldPath));
  const events = documentEvents(rows, "Europe/Sofia");
  assert.deepEqual(groupEvents(events, 72).map((group) => group.events), [events.slice(0, 2), events.slice(2)]);
  assert.deepEqual(groupEvents(events, 180).map((group) => group.events), events.map((e) => [e]));
  assert.deepEqual(groupEvents(events, 0).map((group) => group.events), [events]);
  for (const [name, x, expected] of [
    ["before the track", -0.5, 0], ["the nearest change", 0.69, 3], ["after the track", 1.5, 4],
  ]) {
    assert.equal(nearestEvent(events, x), events[expected], name);
  }
  const enabled = [events[1], events[3]];
  assert.equal(nearestEvent(enabled, 0), events[1]);
  assert.equal(nearestEvent(enabled, 0.6), events[3]);
  assert.equal(nearestEvent([], 0.5), null);
});

test("drag previews never commit until the active pointer releases", () => {
  const start = dragState(null, { type: "start", pointer: 5 });
  assert.deepEqual(start, { pointer: 5, preview: null, commit: null });
  const moving = dragState(start, { type: "move", pointer: 5, selected: id(2) });
  assert.deepEqual(moving, { pointer: 5, preview: id(2), commit: null });
  assert.equal(dragState(moving, { type: "release", pointer: 6 }), moving);
  assert.deepEqual(dragState(moving, { type: "release", pointer: 5, selected: id(3) }), { pointer: null, preview: null, commit: id(3) });
  assert.deepEqual(dragState(moving, { type: "cancel", pointer: 5 }), { pointer: null, preview: null, commit: null });
});

test("only plain Left and Right inside the active track step through versions", () => {
  for (const [name, e, active, editable, step] of [
    ["earlier", { key: "ArrowLeft" }, true, false, -1],
    ["later", { key: "ArrowRight" }, true, false, 1],
    ["comparison", { key: "ArrowDown" }, true, false, null],
    ["outside the timeline", { key: "ArrowRight" }, false, false, null],
    ["an input", { key: "ArrowLeft" }, true, true, null],
    ["a browser shortcut", { key: "ArrowRight", metaKey: true }, true, false, null],
    ["a key handled by a menu", { key: "ArrowRight", defaultPrevented: true }, true, false, null],
  ]) {
    assert.equal(keyAction(e, active, editable), step, name);
  }
});

test("browser entries keep list and timeline context without storing any text", () => {
  const state = {
    view: "timeline", mode: "document", selected: id(3), activeDoc: memory,
    originScope: "work/memories", originSelected: id(2), recursive: true, shown: 100,
    tab: "version", pin: id(1), fromScope: true, scroll: 380,
    trackScroll: 0, originShown: 150, originScroll: 220, originTrackScroll: 90, documentShown: 100, entry: 3,
  };
  const entry = entryFor({ ...state, text: "private", rows: ["private"], address: "a different route" }, 380);
  assert.deepEqual(entry, state);
  assert.deepEqual(entryFor(JSON.parse(JSON.stringify(entry)), 380), state);
  assert.deepEqual(entryFor({ ...state, view: "list" }, 400), { ...state, view: "list", pin: null, scroll: 400 });
  assert.equal(entryFor({ ...state, mode: "level", originScope: "" }, 0).originScope, "");
  assert.equal(entryFor({ ...state, mode: "level" }, 0).pin, null);
});

test("canonical levels keep escaped components and drop the kind path", () => {
  for (const [path, level] of [
    ["memories/fact.md", ""], ["conventions.md", ""], ["work/glossary.md", "work"],
    ["+bin/notes/topic/idea.md", "+bin"], ["work/+notes/memories/topic/README.md", "work/+notes"],
    ["work/+bin/skills/check/scripts/lint.sh", "work/+bin"], ["work/+README.md/conventions.md", "work/+README.md"],
    ["work/README.md", null], ["/memories/fact.md", null], ["work//notes/a.md", null],
  ]) assert.equal(levelPath(path), level, path);
  for (const [path, scope, recursive, want] of [
    ["memories/fact.md", "", false, true], ["work/memories/fact.md", "", false, false],
    ["work/memories/fact.md", "", true, true], ["work/child/memories/fact.md", "work", false, false],
    ["work/child/memories/fact.md", "work", true, true], ["workbench/memories/fact.md", "work", true, false],
    ["work/notes/ideas/sub/fact.md", "work/notes/ideas", false, true],
    ["work/notes/ideas-other/fact.md", "work/notes/ideas", false, false],
  ]) assert.equal(inTimelineScope(path, scope, recursive), want, `${path} in ${scope}`);
});

test("a move out keeps its old lane path and a reused name keeps separate lanes", () => {
  const first = version(1, memory, on(11), "work/notes/ideas/release.md");
  const move = { ...version(3, memory, on(14), "elsewhere/notes/release.md", [1]), from: [first.path] };
  const other = version(2, reused, on(13), "work/notes/ideas/deep/release.md");
  const origin = version(4, plan, on(11), "elsewhere/plans/release.md");
  const movedIn = { ...version(5, plan, on(14), "work/notes/ideas/release-plan.md", [4]), from: [origin.path] };
  const model = timelineModel([move, movedIn, other, first], false);
  const lanes = levelLanes(model, "work/notes/ideas", false);
  assert.deepEqual(new Map(lanes.map((lane) => [lane.docID, lane.path])), new Map([[memory, first.path], [reused, other.path], [plan, movedIn.path]]));
  assert.equal(timelinePair(model, move.version_id).right.path, move.path);
  assert.equal(timelinePair(model, move.version_id).left.path, first.path);
  assert.equal(timelinePair(model, movedIn.version_id).leftID, origin.version_id);
  assert.equal(timelinePair(model, movedIn.version_id).left, null);
});

test("the level has one local calendar axis with stable collisions and sensible ticks", () => {
  const zone = "Europe/Sofia";
  const a = version(1, memory, "2026-10-24T20:55:00Z", oldPath);
  const b = version(2, plan, "2026-10-24T21:15:00Z", planPath);
  const c = version(3, memory, "2026-10-25T00:30:00Z", oldPath, [1]);
  const d = version(4, memory, "2026-10-25T01:30:00Z", oldPath, [3]);
  const e = version(5, plan, "2026-10-26T22:30:00Z", planPath, [2]);
  const axis = levelAxis([a, b, c, d, e], zone);
  assert.deepEqual(axis.events.map(({ day, time, position }) => [day, time, position]), [
    ["24 Oct 2026", "23:55", 0], ["25 Oct 2026", "00:15", 1 / 3], ["25 Oct 2026", "03:30", 1 / 3],
    ["25 Oct 2026", "03:30", 1 / 3], ["27 Oct 2026", "00:30", 1],
  ]);
  assert.deepEqual(levelTicks(axis, 1000).map(({ day }) => day), ["24 Oct 2026", "25 Oct 2026", "26 Oct 2026", "27 Oct 2026"]);
  assert.deepEqual(levelTicks(axis, 140).map(({ day }) => day), ["24 Oct 2026", "27 Oct 2026"]);
  assert.deepEqual(groupEvents(axis.events.filter(({ row }) => row.doc_id === memory), 1000).at(-1).events.map(({ row }) => row), [c, d]);
  const model = timelineModel([e, d, c, b, a], false);
  assert.equal(timelineStep(model, c.version_id, 1), d.version_id);
  assert.equal(timelineStep(model, d.version_id, 1), e.version_id);
  const sameDay = levelAxis([b, d], zone);
  assert.deepEqual(sameDay.events.map(({ position }) => position), [0.5, 0.5]);
  assert.deepEqual(levelTicks(sameDay, 500), [{ day: "25 Oct 2026", position: 0.5 }]);
  assert.deepEqual(levelTicks(levelAxis([], zone), 500), []);
  const acrossYear = levelAxis([
    version(7, memory, "2026-12-20T12:00:00Z", oldPath), version(8, memory, "2027-01-08T12:00:00Z", oldPath),
  ], zone);
  const ticks = levelTicks(acrossYear, 860);
  assert.equal(ticks.at(-1).day, "8 Jan 2027");
  assert.ok((ticks.at(-1).position - ticks.at(-2).position) * 860 >= 96, "A full date must fit in the last gap.");
});

test("level rows page by document and reveal the selected lane", () => {
  const lanes = Array.from({ length: 121 }, (_, i) => ({ docID: `doc${i}`, path: `root/notes/${"long-path-".repeat(16)}${i}.md` }));
  assert.deepEqual(laneWindow(lanes, "doc0", 50), { visible: lanes.slice(0, 50), limit: 50 });
  assert.deepEqual(laneWindow(lanes, "doc92", 50), { visible: lanes.slice(0, 100), limit: 100 });
  assert.deepEqual(laneWindow(lanes, "doc12", 150), { visible: lanes, limit: 150 });
  assert.equal(stackTimeline(719.9), true);
  assert.equal(stackTimeline(720), false);
});

test("timeline queries follow the active mode across stored browser entries", () => {
  const fields = { view: "timeline", mode: "level", selected: id(3), activeDoc: memory, originScope: "work/notes/ideas", originSelected: id(3) };
  const scope = entryFor(fields);
  const doc = entryFor({ ...scope, mode: "document", selected: id(4), recursive: true });
  assert.deepEqual(timelineQuery(JSON.parse(JSON.stringify(scope))), { key: "scope", query: "?scope=work%2Fnotes%2Fideas" });
  assert.deepEqual(timelineQuery(JSON.parse(JSON.stringify(doc))), { key: "document", query: "?doc=" + memory });
  assert.deepEqual(timelineQuery(entryFor({ ...doc, mode: "level", originScope: "" })), { key: "scope", query: "?scope=&recursive=1" });
  assert.equal(timelineQuery(entryFor({ mode: "document" })), null);
});

test("only the current pair and view can receive a success or a failure", async () => {
  const controller = new AbortController();
  const old = { leftID: id(1), rightID: id(2), view: "timeline", mode: "document", role: "parent", signal: controller.signal };
  const fresh = { ...old, rightID: id(3), leftID: id(2), signal: new AbortController().signal };
  assert.equal(stillSelected(old, old), true);
  assert.equal(stillSelected({ ...old, error: "The body has not arrived." }, old), true);
  let release;
  const late = new Promise((resolve) => { release = resolve; }).then((error) => stillSelected({ ...old, error }, fresh));
  release("The old reply failed.");
  assert.equal(await late, false);
  assert.equal(stillSelected(fresh, { ...fresh, leftID: id(1), role: "pin" }), false);
  assert.equal(stillSelected(fresh, { ...fresh, view: "list" }), false);
  controller.abort();
  assert.equal(stillSelected(old, old), false);
});

test("the saved pin is revalidated against the selected branch after a reload", () => {
  const base = version(1, memory, on(11), oldPath);
  const pinned = version(2, memory, on(12), oldPath, [1]);
  const descends = version(3, memory, on(13), oldPath, [2]);
  const sibling = version(4, memory, on(14), oldPath, [1]);
  for (const [name, rows, selected, want] of [
    ["the pinned branch is still known", [descends, pinned, base], descends, pinned.version_id],
    ["the restored selection is a sibling", [sibling, descends, pinned, base], sibling, null],
    ["the link to the pin is missing", [descends, base], descends, null],
  ]) {
    const saved = entryFor({ view: "timeline", selected: selected.version_id, pin: pinned.version_id });
    const entry = entryFor(JSON.parse(JSON.stringify(saved)));
    const fixed = timelinePin(timelineModel(rows, true), entry.selected, entry.pin);
    assert.equal(fixed?.id ?? null, want, name);
  }
});

// The fake supplies only elements, events, focus and a measured track. Browser checks cover actual layout.
function timelineDOM(t, width = 900) {
  const globals = {};
  const doc = { activeElement: null };
  const win = Object.assign(new EventTarget(), { scrollY: 0, scrollTo() {} });
  const frames = new Map();
  const cleanups = [];
  let observed;
  let nextFrame = 0;
  function set(name, value) {
    if (!Object.hasOwn(globals, name)) globals[name] = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  t.after(() => {
    for (const cleanup of cleanups) cleanup();
    for (const [name, original] of Object.entries(globals)) {
      if (original) Object.defineProperty(globalThis, name, original);
      else delete globalThis[name];
    }
  });
  set("document", doc);
  set("window", win);
  set("matchMedia", () => Object.assign(new EventTarget(), { matches: false }));
  set("ResizeObserver", class {
    constructor(callback) { this.callback = callback; }
    observe() { observed = this.callback; }
    disconnect() { observed = null; }
  });
  set("requestAnimationFrame", (callback) => { frames.set(++nextFrame, callback); return nextFrame; });
  set("cancelAnimationFrame", (id) => frames.delete(id));
  class Element extends EventTarget {
    constructor(tag, attrs, kids) {
      super();
      this.tag = tag;
      this.attrs = { ...attrs };
      this.nodes = [];
      this.style = {};
      this.dataset = { version: attrs?.["data-version"] };
      this.hidden = Object.hasOwn(this.attrs, "hidden");
      this.classList = new Set((attrs?.class || "").split(" "));
      this.classList.toggle = (name, value) => value ? this.classList.add(name) : this.classList.delete(name);
      this.append(...kids);
    }
    append(...kids) {
      for (const kid of kids.flat().filter((child) => child != null)) {
        if (kid instanceof Element) {
          if (kid.parentElement) {
            if (kid.contains(doc.activeElement)) doc.activeElement = null;
            kid.parentElement.nodes = kid.parentElement.nodes.filter((node) => node !== kid);
          }
          kid.parentElement = this;
        }
        this.nodes.push(kid);
      }
    }
    replaceChildren(...kids) {
      for (const child of this.children) {
        if (child.contains(doc.activeElement)) doc.activeElement = null;
        child.parentElement = null;
      }
      this.nodes = [];
      this.append(...kids.map((kid) => kid === null ? "null" : kid));
    }
    get children() { return this.nodes.filter((node) => node instanceof Element); }
    get textContent() { return this.nodes.map((node) => node instanceof Element ? node.textContent : node).join(""); }
    set textContent(text) { this.replaceChildren(text); }
    contains(other) { return this === other || this.children.some((node) => node.contains(other)); }
    setAttribute(name, value) { this.attrs[name] = value; }
    focus() { if (!this.disabled) doc.activeElement = this; }
    scrollIntoView() {}
    getBoundingClientRect() { return { left: 0, width }; }
    setPointerCapture(pointer) { this.pointer = pointer; }
    hasPointerCapture(pointer) { return pointer === this.pointer; }
    releasePointerCapture() { this.pointer = null; }
  }
  const el = (tag, attrs, ...kids) => new Element(tag, attrs, kids);
  const all = (node) => [node, ...node.children.flatMap(all)];
  const findClass = (node, name) => all(node).find((child) => child.classList.has(name));
  const button = (node, label) => all(node).find((child) => child.tag === "button" && child.textContent === label);
  const fire = (node, name, values) => node.dispatchEvent(Object.assign(new Event(name, { cancelable: true }), values));
  const resize = (next) => {
    width = next;
    observed([{ contentRect: { width } }]);
  };
  function drawFrame() {
    const callbacks = [...frames.values()];
    frames.clear();
    for (const callback of callbacks) callback();
  }
  return { set, el, doc, win, all, findClass, button, fire, frames, cleanups, resize, drawFrame };
}

const timelineActions = { choose() {}, togglePin() {}, previewing() {}, describe: () => "Revision" };

test("markers flag reversed clocks and show every year when the track crosses a year", (t) => {
  const { el, all, findClass, cleanups } = timelineDOM(t);
  const before = version(1, memory, "2026-12-29T12:00:00Z", oldPath);
  const late = version(2, memory, "2027-01-03T12:00:00Z", oldPath, [1]);
  const reversed = version(3, memory, "2026-12-31T12:00:00Z", oldPath, [2]);
  const right = version(4, memory, reversed.time, oldPath, [3]);
  const model = timelineModel([right, reversed, late, before], true);
  const view = mountDocumentTimeline(el, model, timelineActions);
  cleanups.push(view.dispose);
  view.set(timelinePair(model, right.version_id), null);
  const markers = all(view.element).filter((node) => node.classList.has("timeline-marker"));
  assert.match(markers[2].attrs["aria-label"], /first parent has a later write time/i);
  assert.doesNotMatch(markers[1].attrs["aria-label"], /first parent has a later write time/i);
  const localDays = [...new Set(documentEvents(model.versions).map(({ day }) => day))];
  assert.deepEqual(findClass(view.element, "timeline-dates").children.map((node) => node.textContent), localDays);
});

test("a count and its choices distinguish both versions and unpinning keeps focus in the timeline", (t) => {
  const { el, button, doc, fire, all, findClass, cleanups } = timelineDOM(t, 35);
  const first = version(2, memory, on(11), oldPath);
  const next = version(3, memory, on(13), oldPath, [2]);
  const merge = version(4, memory, on(14), oldPath, [1, 3]);
  const model = timelineModel([merge, next, first], true);
  const view = mountDocumentTimeline(el, model, timelineActions);
  cleanups.push(view.dispose);
  const pin = timelinePin(model, next.version_id);
  view.set(timelinePair(model, merge.version_id, pin), pin);
  const group = findClass(view.element, "timeline-group");
  assert.match(group.attrs["aria-label"], /including the pinned version/);
  assert.match(group.attrs["aria-label"], /including the selected version/);
  assert.equal(findClass(group, "timeline-role-earlier").hidden, false);
  assert.equal(findClass(group, "timeline-role-selected").hidden, false);
  fire(group, "click");
  const choices = findClass(view.element, "timeline-choices");
  const pick = (row) => all(choices).find((node) => node.dataset.version === row.version_id);
  assert.match(pick(first).attrs["aria-label"], /Pinned version/);
  assert.match(pick(merge).attrs["aria-label"], /Selected version/);
  const unpin = button(view.element, "Unpin");
  unpin.focus();
  view.set(timelinePair(model, merge.version_id), null);
  assert.equal(unpin.disabled, true);
  assert.ok(view.element.contains(doc.activeElement) && !doc.activeElement.disabled);
});

test("resizing Level groups real changes and a choice selects its version", (t) => {
  const { el, all, findClass, fire, doc, resize, drawFrame, cleanups } = timelineDOM(t);
  const rows = [
    { ...version(3, memory, on(19), newPath, [2]), version_id: "c".repeat(64), parents: ["b".repeat(64)] },
    { ...version(2, memory, on(13), newPath, [1]), version_id: "b".repeat(64), parents: ["a".repeat(64)] },
    { ...version(1, memory, on(11), newPath), version_id: "a".repeat(64) },
  ];
  const model = timelineModel(rows, false);
  const chosen = [];
  const view = mountLevelTimeline(el, model, { ...timelineActions, choose(row) {
    chosen.push(row.version_id);
    view.set(timelinePair(model, row.version_id), null);
  } }, { scope: "work", recursive: false, onShown() {}, onScroll() {} });
  cleanups.push(view.dispose);
  const markers = () => all(view.element).filter((node) => node.classList.has("timeline-marker"));
  const current = () => markers().find((node) => node.attrs["aria-current"] === "true");
  view.set(timelinePair(model, rows[2].version_id), null);
  assert.equal(markers().length, 3);
  current().focus();
  resize(120);
  assert.equal(markers().length, 3, "The resize callback defers DOM changes.");
  drawFrame();
  assert.equal(markers().length, 2);
  assert.equal(current(), doc.activeElement);
  assert.equal(current().classList.has("timeline-group"), true);
  assert.equal(view.element.classList.has("timeline-stacked"), true);
  assert.equal(findClass(view.element, "timeline-count").textContent, "1 / 3");
  fire(current(), "click");
  const choices = findClass(view.element, "timeline-choices");
  const times = levelAxis(rows).events.map(({ time }) => time);
  assert.deepEqual(choices.children.map((node) => node.dataset.version), [rows[2].version_id, rows[1].version_id]);
  choices.children.forEach((node, at) => assert.ok(node.textContent.includes(`${times[at]}, ${node.dataset.version.slice(0, 12)}`)));
  fire(choices.children[1], "click");
  assert.deepEqual(chosen, [rows[1].version_id]);
  assert.equal(choices.hidden, true);
  assert.equal(findClass(view.element, "timeline-count").textContent, "2 / 3");
  resize(720);
  drawFrame();
  assert.equal(markers().length, 3);
  assert.equal(view.element.classList.has("timeline-stacked"), false);
  assert.match(current().attrs["aria-label"], /bbbbbbbbbbbb/);
});

function recordDiff(main) {
  const pairs = [];
  let active;
  function showDiff(slot, pair) {
    assert.ok(main.contains(slot));
    assert.ok(slot.classList.has("wiki-diff"));
    assert.deepEqual(slot.nodes, []);
    assert.equal(active, undefined, "dispose the previous comparison before mounting another");
    pairs.push(pair);
    active = slot;
    const view = { dispose() {
      assert.equal(this, view);
      assert.equal(active, slot);
      assert.ok(main.contains(slot), "dispose before replacing the slot");
      active = undefined;
    } };
    return view;
  }
  return { pairs, showDiff, get active() { return active; } };
}

test("a view switch retries failed reads and repeated selection keeps the mounted comparison", async (t) => {
  const { el, set, fire, button, findClass, win, frames } = timelineDOM(t);
  const first = version(1, memory, on(11), oldPath);
  const second = version(2, memory, on(13), oldPath, [1]);
  const pathname = `/-/history/doc/${memory}`;
  const location = { pathname };
  const replacements = [];
  const history = { state: null, replaceState(value, title, route) { this.state = value; replacements.push(route); } };
  set("location", location);
  set("history", history);
  const attempts = new Map();
  set("fetch", async (url) => {
    if (url.includes("?doc=")) return { ok: true, json: () => ({ rows: [second, first], can_recurse: false }) };
    const key = new URL(url, "http://local").searchParams.get("id");
    attempts.set(key, (attempts.get(key) || 0) + 1);
    if (attempts.get(key) === 1) return { ok: false, status: 503, text: () => "Retry after a transient failure." };
    const row = key === second.version_id ? second : first;
    return { ok: true, json: () => ({ ...row, state: "readable", text: key }) };
  });
  const main = el("main", {});
  const viewer = recordDiff(main);
  const settle = () => new Promise(setImmediate);
  mountHistory({ main, el, showDiff: viewer.showDiff, crumbs() {}, permalink() {}, reveal() {} });
  await settle();
  assert.match(findClass(main, "history-preview").textContent, /transient failure/);
  fire(button(main, "Timeline"), "click");
  await settle();
  assert.equal(attempts.get(second.version_id), 2);
  assert.match(findClass(main, "history-preview").textContent, /transient failure/);
  fire(button(main, "Pin left"), "click");
  await settle();
  assert.equal(attempts.get(first.version_id), 2);
  const mounted = viewer.active;
  assert.ok(mounted);
  fire(findClass(main, "timeline-right"), "click");
  assert.equal(viewer.active, mounted);
  assert.equal(viewer.pairs.length, 1);
  fire(button(main, "Unpin"), "click");
  const unpinned = viewer.active;
  const beforeDrag = viewer.pairs.length;
  const rail = findClass(main, "timeline-rail");
  const pointer = { pointerId: 5, button: 0, isPrimary: true, clientY: 0 };
  fire(rail, "pointerdown", { ...pointer, clientX: 760 });
  fire(win, "pointermove", { ...pointer, clientX: 0 });
  for (const callback of frames.values()) callback();
  frames.clear();
  assert.equal(findClass(main, "history-preview").hidden, true);
  assert.equal(findClass(main, "timeline-count").textContent, "1 / 2");
  fire(win, "pointercancel", pointer);
  assert.equal(findClass(main, "history-preview").hidden, false);
  assert.equal(findClass(main, "timeline-count").textContent, "2 / 2");
  assert.equal(viewer.active, unpinned);
  assert.equal(viewer.pairs.length, beforeDrag);
  assert.equal(location.pathname, pathname);
  assert.ok(replacements.every((route) => route === undefined));
});

test("History mounts the pin or first parent and ignores late replies after another selection", async (t) => {
  const { el, set, fire, button, win } = timelineDOM(t);
  const first = version(1, memory, on(11), oldPath);
  const second = version(2, memory, on(13), newPath, [1]);
  const third = version(3, memory, on(14), newPath, [2]);
  const rows = [third, second, first];
  const history = {
    state: { memcoreHistory: entryFor({ view: "timeline", selected: second.version_id, activeDoc: memory }) },
    replaceState(value) { this.state = value; },
  };
  set("location", { pathname: `/-/history/doc/${memory}` });
  set("history", history);
  let hold;
  set("fetch", async (url) => {
    if (!url.includes("version?")) return { ok: true, json: () => ({ rows }) };
    const row = rows.find((v) => url.endsWith(v.version_id));
    if (row === third && hold) await hold;
    return { ok: true, json: () => ({ ...row, state: "readable", text: row.version_id }) };
  });
  const main = el("main", {});
  const viewer = recordDiff(main);
  const settle = () => new Promise(setImmediate);
  const click = (name) => fire(button(main, name), "click");
  const pair = (a, b) => ({
    oldName: a.path + "@" + a.version_id.slice(0, 12), oldText: a.version_id,
    newName: b.path + "@" + b.version_id.slice(0, 12), newText: b.version_id,
  });
  mountHistory({ main, el, showDiff: viewer.showDiff, crumbs() {}, permalink() {}, reveal() {} });
  await settle();
  assert.deepEqual(viewer.pairs, [pair(first, second)]);
  click("Pin left");
  click("Later");
  await settle();
  assert.deepEqual(viewer.pairs.at(-1), pair(first, third));
  click("Unpin");
  await settle();
  assert.deepEqual(viewer.pairs.at(-1), pair(second, third));
  click("Version");
  assert.equal(viewer.active, undefined);
  click("Diff");
  assert.ok(viewer.active);
  click("Earlier");
  await settle();
  let release;
  hold = new Promise((resolve) => { release = resolve; });
  click("Later");
  assert.equal(viewer.active, undefined);
  click("Earlier");
  await settle();
  const current = viewer.active;
  assert.ok(current);
  const count = viewer.pairs.length;
  release();
  await settle();
  assert.equal(viewer.pairs.length, count);
  assert.equal(viewer.active, current);
  click("Level");
  assert.equal(viewer.active, undefined);
  await settle();
  assert.ok(viewer.active);
  history.state = { memcoreHistory: entryFor({ entry: 1, tab: "version", activeDoc: memory }) };
  fire(win, "popstate", { state: history.state });
  await settle();
  assert.equal(viewer.active, undefined);
});

test("Level and Document keep a folder and its selection across an off-scope step", async (t) => {
  const { el, set, fire, button, findClass } = timelineDOM(t);
  const folder = "work/notes/ideas";
  const first = version(1, memory, on(11), "elsewhere/notes/release.md");
  const movedIn = { ...version(3, memory, on(13), folder + "/release.md", [1]), from: [first.path] };
  const movedOut = { ...version(4, memory, on(14), "elsewhere/notes/release.md", [3]), from: [movedIn.path] };
  const later = version(5, memory, on(14), "elsewhere/notes/release.md", [4]);
  const scopeRows = [movedOut, movedIn];
  const documentRows = [later, movedOut, movedIn, first];
  const location = { pathname: "/-/history/scope/" + folder };
  const history = { state: null, replaceState(value) { this.state = value; } };
  set("location", location);
  set("history", history);
  const requests = [];
  set("fetch", async (url) => {
    requests.push(url);
    const query = new URL(url, "http://local").searchParams;
    if (query.has("scope")) return { ok: true, json: () => ({ rows: scopeRows, can_recurse: false }) };
    if (query.has("doc")) return { ok: true, json: () => ({ rows: documentRows, can_recurse: false }) };
    const row = documentRows.find(({ version_id }) => version_id === query.get("id"));
    return { ok: true, json: () => ({ ...row, state: "readable", text: row.version_id }) };
  });
  const main = el("main", {});
  const settle = () => new Promise(setImmediate);
  const show = () => mountHistory({ main, el, crumbs() {}, permalink() {}, reveal() {}, showDiff() { return { dispose() {} }; } });
  show();
  await settle();
  fire(button(main, "Timeline"), "click");
  assert.equal(history.state.memcoreHistory.mode, "level");
  assert.equal(findClass(main, "timeline-lane-label").textContent, movedIn.path);
  fire(button(main, "Earlier"), "click");
  await settle();
  assert.match(findClass(main, "timeline-captions").textContent, /Outside scope/);
  fire(button(main, "Document"), "click");
  await settle();
  assert.equal(history.state.memcoreHistory.selected, movedIn.version_id);
  assert.equal(history.state.memcoreHistory.mode, "document");
  fire(button(main, "Level"), "click");
  await settle();
  assert.match(findClass(main, "timeline-captions").textContent, /Outside scope/, "A cached parent is also labelled outside the scope.");
  assert.equal(findClass(main, "timeline-left"), undefined, "An outside parent does not gain a point.");
  fire(button(main, "Document"), "click");
  await settle();
  fire(button(main, "Later"), "click");
  fire(button(main, "Later"), "click");
  await settle();
  assert.equal(history.state.memcoreHistory.selected, later.version_id);
  show();
  await settle();
  assert.equal(history.state.memcoreHistory.mode, "document");
  assert.equal(history.state.memcoreHistory.selected, later.version_id);
  fire(button(main, "Level"), "click");
  await settle();
  assert.equal(history.state.memcoreHistory.selected, movedIn.version_id);
  assert.equal(history.state.memcoreHistory.originScope, folder);
  assert.equal(location.pathname, "/-/history/scope/" + folder);
  assert.ok(requests.filter((url) => url.includes("scope=")).every((url) => url === "/-/api/history?scope=work%2Fnotes%2Fideas"));
  assert.ok(requests.includes("/-/api/history?doc=" + memory));
});

test("Back restores a separate Level list entry even when the pathname is unchanged", async (t) => {
  const { el, set, fire, button, all, win } = timelineDOM(t);
  const row = version(1, memory, on(11), "work/notes/release.md");
  const location = { pathname: `/-/history/doc/${memory}` };
  const history = {
    state: { memcoreHistory: entryFor({ mode: "level", originScope: "work", selected: row.version_id, activeDoc: memory }) },
    replaceState(value) { this.state = value; },
    pushState(value) { this.before = this.state; this.state = value; },
    back() { this.state = this.before; fire(win, "popstate", { state: this.state }); },
  };
  set("location", location);
  set("history", history);
  set("fetch", async (url) => ({ ok: true, json: () => url.includes("version?") ? { ...row, state: "readable", text: "a fact" } : { rows: [row], can_recurse: false } }));
  const main = el("main", {});
  const settle = () => new Promise(setImmediate);
  mountHistory({ main, el, crumbs() {}, permalink() {}, reveal() {}, showDiff() { return { dispose() {} }; } });
  await settle();
  const open = all(main).find((node) => node.tag === "a" && node.textContent === "Document history");
  fire(open, "click", { button: 0 });
  await settle();
  assert.equal(history.state.memcoreHistory.mode, "document");
  fire(button(main, "Back"), "click");
  await settle();
  assert.equal(history.state.memcoreHistory.mode, "level");
  assert.ok(all(main).some((node) => node.tag === "a" && node.textContent === "Document history"));
});

test("a direct version link restores Level and its child-level choice without changing the route", async (t) => {
  const { el, set, fire, button, all, doc } = timelineDOM(t);
  const first = version(1, memory, on(11), "+bin/notes/ideas/release.md");
  const selected = version(2, memory, on(13), first.path, [1]);
  const rows = [selected, first];
  const location = { pathname: `/-/history/version/${selected.version_id}` };
  const history = { state: null, replaceState(value) { this.state = value; } };
  set("location", location);
  set("history", history);
  const requests = [];
  set("fetch", async (url) => {
    requests.push(url);
    const query = new URL(url, "http://local").searchParams;
    if (query.has("scope") || query.has("doc")) return { ok: true, json: () => ({ rows, can_recurse: query.has("scope") }) };
    const row = rows.find(({ version_id }) => version_id === query.get("id"));
    return { ok: true, json: () => ({ ...row, state: "readable", text: row.version_id }) };
  });
  const main = el("main", {});
  const settle = () => new Promise(setImmediate);
  const show = () => mountHistory({ main, el, crumbs() {}, permalink() {}, reveal() {}, showDiff() { return { dispose() {} }; } });
  show();
  await settle();
  fire(button(main, "Timeline"), "click");
  fire(button(main, "Level"), "click");
  await settle();
  const childLevels = all(main).find((node) => node.tag === "input");
  childLevels.focus();
  childLevels.checked = true;
  fire(childLevels, "change");
  assert.ok(doc.activeElement === childLevels, "Focus survives while the history reloads.");
  const toggle = button(main, "List");
  toggle.focus();
  await settle();
  assert.ok(doc.activeElement === toggle, "Reloading does not reclaim focus.");
  const at = requests.length;
  show();
  await settle();
  assert.equal(history.state.memcoreHistory.mode, "level");
  assert.equal(history.state.memcoreHistory.recursive, true);
  assert.equal(history.state.memcoreHistory.originScope, "+bin");
  assert.equal(requests[at], "/-/api/history?scope=%2Bbin&recursive=1");
  fire(button(main, "Document"), "click");
  await settle();
  assert.equal(history.state.memcoreHistory.mode, "document");
  assert.equal(history.state.memcoreHistory.selected, selected.version_id);
  assert.equal(location.pathname, `/-/history/version/${selected.version_id}`);
  assert.ok(requests.includes("/-/api/history?doc=" + memory));
});

test("Level reads an unlisted first parent even in Version and assigns scope only with a known path", async (t) => {
  const first = version(1, memory, on(11), oldPath);
  const moved = { ...version(2, memory, on(13), newPath, [1]), from: [first.path] };
  const created = version(3, plan, on(11), planPath);
  for (const [name, response, label] of [
    ["outside", { ok: true, json: () => ({ ...first, state: "purged" }) }, "Earlier · Outside scope"],
    ["unknown", { ok: false, status: 404, text: () => "No version." }, "Earlier · Not on this timeline"],
    ["failed", { ok: false, status: 503, text: () => "Unable to read." }, "Earlier · Not on this timeline"],
  ]) await t.test(name, async (t) => {
    const { el, set, findClass, fire, button } = timelineDOM(t);
    set("location", { pathname: "/-/history/scope/work" });
    set("history", { state: { memcoreHistory: entryFor({ mode: "level", view: "timeline", tab: "version" }) }, replaceState(value) { this.state = value; } });
    let reply;
    set("fetch", async (url) => {
      const query = new URL(url, "http://local").searchParams;
      if (query.has("scope")) return { ok: true, json: () => ({ rows: [moved, created], can_recurse: false }) };
      if (query.get("id") === first.version_id) return new Promise((resolve) => { reply = resolve; });
      return { ok: true, json: () => ({ ...(query.get("id") === moved.version_id ? moved : created), state: "readable", text: "" }) };
    });
    const main = el("main", {});
    mountHistory({ main, el, crumbs() {}, permalink() {}, reveal() {}, showDiff() { return { dispose() {} }; } });
    const settle = () => new Promise(setImmediate);
    await settle();
    const before = findClass(main, "timeline-captions").children[0].children[0];
    assert.equal(before.children[0].textContent, "Earlier · Not on this timeline");
    assert.equal(before.children.length, 2);
    assert.doesNotMatch(before.textContent, /null/);
    assert.ok(reply, "Version starts the parent read.");
    reply(response);
    await settle();
    assert.equal(before.children[0].textContent, label);
    if (response.ok) assert.equal(before.children[2].textContent, first.path);
    else assert.doesNotMatch(before.textContent, /null/);
    assert.match(findClass(main, "history-preview").textContent, /empty text/);
    fire(button(main, "Earlier"), "click");
    await settle();
    assert.equal(before.children[0].textContent, "Earlier");
    assert.equal(before.textContent, "EarlierNo earlier version");
  });
});

test("direct links first open Level at the currently selected path, even after reloading Document", async (t) => {
  const first = version(1, memory, on(11), "memories/release.md");
  const moved = version(2, memory, on(13), newPath, [1]);
  const later = version(3, memory, on(14), newPath, [2]);
  for (const route of [`doc/${memory}`, `version/${moved.version_id}`]) await t.test(route.split("/")[0], async (t) => {
    const { el, set, fire, button } = timelineDOM(t);
    const pathname = "/-/history/" + route;
    const history = { state: null, replaceState(value) { this.state = value; } };
    set("location", { pathname });
    set("history", history);
    const requests = [];
    set("fetch", async (url) => {
      const query = new URL(url, "http://local").searchParams;
      requests.push(query);
      if (query.has("scope")) return { ok: true, json: () => ({ rows: [moved, first], can_recurse: true }) };
      if (query.has("doc")) return { ok: true, json: () => ({ rows: [later, moved, first], can_recurse: false }) };
      const row = [later, moved, first].find(({ version_id }) => version_id === query.get("id"));
      return { ok: true, json: () => ({ ...row, state: "readable", text: "" }) };
    });
    const main = el("main", {});
    const show = () => mountHistory({ main, el, crumbs() {}, permalink() {}, reveal() {}, showDiff() { return { dispose() {} }; } });
    const settle = () => new Promise(setImmediate);
    show();
    await settle();
    fire(button(main, "Timeline"), "click");
    fire(button(main, "Earlier"), "click");
    if (route.startsWith("doc/")) fire(button(main, "Earlier"), "click");
    await settle();
    show();
    await settle();
    assert.equal(history.state.memcoreHistory.selected, first.version_id);
    assert.equal(history.state.memcoreHistory.originScope, null);
    fire(button(main, "Level"), "click");
    await settle();
    assert.equal(history.state.memcoreHistory.originScope, "");
    assert.equal(requests.find((q) => q.has("scope")).get("scope"), "");
    assert.equal(history.state.memcoreHistory.selected, first.version_id);
    fire(button(main, "Document"), "click");
    await settle();
    fire(button(main, "Later"), "click");
    fire(button(main, "Later"), "click");
    fire(button(main, "Level"), "click");
    await settle();
    assert.equal(history.state.memcoreHistory.originScope, "");
    assert.equal(history.state.memcoreHistory.selected, first.version_id);
  });
});
