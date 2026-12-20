import { el, render, snap } from './app.js';
import {
  CUSTOM, PHONE_QUICK, PRESETS, dayCount, dayRange, monthGrid, monthOf, orderDays, parseYmd, projectsLabel,
  rangeLabel, toggleProject, ymd,
} from './statsrange.js';
// The Stats toolbar (docs/dev/spec/ui.md "Stats", SCENARIOS UI-R46, UI-R47): the range chips with Custom, and the
// Projects button with its checklist. From 700 px each opens a popover; below it a bottom sheet, and the chips are one
// row of four buttons (24h, 7d, 30d, More). Nothing here scrolls sideways.

const SHEET_QUERY = '(max-width: 699px)';
const RANGE = 'range';
const PROJECTS = 'projects';
const WEEKDAYS = ['Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa', 'Su'];
const IDS = { custom: 'stats-custom', more: 'stats-more', projects: 'stats-projects-btn' };

// open is the panel shown (RANGE, PROJECTS or null), pick the days chosen in the calendar so far and month the first
// month it shows; they live across repaints.
const open = { panel: null, a: null, b: null, month: null, opener: null };

export const sheetMode = () => window.matchMedia(SHEET_QUERY).matches;

const focusLater = (id) => queueMicrotask(() => { const n = document.getElementById(id); if (n) n.focus({ preventScroll: true }); });

// closePanel closes the open panel and gives focus back to the button that opened it.
function closePanel() {
  if (!open.panel) return;
  const back = open.opener;
  open.panel = null;
  render();
  focusLater(back);
}

function openRange(f, opener, now, dataFrom) {
  open.panel = RANGE;
  open.opener = opener;
  if (f.range === CUSTOM) [open.a, open.b] = [f.from, f.to];
  else { open.a = null; open.b = null; }
  const shown = open.b || ymd(now);
  open.month = monthOf(shown, sheetMode() ? 0 : -1);
  if (dataFrom && open.month < monthOf(ymd(dataFrom))) open.month = monthOf(ymd(dataFrom));
  render();
  focusLater(sheetMode() ? 'stats-range-sheet' : 'stats-range-pop');
}

function toggle(panel, f, opener, ctx) {
  if (open.panel === panel) { closePanel(); return; }
  if (panel === RANGE) { openRange(f, opener, ctx.now, ctx.dataFrom); return; }
  open.panel = panel;
  open.opener = opener;
  render();
  focusLater('stats-pick-all');
}

const onEscape = (ev) => {
  if (ev.key !== 'Escape') return;
  ev.preventDefault();
  ev.stopPropagation();
  closePanel();
};

const seg = (label, pressed, onclick, attrs = {}) => el('button', { type: 'button', 'aria-pressed': String(pressed), onclick, ...attrs }, label);

// rangeGroup is the chips: every preset and Custom from 700 px; 24h, 7d, 30d and More below.
function rangeGroup(f, ctx) {
  const go = (r) => { open.panel = null; ctx.go({ ...f, range: r, from: null, to: null }); };
  const quick = PHONE_QUICK.includes(f.range);
  const expanded = String(open.panel === RANGE);
  return el('div', { class: 'stats-range', role: 'group', 'aria-label': 'Range' },
    PRESETS.map(([key, label]) => seg(label, f.range === key, () => go(key), { 'data-range': key, class: PHONE_QUICK.includes(key) ? '' : 'stats-wide' })),
    el('button', { type: 'button', id: IDS.custom, class: 'stats-wide stats-custom', 'aria-haspopup': 'dialog', 'aria-expanded': expanded,
      'aria-pressed': String(f.range === CUSTOM), onclick: () => toggle(RANGE, f, IDS.custom, ctx) }, f.range === CUSTOM ? rangeLabel(f) : 'Custom'),
    el('button', { type: 'button', id: IDS.more, class: 'stats-narrow', 'aria-haspopup': 'dialog', 'aria-expanded': expanded,
      'aria-pressed': String(!quick), onclick: () => toggle(RANGE, f, IDS.more, ctx) }, quick ? 'More' : rangeLabel(f)));
}

function dayButton(d) {
  const [lo, hi] = open.a ? orderDays(open.a, open.b || open.a) : [null, null];
  const end = d.ymd === lo || d.ymd === hi;
  const cls = [end ? 'end' : lo && d.ymd > lo && d.ymd < hi ? 'in' : '', d.today ? 'today' : ''].join(' ').trim();
  return el('button', { type: 'button', class: cls, 'data-day': d.ymd, disabled: d.disabled, 'aria-pressed': String(end),
    'aria-label': dayRange(d.ymd, d.ymd).split(' – ')[1] + (d.disabled ? ', no data' : ''),
    onclick: () => { if (!open.a || open.b) { open.a = d.ymd; open.b = null; } else open.b = d.ymd; render(); focusLater('stats-day-' + d.ymd); },
    id: 'stats-day-' + d.ymd }, String(d.day));
}

function month(m, first, last, ctx) {
  const g = monthGrid(m, ctx.now, ctx.dataFrom);
  const lo = ctx.dataFrom ? monthOf(ymd(ctx.dataFrom)) : null;
  const step = (n, label, id, disabled) => el('button', { type: 'button', id, class: 'stats-month-step', 'aria-label': label, disabled,
    onclick: () => { open.month = new Date(open.month.getFullYear(), open.month.getMonth() + n, 1); render(); focusLater(id); } }, n < 0 ? '‹' : '›');
  return el('div', { class: 'stats-month' },
    el('div', { class: 'stats-month-head' },
      first ? step(-1, 'Earlier month', 'stats-month-prev', !!lo && open.month <= lo) : el('span'),
      el('span', { class: 'stats-month-title' }, g.title),
      last ? step(1, 'Later month', 'stats-month-next', m >= monthOf(ymd(ctx.now))) : el('span')),
    el('div', { class: 'stats-days' }, WEEKDAYS.map((w) => el('span', { 'aria-hidden': 'true' }, w)),
      Array.from({ length: g.blanks }, () => el('span')), g.days.map(dayButton)));
}

function applyDays(f, ctx) {
  const [a, b] = orderDays(open.a, open.b || open.a);
  open.panel = null;
  ctx.go({ ...f, range: CUSTOM, from: a, to: b });
  focusLater(open.opener);
}

function typedDay(which, ctx) {
  return (ev) => {
    const d = parseYmd(ev.target.value);
    if (!d) return;
    if (which === 'from') open.a = ev.target.value; else { open.b = ev.target.value; if (!open.a) open.a = open.b; }
    open.month = monthOf(ev.target.value, sheetMode() ? 0 : -1);
    const lo = ctx.dataFrom ? monthOf(ymd(ctx.dataFrom)) : null;
    if (lo && open.month < lo) open.month = lo;
    render();
  };
}

// calendar is the months, the typed From/To fields, the hint and the actions of the range panel.
function calendar(f, ctx, sheet) {
  const months = sheet ? [open.month] : [open.month, new Date(open.month.getFullYear(), open.month.getMonth() + 1, 1)];
  const sel = open.a ? orderDays(open.a, open.b || open.a) : null;
  const min = ctx.dataFrom ? ymd(ctx.dataFrom) : '';
  const max = ymd(ctx.now);
  const since = ctx.dataFrom ? 'Data since ' + dayRange(min, min).split(' – ')[1] + ' · ' : '';
  return el('div', { class: 'stats-cal' },
    el('div', { class: 'stats-months' }, months.map((m, i) => month(m, i === 0, i === months.length - 1, ctx))),
    el('div', { class: 'stats-fields' },
      el('label', {}, 'From', el('input', { type: 'date', id: 'stats-from', min, max, value: sel ? sel[0] : '', onchange: typedDay('from', ctx) })),
      el('label', {}, 'To (inclusive)', el('input', { type: 'date', id: 'stats-to', min, max, value: sel ? sel[1] : '', onchange: typedDay('to', ctx) }))),
    el('p', { class: 'stats-hint muted' }, since + 'days in your time zone · ' +
      (sel ? dayCount(sel[0], sel[1]) + ' days selected' : 'pick the first day, then the last')),
    el('div', { class: 'stats-acts' },
      el('button', { type: 'button', onclick: closePanel }, 'Cancel'),
      el('button', { type: 'button', class: 'send', id: 'stats-apply', disabled: !sel, onclick: () => applyDays(f, ctx) },
        sel ? 'Show ' + dayRange(sel[0], sel[1]) : 'Show range')));
}

function presetList(f, ctx, cls) {
  return el('div', { class: cls, role: 'group', 'aria-label': 'Presets' }, PRESETS.map(([key, label]) =>
    seg(label, f.range === key, () => { open.panel = null; ctx.go({ ...f, range: key, from: null, to: null }); focusLater(open.opener); }, { 'data-range': key })));
}

const sheet = (id, label, ...body) => [
  el('div', { class: 'stats-sheet-scrim', onclick: closePanel }),
  el('div', { class: 'stats-sheet', id, role: 'dialog', 'aria-modal': 'true', 'aria-label': label, tabindex: '-1', onkeydown: onEscape },
    el('div', { class: 'stats-grab', 'aria-hidden': 'true' }), el('h3', {}, label), ...body),
];

function rangePanel(f, ctx) {
  if (sheetMode()) return sheet('stats-range-sheet', 'Range', presetList(f, ctx, 'stats-chips'), calendar(f, ctx, true));
  return [el('div', { class: 'stats-pop-scrim', onclick: closePanel }),
    el('div', { class: 'stats-pop stats-pop-range', id: 'stats-range-pop', role: 'dialog', 'aria-label': 'Choose a range', tabindex: '-1', onkeydown: onEscape },
      presetList(f, ctx, 'stats-presets'), calendar(f, ctx, false))];
}

const fmtTokens = (n) => (n >= 1e9 ? (n / 1e9).toFixed(2) + ' B' : n >= 1e6 ? (n / 1e6).toFixed(1) + ' M' : n >= 1e3 ? Math.round(n / 1e3) + ' k' : String(n));

// checklist is All, then each project with its tokens in the range; a tick applies at once.
function checklist(f, ctx) {
  const all = !f.projects.length;
  const tokens = (p) => (ctx.tokens && ctx.tokens.has(p) ? fmtTokens(ctx.tokens.get(p)) : '');
  const sum = ctx.tokens ? fmtTokens([...ctx.tokens.values()].reduce((a, b) => a + b, 0)) : '';
  const go = (projects) => ctx.go({ ...f, projects });
  return [
    el('label', { class: 'stats-check all' }, el('input', { type: 'checkbox', id: 'stats-pick-all', checked: all,
      onchange: (ev) => { if (all) { ev.target.checked = true; return; } go([]); } }),
      el('span', {}, 'All projects'), el('span', { class: 'stats-check-n' }, sum)),
    ...snap.projects.map((p) => {
      const on = !all && f.projects.includes(p);
      const last = on && f.projects.length === 1;
      return el('label', { class: 'stats-check' },
        el('input', { type: 'checkbox', id: 'stats-pick-' + p, 'data-project': p, checked: on, 'aria-describedby': last ? 'stats-pick-count' : null,
          onchange: (ev) => { if (last) { ev.target.checked = true; return; } go(toggleProject(f.projects, p, snap.projects)); } }),
        el('span', { class: 'stats-dot', 'aria-hidden': 'true', style: '--pc:' + ctx.color(p) }), el('span', { class: 'stats-check-name' }, p),
        el('span', { class: 'stats-check-n' }, tokens(p)));
    }),
    el('p', { class: 'stats-hint muted', id: 'stats-pick-count' }, (all ? 'All ' + snap.projects.length + ' projects' :
      f.projects.length + ' of ' + snap.projects.length + ' chosen' + (f.projects.length === 1 ? '; the last one stays ticked' : '')) + ' · tokens in this range'),
  ];
}

function projectsPanel(f, ctx) {
  const done = f.projects.length ? 'Show ' + projectsLabel(f.projects) : 'Show all projects';
  if (sheetMode()) {
    return sheet('stats-projects-sheet', 'Projects', checklist(f, ctx),
      el('div', { class: 'stats-acts' }, el('button', { type: 'button', class: 'send', onclick: closePanel }, done)));
  }
  return [el('div', { class: 'stats-pop-scrim', onclick: closePanel }),
    el('div', { class: 'stats-pop stats-pop-projects', role: 'dialog', 'aria-label': 'Projects', tabindex: '-1', onkeydown: onEscape },
      checklist(f, ctx), el('div', { class: 'stats-acts' }, el('button', { type: 'button', onclick: closePanel }, 'Done')))];
}

function projectsButton(f, ctx) {
  const n = f.projects.length;
  const dots = (n ? f.projects : snap.projects).map((p) => el('span', { class: 'stats-dot', style: '--pc:' + ctx.color(p) }));
  return el('button', { type: 'button', id: IDS.projects, class: 'stats-projects', 'aria-haspopup': 'dialog', 'aria-expanded': String(open.panel === PROJECTS),
    'aria-label': 'Projects: ' + (n ? f.projects.join(', ') : 'all'), onclick: () => toggle(PROJECTS, f, IDS.projects, ctx) },
  el('span', { class: 'stats-dots', 'aria-hidden': 'true' }, dots), el('span', { class: 'stats-projects-label' }, projectsLabel(f.projects)),
  n > 1 ? el('span', { class: 'stats-count', 'aria-hidden': 'true' }, String(n)) : null,
  el('span', { class: 'stats-chev', 'aria-hidden': 'true' }, '▾'));
}

// statsToolbar is the range control and the Projects button with whichever panel is open. ctx carries now, dataFrom,
// tokens (a Map of project to tokens in the range, or null), color(project) and go(filter).
export function statsToolbar(f, ctx) {
  const panel = open.panel === RANGE ? rangePanel(f, ctx) : open.panel === PROJECTS ? projectsPanel(f, ctx) : null;
  return el('div', { class: 'stats-tools' }, rangeGroup(f, ctx), projectsButton(f, ctx), panel);
}

// statsPanelOpen is true while a range or projects panel is open, so a drill-down link can close it first.
export const statsPanelOpen = () => open.panel != null;
