'use strict';
// SCENARIOS UI-23: the hosts view, one card per host with its load, workers per project and the unreachable host.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const worker = (agent, project, taskID, extra = {}) => ({ agent, project, session: 's', status: 'working', kind: 'managed', task_id: taskID, waiting_owner: false, ...extra });
const nuc = {
  name: 'nuc', reachable: true, capacity: 2, used: 1, projects: ['p', 'q'],
  workers: [worker('p-1-r1', 'p', 'p-1'), worker('q-1-r1', 'q', 'q-1'), worker('owner-pane', 'p', '', { kind: 'owner', status: 'idle' })],
};
const stale = { name: 'sentinel', reachable: false, warning: 'herdr did not answer', capacity: 1, used: 1, projects: ['q'], last_seen: at(-600), workers: [] };
const nocap = { name: 'spare', reachable: true, capacity: 0, used: 0, projects: [], workers: [] };
const idle = { name: 'quiet', reachable: true, capacity: 2, used: 0, projects: ['p'], workers: [] };

const snapWith = (hosts) => () => H.snapshotOf({
  projects: ['p', 'q'],
  tasks: [H.task('p-1', 'p', 'running', { model: 'opus' }), H.task('q-1', 'q', 'running', { model: 'haiku' })],
  hosts,
});

async function cards(page) {
  return page.evaluate(() => [...document.querySelectorAll('#main .host-card')].map((c) => ({
    name: c.querySelector('h2').textContent.trim(),
    warn: c.classList.contains('warn'),
    text: c.innerText,
    slots: c.querySelector('.cap') && c.querySelector('.cap').innerText.replace(/\s+/g, ' ').trim(),
    meter: c.querySelector('[role=meter]') && { now: c.querySelector('[role=meter]').getAttribute('aria-valuenow'), max: c.querySelector('[role=meter]').getAttribute('aria-valuemax') },
    links: [...c.querySelectorAll('a')].map((a) => a.getAttribute('href')),
    groups: [...c.querySelectorAll('.host-proj')].map((g) => g.querySelector('.host-proj-name').textContent.trim()),
  })));
}

test('UI-23 hosts view', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const run = async (hosts, opts, fn) => {
    const daemon = await H.startDaemon({ snapshot: snapWith(hosts) });
    try { await H.withPage(browser, daemon.base, { hash: '#hosts', ready: '#main > *', ...opts }, fn); } finally { daemon.close(); }
  };

  await t.test('two hosts and an unreachable one: a card each, slots, bar, workers per project with task link and model', async () => {
    await run([nuc, stale], PHONE, async ({ page }) => {
      const c = await cards(page);
      assert.deepStrictEqual(c.map((x) => x.name), ['nuc', 'sentinel']);
      assert.strictEqual(c[0].slots, '1 of 2 slots');
      assert.deepStrictEqual(c[0].meter, { now: '1', max: '2' });
      assert.deepStrictEqual(c[0].groups, ['p', 'q', 'p']); // managed p and q, then the owner session of p
      assert.deepStrictEqual(c[0].links, ['#task/p-1', '#task/q-1']);
      assert.match(c[0].text, /p-1-r1/);
      assert.match(c[0].text, /opus/);
      assert.match(c[0].text, /haiku/);
      assert.match(c[0].text, /owner-pane/);
      assert.strictEqual(c[0].warn, false);
    });
  });

  await t.test('an unreachable host shows warning and last seen while the others still show', async () => {
    await run([nuc, stale], PHONE, async ({ page }) => {
      const c = (await cards(page))[1];
      assert.strictEqual(c.warn, true);
      assert.match(c.text, /herdr did not answer/);
      assert.match(c.text, /Last seen/);
      assert.strictEqual(c.slots, '1 of 1 slots');
      assert.strictEqual((await cards(page))[0].warn, false);
    });
  });

  await t.test('a worker without a project gets a named group, never an empty heading', async () => {
    await run([{ ...nuc, workers: [worker('loose', '', '', { kind: 'owner', status: 'idle' })] }], PHONE, async ({ page }) => {
      assert.deepStrictEqual((await cards(page))[0].groups, ['No project']);
    });
  });

  await t.test('an unreachable host never seen says never', async () => {
    await run([{ ...stale, last_seen: undefined }], PHONE, async ({ page }) => {
      assert.match((await cards(page))[0].text, /Last seen: never/);
    });
  });

  await t.test('capacity 0: no division, no slots wording, an empty bar', async () => {
    await run([nocap], PHONE, async ({ page }) => {
      const c = (await cards(page))[0];
      assert.match(c.text, /no slots/i);
      assert.deepStrictEqual(c.meter, { now: '0', max: '0' });
      assert.strictEqual(await page.locator('.host-card .meter span').evaluate((n) => n.style.width), '0%');
    });
  });

  await t.test('a host with no workers names the state', async () => {
    await run([idle], PHONE, async ({ page }) => {
      const c = (await cards(page))[0];
      assert.match(c.text, /No workers running on this host/);
      assert.strictEqual(c.slots, '0 of 2 slots');
    });
  });

  await t.test('no hosts: the tab is hidden and the empty state names cause and next step', async () => {
    await run([], PHONE, async ({ page }) => {
      assert.strictEqual(await page.locator('#tab-hosts').isHidden(), true);
      const text = await page.locator('#main').innerText();
      assert.match(text, /No hosts reported/);
      assert.match(text, /fleet/i);
      assert.doesNotMatch(text, /No host data/);
    });
    await run([nuc], PHONE, async ({ page }) => {
      assert.strictEqual(await page.locator('#tab-hosts').isVisible(), true);
    });
  });
});

// SCENARIOS UI-26: the daemon's own host first, marked and labelled, then an observe-only host with its agents.
test('UI-26 local and observe-only hosts', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const local = { name: 'local', label: 'nuc-daemon', local: true, observe: false, reachable: true, capacity: 2, used: 1, projects: ['p'], workers: [worker('p-1-r1', 'p', 'p-1')] };
  const orch = { name: 'orch', observe: true, local: false, reachable: true, capacity: 0, used: 0, projects: [], workers: [worker('orchestrator', '', '', { kind: 'owner', status: 'idle' })] };
  const daemon = await H.startDaemon({ snapshot: snapWith([local, orch]) });
  t.after(() => daemon.close());
  await H.withPage(browser, daemon.base, { hash: '#hosts', ready: '#main > *', ...PHONE }, async ({ page }) => {
    const c = await cards(page);
    assert.deepStrictEqual(c.map((x) => x.name), ['local', 'orch']);
    assert.match(c[0].text, /nuc-daemon/);
    assert.match(c[0].text, /this host/);
    assert.match(c[0].text, /p-1-r1/);
    assert.doesNotMatch(c[0].text, /observe only/);
    assert.match(c[1].text, /observe only/);
    assert.match(c[1].text, /orchestrator/);
    assert.match(c[1].text, /Observed only/);
    assert.strictEqual(c[1].warn, false);
  });
});
