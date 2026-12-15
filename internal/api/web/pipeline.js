// Layout of the pipeline view (docs/dev/mockups/pipeline/concept.md): pure functions over the snapshot, no DOM.

// PHONE_MAX_W is the width at and below which the phone layout replaces the graph; style.css repeats it in its media
// queries and modules.test.js checks both.
export const PHONE_MAX_W = 1099;
// SPLIT_MIN_W is the width from which Now and the task page sit side by side, up to PHONE_MAX_W (UI-R18).
export const SPLIT_MIN_W = 700;
// DRAWER_WIDE_MIN_W is the width from which the detail drawer is 400 px wide instead of 360 px.
export const DRAWER_WIDE_MIN_W = 1200;
// NARROW_MAX_W is the second, style-only breakpoint (small phones).
export const NARROW_MAX_W = 600;
// TARGET_MAX_W is the style-only width up to which targets are 44 px whatever the pointer (tablets).
export const TARGET_MAX_W = 1100;

// The task states, once: the pill label and colour and the stage column of each. The first ten rows are the state
// constants of internal/model; the rest refine them for the pill (pillState).
export const STATES = {
  backlog: { label: 'backlog', color: 'done', column: 'backlog' },
  queued: { label: 'queued', color: 'queued', column: 'queued' },
  running: { label: 'running', color: 'running', column: 'running' },
  gating: { label: 'gating', color: 'gating', column: 'gating' },
  post_merge: { label: 'merging', color: 'merging', column: 'merging' },
  needs_owner: { label: 'needs you', color: 'owner', column: 'owner' },
  paused: { label: 'paused', color: 'paused', column: 'owner' },
  done: { label: 'done', color: 'done', column: 'done' },
  failed: { label: 'failed', color: 'failed', column: 'owner' },
  canceled: { label: 'canceled', color: 'done', column: 'done' },
  blocked: { label: 'blocked', color: 'blocked', column: 'queued' },
  ready: { label: 'ready for go', color: 'ready', column: 'gating' },
  asks: { label: 'asks you', color: 'owner', column: 'owner' },
  undriven: { label: 'nothing drives this', color: 'owner', column: 'owner' },
};

// GATE_STYLES maps the daemon's gate phase (task.gate.phase) to its look and nothing else: the pill colour, whether the
// node wears the warn border (a worker or the daemon is on it) and the time-split bucket. The phase and its word come
// from the daemon (word repeats it only to place a gate_phase event, whose detail starts with it); amber (owner) is only undriven and waits_go. Unknown phases and a gating task without a gate object
// fall to GATE_UNKNOWN: the gating colour with a warn border, never a green look.
export const GATE_STYLES = {
  undriven: { word: 'Nothing drives this', color: 'owner', watch: false, bucket: 'misc' },
  waits_go: { word: 'Waits for your go', color: 'owner', watch: false, bucket: 'misc' },
  unreadable: { word: 'Gate unreadable', color: 'gating', watch: true, bucket: 'misc' },
  being_fixed: { word: 'Being fixed', color: 'failed', watch: true, bucket: 'fix' },
  catching_up: { word: 'Catching up with main', color: 'gating', watch: false, bucket: 'ci' },
  ci_runs: { word: 'CI runs', color: 'gating', watch: false, bucket: 'ci' },
  review_runs: { word: 'Review runs', color: 'gating', watch: false, bucket: 'rev' },
  held: { word: 'Held', color: 'gating', watch: true, bucket: 'misc' },
  merge_turn: { word: 'Waits for merge turn', color: 'gating', watch: false, bucket: 'misc' },
  merging: { word: 'Merging', color: 'merging', watch: false, bucket: 'misc' },
};
export const GATE_UNKNOWN = { color: 'gating', watch: true, bucket: 'misc' };
export const GATE_UNKNOWN_WORD = 'gate state unknown';
const GATE_PREFIX = 'gate_';

// DEAD_STATES never finish; CLOSED_STATES are over.
export const DEAD_STATES = ['failed', 'canceled'];
export const CLOSED_STATES = ['done', 'canceled'];

// stateLabel and stateColor read the table; an unknown state shows as itself in the queued colour.
export const stateLabel = (state) => (STATES[state] ? STATES[state].label : state);
export const stateColor = (state) => (STATES[state] ? STATES[state].color : STATES.queued.color);

// indexSnapshot builds the task-by-id and last-run-by-task maps of a snapshot once.
export function indexSnapshot(snap) {
  const taskById = new Map((snap.tasks || []).map((t) => [t.id, t]));
  const lastRunByTask = new Map();
  for (const r of snap.runs || []) {
    const last = lastRunByTask.get(r.task_id);
    if (!last || r.number > last.number) lastRunByTask.set(r.task_id, r);
  }
  return { taskById, lastRunByTask };
}

// WHY_LABELS words a waiting.kind for the queued fold; any other kind shows itself with spaces, no waiting reads "ready".
const WHY_LABELS = { active_pr: 'wait on PR limit', predecessor: 'in chains' };
const WHY_READY = 'ready';
const WHY_OTHER = 'other';
const WHY_MAX_GROUPS = 3;

// whyLabel words a cause key for the fold reason line and the group heads of the open queue.
export const whyLabel = (key) => WHY_LABELS[key] || key.replaceAll('_', ' ');

const WAIT_PLANNED = 'planned';
const WAIT_STUCK = 'stuck';
const WAIT_MIXED = 'mixed';

// waitKindOf is the wait_kind of a task's wait ("planned" or "stuck"); '' for a ready task or a wait without one.
const waitKindOf = (t) => (t.waiting && (t.waiting.wait_kind === WAIT_PLANNED || t.waiting.wait_kind === WAIT_STUCK) ? t.waiting.wait_kind : '');

// waitCounts counts the planned and the stuck waits of the tasks (SCENARIOS UI-27).
export function waitCounts(tasks) {
  const c = { [WAIT_PLANNED]: 0, [WAIT_STUCK]: 0 };
  for (const t of tasks) {
    const k = waitKindOf(t);
    if (k) c[k]++;
  }
  return c;
}

// groupWaitKind is the one wait_kind of a group's counts, or "mixed" when both occur; '' when none does.
function groupWaitKind(c) {
  if (c[WAIT_PLANNED] && c[WAIT_STUCK]) return WAIT_MIXED;
  return c[WAIT_PLANNED] ? WAIT_PLANNED : c[WAIT_STUCK] ? WAIT_STUCK : '';
}

// queuedWhy counts the tasks by cause, largest first; beyond WHY_MAX_GROUPS the smallest are summed as "other".
// Each group carries its planned and stuck counts and its waitKind.
export function queuedWhy(tasks) {
  const byKey = new Map();
  for (const t of tasks) {
    const key = t.waiting && t.waiting.kind ? t.waiting.kind : WHY_READY;
    if (!byKey.has(key)) byKey.set(key, []);
    byKey.get(key).push(t);
  }
  const group = (key, ts, label) => {
    const waits = waitCounts(ts);
    return { key, count: ts.length, label, waits, waitKind: groupWaitKind(waits) };
  };
  const groups = [...byKey].map(([key, ts]) => group(key, ts, whyLabel(key)))
    .sort((a, b) => b.count - a.count || a.label.localeCompare(b.label));
  if (groups.length <= WHY_MAX_GROUPS) return groups;
  const rest = groups.slice(WHY_MAX_GROUPS - 1);
  const waits = { [WAIT_PLANNED]: rest.reduce((s, g) => s + g.waits[WAIT_PLANNED], 0), [WAIT_STUCK]: rest.reduce((s, g) => s + g.waits[WAIT_STUCK], 0) };
  return [...groups.slice(0, WHY_MAX_GROUPS - 1),
    { key: WHY_OTHER, label: WHY_OTHER, count: rest.reduce((s, g) => s + g.count, 0), waits, waitKind: groupWaitKind(waits) }];
}

// whyText is the fold's second line: "48 wait on PR limit · 52 in chains".
// With planned or stuck waits it adds the two counts: "... | 3 planned · 2 stuck" (SCENARIOS UI-27).
export function whyText(why) {
  const text = why.map((g) => g.count + ' ' + g.label).join(' · ');
  const sum = (k) => why.reduce((s, g) => s + ((g.waits && g.waits[k]) || 0), 0);
  const counts = ['planned', 'stuck'].filter((k) => sum(k)).map((k) => sum(k) + ' ' + k);
  return counts.length ? text + ' | ' + counts.join(' · ') : text;
}

export const Pipeline = (() => {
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
  // STUB_W is the width of a column without any node or fold in any lane.
  const STUB_W = 56;
  const DONE_STAGE = 'done';
  const NODE_W = 190;
  const DONE_W = 124;
  const ROW_H = 76;
  const LANE_HEAD = 40;
  const LANE_PAD = 12;
  const COMPACT_H = 32;
  const QUEUED_FOLD_MIN = 5;
  const NODE_INSET = 12;
  const DEPTH_INDENT = 18;
  const EDGE_INSET = 24;
  const FOLD_ID = 'fold:';
  const QUEUED_FOLD_ID = 'fold-queued:';
  const BACKLOG_STAGE = 'backlog';
  const BACKLOG_FOLD_ID = 'fold-backlog:';
  // The open queue above QUEUED_FOLD_MIN tasks: compact rows in columns, grouped by cause in QUEUE_ORDER, other causes alphabetically.
  const QROW_H = 28;
  const QCOL_W = 340;
  const QCOL_GAP = 16;
  const QDEPTH_MAX = 3;
  const QINDENT = 12;
  const QUEUE_ORDER = [WHY_READY, 'active_pr', 'predecessor'];
  const CHAIN_CAUSE = 'predecessor';
  const WAIT_KIND_ORDER = ['', WAIT_PLANNED, WAIT_STUCK];

  // stageOf is the column the daemon put the task in (task.stage); the browser only reads it.
  const stageOf = (task) => task.stage || STAGES[0];

  const stageIdx = (task) => STAGES.indexOf(stageOf(task));

  // nodesOf is the open tasks of the snapshot plus the done tasks of each board batch, one entry per id.
  function nodesOf(snap) {
    const byId = new Map();
    for (const t of snap.tasks || []) byId.set(t.id, { ...t, after: t.after || [] });
    const done = new Map();
    for (const b of snap.board || []) {
      done.set(b.project, { count: b.done.count, ids: [], last: '' });
      for (const t of b.done.newest || []) {
        if (t.updated_at && t.updated_at > done.get(b.project).last) done.get(b.project).last = t.updated_at;
        if (byId.has(t.id)) continue;
        byId.set(t.id, { ...t, project: b.project, after: [], state: 'done', stage: DONE_STAGE });
        done.get(b.project).ids.push(t.id);
      }
    }
    return { byId, done };
  }

  // RED_KINDS is the one label table of a red gate (attention.kind): the pill state, its word and its colour key.
  const RED_KINDS = {
    review_open: { state: 'reviewing', label: 'review open', color: 'gating' },
    conflict: { state: 'conflict', label: 'conflict', color: 'paused' },
    ci_red: { state: 'fixing', label: 'CI red', color: 'failed' },
    gate_red: { state: 'gatered', label: 'gate red', color: 'failed' },
  };
  const RED_STATES = Object.values(RED_KINDS).map((r) => r.state);
  const isGateRed = (ps) => RED_STATES.includes(ps);

  // pillState is the state shown on the node: asks, blocked, ready for go and a red gate's cause refine queued and gating.
  function pillState(task, byId) {
    if (task.attention && task.attention.kind === 'question') return 'asks';
    if (task.state === 'queued' && task.after.some((a) => byId.has(a) && stageOf(byId.get(a)) !== DONE_STAGE)) return 'blocked';
    const kind = task.attention && task.attention.kind;
    if (RED_KINDS[kind]) return RED_KINDS[kind].state;
    if (kind === 'go') return 'ready';
    if (kind === 'undriven') return 'undriven';
    if (task.state === 'gating') return task.gate && GATE_STYLES[task.gate.phase] ? GATE_PREFIX + task.gate.phase : GATE_PREFIX + 'unknown';
    return task.state;
  }

  // pillLabel is the word on the pill: the daemon's gate word for a gate phase, the state's own word otherwise.
  const pillLabel = (task, ps) => (ps === GATE_PREFIX + 'unknown' ? GATE_UNKNOWN_WORD : ps.startsWith(GATE_PREFIX) ? task.gate.word : stateLabel(ps));
  const isGateWatch = (ps) => ps.startsWith(GATE_PREFIX) && (GATE_STYLES[ps.slice(GATE_PREFIX.length)] || GATE_UNKNOWN).watch;

  const isStuck = (task) => stageOf(task) === 'owner';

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

  // placeSingles stacks the tasks without edges column-wise: each takes the first row whose cell in its column is
  // free and not crossed by a chain edge. taken holds "col:row" cells and is updated; it returns the rows used.
  function placeSingles(singles, taken, pos) {
    let rows = 0;
    for (const t of singles) {
      const col = stageOf(t);
      let row = 0;
      while (taken.has(col + ':' + row)) row++;
      taken.add(col + ':' + row);
      pos.set(t.id, { id: t.id, col, row, depth: 0 });
      rows = Math.max(rows, row + 1);
    }
    return rows;
  }

  // blockEdges marks every cell a chain edge runs through, so a single never sits under an arrow.
  function blockEdges(chain, taken, pos) {
    for (const t of chain) {
      const me = pos.get(t.id);
      taken.add(me.col + ':' + me.row);
      for (const a of t.after) {
        const up = pos.get(a);
        if (!up || !chain.some((x) => x.id === a)) continue;
        const [c0, c1] = [STAGES.indexOf(me.col), STAGES.indexOf(up.col)].sort((x, y) => x - y);
        for (let r = Math.min(me.row, up.row); r <= Math.max(me.row, up.row); r++) {
          for (let c = c0; c <= c1; c++) taken.add(STAGES[c] + ':' + r);
        }
      }
    }
  }

  // chainOrder lists a group's tasks oldest first, each right after its predecessor in the group, with its depth.
  function chainOrder(tasks) {
    const ids = new Set(tasks.map((t) => t.id));
    const out = [];
    const seen = new Set();
    const visit = (t, depth) => {
      seen.add(t.id);
      out.push({ t, depth: Math.min(depth, QDEPTH_MAX) });
      for (const c of tasks) if (!seen.has(c.id) && c.after.includes(t.id)) visit(c, depth + 1);
    };
    for (const t of tasks) if (!seen.has(t.id) && !t.after.some((a) => ids.has(a))) visit(t, 0);
    for (const t of tasks) if (!seen.has(t.id)) visit(t, 0);
    return out;
  }

  // queueGroups splits the queued tasks by wait_kind (ready, planned, stuck), then by waiting cause in QUEUE_ORDER; the chains group is in chain order.
  function queueGroups(queued) {
    const byAge = [...queued].sort((a, b) => (Date.parse(a.created_at) || 0) - (Date.parse(b.created_at) || 0) || a.id.localeCompare(b.id));
    const byKey = new Map();
    for (const t of byAge) {
      const key = t.waiting && t.waiting.kind ? t.waiting.kind : WHY_READY;
      const id = waitKindOf(t) + '|' + key;
      if (!byKey.has(id)) byKey.set(id, { key, waitKind: waitKindOf(t), tasks: [] });
      byKey.get(id).tasks.push(t);
    }
    const rank = (k) => (QUEUE_ORDER.includes(k) ? QUEUE_ORDER.indexOf(k) : QUEUE_ORDER.length);
    const kindRank = (k) => WAIT_KIND_ORDER.indexOf(k);
    return [...byKey.values()].sort((a, b) => kindRank(a.waitKind) - kindRank(b.waitKind) || rank(a.key) - rank(b.key) || a.key.localeCompare(b.key)).map(({ key, waitKind, tasks }) => {
      const rows = key === CHAIN_CAUSE ? chainOrder(tasks) : tasks.map((t) => ({ t, depth: 0 }));
      return { key, waitKind, label: whyLabel(key), count: rows.length, ids: rows.map((r) => r.t.id), rows };
    });
  }

  // placeQueue lays an open queue's groups out from y: a head row, then the rows top to bottom, column by column.
  function placeQueue(lane, cols, y, nodes) {
    const q = lane.queue;
    q.cols = cols;
    q.x = NODE_INSET;
    q.y = y;
    q.w = cols * QCOL_W + (cols - 1) * QCOL_GAP;
    let at = y;
    for (const g of q.groups) {
      g.y = at;
      at += QROW_H;
      const perCol = Math.ceil(g.rows.length / cols);
      g.rows.forEach(({ t, depth }, i) => nodes.push({ task: t, id: t.id, qrow: true, group: g.key, project: lane.project, col: 'queued', depth,
        w: QCOL_W, x: q.x + Math.floor(i / perCol) * (QCOL_W + QCOL_GAP), y: at + (i % perCol) * QROW_H }));
      at += perCol * QROW_H;
      delete g.rows;
    }
    q.h = at - y;
  }

  // layout turns a snapshot into lanes, nodes and edges. opts.doneOpen is the set of projects whose done tasks are
  // unfolded, opts.queuedOpen the projects whose queued column is unfolded (it folds above QUEUED_FOLD_MIN tasks)
  // and opts.idleOpen the projects without open work that are shown as a full lane instead of one compact row.
  // L.idle names the projects without a lane, in snapshot order; the views list them as one row.
  // opts.width is the visible width the columns of an open queue fit into (default: the canvas width).
  function layout(snap, opts) {
    const doneOpen = (opts && opts.doneOpen) || new Set();
    const queuedOpen = (opts && opts.queuedOpen) || new Set();
    const idleOpen = (opts && opts.idleOpen) || new Set();
    const backlogOpen = (opts && opts.backlogOpen) || new Set();
    const { byId, done } = nodesOf(snap);
    const lanes = [];
    const idle = [];
    const nodes = [];
    const pos = new Map();
    let hiddenQueued = 0;
    let y = 0;
    for (const project of snap.projects || []) {
      const mine = [...byId.values()].filter((t) => t.project === project && stageOf(t) !== DONE_STAGE);
      const backlog = mine.filter((t) => stageOf(t) === BACKLOG_STAGE);
      const all = mine.filter((t) => stageOf(t) !== BACKLOG_STAGE);
      const d = { ...(done.get(project) || { count: 0, ids: [], last: '' }) };
      for (const m of snap.merged_today || []) if (m.project === project && m.merged_at > d.last) d.last = m.merged_at;
      if (all.length === 0 && backlog.length === 0 && d.count === 0 && !d.last) {
        idle.push(project);
        continue;
      }
      if (all.length === 0 && backlog.length === 0 && !idleOpen.has(project)) {
        lanes.push({ project, y, h: COMPACT_H, rows: 0, doneCount: d.count, doneOpen: false, compact: true, lastMerge: d.last, queue: null });
        y += COMPACT_H;
        continue;
      }
      const queued = all.filter((t) => stageOf(t) === 'queued');
      const queuedFolded = queued.length > QUEUED_FOLD_MIN && !queuedOpen.has(project);
      const open = queued.length > QUEUED_FOLD_MIN ? all.filter((t) => stageOf(t) !== 'queued') : all;
      if (queuedFolded) hiddenQueued += queued.length;
      const taken = new Set();
      const chains = chainsOf(open);
      let rows = 0;
      for (const chain of chains.filter((c) => c.length > 1)) {
        const used = placeChain(chain, rows, pos);
        blockEdges(chain, taken, pos);
        rows += used;
      }
      let stubRow = -1;
      if (queued.length > QUEUED_FOLD_MIN) {
        stubRow = 0;
        while (taken.has('queued:' + stubRow)) stubRow++;
        taken.add('queued:' + stubRow);
        rows = Math.max(rows, stubRow + 1);
      }
      rows = Math.max(rows, placeSingles(chains.filter((c) => c.length === 1).flat(), taken, pos));
      const backlogRow = backlog.length > 0 ? rows : -1;
      const backlogUnfolded = backlogOpen.has(project);
      if (backlogRow >= 0) rows = backlogRow + 1 + (backlogUnfolded ? backlog.length : 0);
      const unfolded = doneOpen.has(project);
      rows = Math.max(rows, 1, unfolded ? d.ids.length + 1 : 1);
      const h = LANE_HEAD + rows * ROW_H + LANE_PAD;
      const top = y + LANE_HEAD;
      for (const t of open) {
        const p = pos.get(t.id);
        nodes.push({ task: t, id: t.id, col: p.col, row: p.row, depth: p.depth, w: NODE_W, project,
          x: NODE_INSET + Math.min(p.depth, 1) * DEPTH_INDENT, y: top + p.row * ROW_H });
      }
      if (stubRow >= 0) {
        nodes.push({ fold: 'queued', id: QUEUED_FOLD_ID + project, project, count: queued.length, why: queuedWhy(queued), open: !queuedFolded, col: 'queued',
          row: stubRow, w: NODE_W, x: NODE_INSET, y: top + stubRow * ROW_H });
      }
      if (backlogRow >= 0) {
        nodes.push({ fold: BACKLOG_STAGE, id: BACKLOG_FOLD_ID + project, project, count: backlog.length, open: backlogUnfolded,
          col: 'queued', row: backlogRow, w: NODE_W, x: NODE_INSET, y: top + backlogRow * ROW_H });
        if (backlogUnfolded) {
          backlog.forEach((t, i) => nodes.push({ task: t, id: t.id, col: 'queued', row: backlogRow + 1 + i, depth: 0, w: NODE_W, project,
            x: NODE_INSET, y: top + (backlogRow + 1 + i) * ROW_H }));
        }
      }
      if (d.count > 0) {
        nodes.push({ fold: 'done', id: FOLD_ID + project, project, count: d.count, open: unfolded, col: DONE_STAGE, row: 0,
          w: DONE_W, x: NODE_INSET, y: top });
        if (unfolded) {
          d.ids.forEach((id, i) => nodes.push({ task: byId.get(id), id, project, col: DONE_STAGE, row: i + 1, depth: 0, w: DONE_W,
            x: NODE_INSET, y: top + (i + 1) * ROW_H }));
        }
      }
      const queue = queued.length > QUEUED_FOLD_MIN && !queuedFolded ? { groups: queueGroups(queued) } : null;
      lanes.push({ project, y, h, rows, doneCount: d.count, doneOpen: unfolded, compact: false, lastMerge: d.last, queue });
      y += h;
    }
    // Node x is relative to its column until the widths are known: a column nobody occupies is a stub.
    const used = new Set(nodes.map((n) => n.col));
    const colX = {};
    const colW = {};
    let W = 0;
    for (const c of COLUMNS) { colX[c.key] = W; colW[c.key] = used.has(c.key) ? c.w : STUB_W; W += colW[c.key]; }
    for (const n of nodes) n.x += colX[n.col];
    // An open queue sits below its lane's rows; the lanes under it move down by its height.
    const span = (opts && opts.width) || W;
    const qcols = Math.max(1, Math.floor((span - 2 * NODE_INSET + QCOL_GAP) / (QCOL_W + QCOL_GAP)));
    let shift = 0;
    for (const lane of lanes) {
      if (shift) {
        lane.y += shift;
        for (const n of nodes) if (n.project === lane.project) n.y += shift;
      }
      if (!lane.queue) continue;
      placeQueue(lane, qcols, lane.y + LANE_HEAD + lane.rows * ROW_H, nodes);
      lane.h += lane.queue.h;
      shift += lane.queue.h;
      W = Math.max(W, lane.queue.x + lane.queue.w + NODE_INSET);
    }
    y += shift;
    const placed = new Set(nodes.filter((n) => !n.fold).map((n) => n.id));
    const edges = [];
    for (const n of nodes) {
      if (n.fold) continue;
      for (const a of n.task.after) {
        const up = byId.get(a);
        if (!up || !placed.has(a)) continue;
        const upNode = nodes.find((m) => m.id === a);
        let cls = '';
        if (DEAD_STATES.includes(up.state)) cls = 'dead';
        else if (isStuck(up)) cls = 'hot';
        const q = !!(n.qrow || upNode.qrow);
        edges.push({ from: n.id, to: a, cls, q, sameCol: n.col === upNode.col && !q });
      }
    }
    const cols = COLUMNS.map((c) => ({ ...c, x: colX[c.key], w: colW[c.key], stub: !used.has(c.key),
      count: c.key === DONE_STAGE ? [...done.values()].reduce((s, v) => s + v.count, 0)
        : nodes.filter((n) => !n.fold && n.col === c.key).length + (c.key === 'queued' ? hiddenQueued : 0) }));
    const idleY = y;
    if (idle.length) y += COMPACT_H;
    return { W, H: y, idleY, cols, lanes, idle, nodes, edges, byId };
  }

  // edgePath is the SVG path of a wait from the waiting node to its dependency; pos maps a node id to its measured
  // x, y, w and h. Two nodes of one column are joined vertically, top of the waiting node to bottom of its predecessor.
  function edgePath(e, pos) {
    const me = pos.get(e.from);
    const dep = pos.get(e.to);
    const mid = (n) => n.y + n.h / 2;
    if (e.sameCol) {
      const x = me.x + EDGE_INSET;
      return 'M' + x + ' ' + me.y + ' L' + x + ' ' + (dep.y + dep.h);
    }
    if (dep.x > me.x) return 'M' + (me.x + me.w) + ' ' + mid(me) + ' L' + dep.x + ' ' + mid(dep);
    const x2 = dep.x + dep.w;
    return 'M' + me.x + ' ' + mid(me) + ' C' + (me.x - 30) + ' ' + mid(me) + ' ' + (x2 + 30) + ' ' + mid(dep) + ' ' + x2 + ' ' + mid(dep);
  }

  // agoLabel is how long before nowMs the ISO time iso lies, in the largest whole unit; empty when it is unknown.
  function agoLabel(iso, nowMs) {
    const then = Date.parse(iso);
    if (!then) return '';
    const min = Math.max(0, Math.floor((nowMs - then) / 60000));
    if (min < 1) return 'just now';
    if (min < 60) return min + ' min ago';
    if (min < 1440) return Math.floor(min / 60) + ' h ago';
    return Math.floor(min / 1440) + ' d ago';
  }

  return { agoLabel, COLUMNS, STAGES, STUB_W, NODE_W, DONE_W, ROW_H, LANE_HEAD, LANE_PAD, COMPACT_H, QROW_H, QCOL_W, QCOL_GAP, QINDENT, QUEUED_FOLD_MIN, FOLD_ID, QUEUED_FOLD_ID, BACKLOG_FOLD_ID,
    RED_KINDS, edgePath, isGateRed, isGateWatch, pillLabel, stageOf, pillState, isStuck, openDownstream, chainsOf, layout };
})();

export const { STAGES, LANE_HEAD } = Pipeline;

for (const [phase, g] of Object.entries(GATE_STYLES)) STATES[GATE_PREFIX + phase] = { label: g.word, color: g.color, column: 'gating' };
STATES[GATE_PREFIX + 'unknown'] = { label: GATE_UNKNOWN_WORD, color: GATE_UNKNOWN.color, column: 'gating' };
for (const r of Object.values(Pipeline.RED_KINDS)) STATES[r.state] = { label: r.label, color: r.color, column: 'gating' };
