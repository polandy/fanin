import { el, render } from './app.js';
// The Cost section of Stats (docs/dev/spec/ui.md "Stats", SCENARIOS UI-R48): the paid subscription (real spend) beside
// the API list-price equivalent of the tokens (hypothetical), never summed; the trend, the splits by project, model and
// token kind, the most expensive tasks, the limits now and the prices used, from the view's cost answer.

const SVG = 'http://www.w3.org/2000/svg';
const CHART_W = 640;
const CHART_H = 220;
const PAD_L = 52;
const PAD_B = 22;
const PAD_T = 8;
const TICK_PX = 64;
const PERCENT = 100;
const HUNDRED_USD = 100;
const MODEL_RAMP = ['var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)'];
const KINDS = [['input', 'Input', 'var(--kind-input)'], ['cache_write', 'Cache write', 'var(--kind-cache-write)'],
  ['cache_read', 'Cache read', 'var(--kind-cache-read)'], ['output', 'Output', 'var(--kind-output)']];
const BUCKET_WORD = { hour: 'hour', day: 'day', week: 'week', month: 'month' };
const NO_VALUE = '–';

// selected is the start of the series bucket whose readout shows, null for none; it lives across repaints.
let selected = null;

const usd = (v) => (v == null ? NO_VALUE : v >= HUNDRED_USD ? '$' + Math.round(v).toLocaleString('en-US') : '$' + v.toFixed(2));
const tokens = (n) => (n >= 1e9 ? (n / 1e9).toFixed(2) + ' B' : n >= 1e6 ? (n / 1e6).toFixed(1) + ' M' : n >= 1e3 ? Math.round(n / 1e3) + ' k' : String(n));
const pct = (v) => Math.round(v * PERCENT) + '%';
const card = (cls, title, sub, ...body) => el('section', { class: 'card stats-cost-card ' + cls, 'aria-label': title },
  el('h3', {}, title), sub ? el('p', { class: 'stats-hint muted' }, sub) : null, ...body);
const tag = (cls, text) => el('span', { class: 'stats-tag ' + cls }, text);

// stackTable marks a table to turn into a list below 700 px: each cell carries its column's name.
export function stackTable(t) {
  const heads = [...t.querySelectorAll('thead th')].map((h) => h.textContent);
  t.classList.add('stats-stack');
  for (const row of t.querySelectorAll('tbody tr')) [...row.children].forEach((c, i) => { c.dataset.l = heads[i] || ''; });
  return t;
}

// modelColors gives each model of the answer a step of the chart ramp, most expensive first.
const modelColors = (c) => new Map((c.by_model || []).map((m, i) => [m.key, MODEL_RAMP[i % MODEL_RAMP.length]]));

function tiles(c, f) {
  const fee = (c.subscription || []).at(-1);
  const paidSub = c.paid_usd == null ? 'no subscription in this range' : (f.projects.length ? 'their share of ' : '') +
    (fee ? '$' + fee.monthly_usd + ' / month' : 'the fee') + ', prorated';
  const per = c.merged ? ' · per merged PR ' + usd(c.paid_per_merge) + ' paid, ' + usd(c.api_per_merge) + ' at API prices' : '';
  return el('div', { class: 'stats-cost-head' },
    el('div', { class: 'stats-cost-tiles' },
      el('div', { class: 'card stats-cost-tile', 'data-tile': 'paid' }, el('span', { class: 'stats-cost-lab' }, 'Paid ', tag('real', 'real spend')),
        el('span', { class: 'stats-cost-val' }, usd(c.paid_usd)), el('small', {}, paidSub)),
      el('div', { class: 'card stats-cost-tile hypo', 'data-tile': 'api' }, el('span', { class: 'stats-cost-lab' }, 'API equivalent ', tag('hyp', 'hypothetical')),
        el('span', { class: 'stats-cost-val' }, usd(c.api_usd)), el('small', {}, 'at list prices, not charged')),
      el('div', { class: 'card stats-cost-tile', 'data-tile': 'value' }, el('span', { class: 'stats-cost-lab' }, 'Value'),
        el('span', { class: 'stats-cost-val' }, c.factor == null ? NO_VALUE : '×' + c.factor.toFixed(1)),
        el('small', {}, c.factor == null ? 'no fee in this range' : usd(c.api_usd - c.paid_usd) + ' not paid'))),
    el('p', { class: 'stats-cost-line muted' }, c.merged + ' merged PRs · ' + c.rows + ' ledger rows · ' + tokens(c.tokens) + ' tokens' + per));
}

const svg = (tag, attrs, ...kids) => {
  const n = document.createElementNS(SVG, tag);
  for (const [k, v] of Object.entries(attrs)) n.setAttribute(k, v);
  for (const k of kids) n.append(k.nodeType ? k : document.createTextNode(String(k)));
  return n;
};

const tickOf = (iso, bucket) => {
  const d = new Date(iso);
  if (bucket === 'hour') return String(d.getHours()).padStart(2, '0') + ':00';
  if (bucket === 'month') return d.toLocaleDateString(undefined, { month: 'short' });
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' });
};
const bucketName = (iso, bucket) => {
  const d = new Date(iso);
  if (bucket === 'hour') return d.toLocaleString(undefined, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
  if (bucket === 'week') return 'Week of ' + d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' });
  if (bucket === 'month') return d.toLocaleDateString(undefined, { month: 'long', year: 'numeric' });
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
};

function pick(start) {
  selected = selected === start ? null : start;
  render();
  queueMicrotask(() => { const n = document.querySelector('.stats-chart [data-start="' + CSS.escape(start) + '"]'); if (n) n.focus({ preventScroll: true }); });
}

// chart is the API equivalent per bucket as hatched bars stacked by model, and the paid fee as a line; each bar is a
// button that fills the readout.
function chart(c, colors) {
  const pts = c.series || [];
  const n = Math.max(pts.length, 1);
  const top = Math.max(...pts.map((p) => Math.max(p.api_usd, p.paid_usd || 0)), 0.01);
  const iw = CHART_W - PAD_L - 8;
  const ih = CHART_H - PAD_B - PAD_T;
  const y = (v) => PAD_T + ih - v / top * ih;
  const bw = iw / n;
  const gap = Math.min(4, bw * 0.2);
  const every = Math.ceil(n / (CHART_W / TICK_PX));
  const word = BUCKET_WORD[c.bucket] || c.bucket;
  const root = svg('svg', { class: 'stats-chart-svg', viewBox: '0 0 ' + CHART_W + ' ' + CHART_H, role: 'group', 'aria-label': 'API equivalent and paid per ' + word });
  root.append(svg('defs', {}, svg('pattern', { id: 'stats-hatch', width: 6, height: 6, patternUnits: 'userSpaceOnUse', patternTransform: 'rotate(45)' },
    svg('rect', { width: 2, height: 6, fill: 'var(--hatch)' }))));
  for (const t of [0, 0.5, 1]) {
    root.append(svg('line', { x1: PAD_L, x2: CHART_W - 8, y1: y(top * t), y2: y(top * t), stroke: 'var(--line)' }),
      svg('text', { x: PAD_L - 6, y: y(top * t) + 4, 'text-anchor': 'end' }, usd(top * t)));
  }
  let line = '';
  pts.forEach((p, i) => {
    const x = PAD_L + i * bw;
    const g = svg('g', { class: 'stats-bar' + (selected === p.start ? ' on' : ''), role: 'button', tabindex: '0', 'data-start': p.start,
      'aria-pressed': String(selected === p.start), 'aria-label': bucketName(p.start, c.bucket) + ': API ' + usd(p.api_usd) + ', paid ' + usd(p.paid_usd) });
    g.append(svg('rect', { x, y: PAD_T, width: bw, height: ih, fill: 'transparent' }));
    let acc = 0;
    for (const m of p.by_model || []) {
      if (!m.api_usd) continue;
      const h = y(acc) - y(acc + m.api_usd);
      g.append(svg('rect', { x: x + gap / 2, y: y(acc + m.api_usd), width: bw - gap, height: h, fill: colors.get(m.model) || MODEL_RAMP[2] }),
        svg('rect', { x: x + gap / 2, y: y(acc + m.api_usd), width: bw - gap, height: h, fill: 'url(#stats-hatch)' }));
      acc += m.api_usd;
    }
    g.addEventListener('click', () => pick(p.start));
    g.addEventListener('keydown', (ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); pick(p.start); } });
    root.append(g);
    if (i % every === 0) root.append(svg('text', { x: x + bw / 2, y: CHART_H - 6, 'text-anchor': 'middle' }, tickOf(p.start, c.bucket)));
    if (p.paid_usd != null) line += (line ? 'L' : 'M') + x + ' ' + y(p.paid_usd) + ' L' + (x + bw) + ' ' + y(p.paid_usd);
  });
  if (line) root.append(svg('path', { d: line, fill: 'none', stroke: 'var(--ok)', 'stroke-width': 2.5, class: 'stats-paid-line' }));
  return root;
}

function readout(c, drill) {
  const p = (c.series || []).find((x) => x.start === selected);
  if (!p) return el('div', { class: 'stats-readout muted', 'aria-live': 'polite' }, 'Pick a bar to see its numbers.');
  return el('div', { class: 'stats-readout', 'aria-live': 'polite' }, el('b', {}, bucketName(p.start, c.bucket)),
    el('span', {}, 'API ' + usd(p.api_usd) + ((p.by_model || []).length ? ' (' + p.by_model.filter((m) => m.api_usd).map((m) => m.model + ' ' + usd(m.api_usd)).join(', ') + ')' : '')),
    el('span', {}, 'paid ' + usd(p.paid_usd)), drill('tokens', 'The tasks behind the tokens', 'Show the tasks →'));
}

function trend(c, colors, drill) {
  const word = BUCKET_WORD[c.bucket] || c.bucket;
  return card('stats-cost-trend', 'API equivalent per ' + word + ', and what you paid', 'Bars: hypothetical, by model. Line: paid.',
    el('div', { class: 'stats-legend' }, [...colors].map(([m, col]) => el('span', {}, el('i', { style: 'background:' + col }), m)),
      el('span', {}, el('i', { class: 'line' }), 'paid')),
    el('div', { class: 'stats-chart' }, chart(c, colors)), readout(c, drill));
}

function limitsCard(c) {
  const limits = c.limits || [];
  const body = limits.length ? limits.map((u) => el('div', { class: 'stats-limit', 'data-kind': u.kind },
    el('p', { class: 'stats-hint muted' }, 'Worker kind ' + u.kind + ' · read ' + new Date(u.at).toLocaleTimeString()),
    u.unknown ? el('p', { class: 'stats-none' }, 'The last reading was unknown; no meter is shown.') :
      u.windows.map((w) => el('div', { class: 'stats-meter-row' }, el('span', {}, w.name + (w.model ? ', ' + w.model : '')),
        el('span', { class: 'stats-meter', role: 'meter', 'aria-valuemin': '0', 'aria-valuemax': '100', 'aria-valuenow': String(Math.round(w.used_pct)), 'aria-label': w.name },
          el('span', { style: 'width:' + Math.min(PERCENT, w.used_pct) + '%' })),
        el('b', {}, Math.round(w.used_pct) + '%'),
        el('small', { class: 'muted' }, 'resets ' + new Date(w.resets_at).toLocaleString())))))
    : el('p', { class: 'stats-none muted' }, 'No worker kind has a usage command configured.');
  return card('stats-cost-limits', 'Subscription limits now', null, body,
    el('p', { class: 'stats-hint muted' }, 'Only the current reading exists: fanind keeps no history of it, so there is no usage over time for this range.'));
}

const kindBar = (kinds, field) => {
  const sum = KINDS.reduce((a, [k]) => a + ((kinds.find((x) => x.kind === k) || {})[field] || 0), 0) || 1;
  return el('span', { class: 'stats-split', 'aria-hidden': 'true' }, KINDS.map(([k, , col]) =>
    el('span', { style: 'width:' + (((kinds.find((x) => x.kind === k) || {})[field] || 0) / sum * PERCENT) + '%;background:' + col })));
};

function groupList(cls, title, sub, groups, name, bar, perPR) {
  const max = Math.max(...groups.map((g) => g.api_usd), 0.01);
  return card(cls, title, sub,
    el('div', { class: 'stats-cost-rows' },
      el('div', { class: 'stats-cost-row head', 'aria-hidden': 'true' }, el('span', {}, ''), el('span', {}, ''), el('span', {}, 'API eq.'), el('span', {}, 'Paid'), perPR ? el('span', {}, 'Per PR') : el('span')),
      groups.length ? groups.map((g) => el('div', { class: 'stats-cost-row', 'data-key': g.key },
        el('span', { class: 'stats-cost-name' }, name(g)), bar(g, max),
        el('span', { class: 'num' }, usd(g.api_usd)), el('span', { class: 'num' }, usd(g.paid_usd)),
        el('span', { class: 'num per' }, perPR && g.merged && g.paid_usd != null ? usd(g.paid_usd / g.merged) : perPR ? NO_VALUE : '')))
        : el('p', { class: 'stats-none muted' }, 'No tokens booked in this range.')));
}

function kindsCard(c) {
  const k = c.by_kind || [];
  const tok = k.reduce((a, x) => a + x.tokens, 0) || 1;
  return card('stats-cost-kinds', 'Tokens by kind against their cost', 'Share of each token kind',
    el('div', { class: 'stats-kind-bars' }, el('span', {}, 'Tokens'), kindBar(k, 'tokens'), el('span', {}, 'API cost'), kindBar(k, 'api_usd')),
    el('dl', { class: 'stats-kind-list' }, KINDS.map(([key, label, col]) => {
      const x = k.find((v) => v.kind === key) || { tokens: 0, api_usd: 0 };
      return el('div', { 'data-kind': key }, el('dt', {}, el('i', { style: 'background:' + col }), label),
        el('dd', {}, pct(x.tokens / tok) + ' of tokens · ' + usd(x.api_usd)));
    })));
}

const outcomePill = (o) => el('span', { class: 'stats-pill ' + (o === 'merged' ? 'merged' : '') }, o || 'not finished');

function topCard(c, color) {
  const top = c.top || [];
  if (!top.length) return card('stats-cost-top', 'Most expensive tasks', 'Top 10 by API equivalent, merged or not', el('p', { class: 'stats-none muted' }, 'No task booked tokens in this range.'));
  return card('stats-cost-top', 'Most expensive tasks', 'Top 10 by API equivalent, merged or not',
    stackTable(el('table', { class: 'stats-cost-table' },
      el('thead', {}, el('tr', {}, ['Task', 'Project', 'Runs', 'Tokens', 'API eq.', 'Paid', 'Outcome'].map((h) => el('th', { scope: 'col' }, h)))),
      el('tbody', {}, top.map((t) => el('tr', { 'data-task': t.task_id },
        el('td', {}, el('a', { href: '#task/' + encodeURIComponent(t.task_id) }, t.task_id)),
        el('td', {}, el('span', { class: 'stats-pm', style: '--pc:' + color(t.project) }, t.project)),
        el('td', { class: 'num' }, String(t.runs)), el('td', { class: 'num' }, tokens(t.tokens)),
        el('td', { class: 'num' }, usd(t.api_usd)), el('td', { class: 'num' }, usd(t.paid_usd)), el('td', {}, outcomePill(t.outcome))))))));
}

function pricesCard(c) {
  const subs = c.subscription || [];
  return card('stats-cost-prices', 'Prices used', 'From fanin.yaml prices (USD per million tokens, dated) and subscription. Change them there; a reload applies them.',
    (c.prices || []).length ? stackTable(el('table', { class: 'stats-cost-table' },
      el('thead', {}, el('tr', {}, ['Model', 'From', 'Input', 'Cache write', 'Cache read', 'Output', 'Checked'].map((h) => el('th', { scope: 'col' }, h)))),
      el('tbody', {}, c.prices.map((p) => el('tr', { 'data-model': p.model },
        el('td', { class: 'mono' }, p.model), el('td', {}, p.from), el('td', { class: 'num' }, String(p.input)), el('td', { class: 'num' }, String(p.cache_write)),
        el('td', { class: 'num' }, String(p.cache_read)), el('td', { class: 'num' }, String(p.output)), el('td', {}, p.checked || NO_VALUE))))))
      : el('p', { class: 'stats-none muted' }, 'No prices configured: every token is unpriced.'),
    el('p', { class: 'stats-cost-line' }, subs.length ? 'Subscription: ' + subs.map((s) => '$' + s.monthly_usd + ' / month from ' + s.from).join(', ') + '.'
      : 'No subscription configured: add subscription to fanin.yaml for the paid figure.'));
}

function footnote(c) {
  const from = c.data_from ? 'Counted since ' + new Date(c.data_from).toLocaleDateString() + ' (first ledger row). ' : '';
  const un = c.unpriced_rows ? c.unpriced_rows + ' ledger rows (' + tokens(c.unpriced_tokens) + ' tokens) had no price on their day and are not in the API equivalent. ' : 'Every token in range has a price. ';
  return el('p', { class: 'stats-cost-foot muted' }, from + un + 'Cache writes are priced at the 5-minute rate; 1-hour writes cost more at the API, so the API figure is slightly low. Paid counts the whole fee as fanin\'s.');
}

// costSection is the Cost section of the view, or nothing when the answer has none. ctx carries color(project) and
// drill(metric, label, ...children), a link to a drill-down of the same filter.
export function costSection(c, f, ctx) {
  if (!c) return null;
  const colors = modelColors(c);
  const projectBar = (g, max) => el('span', { class: 'stats-tp-bar' }, el('span', { style: 'width:' + g.api_usd / max * PERCENT + '%;--pc:' + ctx.color(g.key) }));
  return el('section', { class: 'stats-costs', 'aria-labelledby': 'stats-cost-title' },
    el('h2', { id: 'stats-cost-title', class: 'stats-section-title' }, 'Cost'),
    el('p', { class: 'stats-hint muted' }, 'Paid is your subscription, prorated to the range. The API equivalent is hypothetical: what the same tokens would have cost at list prices.'),
    tiles(c, f),
    el('div', { class: 'stats-cost-grid' },
      trend(c, colors, ctx.drill), limitsCard(c),
      groupList('stats-cost-projects', 'By project', 'Paid split by each project\'s share of the API equivalent', c.by_project || [],
        (g) => el('span', { class: 'stats-pm', style: '--pc:' + ctx.color(g.key) }, g.key), projectBar, true),
      groupList('stats-cost-models', 'By model', 'Bar: where each model\'s API cost comes from', c.by_model || [],
        (g) => [el('b', {}, g.key), ' ', el('span', { class: 'muted' }, tokens(g.tokens))], (g) => kindBar(g.kinds || [], 'api_usd'), false),
      kindsCard(c), topCard(c, ctx.color), pricesCard(c)),
    footnote(c));
}
