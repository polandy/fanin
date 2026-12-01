'use strict';
// Layout of the pipeline view (docs/dev/mockups/pipeline/concept.md): pure functions over the snapshot, no DOM.

const Pipeline = (() => {
  // The stage columns, left to right; a task enters at queued and moves right until done.
  const COLUMNS = [
    { key: 'queued', label: 'Queued', w: 252 },
    { key: 'owner', label: 'Needs you', w: 214 },
    { key: 'running', label: 'Running', w: 214 },
    { key: 'gating', label: 'Gating', w: 214 },
    { key: 'merging', label: 'Merging', w: 214 },
    { key: 'done', label: 'Done', w: 150 },
  ];
  const STAGES = COLUMNS.map((c) => c.key);
  const DONE_STAGE = 'done';
  const NODE_W = 190;
  const DONE_W = 124;
  const ROW_H = 86;
  const LANE_HEAD = 46;
  const LANE_PAD = 16;
  const NODE_INSET = 12;
  const DEPTH_INDENT = 18;
  const OWNER_STATES = ['needs_owner', 'paused', 'failed'];
  const STUCK_STATES = ['needs_owner', 'paused', 'failed'];
  const DEAD_STATES = ['failed', 'canceled'];
  const SLOT_STATES = ['running', 'gating', 'needs_owner', 'post_merge'];
  const FOLD_ID = 'fold:';

  function stageOf(task) {
    if (task.decision && task.state !== 'done') return 'owner';
    if (task.state === 'done' || task.state === 'canceled') return 'done';
    if (task.state === 'post_merge') return 'merging';
    if (task.state === 'gating') return 'gating';
    if (task.state === 'running') return 'running';
    if (OWNER_STATES.includes(task.state)) return 'owner';
    return 'queued';
  }

  const stageIdx = (task) => STAGES.indexOf(stageOf(task));

  // nodesOf is the open tasks of the snapshot plus the done tasks of each board batch, one entry per id.
  function nodesOf(snap) {
    const byId = new Map();
    for (const t of snap.tasks || []) byId.set(t.id, { ...t, after: t.after || [] });
    const done = new Map();
    for (const b of snap.board || []) {
      done.set(b.project, { count: b.done.count, ids: [] });
      // An open decision task is the owner's to take, whatever its state (board.decisions).
      for (const d of b.decisions || []) if (byId.has(d.id)) byId.get(d.id).decision = true;
      for (const t of b.done.newest || []) {
        if (byId.has(t.id)) continue;
        byId.set(t.id, { ...t, project: b.project, after: [], state: 'done' });
        done.get(b.project).ids.push(t.id);
      }
    }
    return { byId, done };
  }

  // pillState is the state shown on the node: blocked, ready for go and CI red refine queued and gating.
  function pillState(task, byId) {
    if (task.state === 'queued' && task.after.some((a) => byId.has(a) && stageOf(byId.get(a)) !== DONE_STAGE)) return 'blocked';
    const g = task.gate_verdict;
    if (task.state === 'gating' && g) {
      if (g.state === 'red') return 'fixing';
      if (g.ready) return 'ready';
    }
    return task.state;
  }

  const isStuck = (task) => STUCK_STATES.includes(task.state);

  // openDownstream lists the open tasks that transitively wait on id.
  function openDownstream(id, byId) {
    const waiters = new Map();
    for (const t of byId.values()) {
      if (stageOf(t) === DONE_STAGE) continue;
      for (const a of t.after) {
        if (!waiters.has(a)) waiters.set(a, []);
        waiters.get(a).push(t.id);
      }
    }
    const seen = new Set();
    const queue = [id];
    while (queue.length) {
      for (const w of waiters.get(queue.shift()) || []) {
        if (!seen.has(w)) { seen.add(w); queue.push(w); }
      }
    }
    return [...seen];
  }

  // chainsOf groups open tasks into connected components over their after edges, ordered by the earliest stage
  // in the chain, then creation, then id, so the order is the same on every snapshot.
  function chainsOf(tasks) {
    const ids = new Set(tasks.map((t) => t.id));
    const parent = new Map(tasks.map((t) => [t.id, t.id]));
    const find = (x) => { while (parent.get(x) !== x) x = parent.get(x); return x; };
    for (const t of tasks) for (const a of t.after) if (ids.has(a)) parent.set(find(t.id), find(a));
    const groups = new Map();
    for (const t of tasks) {
      const r = find(t.id);
      if (!groups.has(r)) groups.set(r, []);
      groups.get(r).push(t);
    }
    const key = (c) => Math.min(...c.map(stageIdx));
    const created = (c) => Math.min(...c.map((t) => Date.parse(t.created_at) || 0));
    const first = (c) => c.map((t) => t.id).sort()[0];
    return [...groups.values()].sort((a, b) => key(a) - key(b) || created(a) - created(b) || first(a).localeCompare(first(b)));
  }

  // placeChain puts a chain's tasks into rows, upstream first: a task sits in its stage column on the row of its
  // lowest upstream, and drops a row when that cell is taken. It returns the rows used.
  function placeChain(chain, rowOffset, pos) {
    const ids = new Set(chain.map((t) => t.id));
    const order = [];
    const seen = new Set();
    const visit = (t) => {
      if (seen.has(t.id)) return;
      seen.add(t.id);
      for (const a of t.after) if (ids.has(a)) visit(chain.find((x) => x.id === a));
      order.push(t);
    };
    const byAge = [...chain].sort((a, b) => (Date.parse(a.created_at) || 0) - (Date.parse(b.created_at) || 0) || a.id.localeCompare(b.id));
    for (const t of byAge) visit(t);
    const occupied = new Map(STAGES.map((s) => [s, new Set()]));
    let rows = 0;
    for (const t of order) {
      const col = stageOf(t);
      const ups = t.after.map((a) => pos.get(a)).filter((p) => p && ids.has(p.id));
      let row = ups.length ? Math.max(...ups.map((u) => u.row - rowOffset)) : 0;
      const depth = ups.length ? Math.max(...ups.map((u) => (u.col === col ? u.depth + 1 : 0))) : 0;
      while (occupied.get(col).has(row)) row++;
      occupied.get(col).add(row);
      rows = Math.max(rows, row + 1);
      pos.set(t.id, { id: t.id, col, row: rowOffset + row, depth });
    }
    return rows;
  }

  // layout turns a snapshot into lanes, nodes and edges. opts.doneOpen is the set of projects whose done tasks are
  // unfolded; every other lane shows one "n done" toggle in the done column.
  function layout(snap, opts) {
    const doneOpen = (opts && opts.doneOpen) || new Set();
    const { byId, done } = nodesOf(snap);
    const colX = {};
    let W = 0;
    for (const c of COLUMNS) { colX[c.key] = W; W += c.w; }
    const lanes = [];
    const nodes = [];
    const pos = new Map();
    let y = 0;
    for (const project of snap.projects || []) {
      const open = [...byId.values()].filter((t) => t.project === project && stageOf(t) !== DONE_STAGE);
      const d = done.get(project) || { count: 0, ids: [] };
      if (open.length === 0 && d.count === 0) continue;
      let rows = 0;
      for (const chain of chainsOf(open)) rows += placeChain(chain, rows, pos);
      const unfolded = doneOpen.has(project);
      rows = Math.max(rows, 1, unfolded ? d.ids.length + 1 : 1);
      const h = LANE_HEAD + rows * ROW_H + LANE_PAD;
      const top = y + LANE_HEAD;
      for (const t of open) {
        const p = pos.get(t.id);
        nodes.push({ task: t, id: t.id, col: p.col, row: p.row, depth: p.depth, w: NODE_W,
          x: colX[p.col] + NODE_INSET + Math.min(p.depth, 1) * DEPTH_INDENT, y: top + p.row * ROW_H });
      }
      if (d.count > 0) {
        nodes.push({ fold: true, id: FOLD_ID + project, project, count: d.count, open: unfolded, col: DONE_STAGE, row: 0,
          w: DONE_W, x: colX.done + NODE_INSET, y: top });
        if (unfolded) {
          d.ids.forEach((id, i) => nodes.push({ task: byId.get(id), id, col: DONE_STAGE, row: i + 1, depth: 0, w: DONE_W,
            x: colX.done + NODE_INSET, y: top + (i + 1) * ROW_H }));
        }
      }
      lanes.push({ project, y, h, rows, doneCount: d.count, doneOpen: unfolded });
      y += h;
    }
    const placed = new Set(nodes.filter((n) => !n.fold).map((n) => n.id));
    const edges = [];
    for (const n of nodes) {
      if (n.fold) continue;
      for (const a of n.task.after) {
        const up = byId.get(a);
        if (!up || !placed.has(a)) continue;
        let cls = '';
        if (DEAD_STATES.includes(up.state)) cls = 'dead';
        else if (isStuck(up)) cls = 'hot';
        edges.push({ from: n.id, to: a, cls });
      }
    }
    const cols = COLUMNS.map((c) => ({ ...c, x: colX[c.key],
      count: c.key === DONE_STAGE ? [...done.values()].reduce((s, v) => s + v.count, 0)
        : nodes.filter((n) => !n.fold && n.col === c.key).length }));
    return { W, H: y, cols, lanes, nodes, edges, byId };
  }

  return { COLUMNS, STAGES, NODE_W, DONE_W, ROW_H, LANE_HEAD, SLOT_STATES, FOLD_ID,
    stageOf, pillState, isStuck, openDownstream, chainsOf, layout };
})();

if (typeof module !== 'undefined') module.exports = Pipeline;
