'use strict';
// SCENARIOS UI-R05: the render check's viewport matrix and its sideways-scroll verdict (pure Node, runs in make ci).
const test = require('node:test');
const assert = require('node:assert');
const { VIEWPORTS, DEVICE_VIEWPORTS, VIEWS, sidewaysScroll, viewportsOf } = require('./shoot.js');

const byName = Object.fromEntries([...VIEWPORTS, ...DEVICE_VIEWPORTS].map((v) => [v.name, v]));

test('UI-R05 the matrix has the desktop, three phone widths and the phone in landscape', () => {
  assert.deepStrictEqual(VIEWPORTS.map((v) => [v.name, v.width, v.height]), [
    ['1280', 1280, 900], ['1440', 1440, 900], ['390', 390, 900], ['360', 360, 900], ['320', 320, 900], ['844x390', 844, 390],
  ]);
});

test('UI-R05 every view names known viewports, and the phone cards run at every phone viewport', () => {
  for (const v of VIEWS) {
    for (const name of viewportsOf(v)) assert.ok(byName[name], `${v.name}: unknown viewport ${name}`);
  }
  const phone = VIEWS.find((v) => v.name === 'pipeline-phone');
  assert.deepStrictEqual(phone.viewports, ['390', '360', '320', '844x390']);
  assert.deepStrictEqual(VIEWS.find((v) => v.name === 'pipeline').viewports, ['1280']);
  assert.deepStrictEqual(VIEWS.find((v) => v.name === 'pipeline-large').viewports, ['1440']);
  assert.deepStrictEqual(VIEWS.find((v) => v.name === 'pipeline-phone-large').viewports, ['390']);
});

test('UI-R05 the body scrolling sideways is a problem, the viewport width is not', () => {
  assert.strictEqual(sidewaysScroll({ root: 320, body: 320, inner: 320 }), null);
  assert.match(sidewaysScroll({ root: 400, body: 320, inner: 320 }), /scrollWidth 400 > innerWidth 320/);
  assert.match(sidewaysScroll({ root: 320, body: 335, inner: 320 }), /body scrollWidth 335 > innerWidth 320/);
});

test('UI-R12 UI-R38 UI-R57 only the large and the hundreds views and the decisions views run at 1440', () => {
  const decisions = ['decisions', ...['merged', 'pr-blocked', 'void', 'overturned', 'none'].map((n) => 'task-decisions-' + n)];
  assert.deepStrictEqual(VIEWS.filter((v) => viewportsOf(v).includes('1440')).map((v) => v.name), [...decisions, 'pipeline-large', 'pipeline-hundreds']);
});

test('UI-R38 the 400-task fixture is shot on the desktop and the phone, each with a check', () => {
  const hundreds = VIEWS.filter((v) => v.fixture === 'hundreds');
  assert.deepStrictEqual(hundreds.map((v) => [v.name, v.viewports]), [['pipeline-hundreds', ['1440']], ['pipeline-phone-hundreds', ['390']]]);
  for (const v of hundreds) assert.strictEqual(typeof v.check, 'function', v.name + ' has a check');
});

test('UI-R53 the anchored accordion is shot closed, open and after close at 390x844, 360x780 and 1194x834, light and dark', () => {
  assert.deepStrictEqual(DEVICE_VIEWPORTS.map((v) => [v.name, v.width, v.height]), [['390x844', 390, 844], ['360x780', 360, 780], ['1194x834', 1194, 834]]);
  const disc = VIEWS.filter((v) => /^(projects|task)-(closed|open|section-open|after-close)$/.test(v.name));
  assert.deepStrictEqual(disc.map((v) => v.name), ['projects-closed', 'projects-open', 'projects-after-close', 'task-closed', 'task-section-open', 'task-after-close']);
  for (const v of disc) assert.strictEqual(v.schemes, true, v.name + ' is shot light and dark');
  for (const v of disc.filter((x) => x.name.startsWith('task'))) assert.deepStrictEqual(v.viewports, ['390x844', '360x780', '1194x834'], v.name);
  for (const v of disc.filter((x) => /open|after/.test(x.name))) assert.ok(v.act || /section=/.test(v.hash), v.name + ' opens something');
  const large = VIEWS.find((v) => v.name === 'projects-large-waiting');
  assert.deepStrictEqual([large.fixture, large.viewports, large.hash], ['large', ['390x844'], '#projects?open=harbor&section=waiting']);
  assert.strictEqual(typeof large.check, 'function');
});
