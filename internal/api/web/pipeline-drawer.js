import { Pipeline, stateColor, stateLabel } from './pipeline.js';
import { pipePhone } from './pipeline-phone.js';
import { needsItems, review, reviewOpenAt } from './pipeline-review.js';
import { answerUI, confirmDisarm } from './confirm.js';
import { actionAnswer, actionCancel, actionDo, actionEdit, actionGo, actionLift, actionMenu, actionRelease, actionRepair, actionResumeTask, reasonField } from './actions.js';
import { tpOpen } from './taskpage.js';
import { confirmCard, confirmationOf } from './confirmcard.js';
import { fixLaneBar, fixLaneButton } from './fixlane.js';
import { qcmdBar, qcmdButton } from './queuecmd.js';
import { stateAge, timeEl } from './times.js';
import { gateNowParts, spanText } from './gatephase.js';
import { el, main, openQuestions, questionNote, route, snap, snapIndex } from './app.js';
// The pipeline view's inspector (docs/dev/mockups/pipeline/concept.md "Detail panel", SCENARIOS UI-R41): from 1100 px a
// permanent column beside the board, empty or showing the selected task, so the board never changes width; on a phone
// the same dialog is a modal sheet. The owner actions are the actions.js POSTs.

const DRAWER_PAD = 16;
const DRAWER_STAGES = ['queued', 'running', 'verify', 'gating', 'merging', 'done'];
// STAGE_WORDS are the step bar's labels; verify keeps its word.
const STAGE_WORDS = { queued: 'Queued', running: 'Working', verify: 'verify', gating: 'Checks', merging: 'Merge', done: 'Done' };

// CANCELLABLE are the states whose task the menu offers to cancel (the daemon refuses the others).
const CANCELLABLE = ['backlog', 'queued', 'running', 'gating', 'needs_owner', 'paused', 'failed'];

// PIPE_DRAWER_VIEWS are the views whose rows open the drawer.
const PIPE_DRAWER_VIEWS = ['pipeline', 'projects', 'now'];

export let pipeSel = null;
let pipeSaved = null;
export let pipeTasks = new Map();

// setPipeTasks is the one writer of pipeTasks, the tasks by id the views last drew.
export function setPipeTasks(m) { pipeTasks = m; }

export const pipeReduceMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

// pipeSelect shows a task in the inspector; the page scroll is saved once, on the first selection, and the card
// scrolls into view when it is off screen.
export function pipeSelect(id) {
  if (pipePhone()) { tpOpen(id); return; }
  const pipe = document.getElementById('pipe');
  if (pipeSel === null && pipe) {
    pipeSaved = { x: window.scrollX, y: window.scrollY };
  }
  pipeSel = id;
  confirmDisarm();
  renderDrawer();
  pipeFocus(document.getElementById('drawer-title'));
  pipeReveal(id);
}

// pipeFocus moves focus without scrolling; the drawer and the restore keep their own scroll.
function pipeFocus(target) {
  if (target) target.focus({ preventScroll: true });
}

// pipeFocusNode gives focus back to the node of id, or to the main content when the node is gone or not shown.
function pipeFocusNode(id) {
  const sel = '[data-id="' + CSS.escape(id) + '"]';
  const node = document.querySelector('.node' + sel + ', .rail-next' + sel + ', .mrow' + sel + ' .mgo');
  pipeFocus(node && node.getClientRects().length ? node : main);
}

// pipeClose empties the inspector (closes the phone sheet) and restores the page scroll from before the first selection.
function pipeClose() {
  const saved = pipeSaved;
  const closed = pipeSel;
  const drawer = document.getElementById('drawer');
  const had = drawer.contains(document.activeElement) || document.activeElement === document.body;
  pipeSel = null;
  pipeSaved = null;
  confirmDisarm();
  renderDrawer();
  if (saved && document.getElementById('pipe')) window.scrollTo(saved.x, saved.y);
  if (closed && had) pipeFocusNode(closed);
}

// pipeReveal scrolls the page by the smallest amount that brings the card between the sticky column head and the
// bottom of the viewport; the inspector covers nothing, so it never scrolls sideways.
export function pipeReveal(id) {
  const pipe = document.getElementById('pipe');
  const node = pipe && pipe.querySelector('.node[data-id="' + CSS.escape(id) + '"]');
  if (!node) return;
  const head = pipe.querySelector('.colhead');
  const top = (head ? head.getBoundingClientRect().bottom : document.querySelector('body > header').offsetHeight) + DRAWER_PAD;
  const nr = node.getBoundingClientRect();
  let dy = 0;
  if (nr.top < top) dy = nr.top - top;
  else if (nr.bottom > window.innerHeight - DRAWER_PAD) dy = Math.min(nr.bottom - window.innerHeight + DRAWER_PAD, nr.top - top);
  if (dy) window.scrollBy({ top: dy, behavior: pipeReduceMotion() ? 'auto' : 'smooth' });
}

function pipeHolds(t) {
  return snap.holds.filter((h) => h.project === t.project && (h.fix_task === t.id || (t.state === 'post_merge' && h.kind === 'merge')));
}

// pipeNextQuestion opens the sheet on the next open question of another task, or closes it when none is left.
function pipeNextQuestion(doneTask) {
  const next = snap.questions.find((q) => q.task_id !== doneTask);
  if (next) pipeSelect(next.task_id); else pipeClose();
}

// pipeQuestion is {parts, acts}: the question with its options, and on touch the Send button for the footer.
export function pipeQuestion(q) {
  const ui = answerUI(q, async (answer, text) => {
    const ok = await actionDo('answered', () => actionAnswer(q, answer, text));
    if (ok && !review && pipePhone() && pipeSel === q.task_id) pipeNextQuestion(q.task_id);
    return ok;
  });
  return { parts: [el('p', { class: 'qtext' }, q.question), ...ui.nodes, ...questionNote(q)], acts: ui.send ? [ui.send] : [] };
}

// HEAD_CHARS is the length a commit id is cut to.
const HEAD_CHARS = 7;

function pipeVerdict(t) {
  const g = t.gate_verdict;
  if (!g) return [];
  const pr = g.pr ? (t.pr_url ? el('a', { href: t.pr_url, target: '_blank', rel: 'noopener' }, '#' + g.pr) : '#' + g.pr) : '';
  const rows = [['Checks', g.gate], ['State', g.state], ['Pull request', pr], ['Head', (g.head || '').slice(0, HEAD_CHARS)], ['Reviewer', g.reviewer]].filter((r) => r[1]);
  return [el('p', {}, g.summary), el('dl', { class: 'facts' }, rows.flatMap((r) => [el('dt', {}, r[0]), el('dd', {}, r[1])]))];
}

// undrivenFacts says how long nothing has driven the task, what it holds up and what the daemon saw last.
function undrivenFacts(t) {
  const u = t.undriven;
  const holds = Pipeline.openDownstream(t.id, pipeTasks).length;
  const rows = [u ? ['Quiet for', el('time', { datetime: u.since, title: new Date(u.since).toLocaleString() }, spanText(Date.now() - Date.parse(u.since)))] : null,
    holds ? ['Blocks', holds + (holds === 1 ? ' task' : ' tasks')] : null, u && u.detail ? ['Seen last', u.detail] : null].filter(Boolean);
  return rows.length ? [el('dl', { class: 'facts' }, rows.flatMap(([k, v]) => [el('dt', {}, k), el('dd', {}, v)]))] : [];
}

// pipeNow is the box that differs by state: what the task waits for and what the owner can do about it. The review card
// offers Cancel task only for a failed task; its other items keep one row of actions.
export function pipeNow(t, ps, { review = false } = {}) {
  const byId = pipeTasks;
  const qs = openQuestions(t.id);
  const run = snapIndex().lastRunByTask.get(t.id);
  const parts = [];
  const acts = [];
  const more = [];
  const dz = [];
  if (qs.length) {
    for (const q of qs) {
      const ui = pipeQuestion(q);
      parts.push(...ui.parts);
      acts.push(...ui.acts);
    }
  } else if (ps === 'undriven') {
    parts.push(el('p', {}, t.gate ? el('b', {}, t.gate.sentence) : [el('b', {}, 'Nothing drives this task.'), ' ' + t.attention.reason]), ...undrivenFacts(t));
    acts.push(actionRepair(t));
  } else if (ps === 'ready') {
    parts.push(el('p', {}, el('b', {}, 'Ready for your go.'), ' The checks are done; the pull request waits for you.'), ...gateNowParts(t).slice(1), ...pipeVerdict(t));
    acts.push(actionGo(t));
  } else if (Pipeline.isGateRed(ps)) {
    parts.push(el('p', {}, el('b', {}, t.attention.reason), ' Nothing for you to do yet.'), ...gateNowParts(t).slice(1), ...pipeVerdict(t));
  } else if (t.state === 'gating') {
    parts.push(...gateNowParts(t));
  } else if (t.state === 'failed' || t.state === 'paused') {
    const why = run && run.result && (run.result.text || run.result.reason);
    parts.push(el('p', {}, el('b', {}, t.state === 'failed' ? 'The run failed.' : 'The task is paused.'),
      run ? ' Run ' + run.number + ' ended ' + run.state.replace('_', ' ') + '.' : ''), why ? el('pre', {}, why) : null);
    const reason = reasonField();
    parts.push(reason.node);
    acts.push(actionResumeTask(t, reason.value));
  } else if (t.state === 'needs_owner') {
    parts.push(el('p', {}, el('b', {}, 'Waits for you,'), ' but no open question is in the snapshot. It refreshes with the next event.'));
  } else if (t.state === 'queued' && t.waiting) {
    parts.push(el('p', { class: 'waiting', 'data-kind': t.waiting.kind }, el('b', {}, ps === 'blocked' ? 'Blocked. ' : 'Queued. '), t.waiting.text + '.'));
  } else if (t.attention && t.attention.kind === 'dead_wait' && t.attention.dead && t.attention.dead.length) {
    const reason = reasonField();
    const [first, ...rest] = t.attention.dead.map((a) => actionRelease(t, a, reason.value));
    parts.push(el('p', {}, el('b', {}, 'Waits for a task that will not finish.'), ' ' + t.attention.dead.map((a) => a + ' (' + ((byId.get(a) || {}).state || 'gone') + ')').join(', ') + '.'), reason.node);
    acts.push(first);
    more.push(...rest);
  } else if (ps === 'blocked') {
    const waits = t.after.filter((a) => byId.has(a)).map((a) => a + ' (' + byId.get(a).state + ')');
    parts.push(el('p', {}, el('b', {}, 'Blocked.'), ' Waits for ' + waits.join(', ') + '.'));
  } else if (t.state === 'running') {
    parts.push(el('p', {}, el('b', {}, 'Working.'), run ? ' Run ' + run.number + (run.agent ? ' on ' + run.agent : '') + '.' : ' Starting.'));
  } else if (t.state === 'post_merge') {
    const lock = snap.locks.find((l) => l.project === t.project);
    parts.push(el('p', {}, el('b', {}, 'Merging.'), lock ? ' Merge lock held by ' + lock.holder + (lock.stale ? ' (stale)' : '') + '.' : ''));
  } else if (t.state === 'queued') {
    parts.push(el('p', {}, el('b', {}, 'Queued.'), ' Starts when a worker is free.'));
  } else {
    parts.push(el('p', {}, el('b', {}, 'Done.')));
  }
  for (const h of pipeHolds(t)) {
    parts.push(el('p', { class: 'warn-text' }, el('b', {}, h.kind + ' hold: '), h.reason));
    acts.push(actionLift(h));
  }
  if (t.editable) (acts.length ? more : acts).push(actionEdit(t));
  const lane = review ? null : fixLaneButton(t);
  if (lane) acts.push(lane);
  const qcmd = review ? null : qcmdButton(t);
  if (qcmd) acts.push(qcmd);
  if (CANCELLABLE.includes(t.state) && !confirmationOf(t.id) && (!review || t.state === 'failed')) more.push(actionCancel(t));
  if (more.length) dz.push(actionMenu('more:' + t.id, 'More actions', more));
  const since = stateAge(t);
  const when = since ? el('dl', { class: 'facts' }, el('dt', {}, 'In this state since'), el('dd', {}, since)) : null;
  return el('section', { class: 'now why' }, el('h3', {}, 'Now'), ...parts, when, acts.length ? el('div', { class: 'acts' }, acts) : null,
    review ? null : fixLaneBar(t), review ? null : qcmdBar(t), dz.length ? el('div', { class: 'dz' }, dz) : null);
}

// drawerStage is the stage bar position of a task: the daemon's stage, and for a task the owner holds (paused, failed,
// waiting) the stage its last run reached, so the bar shows where it stopped.
function drawerStage(t) {
  const stage = Pipeline.stageOf(t);
  if (stage !== 'owner') return stage;
  if (t.state === 'post_merge') return 'merging';
  if (t.pr || t.gate_verdict) return 'gating';
  return snap.runs.some((r) => r.task_id === t.id) ? 'running' : 'queued';
}

// pipeStages is the stage bar; pause, failure or a wait for the owner is a warning marker of its own, not a stage.
// verify is the verdict of the task's newest verify run ('' without evidence): it ticks on a pass, turns red on a
// failure or a broken skill, and is dimmed once the task is past running without one.
export function pipeStages(t, verify = '') {
  const at = DRAWER_STAGES.indexOf(drawerStage(t));
  const stuck = Pipeline.stageOf(t) === 'owner';
  const bar = el('div', { class: 'stages', 'aria-label': 'stage' }, DRAWER_STAGES.map((s, i) => {
    if (s === 'verify' && verify) return el('div', { class: verify === 'pass' ? 'past' : 'fail', 'data-verify': verify }, STAGE_WORDS[s]);
    if (s === 'verify' && i < at) return el('div', { class: 'skip', title: 'no verify run' }, STAGE_WORDS[s]);
    if (i !== at) return el('div', { class: i < at ? 'past' : '' }, STAGE_WORDS[s]);
    return el('div', { class: stuck ? 'on stuck' : 'on', 'aria-current': 'step', 'data-failed': t.state === 'failed' ? '' : null }, STAGE_WORDS[s]);
  }));
  if (!stuck) return bar;
  const why = t.attention ? t.attention.reason : t.state;
  return el('div', {}, bar, el('p', { class: 'stage-warn' }, '⚠ ' + t.state.replace(/_/g, ' ') + ': ' + why));
}

// renderDrawer fills the drawer from the snapshot; a half-typed free-text answer lives in the draft store.
export function renderDrawer() {
  const drawer = document.getElementById('drawer');
  const inspector = !pipePhone() && route().view === 'pipeline';
  document.documentElement.classList.toggle('inspector', inspector);
  if (!PIPE_DRAWER_VIEWS.includes(route().view)) { pipeSel = null; pipeSaved = null; confirmDisarm(); }
  const t = pipeSel && pipeTasks.get(pipeSel);
  if (pipeSel && !t) { pipeClose(); return; }
  for (const n of document.querySelectorAll(SELECTABLE.map((c) => c + '.sel').join(', '))) n.classList.toggle('sel', n.dataset.id === pipeSel);
  if (t) for (const n of document.querySelectorAll(SELECTABLE.map((c) => c + '[data-id="' + CSS.escape(pipeSel) + '"]').join(', '))) n.classList.add('sel');
  const fresh = pipeShow(drawer, !!t || inspector);
  const had = drawer.contains(document.activeElement);
  if (!t) {
    drawer.replaceChildren(...(inspector ? inspectorEmpty() : []));
    if (had && !drawer.contains(document.activeElement)) pipeFocus(document.getElementById('drawer-title'));
    return;
  }
  const keep = had && drawerKeep(drawer);
  const ps = Pipeline.pillState(t, pipeTasks);
  const chips = [t.shape, t.model && t.model_rule ? t.model + ' (' + t.model_rule + ')' : t.model, t.priority === 'high' ? 'high priority' : '', t.branch].filter(Boolean);
  const id = t.id + (t.revision ? ' · rev ' + t.revision : '');
  drawer.replaceChildren(
    el('div', { class: 'dh' },
      el('div', { class: 'handle' }),
      el('span', { class: 'tid', title: t.id }, id),
      el('button', { class: 'dclose', 'aria-label': 'Close task details', onclick: pipeClose }, '×'),
      el('h2', { id: 'drawer-title', tabindex: '-1' }, t.title || t.id),
      el('div', { class: 'chips' },
        el('span', { class: 'pill', style: '--sc:var(--s-' + stateColor(ps) + ');--sb:var(--s-' + stateColor(ps) + '-bg)' }, Pipeline.pillLabel(t, ps)),
        el('span', { class: 'chip' }, t.project),
        t.pr ? (t.pr_url ? el('a', { class: 'chip', href: t.pr_url, target: '_blank', rel: 'noopener' }, 'PR #' + t.pr) : el('span', { class: 'chip' }, 'PR #' + t.pr)) : null,
        chips.map((c) => el('span', { class: 'chip' }, c)), el('a', { href: '#task/' + encodeURIComponent(t.id) }, 'task page'))),
    el('div', { class: 'body' }, confirmationOf(t.id) ? confirmCard(confirmationOf(t.id)) : null, pipeStages(t), pipeNow(t, ps)));
  // On a phone the primary actions leave the Now box and stay pinned at the bottom of the sheet.
  const acts = pipePhone() && drawer.querySelector('.now .acts');
  if (acts) { acts.className = 'sheet-acts'; drawer.append(acts); }
  if (keep) drawerRestore(drawer, keep);
  if (fresh || (had && !drawer.contains(document.activeElement))) pipeFocus(document.getElementById('drawer-title'));
}

// SELECTABLE are the elements that mark the selected task: board cards, the queued rail's next task, phone rows.
const SELECTABLE = ['.node', '.rail-next', '.mrow'];
const MOVING_STAGES = ['running', 'gating', 'merging'];

// inspRow is one line of the empty inspector: project bar, title and the state as a word; onclick selects, href links.
function inspRow({ id, project, title, word, tone, onclick, href }) {
  const info = (snap.project_info || []).find((p) => p.name === project);
  const kids = [el('span', { class: 'now-bar', style: 'background:var(--pal-' + ((info && info.color) || 'blue') + ')' }),
    el('span', { class: 'insp-main' }, el('span', { class: 'ti' }, title), el('span', { class: 'insp-sub' }, el('span', { class: 'now-state st-' + tone }, word), ' · ' + project))];
  return el('li', { class: 'insp-row', 'data-id': id || null }, href ? el('a', { href }, kids) : el('button', { type: 'button', onclick }, kids));
}

// inspSection is a titled list of the empty inspector, one muted line when it has nothing.
function inspSection(key, title, rows, empty) {
  return el('section', { class: 'insp-sec', 'data-section': key }, el('h3', {}, title, el('span', { class: 'c' }, String(rows.length))),
    rows.length ? el('ul', { class: 'insp-list' }, rows) : el('p', { class: 'muted' }, empty));
}

// inspectorEmpty is the inspector without a selection: what needs the owner, what moves and what merged today.
function inspectorEmpty() {
  const moving = snap.tasks.filter((t) => MOVING_STAGES.includes(t.stage))
    .sort((a, b) => MOVING_STAGES.indexOf(a.stage) - MOVING_STAGES.indexOf(b.stage) || (a.created_at < b.created_at ? -1 : 1));
  const merged = [...(snap.merged_today || [])].sort((a, b) => (a.merged_at < b.merged_at ? 1 : -1));
  return [
    el('div', { class: 'dh' }, el('h2', { id: 'drawer-title', tabindex: '-1' }, 'Overview'), el('p', { class: 'muted insp-hint' }, 'Pick a card to see its task here.')),
    el('div', { class: 'body' },
      inspSection('needs', 'Waits for you', needsItems(snap).map((i) => inspRow({ id: i.task && i.task.id, project: i.project, title: i.task ? i.task.title || i.task.id : i.reason,
        word: i.kind, tone: 'owner', onclick: () => (i.task ? pipeSelect(i.task.id) : reviewOpenAt(i.key)) })), 'Nothing waits for you.'),
      inspSection('moving', 'Moving now', moving.map((t) => {
        const ps = Pipeline.pillState({ ...t, after: t.after || [] }, pipeTasks);
        return inspRow({ id: t.id, project: t.project, title: t.title || t.id, word: Pipeline.pillLabel(t, ps), tone: t.stage === 'running' ? 'running' : stateColor(ps), onclick: () => pipeSelect(t.id) });
      }), 'Nothing is being worked on or in checks.'),
      inspSection('merged', 'Merged today', merged.map((m) => inspRow({ id: m.id, project: m.project, title: m.title || m.id, word: 'merged', tone: 'done', href: '#task/' + encodeURIComponent(m.id) })),
        'Nothing merged today.')),
  ];
}

// drawerKeep notes the scroll position and the child-index path of the focused element, so a live re-render restores both.
function drawerKeep(drawer) {
  const path = [];
  for (let n = document.activeElement; n && n !== drawer; n = n.parentElement) path.unshift(Array.prototype.indexOf.call(n.parentElement.children, n));
  return { path, tag: document.activeElement.tagName, top: drawer.scrollTop };
}

// drawerRestore puts the scroll back and focuses the element at the same path when it is still the same kind.
function drawerRestore(drawer, keep) {
  drawer.scrollTop = keep.top;
  let n = drawer;
  for (const i of keep.path) n = n && n.children[i];
  if (n && n.tagName === keep.tag) pipeFocus(n);
}

// pipeShow opens the dialog as the inspector column on the desktop and as a modal sheet on the phone; it reports
// whether it opened the dialog now.
function pipeShow(drawer, open) {
  const modal = pipePhone();
  if (drawer.open && (!open || drawer.matches(':modal') !== modal)) drawer.close();
  if (!open || drawer.open) return false;
  drawer.setAttribute('aria-modal', modal ? 'true' : 'false');
  // The inspector opens without the dialog focusing steps, so a render never moves focus or scroll.
  if (modal) drawer.showModal(); else drawer.setAttribute('open', '');
  return true;
}

const pipeDrawer = document.getElementById('drawer');
// A click on the sheet's backdrop lands on the dialog itself; the browser's own Escape close goes through pipeClose.
pipeDrawer.addEventListener('click', (ev) => {
  const r = pipeDrawer.getBoundingClientRect();
  const out = ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
  if (ev.target === pipeDrawer && out) pipeClose();
});
pipeDrawer.addEventListener('cancel', (ev) => { ev.preventDefault(); if (!review) pipeClose(); });
document.addEventListener('keydown', (ev) => { if (ev.key === 'Escape' && pipeSel !== null && !review) pipeClose(); });
