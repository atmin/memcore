// Server order is authoritative, even across a move or a clock discrepancy.
export async function historyModel(rows, { doc, scope = "", recursive = false } = {}, saved = {}, requested = null) {
  const versions = rows.slice().reverse();
  const byID = new Map(versions.map((v) => [v.version_id, v]));
  if (requested && !byID.has(requested)) throw new Error("The requested version is missing.");
  const children = new Map();
  const prefixes = new Map();
  for (const v of versions) {
    for (const id of [v.version_id, ...v.parents]) {
      const prefix = id.slice(0, 12);
      if (!prefixes.has(prefix)) prefixes.set(prefix, id);
      else if (prefixes.get(prefix) !== id) prefixes.set(prefix, null);
    }
    if (!doc) continue;
    for (const id of v.parents) {
      if (byID.get(id)?.doc_id !== v.doc_id) continue;
      if (!children.has(id)) children.set(id, []);
      children.get(id).push(v.version_id);
    }
  }
  const short = (id) => prefixes.get(id.slice(0, 12)) === id ? id.slice(0, 12) : id;
  const h = { byID, children, complete: !!doc, scope, recursive, short, pin: null };
  function index(list) {
    h.visible = list;
    h.order = new Map(list.map((v, i) => [v.version_id, i]));
  }
  index(versions);
  const initial = requested ?? rows[0]?.version_id;
  const restore = validSelection(h, saved);
  const range = restore ? saved.range : initial ? { first: initial, last: initial } : null;
  const focus = restore ? saved.focus ?? null : null;
  if (restore && saved.pin && range.first === range.last) {
    h.pin = pinFor(h, range.first, saved.pin);
    if (h.pin) index(versions.filter((v) => h.pin.enabled.has(v.version_id)));
  }
  const entries = h.visible.map((v) => {
    const date = new Date(v.time);
    const two = (n) => String(n).padStart(2, "0");
    const day = [String(date.getFullYear()).padStart(4, "0"), two(date.getMonth() + 1), two(date.getDate())].join("-");
    const label = [two(date.getHours()) + ":" + two(date.getMinutes()), short(v.version_id), v.action, v.held && "Held"].filter(Boolean).join(" · ");
    // A long unbroken title can widen the inspector beyond its container.
    // Keep the full path and reason in the item and details.
    const name = Array.from(v.path.split("/").at(-1));
    const subject = name.length > 18 ? name.slice(0, 9).join("") + "…" + name.slice(-8).join("") : name.join("");
    return { id: v.version_id, day, label, subject };
  });
  // Versions are immutable. A parent arriving outside a scope can still change its metadata.
  const ids = JSON.stringify(versions.map((v) => [v.version_id, v.missing_parent_ids]));
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(ids));
  const revision = Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, "0")).join("");
  const key = JSON.stringify([doc ?? null, scope, recursive, h.pin?.id, revision]);
  h.model = { key, entries, range, focus };
  return h;
}

export function validSelection(h, { range, focus }) {
  if (!range || (h.pin && range.first !== range.last)) return false;
  const first = h.order.get(range.first), last = h.order.get(range.last);
  const at = focus == null ? first : h.order.get(focus);
  return first <= at && at <= last;
}

// pinFor fixes the known left version. Only its known descendants can be selected.
export function pinFor(model, selected, savedID) {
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

export function describe(h, v) {
  return [
    v.action + " " + v.path, new Date(v.time).toLocaleString(), v.version_id, v.reason,
    h.complete && !h.children.has(v.version_id) && "Head", v.held && "Held",
    v.from?.length && "From " + v.from[0],
    v.executable !== undefined && (v.executable ? "Executable flag set" : "Executable flag cleared"),
    v.parents.length > 1 && "A merge",
    ...v.parents.map((id, i) => [v.missing_parent_ids?.includes(id) && "Missing", i ? "other parent" : "first parent", id].filter(Boolean).join(" ")),
    v.clock_discrepancy && "The first parent has a later time.",
  ].filter(Boolean).join(" · ");
}

// A second start, a fork or a cycle prevents a combined comparison.
function chain(group) {
  let first;
  const next = new Map();
  for (const v of group.values()) {
    const parent = v.parents[0];
    if (!group.has(parent)) {
      if (first) return null;
      first = v;
    } else {
      if (next.has(parent)) return null;
      next.set(parent, v);
    }
  }
  if (!first) return null;
  let last = first, count = 1;
  while (next.has(last.version_id)) {
    last = next.get(last.version_id);
    count++;
  }
  return count === group.size ? [first, last] : null;
}

export function selectedRows(h, query, outer = false) {
  if (!validSelection(h, query)) throw new Error("Invalid history selection.");
  if (!outer && query.focus) return [h.byID.get(query.focus)];
  return h.visible.slice(h.order.get(query.range.first), h.order.get(query.range.last) + 1);
}

export function selectedPairs(h, query) {
  const groups = new Map();
  for (const row of selectedRows(h, query)) {
    if (!groups.has(row.doc_id)) groups.set(row.doc_id, new Map());
    groups.get(row.doc_id).set(row.version_id, row);
  }
  const pairs = new Map();
  function add(first, right, split) {
    const doc = first.doc_id;
    const id = split ? doc + "/" + right.version_id : doc;
    const leftID = h.pin?.id ?? first.parents[0] ?? null;
    const previousPath = h.byID.get(leftID)?.path ?? first.from?.[0];
    const note = [
      split && "These changes compete or have a gap. Each change uses its own first parent.",
      h.pin && "Pinned version " + h.short(leftID),
      first !== right && "From the change " + h.short(first.version_id),
      h.short(right.version_id), right.reason, right.held && "Held",
      right.executable !== undefined && (right.executable ? "Executable flag set" : "Executable flag cleared"),
      !h.complete && previousPath && !inScope(previousPath, h.scope, h.recursive) && "The earlier path is outside this scope.",
    ].filter(Boolean).join("\n");
    const item = { id, path: right.path, note, status: right.action };
    if (previousPath && previousPath !== right.path) item.previousPath = previousPath;
    pairs.set(id, { item, doc, leftID, first, right });
  }
  for (const group of groups.values()) {
    const ends = chain(group);
    if (ends) add(...ends, false);
    else for (const row of group.values()) add(row, row, true);
  }
  return pairs;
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

export function inScope(path, scope, recursive) {
  const level = levelPath(path);
  if (level === null || scope == null) return false;
  if (scope.split("/").some((part) => kindFolders.has(part))) return path.startsWith(scope + "/");
  return level === scope || (recursive && (scope === "" || level.startsWith(scope + "/")));
}
