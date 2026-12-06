import { pipePhone } from './pipeline-phone.js';
import { API, el, needSignIn, readError, render, snap } from './app.js';
// The Stats view (docs/dev/spec/ui.md "Stats", SCENARIOS UI-R20): headline, range and project, throughput and flow, read
// from GET /api/v1/stats; the phone's Today section on Now reads the same summary for today.

export const STATS_RANGES = ['1h', '12h', '24h', '2d', '7d', '30d'];
export const STATS_DEFAULT_RANGE = '24h';
const STATS_TODAY = 'today';
const STATS_EMPTY_RANGE = '30d';
// STATS_TTL_MS is how long a read answer is shown before the next render reads again.
const STATS_TTL_MS = 60 * 1000;
const SECONDS_PER_MINUTE = 60;
const MINUTES_PER_HOUR = 60;
const PERCENT = 100;
const THOUSAND = 1e3;
const MILLION = 1e6;
const TEN_MILLION = 1e7;
const KPI_SKELETONS = 6;
// NO_SAMPLE stands in for a value the range has no sample for.
const NO_SAMPLE = '–';
// STATS_IGNORED_FOR_EMPTY are measured without any finished work, so they never make a range non-empty.
const STATS_IGNORED_FOR_EMPTY = ['slot_utilisation'];

// STATS_KPIS is the headline, in order: the measure, its label and the sub line under the value.
const STATS_KPIS = [
  { metric: 'merged', label: 'Merged PRs', sub: (m, s) => 'in ' + rangeWords(s.range) },
  { metric: 'cycle_time_p50', label: 'Cycle time p50', sub: (m, s) => 'p85 ' + fmtValue(metricOf(s, 'cycle_time_p85')) },
  { metric: 'first_review_ready_ratio', label: 'First review ready', sub: (m) => samplesText(m, 'reviewed PR', 'reviewed PRs') },
  { metric: 'zero_touch_ratio', label: 'Zero-touch merges', sub: () => 'no nudge, no question, one run' },
  { metric: 'tokens_per_merge', label: 'Tokens per merged PR', sub: (m) => samplesText(m, 'merged PR', 'merged PRs') },
  { metric: 'slot_utilisation', label: 'Slot utilisation', sub: () => 'busy share of the worker slots' },
];

// STATS_STATUS_WORD names each target status beside its dot.
const STATS_STATUS_WORD = { ok: 'on target', missed: 'target missed', regressed: 'worse than before', too_little_data: 'too little data' };

const STATS_FLOW = [
  ['lead_time_p50', 'Lead time p50', 'created to merged'],
  ['cycle_time_p50', 'Cycle time p50', 'first start to merged'],
  ['cycle_time_p85', 'Cycle time p85', '85% of merges were this fast'],
];

// statsCache holds the read per range and project: {at, loading, data, error}.
const statsCache = new Map();

class StatsReadError extends Error {}

// statsRead reads one stats route; a failure is an error naming the cause, never an empty answer.
async function statsRead(route, params) {
  let resp;
  try {
    resp = await fetch(API + '/stats/' + route + '?' + new URLSearchParams(params));
  } catch (e) {
    throw new StatsReadError('The daemon is unreachable: ' + e.message + '. Check that fanind runs, then retry.');
  }
  if (resp.status === 401) {
    needSignIn();
    throw new StatsReadError('Not signed in: the stats need the owner.');
  }
  if (!resp.ok) throw new StatsReadError('The stats could not be read: ' + (await readError(resp)).msg);
  return resp.json();
}

const rangeParams = (range, project) => (project ? { range, project } : { range });

// statsLoad answers the cached read of range and project and starts a new one when there is none or it is old;
// withBreakdown adds the merged PRs by project. A finished read paints again.
function statsLoad(range, project, withBreakdown) {
  const key = range + '\u0000' + project + '\u0000' + withBreakdown;
  const c = statsCache.get(key);
  if (c && (c.loading || Date.now() - c.at < STATS_TTL_MS)) return c;
  const entry = { at: Date.now(), loading: true, data: c && !c.error ? c.data : null, error: null };
  statsCache.set(key, entry);
  const p = rangeParams(range, project);
  Promise.all([
    statsRead('summary', p),
    withBreakdown ? statsRead('breakdown', { metric: 'merged', by: 'project', ...p }) : null,
  ]).then(([summary, breakdown]) => {
    entry.data = { summary, breakdown };
  }, (e) => {
    entry.data = null;
    entry.error = e instanceof StatsReadError ? e.message : 'The stats could not be read: ' + e.message;
  }).finally(() => {
    entry.loading = false;
    entry.at = Date.now();
    render();
  });
  return entry;
}

// statsRetry drops the cached reads so the next render reads again.
function statsRetry() {
  statsCache.clear();
  render();
}

// statsFilter is the range and project of the URL (#stats?range=7d&project=x); an unknown one is the default.
export function statsFilter() {
  const q = new URLSearchParams(location.hash.split('?')[1] || '');
  const range = STATS_RANGES.includes(q.get('range')) ? q.get('range') : STATS_DEFAULT_RANGE;
  const project = snap.projects.includes(q.get('project')) ? q.get('project') : '';
  return { range, project };
}

// statsGo replaces the URL with range and project, so a filter click adds no history entry, and paints at once.
function statsGo(range, project) {
  location.replace('#stats?' + new URLSearchParams(rangeParams(range, project)));
  render();
}

const metricOf = (s, name) => (s.metrics || []).find((m) => m.metric === name) || { metric: name, value: null, samples: 0 };

function fmtSeconds(s) {
  const m = Math.round(s / SECONDS_PER_MINUTE);
  if (m < 1) return '< 1 min';
  if (m < MINUTES_PER_HOUR) return m + ' min';
  const h = Math.floor(m / MINUTES_PER_HOUR);
  const r = m % MINUTES_PER_HOUR;
  return r ? h + ' h ' + r + ' min' : h + ' h';
}

function fmtTokens(n) {
  if (n < THOUSAND) return String(Math.round(n));
  if (n < MILLION) return Math.round(n / THOUSAND) + 'k';
  if (n < TEN_MILLION) return (n / MILLION).toFixed(1).replace(/\.0$/, '') + 'M';
  return Math.round(n / MILLION) + 'M';
}

const fmtPercent = (v) => Math.round(v * PERCENT) + '%';
const fmtCount = (v) => (Number.isInteger(v) ? String(v) : v.toFixed(1));
const FORMAT = { seconds: fmtSeconds, ratio: fmtPercent, tokens: fmtTokens, count: fmtCount };
const fmtNumber = (unit, v) => (FORMAT[unit] || fmtCount)(v);
const fmtValue = (m) => (m.value == null ? NO_SAMPLE : fmtNumber(m.unit, m.value));
const fmtUSD = (v) => '≈ $' + v.toFixed(2);

const rangeWords = (range) => (range === STATS_TODAY ? 'today' : 'the last ' + range.replace(/(\d+)/, '$1 '));
const samplesText = (m, one, many) => (m.samples === 1 ? '1 ' + one : m.samples + ' ' + many);

// targetText is the bound of a measure, e.g. "Target ≤ 45 min" or "Target 35–80%"; '' without one.
function targetText(m) {
  const lo = m.target_min;
  const hi = m.target_max;
  if (lo == null && hi == null) return '';
  if (lo != null && hi != null) {
    return 'Target ' + (m.unit === 'ratio' ? Math.round(lo * PERCENT) + '–' + fmtPercent(hi) : fmtNumber(m.unit, lo) + '–' + fmtNumber(m.unit, hi));
  }
  return lo != null ? 'Target ≥ ' + fmtNumber(m.unit, lo) : 'Target ≤ ' + fmtNumber(m.unit, hi);
}

// valueNodes is the value with its USD equivalent beside a token count.
const valueNodes = (m) => [fmtValue(m), m.usd_eq != null && m.value != null ? el('small', {}, ' ' + fmtUSD(m.usd_eq)) : null];

function kpiCard(k, s) {
  const m = metricOf(s, k.metric);
  const target = targetText(m);
  const status = m.status || 'too_little_data';
  return el('article', { class: 'card stats-kpi', 'data-metric': k.metric, 'data-status': status },
    el('div', { class: 'stats-kpi-label' }, k.label),
    el('div', { class: 'stats-kpi-value' }, valueNodes(m)),
    el('div', { class: 'stats-kpi-sub' }, k.sub(m, s)),
    target ? el('div', { class: 'stats-kpi-target' }, target) : null,
    el('div', { class: 'stats-kpi-state' }, el('span', { class: 'stats-state-dot', 'aria-hidden': 'true' }), STATS_STATUS_WORD[status] || status));
}

const projectColor = (project) => {
  const info = (snap.project_info || []).find((p) => p.name === project);
  return 'var(--pal-' + ((info && info.color) || 'blue') + ')';
};

// throughputRows is one row per project with its merges: by count, then name, so zero-merge projects come last.
function throughputRows(breakdown, project) {
  const counts = new Map((breakdown.groups || []).map((g) => [g.key, g.value || 0]));
  const names = project ? [project] : [...new Set([...snap.projects, ...counts.keys()])];
  return names.map((name) => ({ name, count: counts.get(name) || 0 }))
    .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name));
}

function throughputCard(s, breakdown, project) {
  const rows = throughputRows(breakdown, project);
  const max = Math.max(1, ...rows.map((r) => r.count));
  return el('section', { class: 'card stats-card stats-throughput', 'aria-label': 'Throughput' },
    el('h2', {}, 'Throughput'),
    el('p', { class: 'stats-total-line' }, el('span', { class: 'stats-total' }, fmtValue(metricOf(s, 'merged'))), ' ',
      el('span', { class: 'muted' }, 'merged PRs in ' + rangeWords(s.range))),
    el('ul', { class: 'stats-tp' }, rows.map((r) => el('li', { class: 'stats-tp-row' + (r.count ? '' : ' zero'), 'data-project': r.name },
      el('span', { class: 'stats-dot', 'aria-hidden': 'true', style: '--pc:' + projectColor(r.name) }),
      el('span', { class: 'stats-tp-name' }, r.name),
      el('span', { class: 'stats-tp-bar', 'aria-hidden': 'true' }, el('span', { style: 'width:' + Math.round(r.count / max * PERCENT) + '%;--pc:' + projectColor(r.name) })),
      el('span', { class: 'stats-tp-count' }, String(r.count))))));
}

// sleText is the service level expectation: the share of merges within the p85 target.
function sleText(sle) {
  if (!sle || sle.target_seconds == null) return 'No cycle time target is set, so there is no service level expectation.';
  const goal = fmtPercent(sle.percentile) + ' of merges within ' + fmtSeconds(sle.target_seconds);
  if (!sle.samples || sle.within_target == null) return 'Service level: ' + goal + '; no merge in this range yet.';
  return 'Service level: ' + goal + '; ' + fmtPercent(sle.within_target) + ' made it' + (sle.met ? ', met.' : ', missed.');
}

function flowCard(s) {
  return el('section', { class: 'card stats-card stats-flow', 'aria-label': 'Flow' },
    el('h2', {}, 'Flow'),
    el('dl', { class: 'stats-flow-list' }, STATS_FLOW.map(([metric, label, hint]) => el('div', { class: 'stats-flow-row' },
      el('dt', {}, label), el('dd', {}, fmtValue(metricOf(s, metric))), el('dd', { class: 'stats-flow-hint muted' }, hint)))),
    el('p', { class: 'stats-sle' + (s.sle && s.sle.met === false ? ' missed' : '') }, sleText(s.sle)));
}

// statsEmpty is true when nothing finished in the range: no measure but the slot hours has a sample.
const statsEmpty = (s) => (s.metrics || []).every((m) => STATS_IGNORED_FOR_EMPTY.includes(m.metric) || !m.samples);

function head(c, range, project) {
  const s = c.data && c.data.summary;
  const when = s ? new Date(s.from).toLocaleString() + ' – ' + new Date(s.to).toLocaleString() : rangeWords(range);
  return el('div', { class: 'stats-head' }, el('h2', { class: 'stats-title' }, 'Stats'),
    el('p', { class: 'stats-sub muted' }, when + ' · ' + (project || 'all projects')));
}

function toolbar(range, project) {
  const seg = (label, on, onclick, extra = null) => el('button', { type: 'button', 'aria-pressed': String(on), onclick }, extra, label);
  return el('div', { class: 'stats-tools' },
    el('div', { class: 'stats-range', role: 'group', 'aria-label': 'Range' },
      STATS_RANGES.map((r) => seg(r, r === range, () => statsGo(r, project)))),
    el('div', { class: 'stats-projects', role: 'group', 'aria-label': 'Project' },
      seg('All projects', !project, () => statsGo(range, '')),
      snap.projects.map((p) => seg(p, p === project, () => statsGo(range, p),
        el('span', { class: 'stats-dot', 'aria-hidden': 'true', style: '--pc:' + projectColor(p) })))));
}

function skeleton() {
  return el('div', { class: 'stats-loading', 'aria-label': 'Loading the stats' },
    el('div', { class: 'stats-kpis' }, Array.from({ length: KPI_SKELETONS }, () => el('div', { class: 'card stats-skel' }))),
    el('div', { class: 'stats-cards' }, el('div', { class: 'card stats-skel tall' }), el('div', { class: 'card stats-skel tall' })));
}

const errorNote = (msg) => el('div', { class: 'card warn stats-error', role: 'alert' }, el('p', {}, msg),
  el('button', { type: 'button', onclick: statsRetry }, 'Retry'));

function emptyNote() {
  return el('div', { class: 'card stats-empty' }, el('h2', {}, 'No finished work in this range'),
    el('p', { class: 'muted' }, 'Nothing was merged, reviewed or run for this project and range. A wider range or all projects may show more.'),
    el('button', { type: 'button', onclick: () => statsGo(STATS_EMPTY_RANGE, '') }, 'Show 30 days, all projects'));
}

function body(c, project) {
  if (c.error) return errorNote(c.error);
  if (!c.data) return skeleton();
  const s = c.data.summary;
  if (statsEmpty(s)) return emptyNote();
  return [
    el('div', { class: 'stats-kpis' }, STATS_KPIS.map((k) => kpiCard(k, s))),
    el('div', { class: 'stats-cards' }, throughputCard(s, c.data.breakdown, project), flowCard(s)),
  ];
}

// renderStats is the #stats route; on a phone it is a page of its own with a way back to Now.
export function renderStats() {
  const { range, project } = statsFilter();
  const c = statsLoad(range, project, true);
  return [el('div', { class: 'stats', 'aria-busy': String(!c.data && !c.error) },
    pipePhone() ? el('a', { class: 'tp-back', href: '#now' }, '← Now') : null,
    head(c, range, project), toolbar(range, project), body(c, project))];
}

// statsToday is the phone's headline for today: the median cycle time and the tokens with their USD equivalent,
// placeholders while the read runs and the error with retry when it fails.
export function statsToday() {
  const c = statsLoad(STATS_TODAY, '', false);
  if (c.error) return [errorNote(c.error)];
  if (!c.data) return [el('div', { class: 'now-today-wait stats-skel', 'aria-label': 'Loading today' })];
  const s = c.data.summary;
  return [
    el('div', { class: 'now-today-cycle' }, el('b', {}, fmtValue(metricOf(s, 'cycle_time_p50'))), el('span', {}, 'median cycle time')),
    el('div', { class: 'now-today-tokens' }, el('b', {}, valueNodes(metricOf(s, 'tokens'))), el('span', {}, 'tokens')),
  ];
}
