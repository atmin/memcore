import { hrefOf } from "./nav.js";
import { highlightLines, languageOf, renderLines } from "./tokens.js";

// historyOf keeps each path component escaped once in a permanent address.
export const historyOf = (kind, value = "") => `memcore://app/history/${kind}${value ? hrefOf(value) : ""}`;

export function historyRoute(pathname) {
  if (["/-/history", "/-/history/", "/-/history/scope"].includes(pathname)) return { kind: "scope", value: "" };
  const route = /^\/-\/history\/(scope|doc|version)\/(.+)$/.exec(pathname);
  if (!route) return null;
  const [, kind, raw] = route;
  if (kind === "doc") return /^[0-9a-f]{32}$/.test(raw) ? { kind, value: raw } : null;
  if (kind === "version") return /^[0-9a-f]{64}$/.test(raw) ? { kind, value: raw } : null;
  try {
    const parts = raw.split("/").map(decodeURIComponent);
    if (parts.some((part) => !part || part === "." || part === ".." || part.includes("/"))) return null;
    return { kind, value: parts.join("/") };
  } catch (err) {
    return null;
  }
}

export const historyLookup = (status, page) => status === 404 || (page?.kind === "document" && !page.doc_id);

export const historyDocuments = (rows) => [...new Set(rows.map((row) => row.doc_id))];

export function historyPathResult({ data, status }) {
  if (data) return { docs: historyDocuments(data.rows) };
  if (status === 400) return { docs: [] };
  return { docs: [], error: "The wiki could not look up history for this path." };
}

export function historyBodyIssue(state) {
  switch (state) {
    case "purged": return "was purged.";
    case "missing": return "has not arrived.";
    case "invalid_utf8": return "is not valid UTF-8.";
    default: return "is unavailable.";
  }
}

function versionText(version) {
  if (version.state === "forgotten") return "";
  return version.state === "readable" && typeof version.text === "string" ? version.text : null;
}

function versionName(version, short = (id) => id.slice(0, 12)) {
  return version.state === "forgotten" ? "/dev/null" : `${version.path}@${short(version.version_id)}`;
}

// The reader has checked both ids. Only a first write has no earlier version.
export function historyComparison(version, earlier, short) {
  const newText = versionText(version);
  if (newText === null) return { error: "This version's body " + historyBodyIssue(version.state) };
  const oldText = earlier ? versionText(earlier) : "";
  if (oldText === null) return { error: "The first parent's body " + historyBodyIssue(earlier.state) };
  return { oldName: earlier ? versionName(earlier, short) : "/dev/null", oldText, newName: versionName(version, short), newText };
}

// historySource uses the numbered Source lines and keeps old Markdown as text.
export function historySource(el, path, text, prism) {
  const lines = highlightLines(text, languageOf(path, text), prism);
  return el("pre", { class: "source gr-code" }, el("code", {}, lines === null ? text : renderLines(el, lines, true)));
}

// latestRequest cancels an earlier read. Check the signal after a reply before changing the page.
export function latestRequest() {
  let pending;
  return {
    start() {
      pending?.abort();
      pending = new AbortController();
      return pending.signal;
    },
    cancel() {
      pending?.abort();
    },
  };
}
