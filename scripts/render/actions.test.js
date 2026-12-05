'use strict';
// SCENARIOS UI-R13: every owner action is one function of actions.js; each sends its one request.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const gate = { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' };

function snapshotOf() {
  return H.snapshotOf({
    projects: ['p'],
    tasks: [H.task('rdy', 'p', 'gating', { pr: 7, gate_verdict: gate }), H.task('bad', 'p', 'failed'), H.task('pz', 'p', 'paused'),
      H.task('gone', 'p', 'canceled'), H.task('dw', 'p', 'queued', { after: ['gone'] })],
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'bad', created_at: at(0) }],
    project_info: [{ name: 'p', max_parallel: 2, paused: true, color: 'blue' }],
    questions: [H.question('q1', 'rdy', { question: 'Which?', asked_at: at(1) })],
    board: [H.emptyBoard('p')],
  });
}

test('UI-R13 one function per owner action sends one request', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
  t.after(() => context.close());
  // each action runs inside the page, through the same modules the page loaded
  const sent = async (key) => {
    daemon.posts.length = 0;
    const resp = page.waitForResponse((r) => r.request().method() === 'POST');
    await page.evaluate(async (k) => {
      const act = await import('./actions.js');
      const { snap } = await import('./app.js');
      const confirmed = (b) => { document.body.append(b); b.click(); b.click(); };
      const run = {
        answer: () => act.actionAnswer(snap.questions[0], '2'),
        go: () => confirmed(act.actionGo(snap.tasks[0])),
        'resume task': () => act.actionResumeTask(snap.tasks[2]).click(),
        cancel: () => confirmed(act.actionCancel(snap.tasks[1])),
        release: () => act.actionRelease(snap.tasks[4], 'gone').click(),
        lift: () => confirmed(act.actionLift(snap.holds[0])),
        'resume project': () => confirmed(act.actionResumeProject('p')),
        overturn: () => act.actionOverturn('d1', 'use sqlite'),
        'confirm decision': () => act.actionConfirmDecision('d1').click(),
      }[k];
      run();
    }, key);
    await resp;
    return daemon.posts.map((p) => [p.url, p.body]);
  };

  const cases = [
    ['answer', [['/api/v1/tasks/rdy/answer', { answer: '2', question_id: 'q1', revision: 3 }]]],
    ['go', [['/api/v1/tasks/rdy/go', {}]]],
    ['resume task', [['/api/v1/tasks/pz/resume', {}]]],
    ['cancel', [['/api/v1/tasks/bad/cancel', {}]]],
    ['release', [['/api/v1/tasks/dw/release', { drop_after: 'gone' }]]],
    ['lift', [['/api/v1/holds/h1/lift', {}]]],
    ['resume project', [['/api/v1/projects/p/resume', {}]]],
    ['overturn', [['/api/v1/decisions/d1/overturn', { text: 'use sqlite' }]]],
    ['confirm decision', [['/api/v1/decisions/d1/confirm', {}]]],
  ];
  for (const [name, want] of cases) {
    await t.test(name, async () => assert.deepStrictEqual(await sent(name), want));
  }
});
