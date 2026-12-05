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
  const sent = async (expr) => {
    daemon.posts.length = 0;
    const resp = page.waitForResponse((r) => r.request().method() === 'POST');
    await page.evaluate(expr);
    await resp;
    return daemon.posts.map((p) => [p.url, p.body]);
  };
  const confirmed = (make) => `(() => { const b = ${make}; document.body.append(b); b.click(); b.click(); })()`;

  const cases = [
    ['answer', 'actionAnswer(snap.questions[0], "2")', [['/api/v1/tasks/rdy/answer', { answer: '2', question_id: 'q1', revision: 3 }]]],
    ['go', confirmed('actionGo(snap.tasks[0])'), [['/api/v1/tasks/rdy/go', {}]]],
    ['resume task', 'actionResumeTask(snap.tasks[2]).click()', [['/api/v1/tasks/pz/resume', {}]]],
    ['cancel', confirmed('actionCancel(snap.tasks[1])'), [['/api/v1/tasks/bad/cancel', {}]]],
    ['release', 'actionRelease(snap.tasks[4], "gone").click()', [['/api/v1/tasks/dw/release', { drop_after: 'gone' }]]],
    ['lift', confirmed('actionLift(snap.holds[0])'), [['/api/v1/holds/h1/lift', {}]]],
    ['resume project', confirmed('actionResumeProject("p")'), [['/api/v1/projects/p/resume', {}]]],
    ['overturn', 'actionOverturn("d1", "use sqlite")', [['/api/v1/decisions/d1/overturn', { text: 'use sqlite' }]]],
    ['confirm decision', 'actionConfirmDecision("d1").click()', [['/api/v1/decisions/d1/confirm', {}]]],
  ];
  for (const [name, expr, want] of cases) {
    await t.test(name, async () => assert.deepStrictEqual(await sent(expr), want));
  }
});
