// The layout of a TLA+ state graph (docs/dev/spec/formal.md): pure, no DOM, so a Node test can check the cap.

// FORMAL_NODE_CAP is the most states the chart draws; a larger graph is cut and says so.
export const FORMAL_NODE_CAP = 40;
export const FORMAL_COL_W = 190;
export const FORMAL_ROW_H = 64;
export const FORMAL_PAD = 24;
export const FORMAL_NODE_W = 150;
export const FORMAL_NODE_H = 36;

// layoutGraph places the first FORMAL_NODE_CAP states in columns by their distance from the first state; an edge
// is kept when both its ends are shown. total and edgeTotal are the sizes before the cut.
export function layoutGraph(graph, cap = FORMAL_NODE_CAP) {
  const all = (graph && graph.nodes) || [];
  const edgesAll = (graph && graph.edges) || [];
  const shown = all.slice(0, cap);
  const ids = new Set(shown.map((n) => n.id));
  const edges = edgesAll.filter((e) => ids.has(e.from) && ids.has(e.to));
  const layer = new Map();
  const next = new Map(shown.map((n) => [n.id, []]));
  const hasIn = new Set();
  for (const e of edges) { next.get(e.from).push(e.to); if (e.from !== e.to) hasIn.add(e.to); }
  const walk = (start) => {
    layer.set(start, 0);
    const queue = [start];
    for (let i = 0; i < queue.length; i++) {
      for (const to of next.get(queue[i])) if (!layer.has(to)) { layer.set(to, layer.get(queue[i]) + 1); queue.push(to); }
    }
  };
  for (const n of shown) if (!hasIn.has(n.id) && !layer.has(n.id)) walk(n.id);
  for (const n of shown) if (!layer.has(n.id)) walk(n.id);
  const rows = new Map();
  const nodes = shown.map((n) => {
    const col = layer.get(n.id);
    const row = rows.get(col) || 0;
    rows.set(col, row + 1);
    return { id: n.id, label: n.label || n.id, col, row, x: FORMAL_PAD + col * FORMAL_COL_W, y: FORMAL_PAD + row * FORMAL_ROW_H };
  });
  const cols = Math.max(0, ...nodes.map((n) => n.col)) + 1;
  const tallest = Math.max(0, ...rows.values());
  return { nodes, edges, total: all.length, edgeTotal: edgesAll.length, truncated: all.length > shown.length,
    width: FORMAL_PAD * 2 + (cols - 1) * FORMAL_COL_W + FORMAL_NODE_W, height: FORMAL_PAD * 2 + Math.max(0, tallest - 1) * FORMAL_ROW_H + FORMAL_NODE_H };
}
