import { test } from "node:test";
import assert from "node:assert/strict";
import { httpHref } from "../static/nav.js";
import { MAX_BYTES, MAX_LINES } from "../static/tokens.js";
import { historyOf, historyRoute, historyLookup, historyDocuments, historyPathResult, historyComparison, historySource, latestRequest } from "../static/history.js";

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
  assert.match(historyComparison(v, { state: "missing" }).error, /parent.*body.*not arrived/i);
  assert.match(historyComparison(v, { state: "purged" }).error, /parent.*purged/i);
  assert.match(historyComparison({ ...v, state: "invalid_utf8" }).error, /UTF-8/);
  assert.deepEqual(historyComparison(v, { state: "forgotten" }), {
    oldName: "/dev/null", oldText: "", newName: "memories/fact.md@" + version.slice(0, 12), newText: "",
  });
  const read = { ...v, version_id: parent, text: "before" };
  assert.deepEqual(historyComparison({ ...v, state: "forgotten" }, read), {
    oldName: "memories/fact.md@" + parent.slice(0, 12), oldText: "before", newName: "/dev/null", newText: "",
  });
  assert.equal(historyComparison({ ...v, parents: [] }).oldName, "/dev/null");
  assert.equal(historyComparison({ ...v, parents: [] }).newText, "");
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
