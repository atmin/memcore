import { hrefOf } from "./nav.js";
import { highlightLines, languageOf, renderLines } from "./tokens.js";

export const HISTORY_PAGE_SIZE = 50;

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

// historyGroups groups consecutive rows by local day without changing their order.
export function historyGroups(rows, timeZone) {
  const dayFormat = new Intl.DateTimeFormat("en-GB", { year: "numeric", month: "short", day: "numeric", timeZone });
  const timeFormat = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone });
  const groups = [];
  for (const row of rows) {
    const date = new Date(row.time);
    const day = dayFormat.format(date);
    if (groups.at(-1)?.day !== day) groups.push({ day, events: [] });
    groups.at(-1).events.push({ row, time: timeFormat.format(date) });
  }
  return groups;
}

// historyWindow reveals the selection and keeps any rows that were already shown.
export function historyWindow(rows, id, limit = HISTORY_PAGE_SIZE) {
  const index = Math.max(0, rows.findIndex((row) => row.version_id === id));
  const needed = Math.ceil((index + 1) / HISTORY_PAGE_SIZE) * HISTORY_PAGE_SIZE;
  limit = Math.max(limit, needed);
  return { selected: rows[index] ?? null, limit, visible: rows.slice(0, limit) };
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

function equalTextNotice(version, parent, role) {
  if (version.state === "forgotten") {
    if (role === "pin" && parent?.state === "readable") return "The pinned version has empty text. This version forgets the document.";
    return parent?.state === "readable" ? "This version forgets an empty document." : "This version forgets the document.";
  }
  if (!parent) return "This first version has empty text.";
  if (parent.state === "forgotten") {
    if (role === "pin") return "The pinned version is a forget. The selected version has empty text.";
    return "This version returns the document with empty text.";
  }
  return "The text stayed the same.";
}

function diffSides(version, newText, parent, oldText = "", role = "parent", short) {
  const sides = { oldName: parent ? versionName(parent, short) : "/dev/null", oldText, newName: versionName(version, short), newText };
  if (oldText === newText) sides.notice = equalTextNotice(version, parent, role);
  return sides;
}

// historyComparison describes two diff sides, a pending read, or the cause of an incomplete diff.
export function historyComparison(version, earlier, { leftID = version.parents[0] ?? null, role = "parent", short, mismatch = false } = {}) {
  const newText = versionText(version);
  if (newText === null) return { error: `This version's body ${historyBodyIssue(version.state)}` };
  if (leftID === null) return diffSides(version, newText, null, "", role, short);
  const side = role === "pin" ? "The pinned version" : "The first parent";
  const left = earlier?.version;
  if (mismatch || (left?.doc_id && version.doc_id && left.doc_id !== version.doc_id)) return { error: `${side} belongs to another document.` };
  if (!earlier || earlier.waiting) return { waiting: true };
  if (earlier.status === 404) return { error: `${side} has not arrived.` };
  if (!left) return { error: [`${side} could not be read.`, earlier.error].filter(Boolean).join(" ") };
  if (left.version_id && left.version_id !== leftID) return { error: `${side} has a different id.` };
  const oldText = versionText(left);
  if (oldText === null) return { error: `${side}'s body ${historyBodyIssue(left.state)}` };
  return diffSides(version, newText, left, oldText, role, short);
}

// historySource uses the numbered Source lines and keeps old Markdown as text.
export function historySource(el, path, text, prism) {
  const lines = highlightLines(text, languageOf(path, text), prism);
  return el("pre", { class: "source" }, el("code", {}, lines === null ? text : renderLines(el, lines, true)));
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
