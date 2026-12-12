'use strict';
// SCENARIOS UI-30: the forge links of the task page; the pure part, without a browser.
const test = require('node:test');
const assert = require('node:assert');

const load = () => import('../../internal/api/web/forgelinks.js');
const LINKS = { pr: 'https://git.test/o/r/pulls/', commit: 'https://git.test/o/r/commit/', branch: 'https://git.test/o/r/src/branch/', run: 'https://git.test/o/r/actions/runs/' };
const HEAD = '0123abc4567def89';

test('UI-30 a reference gets the URL of its kind; a branch keeps its slashes', async () => {
  const { refHref } = await load();
  assert.strictEqual(refHref(LINKS, 'pr', 7), 'https://git.test/o/r/pulls/7');
  assert.strictEqual(refHref(LINKS, 'commit', HEAD), 'https://git.test/o/r/commit/' + HEAD);
  assert.strictEqual(refHref(LINKS, 'branch', 'feat/a b'), 'https://git.test/o/r/src/branch/feat/a%20b');
  assert.strictEqual(refHref(LINKS, 'run', 99), 'https://git.test/o/r/actions/runs/99');
});

test('UI-30 without forge links every reference is plain text', async () => {
  const { refHref, linkSegments } = await load();
  assert.strictEqual(refHref(undefined, 'pr', 7), '');
  assert.strictEqual(refHref({}, 'commit', HEAD), '');
  assert.deepStrictEqual(linkSegments('head ' + HEAD, { shas: [HEAD], pr: 7 }), [{ text: 'head ' + HEAD }]);
});

test('UI-30 a SHA of the task in a free-text detail is linked, short or full, with its text kept', async () => {
  const { linkSegments } = await load();
  const ctx = { links: LINKS, shas: [HEAD] };
  assert.deepStrictEqual(linkSegments('waits at head 0123abc, then ' + HEAD + '.', ctx), [
    { text: 'waits at head ' }, { text: '0123abc', href: LINKS.commit + '0123abc' },
    { text: ', then ' }, { text: HEAD, href: LINKS.commit + HEAD }, { text: '.' }]);
});

test('UI-30 a hex-like word that is not a SHA of the task is left alone', async () => {
  const { linkSegments } = await load();
  const ctx = { links: LINKS, shas: [HEAD] };
  for (const s of ['deadbeef is a word', 'build 1234567 ok', 'abc123 too short', 'cafebabe0123abc']) {
    assert.deepStrictEqual(linkSegments(s, ctx), [{ text: s }], s);
  }
  assert.deepStrictEqual(linkSegments('no shas known 0123abc', { links: LINKS, shas: [] }), [{ text: 'no shas known 0123abc' }]);
});

test('UI-30 the task\'s own PR reference is linked, another PR is not', async () => {
  const { linkSegments } = await load();
  assert.deepStrictEqual(linkSegments('PR #7 and PR #8', { links: LINKS, shas: [], pr: 7 }), [
    { text: 'PR #7', href: LINKS.pr + '7' }, { text: ' and PR #8' }]);
});
