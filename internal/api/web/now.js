import { Pipeline } from './pipeline.js';
import { prsFull, prsText, slotsLabel } from './pipeline-view.js';
import { pipeSelect } from './pipeline-drawer.js';
import { REVIEW_KIND_LABEL, needsItems, reviewOpen, reviewOpenAt } from './pipeline-review.js';
import { ageText } from './confirm.js';
import { el, render, snap } from './app.js';
// The phone start page 'Now' (docs/dev/spec/ui.md "Now"): the work ordered by state, not by project. The daemon staged
// every task and named its attention (internal/api/attention.go); this file only groups and draws.

const NOW_RUN_STAGES = ['running', 'gating', 'merging'];
const NOW_ATTENTION_WORD = { ...Object.fromEntries(Object.entries(Pipeline.RED_KINDS).map(([k, r]) => [k, r.label])), dead_wait: 'waits', paused: 'paused', asks: 'asks', held: 'held' };
const NOW_MERGED_SHOWN = 5;
let nowMergedOpen = false; // page session only, so a live re-render keeps it
const NOW_SECTIONS = [
  { key: 'needs', title: 'Needs you', empty: 'Nothing needs you' },
  { key: 'running', title: 'Running', empty: 'Nothing is running' },
  { key: 'watch', title: 'Being fixed', empty: 'Nothing is being fixed' },
  { key: 'merged', title: 'Merged today', empty: 'Nothing merged today' },
];

// nowGroups splits the snapshot into the sections of the page; a task sits in exactly one of them.
function nowGroups(s) {
  const needs = needsItems(s);
  const open = s.tasks.filter((t) => !t.attention);
  return {
    needs,
    running: open.filter((t) => NOW_RUN_STAGES.includes(t.stage)),
    watch: s.tasks.filter((t) => t.attention && !t.attention.owner),
    merged: s.merged_today || [],
  };
}

const nowColor = (project) => {
  const info = (snap.project_info || []).find((p) => p.name === project);
  return 'var(--pal-' + ((info && info.color) || 'blue') + ')';
};

// nowRow draws one line: the project bar, project and title, state as word and color, and a detail.
function nowRow({ project, title, state, tone, detail, onclick }) {
  const bar = el('span', { class: 'now-bar', style: 'background:' + nowColor(project) });
  const body = el('span', { class: 'now-main' },
    el('span', { class: 'now-line' }, bar, el('span', { class: 'now-project' }, project), el('span', { class: 'now-title' }, title)),
    el('span', { class: 'now-sub' }, el('span', { class: 'now-state st-' + tone }, state), detail ? el('span', { class: 'now-detail' }, detail) : null));
  return el('li', { class: 'now-row' }, onclick ? el('button', { type: 'button', onclick }, body) : body);
}

// nowDuration is how long the task's latest run has been going.
function nowDuration(t) {
  const runs = snap.runs.filter((r) => r.task_id === t.id);
  if (!runs.length) return '';
  return ageText(runs.reduce((a, b) => (b.number > a.number ? b : a)).started_at);
}

function nowTime(iso) {
  return new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

function nowRows(key, g) {
  const open = (t) => () => pipeSelect(t.id);
  if (key === 'needs') {
    return g.needs.map((i) => nowRow({ project: i.project, title: i.task ? i.task.title || i.task.id : i.kind, state: REVIEW_KIND_LABEL[i.kind],
      tone: 'owner', detail: i.reason, onclick: () => reviewOpenAt(i.key) }));
  }
  if (key === 'running') {
    return g.running.map((t) => nowRow({ project: t.project, title: t.title || t.id, state: t.stage, tone: t.stage,
      detail: nowDuration(t), onclick: open(t) }));
  }
  if (key === 'watch') {
    return g.watch.map((t) => nowRow({ project: t.project, title: t.title || t.id, state: NOW_ATTENTION_WORD[t.attention.kind] || t.attention.kind,
      tone: 'watch', detail: t.attention.reason, onclick: open(t) }));
  }
  const byNewest = [...g.merged].sort((a, b) => new Date(b.merged_at) - new Date(a.merged_at));
  const shown = nowMergedOpen ? byNewest : byNewest.slice(0, NOW_MERGED_SHOWN);
  return shown.map((m) => nowRow({ project: m.project, title: m.title || m.id, state: 'merged', tone: 'done', detail: nowTime(m.merged_at) }));
}

// nowMore is the fold toggle under the merged list; it redraws the page through render().
function nowMore(total) {
  return el('button', { type: 'button', class: 'now-more', 'aria-expanded': String(nowMergedOpen),
    onclick: () => { nowMergedOpen = !nowMergedOpen; render(); } },
  nowMergedOpen ? 'Show newest ' + NOW_MERGED_SHOWN : 'Show all ' + total);
}

function nowSection(sec, g) {
  const rows = nowRows(sec.key, g);
  const kids = [el('h2', {}, sec.title)];
  if (sec.key === 'needs' && rows.length) {
    kids.push(el('a', { class: 'now-review', href: '#now', onclick: (ev) => { ev.preventDefault(); reviewOpen(); } }, 'Review all'));
  }
  kids.push(rows.length ? el('ul', { class: 'now-list' }, rows) : el('p', { class: 'now-empty' }, sec.empty));
  if (sec.key === 'merged' && g.merged.length > NOW_MERGED_SHOWN) kids.push(nowMore(g.merged.length));
  return el('section', { class: 'now-sec', id: 'now-' + sec.key }, kids);
}

// nowProjects is the last section: one line per project that opens its card on the Projects tab.
function nowProjects() {
  const rows = snap.projects.map((name) => {
    const info = snap.project_info.find((p) => p.name === name) || { name };
    return el('li', { class: 'now-row' }, el('a', { class: 'now-proj', href: '#projects' },
      el('span', { class: 'now-line' }, el('span', { class: 'now-bar', style: 'background:' + nowColor(name) }), el('span', { class: 'now-project' }, name),
        el('span', { class: 'grow' }), slotsLabel(info, 'slotlbl'),
        info.max_active_prs ? el('span', { class: 'slotlbl prslbl' + (prsFull(info) ? ' full' : '') }, prsText(info, false)) : null)));
  });
  return el('section', { class: 'now-sec', id: 'now-projects' }, el('h2', {}, 'Projects'),
    rows.length ? el('ul', { class: 'now-list' }, rows) : el('p', { class: 'now-empty' }, 'No projects'));
}

export function renderNow() {
  const g = nowGroups(snap);
  const tiles = el('div', { class: 'now-tiles' }, NOW_SECTIONS.map((sec) => el('a', { class: 'now-tile', 'data-section': sec.key, href: '#now-' + sec.key,
    onclick: (ev) => { ev.preventDefault(); document.getElementById('now-' + sec.key).scrollIntoView({ block: 'start' }); } },
  el('b', {}, String(g[sec.key].length)), ' ', el('span', {}, sec.title))));
  return [el('div', { class: 'now' }, tiles, NOW_SECTIONS.map((sec) => nowSection(sec, g)), nowProjects())];
}
