'use strict';
// The pipeline view's detail drawer (docs/dev/mockups/pipeline/concept.md "Detail panel"): a fixed overlay that never
// reflows the graph. The owner actions are the same POSTs the inbox and board send.

const DRAWER_PAD = 16;
const DRAWER_ARMED_GO = 'go:';
const DRAWER_ARMED_LIFT = 'lift:';
const DRAWER_ARMED_CANCEL = 'cancel:';
const DRAWER_STAGES = ['queued', 'running', 'gating', 'merging', 'done'];
const DRAWER_STAGE_OF = { owner: 'running' };

let pipeSel = null;
let pipeSaved = null;
let pipeArmed = '';
let pipeActing = '';
let pipeTasks = new Map();

const pipeReduceMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

// pipeSelect opens the drawer on a node. The view is saved once, on open; the node scrolls into the uncovered part.
function pipeSelect(id) {
  const pipe = document.getElementById('pipe');
  if (pipeSel === null && pipe) {
    pipeSaved = { left: pipe.scrollLeft, x: window.scrollX, y: window.scrollY, zoom: pipe.dataset.zoom };
  }
  pipeSel = id;
  pipeArmed = '';
  renderDrawer();
  pipeReveal(id);
}

// pipeClose restores the scroll from before the drawer opened, unless the zoom changed meanwhile.
function pipeClose() {
  const saved = pipeSaved;
  pipeSel = null;
  pipeSaved = null;
  pipeArmed = '';
  renderDrawer();
  const pipe = document.getElementById('pipe');
  if (saved && pipe && pipe.dataset.zoom === saved.zoom) {
    pipe.scrollLeft = saved.left;
    window.scrollTo(saved.x, saved.y);
  }
}

// pipeReveal scrolls by the smallest amount that uncovers the node: the page for the viewport, the graph for the drawer.
function pipeReveal(id) {
  const pipe = document.getElementById('pipe');
  const drawer = document.getElementById('drawer');
  const node = pipe && pipe.querySelector('.node[data-id="' + CSS.escape(id) + '"]');
  if (!node) return;
  const behavior = pipeReduceMotion() ? 'auto' : 'smooth';
  const pr = pipe.getBoundingClientRect();
  const nr = node.getBoundingClientRect();
  const dr = drawer.getBoundingClientRect();
  const top = document.querySelector('body > header').offsetHeight + DRAWER_PAD;
  const right = Math.min(pr.right, dr.left) - DRAWER_PAD;
  let dx = 0;
  if (nr.right > right) dx = nr.right - right;
  else if (nr.left < pr.left + DRAWER_PAD) dx = nr.left - pr.left - DRAWER_PAD;
  let dy = 0;
  if (nr.bottom > window.innerHeight - DRAWER_PAD) dy = nr.bottom - window.innerHeight + DRAWER_PAD;
  else if (nr.top < top) dy = nr.top - top;
  if (dx) pipe.scrollBy({ left: dx, behavior });
  if (dy) window.scrollBy({ top: dy, behavior });
}

function pipeHolds(t) {
  return snap.holds.filter((h) => h.project === t.project && (h.fix_task === t.id || (t.state === 'post_merge' && h.kind === 'merge')));
}

// pipeArm turns an action into a two-click one: the first click arms it, the second sends it.
function pipeArm(key, send) {
  return () => {
    if (pipeArmed === key) { pipeArmed = ''; send(); return; }
    pipeArmed = key;
    renderDrawer();
    if (review) renderReview();
  };
}

// pipeDo runs an owner action; review mode reads the label to say what resolved the item.
async function pipeDo(label, fn) {
  pipeActing = label;
  const ok = await fn();
  pipeActing = '';
  if (ok && review) reviewActed();
  return ok;
}

function pipeQuestion(q) {
  if (superseded(q)) return [el('p', { class: 'qtext' }, q.question), supersededNote()];
  const opts = q.options.map((o, i) => el('button', {
    class: 'opt' + (i + 1 === q.recommended ? ' recommended' : ''),
    onclick: async (ev) => {
      const buttons = ev.target.closest('.now').querySelectorAll('button');
      buttons.forEach((b) => { b.disabled = true; });
      if (!(await pipeDo('answered', () => answer(q, String(i + 1))))) buttons.forEach((b) => { b.disabled = false; });
    },
  }, (i + 1) + ') ' + o.label + (i + 1 === q.recommended ? ' (recommended)' : ''), o.description ? el('small', {}, o.description) : null));
  const free = q.allow_text ? el('form', { class: 'free', onsubmit: (ev) => {
    ev.preventDefault();
    const text = ev.target.elements.text.value.trim();
    if (text) pipeDo('answered', () => answer(q, text));
  } }, el('input', { name: 'text', placeholder: 'Free-text answer', 'aria-label': 'Free-text answer' }), el('button', { type: 'submit' }, 'Send')) : null;
  return [el('p', { class: 'qtext' }, q.question), el('div', { class: 'options' }, opts), free, ...questionNote(q)];
}

// HEAD_CHARS is the length a commit id is cut to.
const HEAD_CHARS = 7;

function pipeVerdict(t) {
  const g = t.gate_verdict;
  if (!g) return [];
  const pr = g.pr ? (t.pr_url ? el('a', { href: t.pr_url, target: '_blank', rel: 'noopener' }, '#' + g.pr) : '#' + g.pr) : '';
  const rows = [['Gate', g.gate], ['State', g.state], ['PR', pr], ['Head', (g.head || '').slice(0, HEAD_CHARS)], ['Reviewer', g.reviewer]].filter((r) => r[1]);
  return [el('p', {}, g.summary), el('dl', { class: 'facts' }, rows.flatMap((r) => [el('dt', {}, r[0]), el('dd', {}, r[1])]))];
}

// pipeNow is the box that differs by state: what the task waits for and what the owner can do about it.
function pipeNow(t, ps) {
  const byId = pipeTasks;
  const q = newestQuestion(t.id);
  const run = snap.runs.filter((r) => r.task_id === t.id).sort((a, b) => b.number - a.number)[0];
  const parts = [];
  const acts = [];
  if (q) {
    parts.push(...pipeQuestion(q));
  } else if (ps === 'ready') {
    parts.push(el('p', {}, el('b', {}, 'Ready for your go.'), ' The gate is done; the PR waits for you.'), ...pipeVerdict(t));
    acts.push(el('button', { class: 'go' + (pipeArmed === DRAWER_ARMED_GO + t.id ? ' armed' : ''),
      onclick: pipeArm(DRAWER_ARMED_GO + t.id, () => pipeDo('go sent', () => post('/tasks/' + encodeURIComponent(t.id) + '/go'))) },
    pipeArmed === DRAWER_ARMED_GO + t.id ? 'Confirm go' : 'Go'));
  } else if (ps === 'fixing') {
    parts.push(el('p', {}, el('b', {}, 'CI is red.'), ' The worker fixes it; nothing for you to do yet.'), ...pipeVerdict(t));
  } else if (t.state === 'gating') {
    parts.push(el('p', {}, el('b', {}, 'Waiting for the gate.')), ...pipeVerdict(t));
  } else if (t.state === 'failed' || t.state === 'paused') {
    const why = run && run.result && (run.result.text || run.result.reason);
    parts.push(el('p', {}, el('b', {}, t.state === 'failed' ? 'The run failed.' : 'The task is paused.'),
      run ? ' Run ' + run.number + ' ended ' + run.state.replace('_', ' ') + '.' : ''), why ? el('pre', {}, why) : null);
    acts.push(el('button', { class: 'resume', onclick: () => pipeDo('resumed', () => post('/tasks/' + encodeURIComponent(t.id) + '/resume')) }, 'Resume'));
    if (t.state === 'failed') {
      const key = DRAWER_ARMED_CANCEL + t.id;
      acts.push(el('button', { class: 'danger' + (pipeArmed === key ? ' armed' : ''),
        onclick: pipeArm(key, () => pipeDo('cancelled', () => post('/tasks/' + encodeURIComponent(t.id) + '/cancel'))) },
      pipeArmed === key ? 'Confirm cancel' : 'Cancel task'));
    }
  } else if (t.state === 'needs_owner') {
    parts.push(el('p', {}, el('b', {}, 'Asks you,'), ' but no open question is in the snapshot. It refreshes with the next event.'));
  } else if (ps === 'blocked') {
    const waits = t.after.filter((a) => byId.has(a)).map((a) => a + ' (' + byId.get(a).state + ')');
    parts.push(el('p', {}, el('b', {}, 'Blocked.'), ' Waits for ' + waits.join(', ') + '.'));
  } else if (t.state === 'running') {
    parts.push(el('p', {}, el('b', {}, 'Running.'), run ? ' Run ' + run.number + (run.agent ? ' on ' + run.agent : '') + '.' : ' Starting.'));
  } else if (t.state === 'post_merge') {
    const lock = snap.locks.find((l) => l.project === t.project);
    parts.push(el('p', {}, el('b', {}, 'Merging.'), lock ? ' Merge lock held by ' + lock.holder + (lock.stale ? ' (stale)' : '') + '.' : ''));
  } else if (t.state === 'queued') {
    parts.push(el('p', {}, el('b', {}, 'Queued.'), ' Starts on the next tick.'));
  } else {
    parts.push(el('p', {}, el('b', {}, 'Done.')));
  }
  for (const h of pipeHolds(t)) {
    const key = DRAWER_ARMED_LIFT + h.id;
    parts.push(el('p', { class: 'warn-text' }, el('b', {}, h.kind + ' hold: '), h.reason));
    acts.push(el('button', { class: 'lift' + (pipeArmed === key ? ' armed' : ''),
      onclick: pipeArm(key, () => pipeDo('hold lifted', () => post('/holds/' + encodeURIComponent(h.id) + '/lift'))) }, pipeArmed === key ? 'Confirm lift' : 'Lift hold'));
  }
  return el('section', { class: 'now why' }, el('h3', {}, 'Now'), ...parts, acts.length ? el('div', { class: 'acts' }, acts) : null);
}

function pipeStages(stage) {
  const at = DRAWER_STAGES.indexOf(DRAWER_STAGE_OF[stage] || stage);
  return el('div', { class: 'stages', 'aria-label': 'stage' }, DRAWER_STAGES.map((s, i) => el('div',
    { class: i === at ? 'on' : (i < at ? 'past' : '') }, s)));
}

// renderDrawer fills the drawer from the snapshot; it keeps a half-typed free-text answer across refreshes.
function renderDrawer() {
  const drawer = document.getElementById('drawer');
  const pipe = document.getElementById('pipe');
  if (route().view !== 'pipeline') { pipeSel = null; pipeSaved = null; pipeArmed = ''; }
  const t = pipeSel && pipeTasks.get(pipeSel);
  if (pipeSel && !t) { pipeClose(); return; }
  if (pipe) pipe.classList.toggle('with-drawer', !!t);
  for (const n of document.querySelectorAll('.node.sel, .mrow.sel')) n.classList.toggle('sel', n.dataset.id === pipeSel);
  const node = t && document.querySelector('.node[data-id="' + CSS.escape(pipeSel) + '"], .mrow[data-id="' + CSS.escape(pipeSel) + '"]');
  if (node) node.classList.add('sel');
  const typed = drawer.querySelector('input[name=text]');
  const draft = typed ? typed.value : '';
  drawer.hidden = !t;
  document.getElementById('sheet-bg').hidden = !t;
  if (!t) { drawer.replaceChildren(); return; }
  const ps = Pipeline.pillState(t, pipeTasks);
  const chips = [t.shape, t.model && t.model_rule ? t.model + ' (' + t.model_rule + ')' : t.model, t.priority === 'high' ? 'high priority' : '', t.pr ? 'PR #' + t.pr : '', t.branch].filter(Boolean);
  drawer.replaceChildren(
    el('header', { class: 'dh' },
      el('div', { class: 'handle' }),
      el('div', { class: 'row' },
        el('span', { class: 'pill', style: '--sc:var(--s-' + PIPE_STATE_COLOR[ps] + ');--sb:var(--s-' + PIPE_STATE_COLOR[ps] + '-bg)' }, PIPE_STATE_LABEL[ps] || ps),
        el('span', { class: 'tid' }, t.id + (t.revision ? ' · rev ' + t.revision : '')),
        el('button', { class: 'dclose', 'aria-label': 'Close the detail', onclick: pipeClose }, '×')),
      el('h2', {}, t.title || t.id),
      el('div', { class: 'chips' }, chips.map((c) => el('span', { class: 'chip' }, c)), el('a', { href: '#task/' + encodeURIComponent(t.id) }, 'task page'))),
    el('div', { class: 'body' }, pipeStages(Pipeline.stageOf(t)), pipeNow(t, ps)));
  // On a phone the primary actions leave the Now box and stay pinned at the bottom of the sheet.
  const acts = pipePhone() && drawer.querySelector('.now .acts');
  if (acts) { acts.className = 'sheet-acts'; drawer.append(acts); }
  const input = drawer.querySelector('input[name=text]');
  if (input && draft) { input.value = draft; if (typed === document.activeElement) input.focus(); }
}

document.getElementById('sheet-bg').addEventListener('click', pipeClose);
document.addEventListener('keydown', (ev) => { if (ev.key === 'Escape' && pipeSel !== null && !review) pipeClose(); });
