import { test } from "node:test";
import assert from "node:assert/strict";
import { mountHistory } from "../static/history-view.js";

const docID = "d".repeat(32);
const id = (n) => String(n).repeat(64);
const row = (n, parent) => ({ doc_id: docID, version_id: id(n), parents: parent ? [id(parent)] : [],
  action: "revision", time: "2026-01-02T00:00:00Z", path: (n === 3 ? "away" : "work") + "/notes/f.md" });
const rows = [row(3, 2), row(2, 1), row(1)];
const folder = "/-/history/scope/work/notes";
const docPath = "/-/history/doc/" + docID;
const versionPath = "/-/history/version/" + id(2);
const range = (n, end = n) => ({ first: id(n), last: id(end) });
const until = async (predicate) => {
  for (let i = 0; i < 100; i++) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 3));
  }
  assert.fail("History did not settle.");
};

function browser(t, pathname = folder, saved, intercept) {
  const globals = {};
  const doc = { activeElement: null };
  const win = Object.assign(new EventTarget(), { scrollY: 0, scrollTo() {} });
  function set(name, value) {
    if (!Object.hasOwn(globals, name)) globals[name] = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  t.after(() => {
    for (const [name, original] of Object.entries(globals)) {
      if (original) Object.defineProperty(globalThis, name, original);
      else delete globalThis[name];
    }
  });
  set("document", doc);
  set("window", win);
  class Element extends EventTarget {
    constructor(tag, attrs, kids) {
      super();
      this.tag = tag;
      this.attrs = { ...attrs };
      this.nodes = [];
      this.style = {};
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
    removeAttribute(name) { delete this.attrs[name]; }
    setAttribute(name, value) { this.attrs[name] = value; }
    focus() { if (!this.disabled) doc.activeElement = this; }
    scrollIntoView() {}
  }
  const el = (tag, attrs, ...kids) => new Element(tag, attrs, kids);
  const all = (node) => [node, ...node.children.flatMap(all)];
  const findClass = (node, name) => all(node).find((child) => child.classList.has(name));
  const button = (node, label) => all(node).find((child) => child.tag === "button" && child.textContent === label);
  const fire = (node, name, values) => node.dispatchEvent(Object.assign(new Event(name, { cancelable: true }), values));
  const location = { pathname };
  const history = {
    state: saved,
    replaceState(value) { this.state = structuredClone(value); },
    pushState(value, _, url) { location.pathname = url; this.replaceState(value); },
  };
  set("location", location);
  set("history", history);
  const calls = [];
  set("fetch", async (url, { signal }) => {
    const params = new URL(url, "http://local").searchParams;
    calls.push({ params, signal });
    const data = await intercept?.(params, signal);
    const v = rows.find((v) => v.version_id === params.get("id"));
    return { ok: true, json: () => data ?? (v ? { ...v, state: "readable", text: "private body" } :
      { rows: params.has("doc") ? rows : rows.slice(1), can_recurse: params.get("scope") === "work" }) };
  });
  const main = el("main");
  const mounts = [];
  let live, link;
  mountHistory({ main, el, crumbs() {}, reveal() {}, permalink(value) { link = value; },
    mountInspector(slot, model, options) {
      assert.ok(main.contains(slot));
      assert.ok(!live);
      live = { model, options, offset: options.initialPosition?.offset ?? 0,
        position() { return { offset: this.offset }; },
        update(next) { this.model = next; return Promise.resolve(); },
        dispose() { assert.ok(main.contains(slot)); live = undefined; options.onItem(null); } };
      mounts.push(live);
      return live;
    } });
  const find = (label) => all(main).find((e) => ["a", "button"].includes(e.tag) && e.textContent === label);
  const click = (name, args = {}) => fire(find(name), "click", { button: 0, ...args });
  const pop = (path, state) => {
    location.pathname = path;
    history.state = state;
    fire(win, "popstate", { state });
  };
  return { calls, mounts, main, doc, win, history, location, click, pop, find, all, fire, findClass,
    state: () => history.state.memcoreHistory, link: () => link, live: () => live };
}

test("a folder opens on the newest change and restores it after leaving its scope", async (t) => {
  const b = browser(t, folder, { memcoreHistory: { view: "timeline", selected: id(1) } });
  await until(b.live);
  assert.deepEqual(b.live().model.range, range(2));
  assert.equal(b.link(), "memcore://app/history/version/" + id(2));
  assert.ok(b.all(b.main).find((e) => e.tag === "label").hidden);
  b.click("Document");
  await until(() => b.mounts.length === 2);
  assert.equal(b.location.pathname, folder);
  b.live().options.onSelection({ ...b.live().model, range: range(3) });
  b.click("Level");
  await until(() => b.mounts.length === 3);
  assert.equal(b.calls.at(-1).params.get("scope"), "work/notes");
  assert.deepEqual(b.live().model.range, range(2));
  assert.ok(b.doc.activeElement);
});

test("Back, Forward and a reload preserve separate positions without another selection", async (t) => {
  const b = browser(t);
  await until(b.live);
  b.live().offset = 120;
  b.click("Document history", { metaKey: true });
  assert.equal(b.location.pathname, folder);
  b.click("Document history");
  await until(() => b.mounts.length === 2);
  const origin = { memcoreHistory: { entry: 0 } };
  const destination = b.history.state;
  b.live().offset = 780;
  b.pop(folder, origin);
  await until(() => b.mounts.length === 3);
  assert.equal(b.live().offset, 120);
  b.pop(docPath, destination);
  await until(() => b.mounts.length === 4);
  assert.equal(b.live().offset, 780);
  b.fire(b.win, "pagehide");
  const again = browser(t, docPath, b.history.state);
  await until(again.live);
  assert.equal(again.live().offset, 780);
  assert.equal(again.live().options.terms.item, "document");
});

test("a direct version, pin and unpin keep the right version and refresh the comparison", async (t) => {
  const b = browser(t, versionPath);
  await until(b.live);
  const view = b.live();
  assert.equal(b.calls[0].params.get("id"), id(2));
  assert.deepEqual(view.model.range, range(2));
  const key = view.model.key;
  b.click("Pin left");
  await until(() => view.model.key !== key);
  assert.equal(view.options.allowSelection({ range: range(2, 3) }), false);
  assert.equal(view.options.allowSelection({ range: range(1) }), false);
  assert.deepEqual(view.model.entries.map((e) => e.id), [id(2), id(3)]);
  b.click("Unpin");
  await until(() => view.model.key === key);
  assert.deepEqual(view.model.range, range(2));
  b.click("Level");
  await until(() => b.mounts.length === 2);
  assert.equal(b.calls.at(-1).params.get("scope"), "work");
  const check = b.all(b.main).find((e) => e.tag === "input");
  check.checked = true;
  b.fire(check, "change");
  await until(() => b.mounts.length === 3);
  assert.equal(b.calls.at(-1).params.get("recursive"), "1");
});

test("inspection and Version follow the active endpoint, even with an unavailable parent", async (t) => {
  const b = browser(t, docPath, null, (p) => p.get("id") === id(1) ? { ...rows[2], state: "purged" } : null);
  await until(b.live);
  const { model, options } = b.live();
  const q = { key: model.key, range: range(1, 3), focus: id(2) };
  options.onSelection(q);
  const signal = new AbortController().signal;
  assert.match((await options.compare(q, signal).read(docID, signal)).reason, /purged/);
  options.onItem(docID);
  assert.ok(b.link().endsWith(id(2)));
  b.click("Version");
  await until(() => b.main.textContent.includes("private body"));
  assert.ok(!JSON.stringify(b.history.state).includes("private body"));
  b.click("Diff");
  options.onSelection({ ...q, focus: null });
  options.onItem(docID);
  assert.ok(b.link().endsWith(id(3)));
  options.onItem(null);
  assert.ok(!b.link().endsWith(id(3)));
  assert.ok(b.find("Version").disabled);
});

test("wrong direct ids and missing direct targets never open the latest change", async (t) => {
  for (const wrong of [true, false]) {
    const b = browser(t, versionPath, null, (p) => p.has("id") ? rows[wrong ? 0 : 1] : { rows: [rows[0]] });
    await until(() => b.main.textContent.toLowerCase().includes("missing") || b.main.textContent.includes("another version"));
    assert.equal(b.mounts.length, 0);
  }
});

test("navigation cancels direct, list and Version reads and ignores late replies", async (t) => {
  for (const target of ["direct", "list", "source"]) {
    let finish;
    const b = browser(t, target === "direct" ? versionPath : docPath, null, (p) => {
      if (!finish && (target === "list" ? p.has("doc") : p.has("id"))) return new Promise((resolve) => { finish = resolve; });
    });
    if (target === "source") {
      await until(b.live);
      b.click("Version");
    }
    await until(() => finish);
    const call = b.calls.at(-1);
    b.pop(folder, { memcoreHistory: { entry: 99 } });
    assert.ok(call.signal.aborted);
    finish(rows[0]);
    await until(b.live);
    assert.deepEqual(b.live().model.range, range(2));
    assert.ok(!b.main.textContent.includes("private body"));
  }
});

test("leaving an unfinished direct link never restores the newest version in its place", async (t) => {
  const b = browser(t, versionPath, null, () => new Promise(() => {}));
  b.fire(b.win, "pagehide");
  const next = browser(t, versionPath, b.history.state);
  await until(next.live);
  assert.deepEqual(next.live().model.range, range(2));
});

test("incompatible positions are discarded, and saved Version loads independently", async (t) => {
  const b = browser(t, docPath);
  await until(b.live);
  b.live().offset = 120;
  b.click("Version");
  b.fire(b.win, "pagehide");
  b.state().key = "different";
  const next = browser(t, docPath, b.history.state);
  await until(() => next.main.textContent.includes("private body"));
  assert.equal(next.live().offset, 0);
  assert.equal(next.find("Version").attrs["aria-pressed"], "true");
});

test("a fragment with no state keeps the document entry and its version", async (t) => {
  const b = browser(t);
  await until(b.live);
  b.click("Document history");
  await until(() => b.mounts.length === 2);
  b.click("Version");
  b.pop(docPath, null);
  assert.equal(b.state().entry, 1);
  assert.equal(b.state().version, true);
  assert.deepEqual(b.state().range, range(2));
  assert.equal(b.mounts.length, 2);
});

for (const name of ["Document", "Document history"]) {
  test("an off-scope version restores the origin inspection through " + name, async (t) => {
    const b = browser(t);
    await until(b.live);
    b.live().options.onSelection({ ...b.live().model, range: range(1, 2), focus: id(1) });
    b.live().offset = 36;
    b.click(name);
    await until(() => b.mounts.length === 2);
    b.live().options.onSelection({ ...b.live().model, range: range(3) });
    b.click("Level");
    await until(() => b.mounts.length === 3);
    assert.deepEqual(b.live().model.range, range(1, 2));
    assert.equal(b.live().model.focus, id(1));
    assert.equal(b.live().offset, 36);
  });
}
