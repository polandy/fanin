'use strict';
// SCENARIOS UI-2: the shooter's check fails on a page error, a 4xx or 5xx request and horizontal scroll.
const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const { chromium } = require('playwright');
const { inspect, compareViews } = require('./shoot.js');
const path = require('node:path');
const os = require('node:os');
const fs = require('node:fs');

const page = (body) => `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body><main id="main"><p>x</p></main>${body}</body></html>`;
const pages = {
  '/ok': page(''),
  '/pageerror': page('<script>throw new Error("boom")</script>'),
  '/status404': page('<img src="/missing.png" alt="">'),
  '/status500': page('<script src="/broken.js"></script>'),
  '/wide': page('<div style="width:3000px;height:10px"></div>'),
};

test('UI-2 the render check', async (t) => {
  const server = http.createServer((req, res) => {
    if (req.url === '/broken.js') { res.writeHead(500); res.end(); return; }
    const body = pages[req.url];
    if (!body) { res.writeHead(404); res.end(); return; }
    res.writeHead(200, { 'Content-Type': 'text/html' });
    res.end(body);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const base = `http://127.0.0.1:${server.address().port}`;
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); server.close(); });

  const cases = [
    ['a clean page passes', '/ok', null],
    ['a page error fails', '/pageerror', /page error: boom/],
    ['a 404 request fails', '/status404', /answered 404/],
    ['a 500 request fails', '/status500', /answered 500/],
    ['horizontal scroll fails', '/wide', /horizontal scroll/],
  ];
  for (const [name, route, want] of cases) {
    await t.test(name, async () => {
      const { png, problems } = await inspect(browser, { url: base + route, width: 390 });
      assert.ok(png.length > 0);
      if (want === null) assert.deepStrictEqual(problems, []);
      else assert.ok(problems.some((p) => want.test(p)), `problems ${JSON.stringify(problems)} do not match ${want}`);
    });
  }

  await t.test('compare.txt names known views only', () => {
    assert.ok(compareViews(path.join(__dirname, 'compare.txt')).size <= 3);
    const bad = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'cmp-')), 'compare.txt');
    fs.writeFileSync(bad, 'nope\n');
    assert.throws(() => compareViews(bad), /unknown view "nope"/);
  });
});
