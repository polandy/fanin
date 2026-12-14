'use strict';
// SCENARIOS FV-15: the layout of a state graph and its node cap, without a browser.
const test = require('node:test');
const assert = require('node:assert');
let G;
test.before(async () => { G = await import('../../internal/api/web/formalgraph.js'); });

const chain = (n) => ({ nodes: Array.from({ length: n }, (_, i) => ({ id: 's' + i, label: 'state ' + i })),
  edges: Array.from({ length: n - 1 }, (_, i) => ({ from: 's' + i, to: 's' + (i + 1), label: 'Next' })) });

test('FV-15 a graph within the cap is laid out in columns and not truncated', () => {
  const g = G.layoutGraph(chain(3));
  assert.strictEqual(g.truncated, false);
  assert.deepStrictEqual(g.nodes.map((n) => n.col), [0, 1, 2]);
  assert.strictEqual(g.edges.length, 2);
});

test('FV-15 a graph above the cap keeps the first nodes, the edges between them and says truncated', () => {
  const g = G.layoutGraph(chain(G.FORMAL_NODE_CAP + 10));
  assert.strictEqual(g.truncated, true);
  assert.strictEqual(g.nodes.length, G.FORMAL_NODE_CAP);
  assert.strictEqual(g.total, G.FORMAL_NODE_CAP + 10);
  assert.strictEqual(g.edges.length, G.FORMAL_NODE_CAP - 1);
  assert.strictEqual(g.edgeTotal, G.FORMAL_NODE_CAP + 9);
});

test('FV-15 a cycle, a self loop and an unreachable node get a column and no edge is lost', () => {
  const g = G.layoutGraph({ nodes: [{ id: 'a' }, { id: 'b' }, { id: 'c' }], edges: [{ from: 'a', to: 'b' }, { from: 'b', to: 'a' }, { from: 'b', to: 'b' }] });
  assert.strictEqual(g.nodes.length, 3);
  assert.ok(g.nodes.every((n) => Number.isInteger(n.col)));
  assert.strictEqual(g.edges.length, 3);
  assert.strictEqual(G.layoutGraph(null).nodes.length, 0);
});
