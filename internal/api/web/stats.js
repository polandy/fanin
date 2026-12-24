import { pipePhone } from './pipeline-phone.js';
import { API, el, needSignIn, readError, render, snap } from './app.js';
import { apiParams, clipped, filterQuery, parseFilter, rangeWords } from './statsrange.js';
import { statsToolbar } from './statsfilter.js';
import { costSection, stackTable } from './statscost.js';
// The Stats view (docs/dev/spec/ui.md "Stats", SCENARIOS UI-R20, UI-R21): headline, range and project, throughput, flow,
// utilisation, quality, cost, autonomy and health, and the drill-down behind each number, read from GET /api/v1/stats;
// the phone's Today section on Now reads the same summary for today.

const STATS_TODAY = { range: 'today', from: null, to: null, projects: [] };
const STATS_EMPTY = { range: '30d', from: null, to: null, projects: [] };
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
  { metric: 'merged', label: 'Merged PRs', sub: (m, s, f) => 'in ' + rangeWords(f) },
  { metric: 'cycle_time_p50', label: 'Cycle time p50', sub: (m, s) => 'p85 ' + fmtValue(metricOf(s, 'cycle_time_p85')) },
  { metric: 'first_review_ready_ratio', label: 'First review ready', sub: (m) => samplesText(m, 'reviewed PR', 'reviewed PRs') },
  { metric: 'zero_touch_ratio', label: 'Zero-touch merges', sub: () => 'no nudge, no question, one run' },
  { metric: 'tokens_per_merge', label: 'Tokens per merged PR', sub: (m) => samplesText(m, 'merged PR', 'merged PRs') },
  { metric: 'slot_utilisation', label: 'Slot utilisation', sub: () => 'busy share of the worker slots' },
];

// STATS_LABEL names each measure on a card and in its drill-down.
const STATS_LABEL = {
  merged: 'Merged PRs', cycle_time_p50: 'Cycle time p50', cycle_time_p85: 'Cycle time p85', lead_time_p50: 'Lead time p50',
  first_review_ready_ratio: 'First review ready', zero_touch_ratio: 'Zero-touch merges', runs_per_merge: 'Runs per merged PR',
  tokens_per_merge: 'Tokens per merged PR', tokens: 'Tokens', real_questions: 'Real owner questions', ci_red_ratio: 'Red CI on PRs',
  slot_utilisation: 'Slot utilisation', touch_free_ratio: 'Touch-free merges', owner_touches: 'Owner touches',
};
// STATS_HOST_DRILL is the one measure whose drill-down lists hosts, not tasks.
const STATS_HOST_DRILL = 'slot_utilisation';

// STATS_GAP_WORDS says what each health gap means; the count leads a pair, a plain string has none.
const STATS_GAP_WORDS = {
  stale_facts: ['task fact comes from an older fanind and is due for a rebuild', 'task facts come from an older fanind and are due for a rebuild'],
  events_behind: ['event is not in the stats yet', 'events are not in the stats yet'],
  legacy_facts: ['task predates the facts and misses some fields', 'tasks predate the facts and miss some fields'],
  unpriced_tokens: ['token row has no list price, so the USD figure is low', 'token rows have no list price, so the USD figure is low'],
  no_capacity: ['host hour had no slot capacity', 'host hours had no slot capacity'],
  no_prices: 'no token row of the last 30 days has a list price, so USD figures are missing or $0: check prices in fanin.yaml',
  busy_unknown: 'the busy time of the workers is not recorded, so Slot utilisation shows 0 %',
};
const counted = (n, [one, many]) => n + ' ' + (n === 1 ? one : many);
const gapText = ({ kind, count }) => {
  const words = STATS_GAP_WORDS[kind];
  if (!words) return count + ' × ' + kind;
  return typeof words === 'string' ? words : counted(count, words);
};

// STATS_STATUS_WORD names each target status beside its dot.
const STATS_STATUS_WORD = { ok: 'on target', missed: 'target missed', regressed: 'worse than before', too_little_data: 'too little data', not_judged: 'not judged' };

const STATS_FLOW = [
  ['lead_time_p50', 'Lead time p50', 'created to merged'],
  ['cycle_time_p50', 'Cycle time p50', 'first start to merged'],
  ['cycle_time_p85', 'Cycle time p85', '85% of merges were this fast'],
];

// statsCache holds the read per range and project: {at, loading, data, error}; drillCache the drill-down per measure too.
const statsCache = new Map();
const drillCache = new Map();
const compareCache = new Map();
// learnCache holds the learn task reads by project (SCENARIOS LR-9).
const learnCache = new Map();
const lessonsCache = new Map();
// LESSON_FIELDS are the fields of a lessons-memory entry the card shows under its rule, in order.
const LESSON_FIELDS = ['why', 'trigger', 'bad', 'good', 'check'];
const LESSON_OUTCOMES = ['added', 'strengthened', 'malformed', 'rejected', 'evicted'];
// compareChoice is the marker and window the compare card shows; no marker means the newest.
const compareChoice = { marker: null, window: '7d' };
const COMPARE_WINDOWS = ['1h', '12h', '24h', '2d', '7d', '30d', '90d'];
// COMPARE_NOISE is the relative change below which a before/after difference is read as noise.
const COMPARE_NOISE = 0.05;
// drillFrom is the hash a link of this page opened the drill-down from; closing goes back there when it is the view.
let drillFrom = null;
// drillShown is the drill-down on screen, drillReturn the measure whose link gets focus once it closes.
let drillShown = null;
let drillReturn = null;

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

// dataFrom is the first recorded day the last view answer named: the calendar disables the days before it.
let dataFrom = null;
const browserTZ = () => Intl.DateTimeFormat().resolvedOptions().timeZone;
// filterParams is the read parameters of a filter, as pairs (a project set repeats project).
const filterParams = (f) => apiParams(f, new Date(), dataFrom, browserTZ());
const paramsKey = (pairs) => new URLSearchParams(pairs).toString();
// oneProject is the read parameter of a route that takes one project: the set's one member, else all.
const oneProject = (f) => (f.projects.length === 1 ? { project: f.projects[0] } : {});
const inSet = (f, project) => !f.projects.length || f.projects.includes(project);

// STATS_BREAKDOWNS are the splits the full view shows beside the summary: its name for it, metric and by, as
// GET /api/v1/stats/view answers them.
const STATS_BREAKDOWNS = [
  ['hosts', 'slot_utilisation', 'host'], ['models', 'tokens', 'model'], ['red', 'ci_red_ratio', 'project'],
  ['arbiterRulings', 'arbiter_rulings', 'project'], ['arbiterAnswered', 'arbiter_answered', 'project'],
  ['arbiterAgreed', 'arbiter_agreed', 'project'], ['arbiterAgreement', 'arbiter_agreement', 'project'],
  ['breakdown', 'merged', 'project'],
  ['readyByModel', 'first_review_ready_ratio', 'model'], ['runsByModel', 'runs_per_merge', 'model'],
  ['tokensByModel', 'tokens_per_merge', 'model'], ['readyBySize', 'first_review_ready_ratio', 'size'],
  ['runsBySize', 'runs_per_merge', 'size'], ['tokensBySize', 'tokens_per_merge', 'size'],
];

// cachedRead answers the cached read of key from cache and starts read() when there is none or it is old; the old
// answer stays while a newer read runs, a failure clears it. A finished read paints again.
function cachedRead(cache, key, read) {
  const c = cache.get(key);
  if (c && (c.loading || Date.now() - c.at < STATS_TTL_MS)) return c;
  const entry = { at: Date.now(), loading: true, data: c && !c.error ? c.data : null, error: null };
  cache.set(key, entry);
  read().then((data) => {
    entry.data = data;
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

// statsLoad reads the summary of a filter; full reads the whole view (summary, health, breakdowns and cost) in one
// round trip instead (SCENARIOS SF-44).
function statsLoad(f, full) {
  const p = filterParams(f);
  return cachedRead(statsCache, paramsKey(p) + '\u0000' + full, async () => {
    if (!full) return { summary: await statsRead('summary', p), health: null };
    const v = await statsRead('view', p);
    if (v.data_from) dataFrom = new Date(v.data_from);
    const split = (metric, by) => (v.breakdowns || []).find((b) => b.metric === metric && b.by === by) || { groups: [] };
    return { summary: v.summary, health: v.health, tokenCost: v.token_cost || null, cost: v.cost || null,
      ...Object.fromEntries(STATS_BREAKDOWNS.map(([name, metric, by]) => [name, split(metric, by)])) };
  });
}

// drillLoad reads what a measure was computed from: the tasks, or the hosts for slot utilisation.
function drillLoad(metric, f) {
  const p = filterParams(f);
  return cachedRead(drillCache, metric + '\u0000' + paramsKey(p), () => (metric === STATS_HOST_DRILL
    ? statsRead('breakdown', [['metric', metric], ['by', 'host'], ...p])
    : statsRead('tasks', [['metric', metric], ...p])));
}

// statsRetry drops the cached reads so the next render reads again.
function statsRetry() {
  statsCache.clear();
  drillCache.clear();
  learnCache.clear();
  lessonsCache.clear();
  render();
}

// statsFilter is the range or days and the project set of the URL (#stats?range=7d&project=x&project=y, or
// #stats?from=2026-11-03&to=2026-11-20); anything unknown is the default.
export const statsFilter = () => parseFilter(new URLSearchParams(location.hash.split('?')[1] || ''), snap.projects, new Date());

// statsDrill is the measure of a drill-down URL (#stats/cycle_time_p50?range=7d): '' without one, null for an unknown one.
function statsDrill() {
  const path = location.hash.replace(/^#/, '').split('?')[0];
  if (!path.startsWith('stats/')) return '';
  const metric = path.slice('stats/'.length);
  return Object.hasOwn(STATS_LABEL, metric) ? metric : null;
}

const statsHref = (f) => '#stats?' + filterQuery(f);
const drillHref = (metric, f) => '#stats/' + metric + '?' + filterQuery(f);

// drillLink opens the drill-down of metric; label names it when the link has no text of its own.
function drillLink(metric, f, label, ...children) {
  return el('a', { class: 'stats-drill-go', href: drillHref(metric, f), 'data-drill': metric, 'aria-label': label,
    onclick: () => { drillFrom = location.hash; } }, ...children);
}

// drillClose leaves the drill-down for the view of the same filter: back in history when it came from there, else by replacing the URL.
function drillClose(ev, metric, f) {
  if (ev) ev.preventDefault();
  drillReturn = metric;
  const to = statsHref(f);
  const back = drillFrom === to;
  drillFrom = null;
  if (back) history.back();
  else location.replace(to);
}

// statsGo replaces the URL with the filter, so a filter click adds no history entry, and paints at once.
function statsGo(f) {
  location.replace(statsHref(f));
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

// statusNodes is the status dot and its word; a figure that is not judged has no dot.
const statusNodes = (status) => [status === 'not_judged' ? null : el('span', { class: 'stats-state-dot', 'aria-hidden': 'true' }), STATS_STATUS_WORD[status] || status];

// behindWords names what a drill-down lists.
const behindWords = (metric) => (metric === STATS_HOST_DRILL ? 'the hosts behind it' : 'the tasks behind it');

function kpiCard(k, s, f) {
  const m = metricOf(s, k.metric);
  const target = targetText(m);
  const status = m.status || 'too_little_data';
  return el('article', { class: 'card stats-kpi', 'data-metric': k.metric, 'data-status': status },
    drillLink(k.metric, f, k.label + ': ' + behindWords(k.metric), el('span', { 'aria-hidden': 'true' }, '›')),
    el('div', { class: 'stats-kpi-label' }, k.label),
    el('div', { class: 'stats-kpi-value' }, valueNodes(m)),
    el('div', { class: 'stats-kpi-sub' }, k.sub(m, s, f)),
    target ? el('div', { class: 'stats-kpi-target' }, target) : null,
    el('div', { class: 'stats-kpi-state' }, statusNodes(status)));
}

const projectColor = (project) => {
  const info = (snap.project_info || []).find((p) => p.name === project);
  return 'var(--pal-' + ((info && info.color) || 'blue') + ')';
};

// throughputRows is one row per project with its merges: by count, then name, so zero-merge projects come last.
function throughputRows(breakdown, set) {
  const counts = new Map((breakdown.groups || []).map((g) => [g.key, g.value || 0]));
  const names = set.length ? set : [...new Set([...snap.projects, ...counts.keys()])];
  return names.map((name) => ({ name, count: counts.get(name) || 0 }))
    .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name));
}

function throughputCard(s, breakdown, f) {
  const rows = throughputRows(breakdown, f.projects);
  const max = Math.max(1, ...rows.map((r) => r.count));
  return el('section', { class: 'card stats-card stats-throughput', 'aria-label': 'Throughput' },
    el('h2', {}, 'Throughput'),
    el('p', { class: 'stats-total-line' }, el('span', { class: 'stats-total' }, drillLink('merged', f, null, fmtValue(metricOf(s, 'merged')))), ' ',
      el('span', { class: 'muted' }, 'merged PRs in ' + rangeWords(f))),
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

function flowCard(s, f) {
  return el('section', { class: 'card stats-card stats-flow', 'aria-label': 'Flow' },
    el('h2', {}, 'Flow'),
    el('dl', { class: 'stats-flow-list' }, STATS_FLOW.map(([metric, label, hint]) => el('div', { class: 'stats-flow-row' },
      el('dt', {}, label), el('dd', {}, drillLink(metric, f, null, fmtValue(metricOf(s, metric)))), el('dd', { class: 'stats-flow-hint muted' }, hint)))),
    el('p', { class: 'stats-sle' + (s.sle && s.sle.met === false ? ' missed' : '') }, sleText(s.sle)));
}

// statLine is one number of a card: label, value with its drill-down, and the target with its status where one is set.
function statLine(metric, s, f) {
  const m = metricOf(s, metric);
  const target = targetText(m);
  const status = m.status || 'too_little_data';
  return el('div', { class: 'stats-stat', 'data-metric': metric, 'data-status': status },
    el('span', { class: 'stats-stat-label' }, STATS_LABEL[metric]),
    el('span', { class: 'stats-stat-value' }, drillLink(metric, f, null, valueNodes(m))),
    target ? el('span', { class: 'stats-stat-target' }, target, ' · ', el('span', { class: 'stats-stat-state' }, statusNodes(status))) : null);
}

// groupValue is a breakdown group's value, with the USD equivalent beside tokens.
const groupValue = (unit, g) => [fmtNumber(unit, g.value), g.usd_eq != null ? el('small', {}, ' ' + fmtUSD(g.usd_eq)) : null];

// groupRows is one row per group of a breakdown, largest first, with a bar: ratios on their own scale, the rest
// against the largest; over marks a value past the bound in red. none is the line without any group.
function groupRows(b, { none, color = () => null, over = () => false }) {
  const unit = b && b.unit;
  const groups = ((b && b.groups) || []).filter((g) => g.value != null)
    .sort((x, y) => y.value - x.value || x.key.localeCompare(y.key));
  if (!groups.length) return el('p', { class: 'muted stats-none' }, none);
  const max = unit === 'ratio' ? 1 : Math.max(...groups.map((g) => g.value)) || 1;
  return el('ul', { class: 'stats-rows' }, groups.map((g) => el('li', { class: 'stats-row' + (over(g) ? ' over' : ''), 'data-key': g.key },
    el('span', { class: 'stats-row-name' }, color(g.key) ? el('span', { class: 'stats-dot', 'aria-hidden': 'true', style: '--pc:' + color(g.key) }) : null, g.key),
    el('span', { class: 'stats-tp-bar', 'aria-hidden': 'true' },
      el('span', { style: 'width:' + Math.round(Math.min(g.value / max, 1) * PERCENT) + '%' + (color(g.key) ? ';--pc:' + color(g.key) : '') })),
    el('span', { class: 'stats-row-value' }, groupValue(unit, g)))));
}

const statsCard = (cls, title, hint, ...body) => el('section', { class: 'card stats-card ' + cls, 'aria-label': title },
  el('h2', {}, title), hint ? el('p', { class: 'stats-hint muted' }, hint) : null, ...body);

const subhead = (text) => el('h3', { class: 'stats-subhead' }, text);

function healthCard(h) {
  const behind = h.behind || 0;
  const stale = h.facts_version !== h.want_version;
  const thin = (h.coverage || []).filter((c) => c.coverage != null && c.coverage < 1);
  return statsCard('stats-health', 'Health', 'What limits these numbers over the last 30 days.',
    el('p', { class: 'stats-health-state' + (behind || stale ? ' behind' : '') }, behind
      ? 'Catching up: the newest events are not counted yet.'
      : 'Up to date: every event is in the stats.'),
    stale ? el('p', { class: 'stats-health-state behind' }, 'The facts have version ' + h.facts_version + ', this fanind derives version ' + h.want_version + ': a rebuild is due.') : null,
    (h.gaps || []).length
      ? el('ul', { class: 'stats-gaps' }, h.gaps.map((g) => el('li', { class: 'stats-gap', 'data-kind': g.kind }, gapText(g))))
      : el('p', { class: 'muted stats-none' }, 'Nothing limits these numbers.'),
    thin.length ? [subhead('Coverage'), el('dl', { class: 'stats-coverage' }, thin.map((c) => el('div', { 'data-metric': c.metric },
      el('dt', {}, STATS_LABEL[c.metric] || c.metric), el('dd', {}, fmtPercent(c.coverage)))))] : null);
}

// arbiterRows is one row per project with an arbiter ruling in range: rulings, answered, agreed and the agreement.
function arbiterRows(d) {
  const by = (b) => new Map(((b && b.groups) || []).map((g) => [g.key, g.value]));
  const cols = [by(d.arbiterRulings), by(d.arbiterAnswered), by(d.arbiterAgreed), by(d.arbiterAgreement)];
  const keys = [...cols[0].keys()].sort();
  if (!keys.length) return el('p', { class: 'muted stats-none' }, 'No arbiter ruling reached the owner in this range.');
  const cell = (v, fmt) => el('td', {}, v == null ? NO_SAMPLE : fmt(v));
  return el('table', { class: 'stats-arbiter' },
    el('thead', {}, el('tr', {}, ['Project', 'Rulings', 'Answered', 'Agreed', 'Agreement'].map((h) => el('th', {}, h)))),
    el('tbody', {}, keys.map((k) => el('tr', { 'data-key': k }, el('th', { scope: 'row' }, k),
      cell(cols[0].get(k), fmtCount), cell(cols[1].get(k), fmtCount), cell(cols[2].get(k), fmtCount),
      cell(cols[3].get(k), fmtPercent)))));
}

// SIZE_ORDER lists the size classes smallest first; other keys follow.
const SIZE_ORDER = ['S', 'M', 'L'];

// splitTable is one row per group of by with first-review ready, runs and tokens per merged PR (SCENARIOS SF-62).
function splitTable(by, label, splits) {
  const values = splits.map((b) => new Map(((b && b.groups) || []).map((g) => [g.key, g.value])));
  const rank = (k) => (SIZE_ORDER.includes(k) ? SIZE_ORDER.indexOf(k) : SIZE_ORDER.length);
  const keys = [...new Set(values.flatMap((v) => [...v].filter(([, x]) => x != null).map(([k]) => k)))]
    .sort((x, y) => rank(x) - rank(y) || x.localeCompare(y));
  if (!keys.length) return el('p', { class: 'muted stats-none' }, 'No finished task in this range.');
  const cell = (v, fmt) => el('td', {}, v == null ? NO_SAMPLE : fmt(v));
  return stackTable(el('table', { class: 'stats-routing-table', 'data-by': by },
    el('thead', {}, el('tr', {}, [label, 'First ready', 'Runs', 'Tokens'].map((h) => el('th', {}, h)))),
    el('tbody', {}, keys.map((k) => el('tr', { 'data-key': k }, el('th', { scope: 'row' }, k),
      cell(values[0].get(k), fmtPercent), cell(values[1].get(k), fmtCount), cell(values[2].get(k), fmtTokens))))));
}

// tokenCostTable is the tokens per merged PR (median and p90 over each PR's runs) by project and model, then the opus
// merges likely solvable by sonnet (SCENARIOS SF-50).
function tokenCostTable(c) {
  if (!c || !c.overall || !c.overall.prs) return el('p', { class: 'muted stats-none' }, 'No merged PR with token data in this range.');
  const row = (name, g) => el('tr', { 'data-key': name },
    el('th', { scope: 'row' }, name), el('td', {}, fmtCount(g.prs)), el('td', {}, fmtTokens(g.median)), el('td', {}, fmtTokens(g.p90)));
  const rows = [row('all', c.overall), ...(c.by_project || []).map((g) => row('project ' + g.key, g)),
    ...(c.by_model || []).map((g) => row('model ' + g.key, g))];
  const flagged = c.candidates || [];
  return [
    el('table', { class: 'stats-tokencost' },
      el('thead', {}, el('tr', {}, ['Group', 'PRs', 'Median', 'P90'].map((h) => el('th', {}, h)))), el('tbody', {}, rows)),
    c.no_tokens ? el('p', { class: 'muted stats-none' }, counted(c.no_tokens, ['merged PR without token data left out.', 'merged PRs without token data left out.'])) : null,
    subhead('Likely solvable by sonnet'),
    el('p', { class: 'stats-hint muted' }, 'Opus merges with no fix round and at most ' + c.sonnet_max_diff_lines + ' changed lines.'),
    flagged.length
      ? el('ul', { class: 'stats-rows stats-sonnet' }, flagged.map((k) => el('li', { class: 'stats-row', 'data-key': k.task_id },
        el('span', { class: 'stats-row-name' }, k.project + ' ' + k.task_id),
        el('span', { class: 'stats-row-value' }, fmtTokens(k.tokens) + ', ' + k.diff_lines + ' lines'))))
      : el('p', { class: 'muted stats-none' }, 'None in this range.'),
  ];
}

// moreCards are the cards below throughput and flow: utilisation, quality, cost, autonomy and health.
function moreCards(d, f) {
  const s = d.summary;
  const red = metricOf(s, 'ci_red_ratio');
  return el('div', { class: 'stats-more' },
    statsCard('stats-util', 'Utilisation', 'Busy share of the worker slots, by host.', statLine('slot_utilisation', s, f),
      groupRows(d.hosts, { none: 'No slot hours in this range.' })),
    statsCard('stats-quality', 'Quality', 'Reviews that pass first time and CI runs that end red.',
      statLine('first_review_ready_ratio', s, f), statLine('ci_red_ratio', s, f), subhead('Red CI by project'),
      groupRows(d.red, { none: 'No CI run in this range.', color: projectColor, over: (g) => red.target_max != null && g.value > red.target_max })),
    statsCard('stats-cost', 'Tokens', 'Billable tokens with their USD equivalent at list price.',
      statLine('tokens', s, f), statLine('tokens_per_merge', s, f), subhead('By model'),
      groupRows(d.models, { none: 'No tokens booked in this range.' }),
      subhead('Per merged PR'), tokenCostTable(d.tokenCost)),
    statsCard('stats-routing', 'Routing', 'First review ready, runs and tokens per merged PR, to tune model choice.',
      subhead('By worker model'), splitTable('model', 'Model', [d.readyByModel, d.runsByModel, d.tokensByModel]),
      subhead('By size class'), splitTable('size', 'Size', [d.readyBySize, d.runsBySize, d.tokensBySize])),
    statsCard('stats-autonomy', 'Autonomy', 'Work that merged without the owner.',
      statLine('zero_touch_ratio', s, f), statLine('real_questions', s, f), statLine('runs_per_merge', s, f)),
    statsCard('stats-arbiter-card', 'Arbiter', 'How often the owner follows the arbiter: answers that matched its recommendation.',
      arbiterRows(d)),
    healthCard(d.health || {}));
}

const compareHours = (c, side) => el('span', { class: 'stats-pill', 'data-side': side },
  Math.round(c.span_seconds / SECONDS_PER_MINUTE / MINUTES_PER_HOUR * 10) / 10 + ' h ' + side);

function compareChange(m) {
  if (m.too_little_data) return el('span', { class: 'muted' }, 'too few runs');
  if (m.change == null) return el('span', { class: 'muted' }, NO_SAMPLE);
  if (Math.abs(m.change) < COMPARE_NOISE) return el('span', { class: 'muted' }, 'within noise');
  const better = (m.change < 0) === m.lower_is_better;
  return el('span', { class: 'stats-change ' + (better ? 'better' : 'worse') }, (m.change > 0 ? '+' : '') + Math.round(m.change * PERCENT) + '%');
}

const compareSide = (m, side) => el('td', {}, side.value == null ? NO_SAMPLE : fmtNumber(m.unit, side.value),
  side.usd_eq != null && side.value != null ? el('small', {}, ' ' + fmtUSD(side.usd_eq)) : null,
  el('small', { class: 'muted' }, ' n=' + side.samples));

function compareTable(c) {
  return el('table', { class: 'stats-compare-table' },
    el('thead', {}, el('tr', {}, ['Metric', 'Before', 'After', 'Change'].map((h) => el('th', { scope: 'col' }, h)))),
    el('tbody', {}, c.metrics.map((m) => el('tr', { 'data-metric': m.metric, 'data-small': String(m.too_little_data) },
      el('th', { scope: 'row' }, STATS_LABEL[m.metric] || m.metric), compareSide(m, m.before), compareSide(m, m.after),
      el('td', {}, compareChange(m))))));
}

const compareMix = (c) => (c.projects || []).length
  ? el('p', { class: 'stats-hint muted stats-compare-mix' }, 'Finished tasks before / after: ' +
    c.projects.map((p) => p.project + ' ' + p.before + '/' + p.after).join(', '))
  : null;

// compareCard compares the windows before and after a change marker; it reads on its own, so a failure stays in the card.
function compareCard(f) {
  const title = 'Compare before and after a change';
  const hint = 'Equal windows before and after the marker, with the number of runs behind each side.';
  const list = cachedRead(compareCache, 'markers', () => statsRead('markers', {}));
  if (list.error) return statsCard('stats-compare', title, hint, el('p', { class: 'muted stats-none' }, list.error));
  if (!list.data) return statsCard('stats-compare', title, hint, el('p', { class: 'muted stats-none' }, 'Loading the markers…'));
  const markers = list.data.markers || [];
  if (!markers.length) return statsCard('stats-compare', title, hint, el('p', { class: 'muted stats-none' }, 'No change marker yet: a new fanin version, a config change or a manual marker adds one.'));
  const newest = markers[markers.length - 1];
  const chosen = markers.find((m) => m.id === compareChoice.marker) || newest;
  const pick = el('select', { 'aria-label': 'Change marker', onchange: (ev) => { compareChoice.marker = Number(ev.target.value); render(); } },
    markers.slice().reverse().map((m) => el('option', { value: String(m.id), selected: m.id === chosen.id }, new Date(m.at).toLocaleString() + ' · ' + m.label)));
  const win = el('select', { 'aria-label': 'Compare window', onchange: (ev) => { compareChoice.window = ev.target.value; render(); } },
    COMPARE_WINDOWS.map((w) => el('option', { value: w, selected: w === compareChoice.window }, w)));
  const one = oneProject(f);
  const key = chosen.id + '\u0000' + compareChoice.window + '\u0000' + (one.project || '');
  const c = cachedRead(compareCache, key, () => statsRead('compare', { marker: chosen.id, window: compareChoice.window, ...one }));
  let result = el('p', { class: 'muted stats-none' }, 'Loading the comparison…');
  if (c.error) result = el('p', { class: 'muted stats-none', role: 'alert' }, c.error);
  else if (c.data) result = [el('div', { class: 'stats-compare-pills' }, compareHours(c.data, 'before'), compareHours(c.data, 'after')),
    compareTable(c.data), compareMix(c.data)];
  return statsCard('stats-compare', title, hint, el('div', { class: 'stats-compare-pick' }, pick, win), result);
}

// learnTable is one row per learn task: cause, task, state, PR and the cause's reds before and after its merge.
function learnTable(tasks) {
  const after = (t) => (t.after == null ? el('span', { class: 'muted' }, 'not merged') : el('span', {
    class: 'stats-change ' + (t.after < t.threshold ? 'better' : 'worse') }, String(t.after)));
  return el('table', { class: 'stats-learn-table' },
    el('thead', {}, el('tr', {}, ['Cause', 'Task', 'State', 'PR', 'Before', 'After', 'Verdict'].map((h) => el('th', { scope: 'col' }, h)))),
    el('tbody', {}, tasks.map((t) => el('tr', { 'data-task': t.task, 'data-cause': t.cause },
      el('th', { scope: 'row' }, t.cause), el('td', {}, t.project + ' · ' + t.task), el('td', {}, t.state),
      el('td', {}, t.pr ? '#' + t.pr : NO_SAMPLE), el('td', {}, String(t.before)), el('td', {}, after(t)),
      el('td', { class: 'stats-verdict' }, t.verdict || (t.after == null ? NO_SAMPLE : 'pending'))))));
}

// learnCard lists the learn tasks of the project filter; it reads on its own, so a failure stays in the card.
function learnCard(f) {
  const title = 'Learning';
  const hint = 'Learn tasks fanin queued for a recurring red cause: its reds before the task and after its merge, per window.';
  const one = oneProject(f);
  const c = cachedRead(learnCache, one.project || '', () => statsRead('learn', one));
  if (c.error) return statsCard('stats-learn', title, hint, el('p', { class: 'muted stats-none', role: 'alert' }, c.error));
  if (!c.data) return statsCard('stats-learn', title, hint, el('p', { class: 'muted stats-none' }, 'Loading the learn tasks…'));
  const tasks = (c.data.tasks || []).filter((t) => inSet(f, t.project));
  if (!tasks.length) return statsCard('stats-learn', title, hint, el('p', { class: 'muted stats-none' }, 'No learn task yet: a red cause that reaches learn.threshold within the window queues one.'));
  return statsCard('stats-learn', title, hint, learnTable(tasks));
}

const lessonEntry = (e) => el('li', { class: 'stats-lesson', 'data-id': String(e.id), 'data-cause': e.cause },
  el('p', {}, el('span', { class: 'stats-pill' }, e.cause), ' ', e.rule,
    el('small', { class: 'muted' }, ' · ' + counted(e.hits, ['hit', 'hits']) + ' · PR #' + e.pr + ' · ' + e.task_id + ' · id ' + e.id)),
  LESSON_FIELDS.some((k) => e[k]) ? el('dl', { class: 'stats-lesson-fields' }, LESSON_FIELDS.filter((k) => e[k]).map((k) =>
    el('div', { 'data-field': k }, el('dt', {}, k), el('dd', {}, k === 'bad' || k === 'good' ? el('pre', {}, e[k]) : e[k])))) : null);

// lessonsCard lists the lessons memory per project (SCENARIOS RC-14); it reads on its own, so a failure stays in the card.
function lessonsCard(f) {
  const title = 'Lessons memory';
  const hint = 'What workers wrote down after a fix round; every new worker and fix nudge reads it. Remove an entry with fanin lessons rm <project> <id>.';
  const one = oneProject(f);
  const c = cachedRead(lessonsCache, one.project || '', () => statsRead('lessons', one));
  if (c.error) return statsCard('stats-lessons', title, hint, el('p', { class: 'muted stats-none', role: 'alert' }, c.error));
  if (!c.data) return statsCard('stats-lessons', title, hint, el('p', { class: 'muted stats-none' }, 'Loading the lessons…'));
  const projects = (c.data.projects || []).filter((p) => inSet(f, p.project));
  if (!projects.length) return statsCard('stats-lessons', title, hint, el('p', { class: 'muted stats-none' }, 'No lesson stored yet.'));
  return statsCard('stats-lessons', title, hint, projects.map((p) => el('div', { class: 'stats-lessons-project', 'data-project': p.project },
    subhead(p.project + ' · ' + p.chars + ' chars'),
    el('p', { class: 'stats-hint muted' }, LESSON_OUTCOMES.map((o) => o + ' ' + ((p.counts || {})[o] || 0)).join(' · ')),
    (p.entries || []).length ? el('ul', { class: 'stats-lesson-list' }, p.entries.map(lessonEntry))
      : el('p', { class: 'muted stats-none' }, 'No entry kept.'))));
}

// statsEmpty is true when nothing finished in the range: no measure but the slot hours has a sample.
const statsEmpty = (s) => (s.metrics || []).every((m) => STATS_IGNORED_FOR_EMPTY.includes(m.metric) || !m.samples);

const setWords = (f) => (f.projects.length ? f.projects.join(', ') : 'all projects');

function head(c, f) {
  const s = c.data && c.data.summary;
  const when = s ? new Date(s.from).toLocaleString() + ' – ' + new Date(s.to).toLocaleString() : rangeWords(f);
  return el('div', { class: 'stats-head' }, el('h2', { class: 'stats-title' }, 'Stats'),
    el('p', { class: 'stats-sub muted' }, when + ' · ' + setWords(f)));
}

// tokensByProject is every project's tokens in the range from the cost answer, for the project checklist.
const tokensByProject = (c) => (c.data && c.data.cost ? new Map((c.data.cost.every_project || []).map((p) => [p.project, p.tokens])) : null);

function toolbar(c, f) {
  return statsToolbar(f, { now: new Date(), dataFrom, tokens: tokensByProject(c), color: projectColor, go: statsGo });
}

// clipNote says the range reaches back before the first recorded token, instead of drawing zeros.
const clipNote = (f) => (clipped(f, new Date(), dataFrom)
  ? el('p', { class: 'card stats-notice', role: 'status' }, 'No tokens were recorded before ' + dataFrom.toLocaleDateString() + '. The range counts from there.')
  : null);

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
    el('button', { type: 'button', onclick: () => statsGo(STATS_EMPTY) }, 'Show 30 days, all projects'));
}

function body(c, f) {
  if (c.error) return errorNote(c.error);
  if (!c.data) return skeleton();
  const s = c.data.summary;
  if (statsEmpty(s)) return emptyNote();
  return [
    el('div', { class: 'stats-kpis' }, STATS_KPIS.map((k) => kpiCard(k, s, f))),
    el('div', { class: 'stats-cards' }, throughputCard(s, c.data.breakdown, f), flowCard(s, f)),
    moreCards(c.data, f),
    costSection(c.data.cost, f, { color: projectColor, drill: (metric, label, ...kids) => drillLink(metric, f, label, ...kids) }),
    compareCard(f),
    learnCard(f),
    lessonsCard(f),
  ];
}

// drillTitle is the measure with its value once the summary is read, e.g. "Cycle time p50: 40 min".
function drillTitle(metric, c) {
  const m = c.data && metricOf(c.data.summary, metric);
  return STATS_LABEL[metric] + (m && m.value != null ? ': ' + fmtValue(m) : '');
}

const drillCell = (...children) => el('td', {}, ...children);

// drillTable lists the hosts of slot utilisation or the tasks of any other measure, with the count and the samples
// they add up to; a ledger row booked without a task reads "No task".
function drillTable(metric, d) {
  if (metric === STATS_HOST_DRILL) {
    const groups = [...(d.groups || [])].sort((x, y) => (y.value || 0) - (x.value || 0) || x.key.localeCompare(y.key));
    if (!groups.length) return el('p', { class: 'muted stats-drill-empty' }, 'No host had worker slots in the range.');
    const hours = groups.reduce((n, g) => n + (g.samples || 0), 0);
    return [el('table', { class: 'stats-drill-table' },
      el('thead', {}, el('tr', {}, el('th', {}, 'Host'), el('th', {}, 'Busy share'), el('th', {}, 'Slot hours'))),
      el('tbody', {}, groups.map((g) => el('tr', { class: 'stats-drill-row', 'data-host': g.key },
        drillCell(g.key), drillCell(g.value == null ? NO_SAMPLE : fmtPercent(g.value)), drillCell(String(g.samples)))))),
    el('p', { class: 'stats-drill-sum muted' }, counted(groups.length, ['host', 'hosts']) + ', ' + counted(hours, ['slot hour', 'slot hours']) + '.')];
  }
  const rows = d.tasks || [];
  if (!rows.length) return el('p', { class: 'muted stats-drill-empty' }, 'No task contributed to this number in the range.');
  const samples = rows.reduce((n, r) => n + (r.samples || 0), 0);
  return [el('table', { class: 'stats-drill-table' },
    el('thead', {}, el('tr', {}, el('th', {}, 'Task'), el('th', {}, 'Project'), el('th', {}, 'Value'), el('th', {}, 'Samples'))),
    el('tbody', {}, rows.map((r) => el('tr', { class: 'stats-drill-row', 'data-task': r.task_id },
      drillCell(r.task_id ? el('a', { href: '#task/' + encodeURIComponent(r.task_id) }, r.task_id) : el('span', { class: 'muted' }, 'No task')),
      drillCell(r.project), drillCell(valueNodes({ unit: d.unit, value: r.value, usd_eq: r.usd_eq })), drillCell(String(r.samples)))))),
  el('p', { class: 'stats-drill-sum muted' }, counted(rows.length, ['task', 'tasks']) + ', ' + counted(samples, ['sample', 'samples']) +
    ': the exact set the number was computed from.')];
}

function drillBody(metric, dc) {
  if (dc.error) return errorNote(dc.error);
  if (!dc.data) return el('div', { class: 'stats-drill-loading stats-skel', 'aria-label': 'Loading ' + behindWords(metric) });
  return drillTable(metric, dc.data);
}

const drillHead = (metric, c, f) => [
  el('h2', { id: 'stats-drill-title', tabindex: '-1' }, drillTitle(metric, c)),
  el('p', { class: 'stats-sub muted' }, 'Worst first · ' + rangeWords(f) + ' · ' + setWords(f)),
];

// drillView is the drill-down of metric: a page with a back link on the phone, a drawer over the view on the desktop.
function drillView(metric, c, f) {
  const dc = drillLoad(metric, f);
  const busy = String(!dc.data && !dc.error);
  if (pipePhone()) {
    return el('div', { class: 'stats stats-drill-page', 'aria-busy': busy },
      el('a', { class: 'tp-back', href: statsHref(f), onclick: (ev) => drillClose(ev, metric, f) }, '← Stats'),
      drillHead(metric, c, f), drillBody(metric, dc));
  }
  return [
    el('div', { class: 'stats-scrim', onclick: (ev) => drillClose(ev, metric, f) }),
    el('aside', { class: 'stats-drawer', role: 'dialog', 'aria-labelledby': 'stats-drill-title', 'aria-busy': busy,
      onkeydown: (ev) => { if (ev.key === 'Escape') drillClose(ev, metric, f); } },
    el('div', { class: 'stats-drawer-head' }, el('div', {}, drillHead(metric, c, f)),
      el('button', { type: 'button', id: 'stats-drill-close', 'aria-label': 'Close', onclick: (ev) => drillClose(ev, metric, f) }, '×')),
    el('div', { class: 'stats-drawer-body' }, drillBody(metric, dc))),
  ];
}

// drillFocus moves focus once the paint is done: to the drill-down's title when it opens, back to its link when it closed.
function drillFocus(metric) {
  if (metric === drillShown) return;
  drillShown = metric;
  const back = metric ? null : drillReturn;
  drillReturn = null;
  queueMicrotask(() => {
    const target = metric ? document.getElementById('stats-drill-title')
      : back && document.querySelector('#main a.stats-drill-go[data-drill="' + CSS.escape(back) + '"]');
    if (target) target.focus({ preventScroll: true });
  });
}

// renderStats is the #stats route; on a phone it is a page of its own with a way back to Now. #stats/<measure> adds
// the drill-down; an unknown measure falls back to the view.
export function renderStats() {
  const f = statsFilter();
  const metric = statsDrill();
  if (metric === null) location.replace(statsHref(f));
  const c = statsLoad(f, true);
  drillFocus(metric || '');
  const out = metric && pipePhone() ? [drillView(metric, c, f)] : [el('div', { class: 'stats', 'aria-busy': String(!c.data && !c.error) },
    pipePhone() ? el('a', { class: 'tp-back', href: '#now' }, '← Now') : null,
    head(c, f), toolbar(c, f), clipNote(f), body(c, f)), metric ? drillView(metric, c, f) : null].flat().filter(Boolean);
  for (const n of out) for (const t of n.querySelectorAll('table:not(.stats-stack)')) stackTable(t);
  return out;
}

// statsToday is the phone's headline for today: the median cycle time and the tokens with their USD equivalent,
// placeholders while the read runs and the error with retry when it fails.
export function statsToday() {
  const c = statsLoad(STATS_TODAY, false);
  if (c.error) return [errorNote(c.error)];
  if (!c.data) return [el('div', { class: 'now-today-wait stats-skel', 'aria-label': 'Loading today' })];
  const s = c.data.summary;
  return [
    el('div', { class: 'now-today-cycle' }, el('b', {}, fmtValue(metricOf(s, 'cycle_time_p50'))), el('span', {}, 'median cycle time')),
    el('div', { class: 'now-today-tokens' }, el('b', {}, valueNodes(metricOf(s, 'tokens'))), el('span', {}, 'tokens')),
  ];
}
