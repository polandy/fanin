'use strict';
// SCENARIOS UI-R05: the render check's viewport matrix and its sideways-scroll verdict (pure Node, runs in make ci).
const test = require('node:test');
const assert = require('node:assert');
const { VIEWPORTS, VIEWS, sidewaysScroll, viewportsOf } = require('./shoot.js');

const byName = Object.fromEntries(VIEWPORTS.map((v) => [v.name, v]));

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

test('UI-R12 UI-R38 only the large and the hundreds views run at 1440', () => {
  assert.deepStrictEqual(VIEWS.filter((v) => viewportsOf(v).includes('1440')).map((v) => v.name), ['pipeline-large', 'pipeline-hundreds']);
});

test('UI-R38 the 400-task fixture is shot on the desktop and the phone, each with a check', () => {
  const hundreds = VIEWS.filter((v) => v.fixture === 'hundreds');
  assert.deepStrictEqual(hundreds.map((v) => [v.name, v.viewports]), [['pipeline-hundreds', ['1440']], ['pipeline-phone-hundreds', ['390']]]);
  for (const v of hundreds) assert.strictEqual(typeof v.check, 'function', v.name + ' has a check');
});
