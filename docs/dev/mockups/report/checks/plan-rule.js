'use strict';
// The counting rule of the plan, as a reference, and its proof. Run: node plan-rule.js
// task: {id, project, state: 'open'|'done'|'canceled', created, ended, by} (by = superseded_by, ended = 0 while open)
const assert = require('assert');
// A replacement takes over at most one predecessor: the one created first, and only one not created after it.
function items(tasks) {
  const byId = new Map(tasks.map((t) => [t.id, t])), takes = new Map(), taken = new Set();
  for (const o of [...tasks].sort((a, b) => a.created - b.created || (a.id < b.id ? -1 : 1))) {
    const n = o.state === 'canceled' && o.by ? byId.get(o.by) : null;
    if (n && o.created <= n.created && !takes.has(n.id)) { takes.set(n.id, o.id); taken.add(o.id); }
  }
  return tasks.filter((t) => !taken.has(t.id)).map((end) => { // one item per path of replacements, told by its last task
    let first = end, hops = 0; while (takes.has(first.id)) { first = byId.get(takes.get(first.id)); if (++hops > tasks.length) throw new Error('cycle'); }
    return { from: first.created, state: end.state, to: end.state === 'open' ? 0 : end.ended };
  });
}
function count(its, a, b) { const c = { added: 0, dropped: 0, finished: 0 }; for (const i of its) { if (i.from > a && i.from <= b) c.added++; if (i.state === 'canceled' && i.to > a && i.to <= b) c.dropped++; if (i.state === 'done' && i.to > a && i.to <= b) c.finished++; } return c; }
const openAt = (its, t) => its.filter((i) => i.from <= t && (!i.to || i.to > t)).length;
module.exports = { items, count, openAt };
if (require.main === module) {
  const T = (id, created, state, ended, by) => ({ id, created, state, ended: ended || 0, by: by || '' });
  const cases = [
    ['merged', [T('a', 1, 'done', 5)], { added: 1, dropped: 0, finished: 1 }, 0],
    ['cancelled, nothing takes over', [T('a', 1, 'canceled', 5)], { added: 1, dropped: 1, finished: 0 }, 0],
    ['cancelled with a replacement', [T('a', 1, 'canceled', 5, 'b'), T('b', 5, 'open')], { added: 1, dropped: 0, finished: 0 }, 1],
    ['replaced twice, then merged', [T('a', 1, 'canceled', 5, 'b'), T('b', 4, 'canceled', 7, 'c'), T('c', 7, 'done', 9)], { added: 1, dropped: 0, finished: 1 }, 0],
    ['three folded into one', [T('a', 1, 'canceled', 5, 'd'), T('b', 2, 'canceled', 5, 'd'), T('c', 3, 'canceled', 5, 'd'), T('d', 5, 'open')], { added: 3, dropped: 2, finished: 0 }, 1],
    ['the replacement existed before', [T('b', 1, 'open'), T('a', 2, 'canceled', 5, 'b')], { added: 2, dropped: 1, finished: 0 }, 1],
    ['an open task that ran three times is one task', [T('a', 1, 'open')], { added: 1, dropped: 0, finished: 0 }, 1],
  ];
  for (const [name, ts, want, open] of cases) { const its = items(ts); assert.deepStrictEqual(count(its, 0, 100), want, name); assert.strictEqual(openAt(its, 100), open, name); }
  let s = 7; const r = () => (s = (s * 48271) % 2147483647) / 2147483647; let points = 0;
  for (let round = 0; round < 200; round++) {
    const ts = []; for (let i = 0; i < 120; i++) { const c = Math.floor(r() * 900), x = r(), st = x < 0.5 ? 'done' : x < 0.8 ? 'canceled' : 'open'; ts.push(T('t' + String(i).padStart(3, '0'), c, st, st === 'open' ? 0 : c + 1 + Math.floor(r() * 90))); }
    for (const t of ts) if (t.state === 'canceled' && r() < 0.6) { const n = ts[Math.floor(r() * ts.length)]; if (n !== t && (n.created > t.created)) t.by = n.id; }
    const its = items(ts), a = Math.floor(r() * 500), base = openAt(its, a);
    for (let t = a; t <= 1000; t += 13) { const c = count(its, a, t), scope = base + c.added - c.dropped; assert.strictEqual(openAt(its, t), scope - c.finished, 'round ' + round + ' at ' + t); points++; }
    const all = count(its, -1, 5000); assert.strictEqual(its.length, all.added); assert.strictEqual(all.finished, ts.filter((t) => t.state === 'done').length, 'every finished task once'); assert.strictEqual(openAt(its, 5000), ts.filter((t) => t.state === 'open').length);
  }
  console.log('PASS plan-rule: ' + cases.length + ' cases, ' + points + ' points of 200 random histories: open = planned in total - done');
}
