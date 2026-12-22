'use strict';
// SCENARIOS UI-R14a: focus, dialogs and names, and the axe-core gate over every view of the render fixture.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

// The page's CSP forbids inline scripts; the axe pages bypass it to inject axe-core.
const AXE = require.resolve('axe-core/axe.min.js');
const FIXTURE_UI = `${H.fixtureBase()}/ui`;
const DESKTOP = { width: 1280, height: 800 };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };

// The axe gate: every view of the render fixture, desktop and phone, with zero violations.
const AXE_VIEWS = [
  { name: 'pipeline', hash: '#pipeline', ready: '#pipe[data-ready]' },
  { name: 'pipeline with the drawer', hash: '#pipeline', ready: '#pipe[data-ready]', open: (p) => p.locator('.node[data-id]').first().click(), done: '#drawer .dclose' },
  { name: 'decisions', hash: '#decisions' },
  { name: 'hosts', hash: '#hosts' },
  { name: 'deploy', hash: '#deploy', ready: '#main .deploy-view .deploy-row[data-row=ci] .deploy-chip.red' },
  { name: 'needs you', hash: '#needs', ready: '#review .rcard' },
  { name: 'task', hash: '#task/fanin-cutover-2', ready: '#taskpage[data-ready]' },
  { name: 'now (phone)', hash: '#now', ready: '.now', ...PHONE },
  { name: 'projects (phone)', hash: '#projects', ready: '.mproj', ...PHONE },
  { name: 'deploy (phone)', hash: '#deploy', ready: '#main .deploy-view .deploy-row[data-row=ci] .deploy-chip.red', ...PHONE },
  { name: 'needs you (phone)', hash: '#needs', ready: '#review .rcard', ...PHONE },
  { name: 'task (phone)', hash: '#task/fanin-cutover-2', ready: '#taskpage[data-ready]', ...PHONE },
  // UI-R53: the anchored accordion with a card and a task section open.
  { name: 'projects (phone) with a card open', hash: '#projects', ready: '.mproj', ...PHONE, open: (p) => p.locator('.mproj-h').first().click(), done: '.disc-bar' },
  { name: 'task (phone) with a section open', hash: '#task/fanin-cutover-2?section=activity', ready: '.tp-sec.open', ...PHONE },
];

async function axe(page) {
  await page.addScriptTag({ path: AXE });
  return page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
    .map((v) => v.id + ' (' + v.impact + '): ' + v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
}

test('UI-R14a axe-core finds no violation in any view', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  for (const v of AXE_VIEWS) {
    await t.test(v.name, async () => {
      const { name, open, done, viewport = DESKTOP, ...opts } = v;
      await H.withPage(browser, FIXTURE_UI, { viewport, bypassCSP: true, ...opts }, async ({ page, errors }) => {
        if (open) { await open(page); await page.waitForSelector(done); }
        assert.deepStrictEqual(await axe(page), [], name);
        assert.deepStrictEqual(errors, []);
      });
    });
  }
});

// UI-R56: the decisions log and the task's Decisions section, with the overturn form and the confirm card open, pass axe on a
// stub daemon at the phone and the desktop width; the section head names what it controls and the filters are labelled groups.
test('UI-R56 axe-core finds no violation on #decisions and the Decisions section', async (t) => {
  const dec = (id, state, extra = {}) => ({ id, task_id: 'a-run', run_id: 'r1', project: 'a', question: 'Which store for ' + id + '?', options: [{ label: 'no' }, { label: 'SQLite' }],
    chosen: 2, why: 'simple', state, decided_at: '2026-11-28T08:10:00Z', pr: 7, ...extra });
  const rows = [dec('d1', 'confirmed', { resolved_by: 'merge', spec_path: 'docs/dev/spec/x.md', spec_anchor: 'store' }), dec('d2', 'pending'), dec('d3', 'void'), dec('d4', 'overturned', { follow_up: 'a-q1', text: 'other' })];
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  daemon.state.decisions = rows;
  daemon.state.details['a-run'] = { task: snapshotOf().tasks[0], runs: [], events: [], decisions: rows, decisions_summary: '4 decided' };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const [name, view] of [['390', PHONE], ['1440', { viewport: { width: 1440, height: 900 } }]]) {
    await t.test(name + ': #decisions', async () => {
      await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#dlog-body .drow', bypassCSP: true, ...view }, async ({ page, errors }) => {
        assert.deepStrictEqual(await axe(page), []);
        assert.deepStrictEqual(await page.locator('.dgroup').evaluateAll((g) => g.map((n) => [n.getAttribute('role'), n.getAttribute('aria-label')])), [['group', 'Project'], ['group', 'State']]);
        assert.strictEqual(await page.locator('.dchip:not([aria-pressed])').count(), 0);
        assert.strictEqual(await page.locator('#dlog-status').getAttribute('role'), 'status');
        assert.deepStrictEqual(errors, []);
      });
    });
    await t.test(name + ': the task page with the section open, the overturn form and the confirm card', async () => {
      await H.withPage(browser, daemon.base, { hash: '#task/a-run?section=decisions', ready: '.tp-sec.open .dtask', bypassCSP: true, ...view }, async ({ page, errors }) => {
        const head = page.locator('.tp-sec[data-sec="decisions"] .tp-sec-h');
        assert.strictEqual(await head.getAttribute('aria-expanded'), 'true');
        assert.ok(await head.getAttribute('aria-controls'));
        assert.deepStrictEqual(await axe(page), [], 'section open');
        await page.locator('[data-overturn]').first().click();
        assert.deepStrictEqual(await axe(page), [], 'form');
        await page.locator('.dov textarea').fill('use files');
        await page.locator('.dov-next').click();
        assert.deepStrictEqual(await axe(page), [], 'confirm card');
        assert.deepStrictEqual(errors, []);
      });
    });
  }
});

// snapshotOf has two projects with a chain, singles in several columns and three items that need the owner.
function snapshotOf() {
  const task = (id, project, state, extra) => H.task(id, project, state, { title: 'Title of ' + id, ...extra });
  return H.snapshotOf({
    projects: ['a', 'b'],
    tasks: [
      task('a-run', 'a', 'running'), task('a-q1', 'a', 'queued'), task('a-ask', 'a', 'needs_owner'),
      task('a-dep', 'a', 'queued', { after: ['a-run'] }), task('a-bad', 'a', 'failed'),
      task('b-q', 'b', 'queued'), task('b-run', 'b', 'running'),
      task('b-rdy', 'b', 'gating', { pr: 9, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 9, head: 'abc', summary: 'CI green' } }),
    ],
    project_info: [{ name: 'a', max_parallel: 2, paused: false, color: 'blue' }, { name: 'b', max_parallel: 2, paused: false, color: 'teal' }],
    questions: [H.question('q1', 'a-ask', { project: 'a' })],
  });
}

// emptied waits for the inspector to show its empty state again after a close.
const emptied = (page) => page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Overview');

const focused = (page) => page.evaluate(() => {
  const a = document.activeElement;
  return a ? a.tagName.toLowerCase() + (a.id ? '#' + a.id : '') + (a.dataset.id ? '[' + a.dataset.id + ']' : '') + ' ' + a.textContent.trim().slice(0, 40) : '';
});

test('UI-R14a focus, dialogs and names', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desktop = (fn) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, fn);
  const phone = (fn) => H.withPage(browser, daemon.base, { hash: '#now', ready: '.now', ...PHONE }, fn);

  await t.test('the inspector is a dialog: focus to its title on select, Escape empties it, focus back to the node', async () => {
    await desktop(async ({ page, errors }) => {
      await page.waitForSelector('dialog#drawer[open]');
      assert.strictEqual(await page.evaluate(() => document.activeElement === document.body || document.activeElement.id === 'main'), true, 'the open inspector takes no focus');
      await page.locator('.node[data-id="a-bad"]').focus();
      await page.keyboard.press('Enter');
      await page.waitForFunction(() => document.activeElement.id === 'drawer-title' && document.activeElement.textContent === 'Title of a-bad');
      const labelled = await page.evaluate(() => {
        const d = document.getElementById('drawer');
        return document.getElementById(d.getAttribute('aria-labelledby')).textContent;
      });
      assert.strictEqual(labelled, 'Title of a-bad');
      await page.keyboard.press('Escape');
      await emptied(page);
      assert.match(await focused(page), /^a\[a-bad\]/);
      await page.locator('.node[data-id="a-run"]').click();
      await page.locator('#drawer .dclose').click();
      await emptied(page);
      assert.match(await focused(page), /^a\[a-run\]/);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('the drawer moves focus to the new title when another node is picked while it is open', async () => {
    await desktop(async ({ page }) => {
      await page.locator('.node[data-id="a-run"]').click();
      await page.waitForFunction(() => document.activeElement.textContent === 'Title of a-run');
      await page.locator('.node[data-id="b-run"]').click();
      await page.waitForFunction(() => document.activeElement.textContent === 'Title of b-run');
      await page.keyboard.press('Escape');
      await emptied(page);
      assert.match(await focused(page), /^a\[b-run\]/);
    });
  });

  await t.test('Needs you moves focus to the item heading and Escape gives it back to the opener', async () => {
    await desktop(async ({ page }) => {
      await page.locator('#needs-btn').focus();
      await page.keyboard.press('Enter');
      await page.waitForSelector('#review .rcard');
      await page.waitForFunction(() => document.activeElement.matches('#review h2'));
      await page.keyboard.press('Escape');
      await page.waitForSelector('#pipe[data-ready]');
      await page.waitForFunction(() => document.activeElement.id === 'needs-btn');
    });
  });

  await t.test('on the phone Review all opens the pass at its heading, and closing focuses Review all again', async () => {
    await phone(async ({ page }) => {
      await page.locator('a.now-review').tap();
      await page.waitForSelector('#review .rcard');
      await page.waitForFunction(() => document.activeElement.matches('#review h2'));
      await page.locator('#review .rclose').tap();
      await page.waitForSelector('.now');
      await page.waitForFunction(() => document.activeElement.matches('a.now-review'));
    });
  });

  await t.test('the tab counter reads "3 need you" for a screen reader', async () => {
    await phone(async ({ page }) => {
      assert.strictEqual(await page.locator('#needs-tab .count').innerText(), '3');
      await page.getByRole('link', { name: 'Now 3 need you' }).waitFor();
    });
  });

  await t.test('a node name starts with the visible title, then state and id', async () => {
    await desktop(async ({ page }) => {
      await page.getByRole('link', { name: /^Title of a-bad ?, failed, a-bad(\s|$)/ }).waitFor();
      await page.getByRole('link', { name: /^Title of b-rdy ?, ready for go, b-rdy(\s|$)/ }).waitFor();
      assert.strictEqual(await page.locator('.node[data-id="a-bad"]').getAttribute('aria-label'), null);
    });
  });

  await t.test('cards follow their lane head in the DOM: the band, then column by column, top to bottom', async () => {
    await desktop(async ({ page }) => {
      const order = await page.evaluate(() => {
        const lanes = [...document.querySelectorAll('.lane')];
        return [...document.querySelectorAll('.lanehead, .node')].map((n) => {
          const r = n.getBoundingClientRect();
          const cell = n.closest('.cell');
          return { lane: lanes.indexOf(n.closest('.lane')), head: n.classList.contains('lanehead'), zone: cell ? 1 + [...cell.parentNode.children].indexOf(cell) : 0, x: r.left, y: r.top };
        });
      });
      const sorted = [...order].sort((p, q) => p.lane - q.lane || (q.head ? 1 : 0) - (p.head ? 1 : 0) || p.zone - q.zone || p.y - q.y || p.x - q.x);
      assert.ok(order.filter((o) => !o.head).length >= 5, 'every moving or owner task is a card');
      assert.deepStrictEqual(order, sorted);
    });
  });

  await t.test('the skip link is the first stop and moves focus to the main content without a route change', async () => {
    await desktop(async ({ page }) => {
      await page.keyboard.press('Tab');
      assert.strictEqual(await focused(page), 'a#skip Skip to content');
      await page.keyboard.press('Enter');
      assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'main');
      assert.strictEqual(await page.evaluate(() => location.hash), '#pipeline');
    });
  });

  await t.test('each view names itself and the counter in the title', async () => {
    await desktop(async ({ page }) => {
      assert.strictEqual(await page.title(), '(3) Pipeline · fanin');
      await page.evaluate(() => { location.hash = '#hosts'; });
      await page.waitForFunction(() => document.title === '(3) Hosts · fanin');
      await page.evaluate(() => { location.hash = '#task/a-run'; });
      await page.waitForFunction(() => document.title === '(3) Title of a-run · fanin');
    });
    await phone(async ({ page }) => {
      assert.strictEqual(await page.title(), '(3) Now · fanin');
    });
  });
});

// SCENARIOS UI-R14a: the pipeline's tab order is the visual order and the focus ring is visible on every node.
test('UI-R14a pipeline focus order and focus ring', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const VIEW = { width: 1440, height: 900 };
  const open = (fn, ctx = {}) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: VIEW, ...ctx }, fn);

  await t.test('Tab never moves left within a lane and never back to an earlier lane', async () => {
    await open(async ({ page }) => {
      const nodes = await page.evaluate(() => document.querySelectorAll('.node').length);
      const seen = [];
      for (let i = 0; i < 120; i++) {
        await page.keyboard.press('Tab');
        const at = await page.evaluate(() => {
          const a = document.activeElement;
          if (!a || !a.classList.contains('node')) return null;
          const lanes = [...document.querySelectorAll('.lane')];
          const cell = a.closest('.cell');
          return { id: a.dataset.id, lane: lanes.indexOf(a.closest('.lane')), x: cell ? cell.getBoundingClientRect().left : 0 };
        });
        if (at && seen.some((x) => x.id === at.id)) break;
        if (at) seen.push(at);
      }
      assert.strictEqual(seen.length, nodes, 'the walk reached every node: ' + JSON.stringify(seen));
      for (const n of seen) assert.ok(n.lane >= 0, `${n.id} sits in a lane`);
      for (let i = 1; i < seen.length; i++) {
        const [p, c] = [seen[i - 1], seen[i]];
        assert.ok(c.lane >= p.lane, `${p.id} -> ${c.id}: back to an earlier lane`);
        if (c.lane === p.lane) assert.ok(c.x >= p.x, `${p.id} -> ${c.id}: left within a lane`);
      }
    });
  });

  await t.test('a keyboard-focused owner node shows a 2px solid outline at 4px and keeps its red ring', async () => {
    await open(async ({ page }) => {
      const ring = await page.locator('.node.stuck').first().evaluate((n) => getComputedStyle(n).boxShadow);
      for (let i = 0; i < 60 && !(await page.evaluate(() => document.activeElement.matches('.node.stuck'))); i++) await page.keyboard.press('Tab');
      const s = await page.evaluate(() => { const c = getComputedStyle(document.activeElement); return { w: c.outlineWidth, st: c.outlineStyle, off: c.outlineOffset, sh: c.boxShadow }; });
      assert.deepStrictEqual([s.w, s.st, s.off], ['2px', 'solid', '4px']);
      assert.strictEqual(s.sh, ring);
      assert.notStrictEqual(ring, 'none');
    });
  });

  for (const scheme of ['light', 'dark']) {
    await t.test(`the outline has 3:1 contrast against the page in the ${scheme} scheme`, async () => {
      await open(async ({ page }) => {
        for (let i = 0; i < 60 && !(await page.evaluate(() => document.activeElement.matches('.node'))); i++) await page.keyboard.press('Tab');
        const ratio = await page.evaluate(() => {
          const rgb = (c) => c.match(/[\d.]+/g).map(Number);
          const lum = ([r, g, b]) => [r, g, b].map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }).reduce((a, v, i) => a + v * [0.2126, 0.7152, 0.0722][i], 0);
          const a = lum(rgb(getComputedStyle(document.activeElement).outlineColor));
          const b = lum(rgb(getComputedStyle(document.body).backgroundColor));
          return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
        });
        assert.ok(ratio >= 3, `${scheme}: outline contrast ${ratio.toFixed(2)}`);
      }, { colorScheme: scheme });
    });
  }

  await t.test('a mouse click shows no ring', async () => {
    await open(async ({ page }) => {
      await page.locator('.node[data-id="a-run"]').click();
      await page.locator('.node[data-id="a-run"]').focus();
      assert.strictEqual(await page.evaluate(() => document.querySelector('.node[data-id="a-run"]').matches(':focus-visible')), false);
    });
  });
});

// SCENARIOS FV-14 to FV-16: axe finds no violation in the formal views (UI-R14a).
test('UI-R14a axe-core finds no violation in the formal views', async (t) => {
  const prop = { area: 'gate-loop', property: 'gate_loop_liveness', statement: 'gating leads to a read', harm: 'a run hangs', tool: 'tla', tool_version: '1.7.4',
    bounds: '1 run', sync_commit: 'abc1234', coverage: ['internal/gate/*.go'], functions: ['fireGate'], outcome: 'violation', stale: true, checked_at: '2026-12-06T14:00:00Z', run_id: 'r1' };
  const nodes = Array.from({ length: 50 }, (_, i) => ({ id: 's' + i, label: 'state ' + i }));
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  daemon.state.formal.projects.a = { project: 'a', properties: [prop] };
  daemon.state.formal.runs.r1 = { run_id: 'r1', results: [{ area: 'gate-loop', outcome: 'violation', tool: 'tla', tool_version: '1.7.4', bounds: '1 run',
    counterexample: ['tick', 'read'], sync_commit: 'abc1234', head_sha: 'fff0000', checked_at: '2026-12-06T14:00:00Z',
    state_graph: { nodes, edges: nodes.slice(1).map((n, i) => ({ from: 's' + i, to: n.id, label: 'Tick' })) } }] };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const [name, hash, ready] of [['formal properties', '#formal/a', '.fm-prop'], ['formal run', '#formal-run/r1', '.fm-truncated']]) {
    await t.test(name, async () => {
      await H.withPage(browser, daemon.base, { hash, ready, viewport: DESKTOP, bypassCSP: true }, async ({ page, errors }) => {
        assert.deepStrictEqual(await axe(page), [], name);
        assert.deepStrictEqual(errors, []);
      });
    });
  }
});

test('UI-R53 the anchored accordion names its heads, headings and context bar', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const heads = (page) => page.locator('.disc-h').evaluateAll((ns) => ns.map((n) => ({
    id: n.id, expanded: n.getAttribute('aria-expanded'), controls: n.getAttribute('aria-controls'),
    target: !!document.getElementById(n.getAttribute('aria-controls')), heading: n.parentElement.tagName,
  })));
  const bar = (page) => page.locator('.disc-bar').evaluate((n) => ({ tag: n.tagName, label: n.getAttribute('aria-label'),
    live: n.querySelector('.disc-pos').getAttribute('aria-live'), current: n.querySelectorAll('[aria-current="true"]').length }));

  await t.test('Projects: h2 card heads and h3 section heads, each with aria-expanded and aria-controls', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      await page.locator('.mproj-h').first().click();
      await page.locator('.disc-bar .disc-chip').first().click();
      await page.locator('.disc-bar .disc-chip[aria-current="true"]').waitFor();
      const hs = await heads(page);
      assert.ok(hs.some((h) => h.heading === 'H3'), 'the open card has section heads');
      for (const h of hs) {
        assert.ok(['true', 'false'].includes(h.expanded) && h.controls && h.target, JSON.stringify(h));
        assert.strictEqual(h.heading, h.id.includes('--') ? 'H3' : 'H2', h.id);
      }
      assert.deepStrictEqual(await bar(page), { tag: 'NAV', label: 'Where you are', live: 'polite', current: 1 });
    });
  });

  await t.test('task page: h3 section heads with aria-expanded and aria-controls, the bar while one is open', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#task/fanin-cutover-2', ready: '.tp-sec', ...PHONE }, async ({ page }) => {
      for (const h of await heads(page)) assert.ok(h.heading === 'H3' && h.controls && h.target && h.expanded === 'false', JSON.stringify(h));
      await page.locator('.tp-sec-h').first().click();
      await page.locator('.disc-bar').waitFor();
      assert.deepStrictEqual(await bar(page), { tag: 'NAV', label: 'Where you are', live: 'polite', current: 1 });
    });
  });
});

// UI-R60: the New task form with intake findings and the open path picker passes axe at the desktop and the phone width.
test('UI-R60 axe-core finds no violation on #new with findings and the open picker', async (t) => {
  const snap = () => H.snapshotOf({ projects: ['p'], project_info: [{ name: 'p', max_parallel: 1, paused: false, color: 'blue', models: ['opus'], serial_parallel: 'lanes', lanes: ['ui', 'core'] }] });
  const warnings = [{ code: 'short_text', message: 'the text is short' }, { code: 'no_docs', message: 'no line names the docs' }];
  const daemon = await H.startDaemon({ snapshot: snap, command: () => ({ status: 200, body: { warnings, lane: 'core' } }) });
  daemon.state.paths = (project, prefix) => ({ prefix, truncated: false, entries: [{ path: 'internal/', dir: true, files: 3 }, { path: 'README.md' }] });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const [name, opts] of [['desktop', { viewport: DESKTOP }], ['phone', PHONE]]) {
    await t.test(name, async () => {
      await H.withPage(browser, daemon.base, { hash: '#new', ready: '#newtask', bypassCSP: true, ...opts }, async ({ page, errors }) => {
        await page.locator('#newtask [name=project]').selectOption('p');
        await page.locator('#newtask [name=text]').fill('do it');
        await page.locator('#nt-check[data-state="warn"]').waitFor();
        await page.locator('#nt-paths').focus();
        await page.locator('#nt-paths-list [role=option]').first().waitFor();
        await page.locator('#nt-paths').press('ArrowDown');
        assert.strictEqual(await page.locator('#nt-live').textContent(), 'Intake check: 2 warnings.', 'the settled check is announced');
        assert.deepStrictEqual(await axe(page), [], '#new ' + name);
        assert.deepStrictEqual(errors, []);
      });
    });
  }
});
