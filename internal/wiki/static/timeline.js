// timelineModel reads the server's newest-first list in reverse without changing any row or list.
// For a complete document, known parents precede their children. A scope uses the server's exact time order.
export function timelineModel(rows, complete = false) {
  const versions = rows.slice().reverse();
  const byID = new Map(versions.map((row) => [row.version_id, row]));
  const documents = new Map();
  const children = new Map();
  for (const row of versions) {
    if (!documents.has(row.doc_id)) documents.set(row.doc_id, []);
    documents.get(row.doc_id).push(row);
    if (!complete) continue;
    for (const id of row.parents) {
      if (byID.get(id)?.doc_id !== row.doc_id) continue;
      if (!children.has(id)) children.set(id, []);
      children.get(id).push(row.version_id);
    }
  }
  return { versions, byID, documents, children, complete };
}

// timelinePair uses the first stored parent even when its row is outside the list.
export function timelinePair(model, selected, pin = null) {
  const right = model.byID.get(selected);
  if (!model.complete) pin = null;
  if (!right || (pin && !pin.enabled.has(selected))) return null;

  const firstID = right.parents[0] ?? null;
  const first = model.byID.get(firstID);
  const leftID = pin?.id ?? firstID;
  const earlier = model.byID.get(leftID);
  const left = earlier?.doc_id === right.doc_id ? earlier : null;
  let leftState = "none";
  if (left) leftState = "known";
  else if (earlier) leftState = "mismatch";
  else if (leftID !== null) leftState = model.complete ? "missing" : "unlisted";
  return {
    right, leftID, left, leftState, otherParents: right.parents.slice(1),
    head: model.complete ? !model.children.has(selected) : null,
    // The server sends UTC. Removing Z keeps the exact fraction and orders a whole second before its fraction.
    clockDiscrepancy: first?.doc_id === right.doc_id && first.time.slice(0, -1) > right.time.slice(0, -1),
  };
}

// timelinePin fixes the known left version. Only its known descendants can be selected.
export function timelinePin(model, selected) {
  if (!model.complete) return null;
  const pair = timelinePair(model, selected);
  if (!pair?.left) return null;
  const id = pair.leftID;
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
  return { id, enabled };
}

// timelineStep visits the next enabled version in the given direction. At the end it keeps the selection.
export function timelineStep(model, selected, step, pin = null) {
  const at = model.versions.findIndex((row) => row.version_id === selected);
  if (at < 0) return null;
  if (step !== -1 && step !== 1) return selected;
  if (!model.complete) pin = null;
  for (let i = at + step; i >= 0 && i < model.versions.length; i += step) {
    const id = model.versions[i].version_id;
    if (!pin || pin.enabled.has(id)) return id;
  }
  return selected;
}
