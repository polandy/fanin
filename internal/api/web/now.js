import { Pipeline, stateColor } from './pipeline.js';
import { milestoneChip, prsFull, prsText, slotsLabel } from './pipeline-view.js';
import { pipeSelect, pipeTasks } from './pipeline-drawer.js';
import { pipeSplit } from './pipeline-phone.js';
import { renderTask } from './taskpage.js';
import { REVIEW_KIND_LABEL, needsItems, reviewOpen, reviewOpenAt } from './pipeline-review.js';
import { ageText } from './confirm.js';
import { NO_PROJECTS, stateAge, timeEl } from './times.js';
import { statsToday } from './stats.js';
import { el, render, snap } from './app.js';
// The phone start page 'Now' (docs/dev/spec/ui.md "Now"): the work ordered by state, not by project. The daemon staged
// every task and named its attention (internal/api/attention.go); this file only groups and draws.

const NOW_RUN_STAGE = 'running';
const NOW_GATE_STAGES = ['gating', 'merging'];
const NOW_QUEUED_STAGE = 'queued';
const NOW_ATTENTION_WORD = { ...Object.fromEntries(Object.entries(Pipeline.RED_KINDS).map(([k, r]) => [k, r.label])), dead_wait: 'waits', paused: 'paused', asks: 'asks', held: 'held' };
const NOW_MERGED_SHOWN = 5;
// MERGED_TODAY labels the count of today's merges on Now and in the insight strip.
export const MERGED_TODAY = 'merged today';
let nowMergedOpen = false; // page session only, so a live re-render keeps it
const NOW_SECTIONS = [
  { key: 'needs', title: 'Needs you', empty: 'Nothing needs you. A question or a PR waiting for your go shows up here.' },
  { key: 'running', title: 'Running', empty: 'Nothing is running. Queued tasks start when a worker slot is free.' },
  { key: 'gate', title: 'Gate & merge', empty: 'Nothing is at the gate. A PR whose run finished shows up here.' },
  { key: 'watch', title: 'Being fixed', empty: 'Nothing is being fixed. A red PR the worker repairs shows up here.' },
  { key: 'queued', title: 'Queued', empty: 'Nothing is queued. Add a task with fanin task add.' },
  { key: 'merged', title: 'Done', empty: 'Nothing merged today. Merged PRs are listed here.' },
];

// nowGroups splits the snapshot into the sections of the page (UI-R41 stage list); a task sits in at most one of them.
// The insight strip above the desktop pipeline counts the same groups.
export function nowGroups(s) {
  const needs = needsItems(s);
  const open = s.tasks.filter((t) => !t.attention);
  return {
    needs,
    running: open.filter((t) => t.stage === NOW_RUN_STAGE),
    gate: open.filter((t) => NOW_GATE_STAGES.includes(t.stage)),
    watch: s.tasks.filter((t) => t.attention && !t.attention.owner),
    queued: open.filter((t) => t.stage === NOW_QUEUED_STAGE),
    merged: s.merged_today || [],
  };
}

// The tablet task column sticks under the header, whatever its height.
new ResizeObserver(([e]) => document.documentElement.style.setProperty('--hdr-h', e.target.offsetHeight + 'px')).observe(document.querySelector('body > header'));

const nowColor = (project) => {
  const info = (snap.project_info || []).find((p) => p.name === project);
  return 'var(--pal-' + ((info && info.color) || 'blue') + ')';
};

// nowRow draws one line: the project bar, project and title, state as word and color, and a detail; sel marks the task shown beside it.
function nowRow({ id, sel, project, title, state, tone, detail, onclick }) {
  const bar = el('span', { class: 'now-bar', style: 'background:' + nowColor(project) });
  const body = el('span', { class: 'now-main' },
    el('span', { class: 'now-line' }, bar, el('span', { class: 'now-project' }, project), el('span', { class: 'now-title' }, title)),
    el('span', { class: 'now-sub' }, el('span', { class: 'now-state st-' + tone }, state), detail ? el('span', { class: 'now-detail' }, detail) : null));
  const on = id !== undefined && id === sel;
  return el('li', { class: 'now-row' + (on ? ' sel' : ''), 'data-id': id }, onclick ? el('button', { type: 'button', onclick, 'aria-current': on ? 'true' : null }, body) : body);
}

// nowWord is the stage of a running task, and for a gating one the daemon's phase word.
const nowWord = (t) => (t.stage === 'gating' ? Pipeline.pillLabel(t, Pipeline.pillState(t, pipeTasks)) : t.stage);
// nowTone is the colour key of that word: the stage's, or the phase's own style for a gating task.
const nowTone = (t) => (t.stage === 'gating' ? stateColor(Pipeline.pillState(t, pipeTasks)) : t.stage);

// nowDuration is how long the task's latest run has been going, then how long it has been in its state.
function nowDuration(t) {
  const runs = snap.runs.filter((r) => r.task_id === t.id);
  const run = runs.length ? ageText(runs.reduce((a, b) => (b.number > a.number ? b : a)).started_at) : '';
  return nowWithAge(run, t);
}

// nowWithAge is detail followed by the task's age in its state.
function nowWithAge(detail, t) {
  const age = stateAge(t);
  return age ? [detail, detail ? ' · ' : null, age] : detail;
}

// nowRows draws a section's rows; beside a task page (sel given) a Needs-you row with a task selects it instead of the review.
function nowRows(key, g, sel) {
  const open = (t) => () => pipeSelect(t.id);
  if (key === 'needs') {
    return g.needs.map((i) => nowRow({ id: i.task && i.task.id, sel, project: i.project, title: i.task ? i.task.title || i.task.id : i.kind, state: REVIEW_KIND_LABEL[i.kind],
      tone: 'owner', detail: i.reason, onclick: sel !== undefined && i.task ? open(i.task) : () => reviewOpenAt(i.key) }));
  }
  if (key === 'running' || key === 'gate') {
    return g[key].map((t) => nowRow({ id: t.id, sel, project: t.project, title: t.title || t.id, state: nowWord(t), tone: nowTone(t),
      detail: nowDuration(t), onclick: open(t) }));
  }
  if (key === 'queued') return nowQueued(g.queued, sel);
  if (key === 'watch') {
    return g.watch.map((t) => nowRow({ id: t.id, sel, project: t.project, title: t.title || t.id, state: NOW_ATTENTION_WORD[t.attention.kind] || t.attention.kind,
      tone: 'watch', detail: nowWithAge(t.attention.reason, t), onclick: open(t) }));
  }
  const byNewest = [...g.merged].sort((a, b) => new Date(b.merged_at) - new Date(a.merged_at));
  const shown = nowMergedOpen ? byNewest : byNewest.slice(0, NOW_MERGED_SHOWN);
  return shown.map((m) => nowRow({ project: m.project, title: m.title || m.id, state: 'merged', tone: 'done', detail: timeEl(m.merged_at) }));
}

// nowQueued is the Queued counter: the next task to start (the oldest without a wait) as a row; the rest are in the Queue view.
function nowQueued(queued, sel) {
  const byAge = (a, b) => (a.waiting ? 1 : 0) - (b.waiting ? 1 : 0) || (a.created_at < b.created_at ? -1 : a.created_at > b.created_at ? 1 : 0);
  const next = [...queued].sort(byAge)[0];
  if (!next) return [];
  return [nowRow({ id: next.id, sel, project: next.project, title: next.title || next.id, state: 'next', tone: 'queued',
    detail: queued.length > 1 ? (queued.length - 1) + ' more queued' : '', onclick: () => pipeSelect(next.id) })];
}

// nowMore is the fold toggle under the merged list; it redraws the page through render().
function nowMore(total) {
  return el('button', { type: 'button', class: 'now-more', 'aria-expanded': String(nowMergedOpen),
    onclick: () => { nowMergedOpen = !nowMergedOpen; render(); } },
  nowMergedOpen ? 'Show newest ' + NOW_MERGED_SHOWN : 'Show all ' + total);
}

function nowSection(sec, g, sel) {
  const rows = nowRows(sec.key, g, sel);
  const kids = [el('h2', {}, sec.title)];
  if (sec.key === 'needs' && rows.length) {
    kids.push(el('a', { class: 'now-review', href: '#now', onclick: (ev) => { ev.preventDefault(); reviewOpen(); } }, 'Review all'));
  }
  kids.push(rows.length ? el('ul', { class: 'now-list' }, rows) : el('p', { class: 'now-empty' }, sec.empty));
  if (sec.key === 'merged' && g.merged.length > NOW_MERGED_SHOWN) kids.push(nowMore(g.merged.length));
  if (sec.key === 'queued' && rows.length) kids.push(el('a', { class: 'now-more now-queue', href: '#queue' }, 'Open the Queue (' + g.queued.length + ')'));
  return el('section', { class: 'now-sec', id: 'now-' + sec.key }, kids);
}

// nowToday is today's headline above Projects (UI-R20): merges, the median cycle time and the tokens, with the way to
// the full stats page.
function nowToday(g) {
  return el('section', { class: 'now-sec now-today', id: 'now-today' }, el('h2', {}, 'Today'),
    el('div', { class: 'now-today-cells' },
      el('div', { class: 'now-today-merged' }, el('b', {}, String(g.merged.length)), el('span', {}, MERGED_TODAY)),
      statsToday()),
    el('a', { class: 'now-today-all', href: '#stats' }, 'All stats'));
}

// nowProjects is the last section: one line per project that opens its card on the Projects tab.
function nowProjects() {
  const rows = snap.projects.map((name) => {
    const info = snap.project_info.find((p) => p.name === name) || { name };
    return el('li', { class: 'now-row' }, el('a', { class: 'now-proj', href: '#projects' },
      el('span', { class: 'now-line' }, el('span', { class: 'now-bar', style: 'background:' + nowColor(name) }), el('span', { class: 'now-project' }, name),
        milestoneChip(name, 'slotlbl'), el('span', { class: 'grow' }), slotsLabel(info, 'slotlbl'),
        info.max_active_prs ? el('span', { class: 'slotlbl prslbl' + (prsFull(info) ? ' full' : '') }, prsText(info, false)) : null)));
  });
  return el('section', { class: 'now-sec', id: 'now-projects' }, el('h2', {}, 'Projects'),
    rows.length ? el('ul', { class: 'now-list' }, rows) : el('p', { class: 'now-empty' }, NO_PROJECTS));
}

// renderNow is the page; sel is the task shown beside it in the tablet layout, null for none, undefined on a phone.
export function renderNow(sel) {
  const g = nowGroups(snap);
  const tiles = el('div', { class: 'now-tiles' }, NOW_SECTIONS.map((sec) => el('a', { class: 'now-tile', 'data-section': sec.key, href: '#now-' + sec.key,
    onclick: (ev) => { ev.preventDefault(); document.getElementById('now-' + sec.key).scrollIntoView({ block: 'start' }); } },
  el('b', {}, String(g[sec.key].length)), ' ', el('span', {}, sec.title))));
  return [el('div', { class: 'now' }, tiles, NOW_SECTIONS.map((sec) => nowSection(sec, g, sel)), nowToday(g), nowProjects())];
}

// renderSplit is the tablet layout (UI-R18): Now on the left, on the right the task of the route, else the first
// Needs-you task, else a one-line hint.
export function renderSplit(r) {
  const needs = needsItems(snap);
  const first = needs.find((i) => i.task);
  const id = r.view === 'task' ? r.id : first ? first.task.id : null;
  const hint = (needs.length ? '' : 'Nothing needs you. ') + 'Pick a task on the left.';
  return [el('div', { class: 'split' },
    el('section', { class: 'split-list', 'aria-label': 'Now' }, renderNow(id)),
    el('section', { class: 'split-detail', 'aria-label': 'Task' }, id ? renderTask({ id }) : el('p', { class: 'split-hint muted' }, hint)))];
}

// nowView is the Now route: two columns in the tablet range, the list alone on a phone.
export function nowView(r) {
  return pipeSplit() ? renderSplit(r) : renderNow();
}
