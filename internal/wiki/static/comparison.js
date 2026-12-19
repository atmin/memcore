// List moves the same panel below a row on narrow screens. Review and Timeline scroll the page.
export function createDiffViewer(mount, bar) {
  return function showDiff(container, comparison) {
    return mount(container, comparison, {
      scroller: container.closest(".history-layout:not(.history-layout-timeline) .history-detail"),
      stickyInset: () => bar.getBoundingClientRect().bottom,
    });
  };
}

export function appendReviewChange(item, el, w, showDiff) {
  for (const note of w.notes) item.append(el("p", { class: "muted" }, note));
  if (!w.diff) return;
  const slot = el("div", { class: "wiki-diff" });
  item.append(slot);
  showDiff(slot, { oldName: w.old_name, newName: w.new_name, oldText: w.old, newText: w.new });
}
