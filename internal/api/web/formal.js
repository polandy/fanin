import { defaultView, el } from './app.js';
import { vfDate, vfPage, vfSha, vfTime } from './verify.js';
import { FORMAL_NODE_H, FORMAL_NODE_W, layoutGraph } from './formalgraph.js';
// The formal views (docs/dev/spec/ui.md "Formal"): a project's verified properties and one run's results with the
// counterexample steps and the state chart. Read-only; every text from the API is set as text.

const SVG_NS = 'http://www.w3.org/2000/svg';
// FM_PILL maps a stored outcome to the pill class of verify.css.
const FM_PILL = { pass: 'pass', violation: 'fail', model_error: 'skill_broken', skill_broken: 'skill_broken', stale: 'exempt' };
const FM_NEVER = 'never checked';
const ARC_LIFT = 46;
const LABEL_LIFT = 6;

const pill = (outcome) => el('span', { class: 'vf-pill ' + (FM_PILL[outcome] || 'never') }, outcome ? outcome.replace('_', ' ') : FM_NEVER);

const svg = (tag, attrs, text) => {
  const n = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs || {})) n.setAttribute(k, String(v));
  if (text != null) n.textContent = text;
  return n;
};

const list = (items, cls) => (items && items.length ? items.flatMap((x, i) => [i ? ', ' : null, el('code', { class: cls || '' }, x)]) : el('span', { class: 'muted' }, 'none'));

// fmChip is the link on a project's lane to its formal view.
export const fmChip = (project) => el('a', { class: 'chip fm-chip', href: '#formal/' + encodeURIComponent(project), title: 'Verified properties of ' + project }, 'formal');

function propertyCard(p) {
  const badge = p.stale ? el('span', { class: 'chip stale', title: 'The model no longer matches the code' }, 'stale')
    : p.outcome ? el('span', { class: 'chip' }, 'current') : null;
  const rows = [['Statement', p.statement], ['Harm if it fails', p.harm], ['Tool', p.tool + (p.tool_version ? ' ' + p.tool_version : '')],
    ['Bounds', p.bounds], ['Covered files', list(p.coverage)], ['Covered functions', list(p.functions)],
    ['Sync commit', el('span', { class: 'vf-sha' }, vfSha(p.sync_commit))],
    ['Checked', p.checked_at ? [vfTime(p.checked_at), ' ', p.run_id ? el('a', { href: '#formal-run/' + encodeURIComponent(p.run_id) }, 'run ' + p.run_id) : null] : el('span', { class: 'muted' }, FM_NEVER)]];
  return el('section', { class: 'card fm-prop' },
    el('div', { class: 'row' }, el('h3', { class: 'grow fm-name' }, p.property, el('span', { class: 'muted meta' }, ' · ' + p.area)), pill(p.outcome), badge),
    el('dl', {}, rows.flatMap(([k, v]) => [el('dt', {}, k), el('dd', {}, v)])));
}

function projectView(d) {
  const props = d.properties || [];
  return [el('a', { class: 'tp-back', href: '#' + defaultView() }, '← Back'),
    el('div', { class: 'row' }, el('h2', { class: 'grow vf-title' }, 'Formal verification: project ', el('b', {}, d.project)),
      el('span', { class: 'muted meta' }, props.length + (props.length === 1 ? ' property' : ' properties'))),
    props.length ? el('div', { class: 'fm-list' }, props.map(propertyCard)) : el('p', { class: 'muted' }, 'The project has no formal properties: no formal-verify skill declares one.')];
}

// edgePath draws a forward edge as a curve and a back or self edge as an arc over the nodes.
function edgePath(a, b) {
  const x1 = a.x + FORMAL_NODE_W, y1 = a.y + FORMAL_NODE_H / 2, x2 = b.x, y2 = b.y + FORMAL_NODE_H / 2;
  if (b.col > a.col) {
    const mid = (x1 + x2) / 2;
    return { d: `M${x1} ${y1} C${mid} ${y1} ${mid} ${y2} ${x2} ${y2}`, lx: mid, ly: (y1 + y2) / 2 - LABEL_LIFT };
  }
  const xa = a.x + FORMAL_NODE_W / 2, xb = b.x + FORMAL_NODE_W / 2, top = Math.min(a.y, b.y) - ARC_LIFT;
  return { d: `M${xa} ${a.y} C${xa} ${top} ${xb} ${top} ${xb} ${b.y}`, lx: (xa + xb) / 2, ly: top + ARC_LIFT / 2 };
}

// stateChart is the inline SVG of a state graph, cut at the node cap with a note.
export function stateChart(graph) {
  const g = layoutGraph(graph);
  const root = el('figure', { class: 'fm-chart' });
  if (!g.nodes.length) return el('p', { class: 'muted' }, 'The stored state graph has no states.');
  const byId = new Map(g.nodes.map((n) => [n.id, n]));
  const s = svg('svg', { class: 'fm-svg', viewBox: `0 -${ARC_LIFT} ${g.width} ${g.height + ARC_LIFT}`, width: g.width, height: g.height + ARC_LIFT, role: 'img',
    'aria-label': 'State chart with ' + g.nodes.length + ' states and ' + g.edges.length + ' steps' });
  const defs = svg('defs');
  const marker = svg('marker', { id: 'fm-arrow', viewBox: '0 0 10 10', refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: 'auto-start-reverse' });
  marker.append(svg('path', { d: 'M0 0L10 5L0 10Z', class: 'fm-arrowhead' }));
  defs.append(marker);
  s.append(defs);
  for (const e of g.edges) {
    const p = edgePath(byId.get(e.from), byId.get(e.to));
    s.append(svg('path', { d: p.d, class: 'fm-edge', 'marker-end': 'url(#fm-arrow)' }));
    if (e.label) s.append(svg('text', { x: p.lx, y: p.ly, class: 'fm-elabel', 'text-anchor': 'middle' }, e.label));
  }
  for (const n of g.nodes) {
    const node = svg('g', { class: 'fm-node' });
    node.append(svg('title', {}, n.label), svg('rect', { x: n.x, y: n.y, width: FORMAL_NODE_W, height: FORMAL_NODE_H, rx: 6 }),
      svg('text', { x: n.x + FORMAL_NODE_W / 2, y: n.y + FORMAL_NODE_H / 2 + 4, 'text-anchor': 'middle' }, n.label));
    s.append(node);
  }
  root.append(el('div', { class: 'fm-scroll', tabindex: '0', role: 'group', 'aria-label': 'State chart, scrolls sideways' }, s));
  if (g.truncated) {
    root.append(el('p', { class: 'fm-truncated', role: 'status' },
      'Truncated: showing the first ' + g.nodes.length + ' of ' + g.total + ' states and ' + g.edges.length + ' of ' + g.edgeTotal + ' steps.'));
  }
  return root;
}

function counterexample(steps) {
  if (!steps || !steps.length) return null;
  return el('div', {}, el('h4', {}, 'Counterexample'), el('ol', { class: 'fm-steps' }, steps.map((x) => el('li', {}, x))));
}

function resultCard(r) {
  return el('section', { class: 'card fm-result' },
    el('div', { class: 'row' }, el('h3', { class: 'grow fm-name' }, r.area), pill(r.outcome)),
    el('p', { class: 'muted meta' }, [r.tool + (r.tool_version ? ' ' + r.tool_version : ''), 'bounds: ' + (r.bounds || 'none'), 'sync ' + vfSha(r.sync_commit),
      'head ' + vfSha(r.head_sha), 'checked ' + vfTime(r.checked_at)].join(' · ')),
    counterexample(r.counterexample),
    r.state_graph ? el('div', {}, el('h4', {}, 'State chart'), stateChart(r.state_graph)) : null);
}

function runView(d) {
  const at = d.results.length ? vfDate(d.results[0].checked_at) : '';
  return [el('a', { class: 'tp-back', href: '#' + defaultView() }, '← Back'),
    el('div', { class: 'row' }, el('h2', { class: 'grow vf-title' }, 'Formal results: run ', el('b', {}, d.run_id)), el('span', { class: 'muted meta' }, at)),
    ...d.results.map(resultCard)];
}

// renderFormal is #formal/<project> (the properties) and #formal-run/<run> (one run's results).
export function renderFormal(r) {
  if (r.run) return vfPage('fr/' + r.run, '/runs/' + encodeURIComponent(r.run) + '/formal', 'formal results', runView);
  return vfPage('fp/' + r.project, '/projects/' + encodeURIComponent(r.project) + '/formal', 'formal properties', projectView);
}
