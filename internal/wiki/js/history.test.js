import { test } from "node:test";
import assert from "node:assert/strict";
import { httpHref } from "../static/nav.js";
import { MAX_BYTES, MAX_LINES } from "../static/tokens.js";
import { historyOf, historyRoute, historyGroups, historyWindow, historyLookup, historyDocuments, historyPathResult, historyComparison, historySource, latestRequest } from "../static/history.js";

const doc = "d".repeat(32);
const version = "a".repeat(64);
const parent = "b".repeat(64);

test("history addresses keep their scheme and escape each part once", () => {
  for (const [kind, value, rest] of [
    ["scope", "", "scope"],
    ["scope", "dev/a space #%?/notes/%23", "scope/dev/a%20space%20%23%25%3F/notes/%2523"],
    ["doc", doc, `doc/${doc}`],
    ["version", version, `version/${version}`],
  ]) {
    const scheme = historyOf(kind, value);
    assert.equal(scheme, `memcore://app/history/${rest}`);
    const http = httpHref(scheme);
    assert.equal(http, `/-/history/${rest}`);
    assert.deepEqual(historyRoute(http), { kind, value });
  }
  assert.deepEqual(historyRoute("/-/history"), { kind: "scope", value: "" });
  for (const p of ["/-/history/other", "/-/history/doc/abcd", "/-/history/scope/", "/-/history/scope/a%2Fb", "/-/history/scope/%2E%2e", "/-/history/scope/%F0", "/dev/history"]) {
    assert.equal(historyRoute(p), null, p);
  }
});

test("history groups by the browser's day and shows local times", () => {
  const rows = ["2026-12-14T22:15:00Z", "2026-12-14T21:55:00Z"].map((time) => ({ time }));
  const days = historyGroups(rows, "Europe/Sofia");
  assert.deepEqual(days, [
    { day: "15 Dec 2026", events: [{ row: rows[0], time: "00:15" }] },
    { day: "14 Dec 2026", events: [{ row: rows[1], time: "23:55" }] },
  ]);
  const autumn = ["2026-10-25T02:30:00Z", "2026-10-25T01:30:00Z", "2026-10-25T00:30:00Z"].map((time) => ({ time }));
  const shifts = historyGroups(autumn, "Europe/Sofia");
  assert.equal(shifts.length, 1);
  assert.deepEqual(shifts[0].events.map((event) => event.time), ["04:30", "03:30", "03:30"]);
});

test("history paging restores a deep or previous selection", () => {
  const rows = Array.from({ length: 125 }, (_, i) => ({ version_id: `v${i}` }));
  assert.deepEqual(historyWindow(rows), { selected: rows[0], limit: 50, visible: rows.slice(0, 50) });
  assert.deepEqual(historyWindow(rows, "v75", 50), { selected: rows[75], limit: 100, visible: rows.slice(0, 100) });
  assert.deepEqual(historyWindow(rows, "v10", 150), { selected: rows[10], limit: 150, visible: rows });
  assert.equal(historyWindow(rows, "removed", 50).selected, rows[0]);
  assert.equal(historyWindow([]).selected, null);
});

test("a missing or ambiguous page gets one history link per document", () => {
  const other = "e".repeat(32);
  assert.equal(historyLookup(404, undefined), true);
  assert.equal(historyLookup(500, undefined), false);
  assert.equal(historyLookup(200, { kind: "document" }), true);
  assert.equal(historyLookup(200, { kind: "document", doc_id: doc }), false);
  assert.equal(historyLookup(200, { kind: "folder" }), false);
  assert.deepEqual(historyDocuments([{ doc_id: doc }, { doc_id: other }, { doc_id: doc }]), [doc, other]);
  assert.deepEqual(historyDocuments([]), []);
});

test("path lookup reports failed reads and omits the notice for unsupported paths", () => {
  assert.deepEqual(historyPathResult({ data: { rows: [{ doc_id: doc }, { doc_id: doc }] } }), { docs: [doc] });
  assert.deepEqual(historyPathResult({ status: 400, error: "unsupported path" }), { docs: [] });
  for (const status of [undefined, 403, 500]) {
    assert.deepEqual(historyPathResult({ status, error: "a backend error" }), {
      docs: [], error: "The wiki could not look up history for this path.",
    });
  }
});

test("a diff keeps intentionally empty sides distinct from missing text", () => {
  const v = { version_id: version, parents: [parent], path: "memories/fact.md", state: "readable", text: "" };
  assert.equal(historyComparison(v).waiting, true);
  assert.match(historyComparison(v, { status: 404 }).error, /first parent.*not arrived/i);
  assert.match(historyComparison(v, { version: { state: "missing" } }).error, /parent.*body.*not arrived/i);
  assert.match(historyComparison(v, { version: { state: "purged" } }).error, /parent.*purged/i);
  assert.match(historyComparison({ ...v, state: "invalid_utf8" }).error, /UTF-8/);
  assert.deepEqual(historyComparison(v, { version: { state: "forgotten" } }), {
    oldName: "/dev/null", oldText: "", newName: `memories/fact.md@${version.slice(0, 12)}`, newText: "",
    notice: "This version returns the document with empty text.",
  });
  const read = { version: { ...v, version_id: parent, text: "before" } };
  assert.deepEqual(historyComparison({ ...v, state: "forgotten" }, read), {
    oldName: `memories/fact.md@${parent.slice(0, 12)}`, oldText: "before", newName: "/dev/null", newText: "",
  });
  assert.equal(historyComparison({ ...v, parents: [] }).oldName, "/dev/null");
  assert.equal(historyComparison({ ...v, parents: [] }).newText, "");
  assert.equal(historyComparison({ ...v, parents: [] }).notice, "This first version has empty text.");
  assert.equal(historyComparison({ ...v, state: "forgotten" }, { version: { ...v, version_id: parent } }).notice, "This version forgets an empty document.");
  assert.equal(historyComparison(v, { version: { ...v, version_id: parent } }).notice, "The text stayed the same.");
  assert.equal(historyComparison({ ...v, text: "same" }, { version: { ...v, version_id: parent, text: "same" } }).notice, "The text stayed the same.");
});

test("a history diff names an unavailable pin and rejects a different document", () => {
  const pinned = "c".repeat(64);
  const v = { version_id: version, doc_id: doc, parents: [parent], path: "memories/fact.md", state: "readable", text: "latest" };
  const left = { version_id: pinned, doc_id: doc, parents: [], path: v.path, state: "readable", text: "older" };
  const pin = { leftID: pinned, role: "pin" };
  assert.equal(historyComparison(v, undefined, pin).waiting, true);
  assert.equal(historyComparison(v, { version: left }, pin).oldText, "older");
  assert.equal(historyComparison(v, { version: { ...left, state: "forgotten" } }, pin).oldName, "/dev/null");
  for (const [state, message] of [["purged", /pinned version.*purged/i], ["missing", /pinned version.*not arrived/i], ["invalid_utf8", /pinned version.*UTF-8/i]]) {
    assert.match(historyComparison(v, { version: { ...left, state } }, pin).error, message);
  }
  assert.match(historyComparison(v, { status: 404 }, pin).error, /pinned version.*not arrived/i);
  assert.match(historyComparison(v, { version: { ...left, version_id: parent } }, pin).error, /pinned version.*id/i);
  assert.match(historyComparison(v, { version: { ...left, doc_id: "wrong" } }, pin).error, /pinned version.*another document/i);
  assert.match(historyComparison(v, undefined, { leftID: parent, mismatch: true }).error, /first parent.*another document/i);
  assert.match(historyComparison(v, { version: { ...left, version_id: parent, doc_id: "wrong" } }).error, /first parent.*another document/i);
});

test("a newer history request invalidates earlier responses", async () => {
  const selection = latestRequest();
  const scope = latestRequest();
  const settled = [];
  const first = scope.start();
  const old = selection.start();
  let release;
  const delayed = new Promise((resolve) => { release = resolve; }).then(() => {
    if (!old.aborted) settled.push("old");
  });
  const current = selection.start();
  if (!current.aborted) settled.push("new");
  release();
  await delayed;
  assert.deepEqual(settled, ["new"]);
  assert.equal(first.aborted, false);
  selection.cancel();
  scope.start();
  assert.equal(current.aborted, true);
  assert.equal(first.aborted, true);
});

test("old Markdown is text, with the byte and line limits of Source", () => {
  const make = (tag, attrs, ...kids) => ({ tag, attrs, kids: kids.flat() });
  let calls = 0;
  const prism = { languages: { markdown: {} }, tokenize: (text) => { calls++; return [text]; } };
  const source = (text) => historySource(make, "notes/a.md", text, prism).kids[0].kids;
  const hostile = "<img src=x onerror=alert(1)>";
  const marked = source(hostile);
  assert.equal(marked[0].kids[1], hostile);
  assert.equal(marked[0].attrs.id, "L1");
  const byteLimit = "é".repeat(MAX_BYTES / 2);
  assert.equal(source(byteLimit)[0].kids[1], byteLimit);
  assert.equal(calls, 2);
  assert.equal(source(byteLimit + "é")[0].kids[1], byteLimit + "é");
  assert.equal(calls, 2);
  assert.equal(source("\n".repeat(MAX_LINES - 1)).length, MAX_LINES);
  assert.equal(calls, 3);
  const beyondLines = "\n".repeat(MAX_LINES) + byteLimit;
  assert.deepEqual(source(beyondLines), [beyondLines]);
  assert.equal(calls, 3);
});
