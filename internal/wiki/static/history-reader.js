import { historyComparison } from "./history.js";
import { describe, selectedPairs, selectedRows } from "./history-model.js";

function issue(reply, id, doc, side) {
  if (reply.status === 404) return side + " has not arrived.";
  if (!reply.data) throw new Error(reply.error || "The wiki could not read this version.");
  if (reply.data.version_id !== id) return side + " has a different id.";
  if (reply.data.doc_id !== doc) return side + " belongs to another document.";
}

async function endpoints(pair, { pin: pinned, short }, readVersion, signal) {
  const { doc, leftID, first, right } = pair;
  const [next, old] = await Promise.all([
    readVersion(right.version_id, signal),
    leftID && readVersion(leftID, signal),
  ]);
  signal.throwIfAborted();
  const reason = issue(next, right.version_id, doc, "This version") ||
    (leftID && issue(old, leftID, doc, pinned ? "The pinned version" : "The first parent"));
  if (reason) return { error: reason };
  const comparison = historyComparison(next.data, old && { version: old.data }, { leftID, short, role: pinned ? "pin" : "parent" });
  if (comparison.notice && (first !== right || (pinned && leftID !== right.parents[0]))) {
    comparison.notice = "The endpoints have identical text. Changes between them can differ.";
  }
  return comparison;
}

// Keep explanations for loaded neighbors, but never keep their bodies or publish a stale read.
export function historyReader(current, readVersion, explain) {
  let active, requests;
  function clear() {
    active = null;
    requests = null;
    explain("");
  }
  function onItem(id) {
    active = id;
    explain(requests?.get(id)?.notice || "");
  }
  function history(query, signal) {
    signal.throwIfAborted();
    const h = current();
    if (query.key !== h.model.key) throw new Error("Obsolete history.");
    return h;
  }
  function compare(query, owner) {
    const h = history(query, owner);
    const pairs = selectedPairs(h, query);
    clear();
    const reads = new Map();
    requests = reads;
    const items = Object.freeze([...pairs.values()].map(({ item }) => Object.freeze(item)));
    async function read(id, signal) {
      const pair = pairs.get(id);
      if (!pair) throw new Error("Unknown comparison.");
      const both = AbortSignal.any([owner, signal]);
      both.throwIfAborted();
      if (requests !== reads) throw new Error("Obsolete comparison.");
      const request = {};
      reads.set(id, request);
      if (active === id) explain("");
      let result;
      try {
        result = await endpoints(pair, h, readVersion, both);
      } finally {
        both.throwIfAborted();
        if (requests !== reads || reads.get(id) !== request) throw new Error("Obsolete comparison.");
      }
      const { error, notice, ...body } = result;
      if (error) return { reason: error };
      request.notice = notice;
      if (active === id) explain(notice || "");
      return body;
    }
    return Object.freeze({ items, read });
  }
  function details(query, signal) {
    const h = history(query, signal);
    return selectedRows(h, query).map((v) => describe(h, v)).join("\n\n");
  }
  function highlights(query, id, signal) {
    const h = history(query, signal);
    const doc = selectedPairs(h, query).get(id)?.doc;
    return selectedRows(h, query, true).filter((v) => v.doc_id === doc).map((v) => v.version_id);
  }
  return { compare, details, highlights, onItem, dispose: clear };
}
