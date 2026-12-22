// The Queue view's drop planning (docs/dev/spec/ui.md "Drag and drop", SCENARIOS UI-R35, UI-R36): where a dragged
// task lands, which lane (fix lane, high, normal) that is, the queue batch it sends and the pill the ghost shows.
// Pure: no DOM, so it is tested without a browser.

export const LANE_FIX = 0;
export const LANE_HIGH = 1;
export const LANE_NORMAL = 2;
// LANE_KEYS name the lanes in data-band; LANE_LABELS in the pill and the band labels.
export const LANE_KEYS = ['fix', 'high', 'normal'];
export const LANE_LABELS = ['fix lane', 'high', 'normal'];
const PRIORITY_OF = { [LANE_HIGH]: 'high', [LANE_NORMAL]: 'normal' };
// CHAIN_CONFIRM_MIN is the block size (the task and its chain) from which a move waits for an inline confirm.
export const CHAIN_CONFIRM_MIN = 6;
export const PLACE_BEFORE = 'before';
export const PLACE_AFTER = 'after';

// laneOf is the lane the picker tries a ready entry in: fix lane, high, the rest.
export const laneOf = (e) => (e.fix_lane ? LANE_FIX : e.priority === PRIORITY_OF[LANE_HIGH] ? LANE_HIGH : LANE_NORMAL);

// REFUSE holds the reasons a drop target is refused; each reads after "<id> stays where it was: ".
export const REFUSE = {
  laneEdge: 'fix lane tasks and other tasks keep separate orders',
  project: (p) => 'the order is per project and ' + p + ' is another one',
  running: 'running and gated tasks stay on top',
  chain: (head) => 'it waits in the chain of ' + head + ' and stays there',
  prereq: (pre) => 'it waits for ' + pre + ', so it cannot go before it',
  dependent: (dep) => dep + ' waits for it, so it cannot go behind ' + dep,
  fixLane: 'the fix lane keeps its own order',
};

// dropLane is the lane a drop between rest[slot-1] and rest[slot] joins: the task's own lane when a neighbour is in
// it, else the less urgent of the two neighbours (so a border drop never escalates further than it must).
export function dropLane(rest, slot, own) {
  const up = slot > 0 ? laneOf(rest[slot - 1]) : -1;
  const down = slot < rest.length ? laneOf(rest[slot]) : -1;
  if (up === own || down === own || (up < 0 && down < 0)) return own;
  return Math.max(up, down);
}

// sameSide are the tasks of list on the same side of the fix lane as me; no move crosses its edge.
export const sameSide = (me, list) => list.filter((x) => !!x.fix_lane === !!me.fix_lane);

// neighbours are the rows the buttons and Alt+Up/Down place ready[i] before and after: adjacent and on its side.
export const neighbours = (me, ready, i) => [sameSide(me, ready.slice(Math.max(0, i - 1), i))[0], sameSide(me, ready.slice(i + 1, i + 2))[0]];

// chainOps are the ops that keep a chain right behind its head, in the order given; a priority moves along.
export function chainOps(head, kids, priority) {
  return kids.map((k, i) => ({ task: k.id, place: PLACE_AFTER, ref: i ? kids[i - 1].id : head, ...(priority ? { priority } : {}) }));
}

// planDrop plans a ready task dropped at slot of the ready order without it (0 = first). kids is the chain that
// travels along. The plan names the positions (1-based), the lanes, the preview order and the batch ops; expedite
// when it lands in the fix lane, noop when nothing changes, refused with a reason when it may not go there.
export function planDrop(ready, id, slot, chain = []) {
  const me = ready.find((e) => e.id === id);
  const kids = sameSide(me, chain);
  const rest = ready.filter((e) => e.id !== id);
  const s = Math.max(0, Math.min(rest.length, slot));
  const own = laneOf(me);
  const lane = dropLane(rest, s, own);
  const plan = { id, from: me.position, to: s + 1, laneFrom: own, lane, chained: kids.length, block: 1 + kids.length, ops: [] };
  if (own === LANE_FIX) return plan.to === plan.from ? { ...plan, noop: true } : { ...plan, refused: REFUSE.fixLane };
  if (lane === LANE_FIX) return { ...plan, expedite: true };
  plan.order = [...rest.slice(0, s).map((e) => e.id), id, ...rest.slice(s).map((e) => e.id)];
  const priority = lane !== own ? PRIORITY_OF[lane] : '';
  if (!priority && plan.to === plan.from) return { ...plan, noop: true };
  const next = rest.slice(s).find((e) => laneOf(e) === lane);
  const prev = rest.slice(0, s).reverse().find((e) => laneOf(e) === lane);
  const place = next ? { place: PLACE_BEFORE, ref: next.id } : prev ? { place: PLACE_AFTER, ref: prev.id } : {}; // {}: the only task
  plan.priority = priority;
  plan.ops = [{ task: id, ...(priority ? { priority } : {}), ...place }, ...chainOps(id, kids, priority)];
  return plan;
}

// prereqs is every task of kids (and beyond) that id waits for, through the after links inside the chain.
function prereqs(kids, id) {
  const byId = new Map(kids.map((k) => [k.id, k]));
  const out = new Set();
  const walk = (k) => {
    for (const a of (k && k.after) || []) if (!out.has(a)) { out.add(a); walk(byId.get(a)); }
  };
  walk(byId.get(id));
  return out;
}

// planKidDrop plans a waiting task dropped at slot of its chain's fold without it: it never goes before a task it
// waits for, nor behind one that waits for it.
export function planKidDrop(kids, id, slot, head) {
  const rest = kids.filter((k) => k.id !== id);
  const s = Math.max(0, Math.min(rest.length, slot));
  const plan = { id, head, kid: true, from: kids.findIndex((k) => k.id === id) + 1, to: s + 1, block: 1, ops: [] };
  const mine = prereqs(kids, id);
  const pre = rest.slice(s).find((k) => mine.has(k.id));
  if (pre) return { ...plan, refused: REFUSE.prereq(pre.id) };
  const dep = rest.slice(0, s).find((k) => prereqs(kids, k.id).has(id));
  if (dep) return { ...plan, refused: REFUSE.dependent(dep.id) };
  if (plan.to === plan.from) return { ...plan, noop: true };
  const me = kids[plan.from - 1];
  const next = sameSide(me, rest.slice(s))[0];
  const prev = sameSide(me, rest.slice(0, s)).pop();
  if (!next && !prev) return { ...plan, refused: REFUSE.laneEdge };
  plan.ops = [{ task: id, ...(next ? { place: PLACE_BEFORE, ref: next.id } : { place: PLACE_AFTER, ref: prev.id }) }];
  return plan;
}

// pill is the ghost's line: "#6 → #2 · normal → high · passes 4 · +3 chained", or the reason it is refused.
export function pill(plan) {
  if (plan.refused) return '✕ ' + plan.refused;
  if (plan.kid) return '#' + plan.from + ' → #' + plan.to + ' in the chain of ' + plan.head;
  if (plan.expedite) return '#' + plan.from + ' → fix lane · expedite, needs a reason';
  const parts = ['#' + plan.from + ' → #' + plan.to];
  if (plan.lane !== plan.laneFrom) parts.push(LANE_LABELS[plan.laneFrom] + ' → ' + LANE_LABELS[plan.lane]);
  const d = plan.from - plan.to;
  if (d > 0) parts.push('passes ' + d);
  else if (d < 0) parts.push('lets ' + -d + ' pass');
  if (plan.chained) parts.push('+' + plan.chained + ' chained');
  return parts.join(' · ');
}

// chainNote is the effect line's tail for a move that took its chain along.
export const chainNote = (n) => (n ? ' with its ' + n + ' chained task' + (n === 1 ? '' : 's') : '');
