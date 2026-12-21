// List moves the same panel below a row on narrow screens. Review and Timeline scroll the page.
export function createDiffViewer(mount, bar) {
  return function showDiff(container, comparison) {
    return mount(container, comparison, {
      scroller: container.closest(".history-layout:not(.history-layout-timeline) .history-detail"),
      stickyInset: () => bar.getBoundingClientRect().bottom,
    });
  };
}
