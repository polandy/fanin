'use strict';
// SCENARIOS UI-R39, UI-R40: keyed rendering of the board rows (internal/api/web/keyed.js) on a hand-written DOM, no
// browser: a refresh replaces only the rows that changed and keeps the identity of every other node.
const test = require('node:test');
const assert = require('node:assert');

const load = () => import('../../internal/api/web/keyed.js');

// FakeNode is the slice of the DOM keyed.js uses: attributes, child list, insertBefore, remove and isEqualNode.
class FakeNode {
  constructor(name, attrs = {}, text = null) {
    this.nodeName = name;
    this.nodeType = name === '#text' ? 3 : 1;
    this.text = text;
    this.attrs = new Map(Object.entries(attrs));
    this.childNodes = [];
    this.parentNode = null;
  }
  get firstChild() { return this.childNodes[0] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const sib = this.parentNode.childNodes;
    return sib[sib.indexOf(this) + 1] || null;
  }
  getAttribute(k) { return this.attrs.has(k) ? this.attrs.get(k) : null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  removeAttribute(k) { this.attrs.delete(k); }
  hasAttribute(k) { return this.attrs.has(k); }
  getAttributeNames() { return [...this.attrs.keys()]; }
  remove() {
    if (!this.parentNode) return;
    this.parentNode.childNodes.splice(this.parentNode.childNodes.indexOf(this), 1);
    this.parentNode = null;
  }
  insertBefore(node, ref) {
    node.remove();
    const i = ref ? this.childNodes.indexOf(ref) : this.childNodes.length;
    if (i < 0) throw new Error('insertBefore: the reference is not a child');
    this.childNodes.splice(i, 0, node);
    node.parentNode = this;
    return node;
  }
  append(...nodes) { for (const n of nodes) this.insertBefore(n, null); }
  isEqualNode(o) {
    if (!o || o.nodeName !== this.nodeName || o.text !== this.text || o.attrs.size !== this.attrs.size) return false;
    for (const [k, v] of this.attrs) if (o.attrs.get(k) !== v) return false;
    return o.childNodes.length === this.childNodes.length && this.childNodes.every((c, i) => c.isEqualNode(o.childNodes[i]));
  }
}

const h = (name, attrs, ...kids) => {
  const n = new FakeNode(name, attrs);
  n.append(...kids.map((k) => (typeof k === 'string' ? new FakeNode('#text', {}, k) : k)));
  return n;
};

// board builds the pipeline's shape: a keyed canvas with a lane per project, a node per open task and one queue block
// per project whose rows are grouped; queued tasks go to the block.
function board(tasks) {
  const projects = [...new Set(tasks.map((t) => t.project))];
  const kids = [];
  for (const p of projects) {
    kids.push(h('div', { class: 'lane', 'data-key': 'lane:' + p }, p));
    const mine = tasks.filter((t) => t.project === p);
    mine.filter((t) => t.state !== 'queued').forEach((t, i) => kids.push(h('a', { class: 'node', 'data-key': 't:' + t.id, 'data-id': t.id, style: 'top:' + i * 40 + 'px' }, t.title)));
    const queued = mine.filter((t) => t.state === 'queued');
    if (queued.length) {
      kids.push(h('div', { class: 'qblock', 'data-key': 'queue:' + p, 'data-keyed': '', style: 'height:' + queued.length * 28 + 'px' },
        ...queued.map((t, i) => h('a', { class: 'qrow', 'data-key': 't:' + t.id, 'data-id': t.id, 'data-group': t.group || 'ready', style: 'top:' + i * 28 + 'px' }, t.title))));
    }
  }
  return h('div', { class: 'canvas', 'data-keyed': '', 'data-key': 'canvas' }, ...kids);
}

const tasks = () => [
  { id: 'a1', project: 'a', state: 'running', title: 'A one' },
  { id: 'a2', project: 'a', state: 'gating', title: 'A two' },
  { id: 'a3', project: 'a', state: 'queued', title: 'A three' },
  { id: 'a4', project: 'a', state: 'queued', title: 'A four', group: 'predecessor' },
  { id: 'b1', project: 'b', state: 'running', title: 'B one' },
  { id: 'b2', project: 'b', state: 'queued', title: 'B two' },
];

// ids maps every task row under root to its node, by data-id.
function ids(root) {
  const out = new Map();
  const walk = (n) => { if (n.getAttribute && n.getAttribute('data-id')) out.set(n.getAttribute('data-id'), n); n.childNodes.forEach(walk); };
  walk(root);
  return out;
}

// inside says whether node hangs under root.
const inside = (root, node) => { for (let n = node; n; n = n.parentNode) if (n === root) return true; return false; };

// show renders tasks into host the way the pipeline does: patch the live canvas with a fresh build.
async function show(host, list) {
  const { patch, place } = await load();
  const fresh = board(list);
  place(host, [patch(host.firstChild, fresh)]);
  return host.firstChild;
}

test('UI-R39 a refresh that changes one task replaces only that row; every other node keeps its identity', async () => {
  const host = h('main', {});
  const canvas = await show(host, tasks());
  const before = ids(host);
  const blocks = canvas.childNodes.filter((n) => n.getAttribute('class') === 'qblock');
  const changed = tasks();
  changed[0].title = 'A one, renamed';
  const after = await show(host, changed);
  assert.strictEqual(after, canvas, 'the canvas is kept, not rebuilt');
  const now = ids(host);
  assert.notStrictEqual(now.get('a1'), before.get('a1'), 'the changed row is a new node');
  assert.strictEqual(now.get('a1').childNodes[0].text, 'A one, renamed');
  for (const id of ['a2', 'a3', 'a4', 'b1', 'b2']) assert.strictEqual(now.get(id), before.get(id), id + ' keeps its node');
  blocks.forEach((b, i) => assert.strictEqual(after.childNodes.filter((n) => n.getAttribute('class') === 'qblock')[i], b, 'the queue block is kept'));
  assert.strictEqual(before.get('a1').parentNode, null, 'the old row left the DOM');
});

test('UI-R39 an equal refresh replaces nothing', async () => {
  const host = h('main', {});
  await show(host, tasks());
  const before = ids(host);
  const lanes = host.firstChild.childNodes.slice();
  await show(host, tasks());
  for (const [id, n] of ids(host)) assert.strictEqual(n, before.get(id), id + ' keeps its node');
  assert.deepStrictEqual(host.firstChild.childNodes, lanes, 'same children, same order');
});

test('UI-R39 a changed queue row inside a kept block is replaced in place; the block syncs its attributes', async () => {
  const host = h('main', {});
  await show(host, tasks());
  const before = ids(host);
  const block = before.get('a3').parentNode;
  const next = tasks();
  next[2].title = 'A three, renamed';
  next.splice(3, 0, { id: 'a5', project: 'a', state: 'queued', title: 'A five' });
  await show(host, next);
  const now = ids(host);
  assert.strictEqual(now.get('a3').parentNode, block, 'the block is kept');
  assert.strictEqual(block.getAttribute('style'), 'height:84px', 'its height follows the new build');
  assert.notStrictEqual(now.get('a3'), before.get('a3'));
  assert.ok(now.get('a5'), 'the new row is added');
  assert.deepStrictEqual(block.childNodes.map((n) => n.getAttribute('data-id')), ['a3', 'a5', 'a4']);
  assert.notStrictEqual(now.get('a4'), before.get('a4'), 'a4 moved down a row (new top), so it is redrawn');
  for (const id of ['a1', 'a2', 'b1', 'b2']) assert.strictEqual(now.get(id), before.get(id), id + ' keeps its node');
});

test('UI-R40 a removed task\'s row disappears and leaves no stale copy', async () => {
  const host = h('main', {});
  await show(host, tasks());
  const before = ids(host);
  await show(host, tasks().filter((t) => t.id !== 'b2' && t.id !== 'a2'));
  const now = ids(host);
  assert.ok(!now.has('b2') && !now.has('a2'), 'the removed rows are gone');
  for (const id of ['a2', 'b2']) assert.ok(!inside(host, before.get(id)), id + ' left the DOM');
  assert.ok(!host.firstChild.childNodes.some((n) => n.getAttribute('data-key') === 'queue:b'), 'the empty queue block is gone');
  for (const id of ['a1', 'a3', 'a4', 'b1']) assert.strictEqual(now.get(id), before.get(id), id + ' keeps its node');
});

test('UI-R40 a task that changes project moves to the new lane once; the rows around it keep their identity', async () => {
  const host = h('main', {});
  await show(host, tasks());
  const before = ids(host);
  const next = tasks();
  next[1].project = 'b';
  next.push(next.splice(1, 1)[0]);
  await show(host, next);
  const now = ids(host);
  const keys = host.firstChild.childNodes.map((n) => n.getAttribute('data-key'));
  assert.strictEqual(keys.filter((k) => k === 't:a2').length, 1, 'drawn once');
  assert.ok(keys.indexOf('t:a2') > keys.indexOf('lane:b'), 'a2 now sits after lane b: ' + keys.join(' '));
  for (const id of ['a1', 'a3', 'a4', 'b2']) assert.strictEqual(now.get(id), before.get(id), id + ' keeps its node');
});

test('UI-R40 a queued task that changes group is redrawn in its new group; a task leaving the queue leaves the block', async () => {
  const host = h('main', {});
  await show(host, tasks());
  const before = ids(host);
  const block = before.get('a3').parentNode;
  const next = tasks();
  next[2].group = 'active_pr';
  next[3].state = 'running';
  await show(host, next);
  const now = ids(host);
  assert.strictEqual(now.get('a3').getAttribute('data-group'), 'active_pr');
  assert.notStrictEqual(now.get('a3'), before.get('a3'));
  assert.strictEqual(now.get('a4').getAttribute('class'), 'node', 'a4 is a node now');
  assert.notStrictEqual(now.get('a4').parentNode, block, 'a4 left the queue block');
  assert.deepStrictEqual(block.childNodes.map((n) => n.getAttribute('data-id')), ['a3']);
  for (const id of ['a1', 'a2', 'b1', 'b2']) assert.strictEqual(now.get(id), before.get(id), id + ' keeps its node');
});

test('UI-R39 place keeps the nodes in order, inserts new ones and drops the rest; a duplicate key is drawn once', async () => {
  const { place, reconcile } = await load();
  const parent = h('div', {});
  const [x, y, z] = ['x', 'y', 'z'].map((k) => h('a', { 'data-key': k }));
  parent.append(x, y, z, new FakeNode('#text', {}, 'loose'));
  place(parent, [z, x]);
  assert.deepStrictEqual(parent.childNodes, [z, x]);
  const fresh = [h('a', { 'data-key': 'x' }), h('a', { 'data-key': 'x', class: 'dup' })];
  const shown = reconcile(parent, fresh);
  assert.strictEqual(shown[0], x, 'the first x is the kept node');
  assert.strictEqual(shown[1], fresh[1], 'the second x is not matched against the same old node');
  assert.deepStrictEqual(parent.childNodes, [x, fresh[1]]);
});

test('UI-R39 patch replaces a node of another tag or without an old node, and a non-container with new content', async () => {
  const { patch } = await load();
  const n = h('a', { 'data-key': 'k' }, 'new');
  assert.strictEqual(patch(null, n), n);
  assert.strictEqual(patch(h('div', { 'data-key': 'k' }), n), n);
  assert.strictEqual(patch(h('a', { 'data-key': 'k' }, 'old'), n), n);
  const same = h('a', { 'data-key': 'k' }, 'new');
  assert.strictEqual(patch(same, n), same);
  const half = h('div', { 'data-keyed': '' }, 'old');
  assert.strictEqual(patch(half, h('div', {}, 'new')).childNodes[0].text, 'new', 'both must be containers to be patched');
});
