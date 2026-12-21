import { acceptLine, schemeOf } from "./nav.js";

// Both the count and these comparisons use the same snapshot of the waiting versions.
export function mountReview({ el, main, mountComparison, prism }, { waiting, notices }) {
  const command = (ids) => el("code", { class: "accept gr-code" }, acceptLine(ids));
  const active = el("section", { class: "review-target", "aria-live": "polite" });
  const slot = el("div", { class: "review-reader" });
  if (waiting.length) {
    main.append(el("p", {}, "Only you run accept, at a terminal."), active, slot);
    if (waiting.length > 1) main.append(el("p", {}, "Accept all ", command(waiting.map((w) => w.version_id))));
  } else if (!notices.length) {
    main.append(el("p", { class: "gr-notice" }, "Nothing waits for a review."));
  }
  for (const n of notices) main.append(el("pre", { class: "source gr-code" }, n));
  if (!waiting.length) return;

  const versions = new Map();
  const items = waiting.map((w) => {
    versions.set(w.version_id, w);
    const item = { id: w.version_id, path: w.path || "Version " + w.version, note: [w.header, ...w.notes].join("\n") };
    if (w.previous_path && w.previous_path !== w.path) item.previousPath = w.previous_path;
    if (!w.diff) item.reason = w.notes.at(-1) || "The text is unavailable.";
    return item;
  });
  function read(id, signal) {
    signal?.throwIfAborted();
    const w = versions.get(id);
    if (!w?.diff) throw new Error("No comparison for this version.");
    return { oldName: w.old_name, newName: w.new_name, oldText: w.old, newText: w.new };
  }
  function onItem(id) {
    active.replaceChildren();
    const w = versions.get(id);
    if (!w) return;
    active.append(el("h2", {}, w.header));
    for (const note of w.notes) active.append(el("p", { class: "gr-notice" }, note));
    if (w.path) active.append(el("a", { class: "gr-link", href: schemeOf(w.path) }, w.path), " ");
    active.append(command([id]));
  }
  const reader = mountComparison(slot, { items, read, aggregate: false }, { terms: { item: "version", items: "versions" }, prism, onItem });
  return { dispose() { reader.dispose(); onItem(null); } };
}
