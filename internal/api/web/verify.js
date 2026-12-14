import { API, defaultView, el, needSignIn, readError, snap } from './app.js';
// The verify views (docs/dev/mockups/verify-ui.html): the project feature map, a feature's history and the project
// chip on the board. Read-only; every text from the API is set as text.

export const VF_PASS = 'pass';
export const VF_FAIL = 'fail';
export const VF_BROKEN = 'skill_broken';
const VF_NEVER = 'never';
const VF_LABEL = { [VF_NEVER]: 'never verified' };
const VF_SHA = 7;
const VF_DATE = 10;
const VF_TIME = 16;

// vfSha is the short form of a commit id; empty for none.
export const vfSha = (h) => (h || '').slice(0, VF_SHA);
// vfDate is the UTC date of an ISO time, vfTime its date and minute.
export const vfDate = (iso) => (iso || '').slice(0, VF_DATE);
export const vfTime = (iso) => (iso || '').slice(0, VF_TIME).replace('T', ' ');

// vfPill is the verdict word as a coloured pill.
export const vfPill = (verdict, text) => el('span', { class: 'vf-pill ' + verdict }, text || VF_LABEL[verdict] || verdict);

// vfRead reads one verify route: {data}, {missing} (404, the message names the cause) or {error}.
export async function vfRead(path) {
  try {
    const resp = await fetch(API + path);
    if (resp.status === 401) { await needSignIn(); return { error: 'sign in to read the verify views' }; }
    if (resp.status === 404) return { missing: (await readError(resp)).msg };
    if (!resp.ok) return { error: (await readError(resp)).msg };
    return { data: await resp.json() };
  } catch (e) {
    return { error: e.message };
  }
}

// vfProblem is the body of a read that gave no data, or null when it did.
export function vfProblem(r, what) {
  if (!r || !(r.data || r.missing || r.error)) return el('p', { class: 'muted' }, 'Loading ' + what + '…');
  if (r.missing) return el('p', { class: 'qerr', role: 'alert' }, r.missing);
  if (r.error) return el('p', { class: 'qerr', role: 'alert' }, 'The ' + what + ' could not be read: ' + r.error);
  return null;
}

// vfChip is the link on a project's card to its verify view, from the snapshot's summary; null without verify_run.
export function vfChip(project, cls) {
  const b = (snap.board || []).find((x) => x.project === project);
  const v = b && b.verify;
  if (!v) return null;
  const last = v.last ? v.last.verdict : '';
  const state = v.failing > 0 ? VF_FAIL : last === VF_BROKEN ? VF_BROKEN : last ? VF_PASS : VF_NEVER;
  const text = v.failing > 0 ? 'verify ' + v.failing + ' failing' : last ? 'verify ' + last.replace('_', ' ') : 'verify';
  return el('a', { class: cls + ' vf-chip ' + state, href: '#verify/' + encodeURIComponent(project),
    title: 'Verification of ' + project + (v.last ? ': newest run ' + last + ' at ' + vfSha(v.last.head) : '') }, text);
}

// The page cache: one read per route, read again when the snapshot's sequence moves (the event stream drives it).
let cache = null;
const folds = new Map();

// vfPage is the container of a verify route; paint turns a finished read into nodes.
export function vfPage(key, path, what, paint) {
  const root = el('div', { class: 'vf-page', id: 'verifypage' });
  if (cache && cache.key !== key) cache = null;
  const show = (r) => root.replaceChildren(...(r && r.data ? paint(r.data) : [vfProblem(r, what)]));
  show(cache);
  if (!cache || (!cache.busy && cache.seq !== snap.last_seq)) {
    const seq = snap.last_seq;
    cache = { ...(cache || { key }), busy: true };
    vfRead(path).then((r) => {
      if (!cache || cache.key !== key) return;
      cache = { key, seq, ...r };
      if (root.isConnected) show(cache);
    });
  }
  return [root];
}

const back = (href, text) => el('a', { class: 'tp-back', href }, text);

// renderVerify is #verify/<project> (the feature map) and #verify/<project>/<feature> (its history).
export function renderVerify(r) {
  const p = encodeURIComponent(r.project);
  if (r.feature) {
    const f = encodeURIComponent(r.feature);
    return vfPage('h/' + r.project + '/' + r.feature, '/projects/' + p + '/verify/features/' + f + '/history', 'history',
      (d) => historyView(d));
  }
  return vfPage('p/' + r.project, '/projects/' + p + '/verify', 'verification', (d) => projectView(d));
}

const unconfigured = (d) => el('div', { class: 'vf-empty' },
  el('h2', {}, 'Verification is not configured for ', el('b', {}, d.project)),
  el('p', { class: 'muted' }, d.message || 'The project has no verify_run block.'),
  el('p', {}, 'Add a ', el('code', {}, 'verify_run:'), ' block to the project config, then set up the skill with ',
    el('code', {}, 'fanin verify init ' + d.project), ':'),
  el('pre', { class: 'vf-term' }, 'verify_run:\n  skill: verify-<app>'));

// treeOf is the roots of the map and each feature's parent: a feature listed under another is its child.
function treeOf(features) {
  const byName = new Map(features.map((f) => [f.name, f]));
  const parent = new Map();
  for (const f of features) for (const c of f.sub_features || []) if (byName.has(c)) parent.set(c, f.name);
  return { byName, parent, roots: features.filter((f) => !parent.has(f.name)) };
}

// verdictOf is a feature's own result, else the worst of its children's; never when none is known.
function verdictOf(f, byName) {
  if (f.last) return f.last.verdict;
  const kids = (f.sub_features || []).map((c) => byName.has(c) ? verdictOf(byName.get(c), byName) : VF_NEVER);
  for (const v of [VF_FAIL, VF_BROKEN, VF_PASS]) if (kids.includes(v)) return v;
  return VF_NEVER;
}

const dl = (rows) => el('dl', {}, rows.filter((r) => r[1] != null).flatMap(([k, v]) => [el('dt', {}, k), el('dd', {}, v)]));

function featureDetail(project, f) {
  const steps = (f.user_path || '').split('\n').map((s) => s.trim()).filter(Boolean);
  return el('div', { class: 'vf-detail' }, dl([
    ['User path', steps.length ? el('ol', {}, steps.map((s) => el('li', {}, s))) : null],
    ['Gotchas', f.gotchas && f.gotchas.length ? el('ul', { class: 'p' }, f.gotchas.map((g) => el('li', {}, g))) : null],
    ['Mapped paths', f.paths && f.paths.length ? f.paths.flatMap((x, i) => [i ? ', ' : null, el('code', {}, x)]) : null],
    ['History', el('a', { href: '#verify/' + encodeURIComponent(project) + '/' + encodeURIComponent(f.name) }, 'runs of ' + f.name)]]));
}

function featureHead(f, byName) {
  const v = verdictOf(f, byName);
  return [el('span', { class: 'vf-name' }, f.name), vfPill(v), f.last ? el('span', { class: 'vf-sha' }, vfSha(f.last.head)) : null,
    f.last ? el('span', { class: 'muted meta' }, vfDate(f.last.at)) : null];
}

function featureNode(project, f, t, depth) {
  const kids = (f.sub_features || []).filter((c) => t.byName.has(c)).map((c) => t.byName.get(c));
  const hasDetail = !!(f.user_path || (f.gotchas || []).length || (f.paths || []).length) || kids.length > 0;
  if (!hasDetail) return el('li', { class: 'leaf' }, el('div', { class: 'vf-leafrow' }, featureHead(f, t.byName)));
  const det = el('details', { 'data-feature': f.name }, el('summary', {}, featureHead(f, t.byName)), featureDetail(project, f),
    kids.length ? el('ul', {}, kids.map((k) => featureNode(project, k, t, depth + 1))) : null);
  det.open = folds.has(f.name) ? folds.get(f.name) : depth === 0 && kids.length > 0;
  det.addEventListener('toggle', () => folds.set(f.name, det.open));
  return el('li', {}, det);
}

// pathOf is "Parent › Child" for a feature.
function pathOf(name, t) {
  const parts = [name];
  for (let p = t.parent.get(name); p && parts.length < t.byName.size; p = t.parent.get(p)) parts.unshift(p);
  return parts.join(' › ');
}

const kpi = (n, label, cls) => el('div', { class: 'vf-kpi' }, el('b', { class: cls || '' }, String(n)), label);

function gaps(d, t) {
  const g = d.gaps || { never_verified: [], unmapped: [], unmapped_total: 0 };
  const more = g.unmapped_total - g.unmapped.length;
  return el('div', { class: 'card warn' },
    el('h3', { class: 'vf-h3' }, 'Features never verified ', vfPill(VF_NEVER, String(g.never_verified.length))),
    el('ul', { class: 'plain meta' }, g.never_verified.length ? g.never_verified.map((n) => el('li', {}, pathOf(n, t))) : el('li', { class: 'muted' }, 'none')),
    el('h3', {}, 'Files mapped to no feature ', vfPill(VF_NEVER, String(g.unmapped_total))),
    el('ul', { class: 'plain meta mono' }, g.unmapped.length ? g.unmapped.map((n) => el('li', {}, n)) : el('li', { class: 'muted' }, 'none'),
      more > 0 ? el('li', { class: 'muted' }, '… and ' + more + ' more') : null),
    el('p', { class: 'meta muted' }, 'Add them to a feature file of the verify skill ', el('code', {}, d.skill || ''), '.'));
}

function projectView(d) {
  if (!d.configured) return [back('#' + defaultView(), '← Back'), unconfigured(d)];
  const t = treeOf(d.features || []);
  const verdicts = (d.features || []).map((f) => (f.last ? f.last.verdict : VF_NEVER));
  const count = (v) => verdicts.filter((x) => x === v).length;
  const broken = (d.features || []).filter((f) => f.last && f.last.verdict === VF_BROKEN).map((f) => f.name);
  return [back('#' + defaultView(), '← Back'),
    el('div', { class: 'row' }, el('h2', { class: 'grow vf-title' }, 'Verification: project ', el('b', {}, d.project)),
      el('span', { class: 'muted meta' }, d.base + ' @ ', el('span', { class: 'vf-sha' }, vfSha(d.base_sha)),
        d.last_run ? ' · newest run ' + vfDate(d.last_run.at) : '')),
    el('div', { class: 'vf-kpis' }, kpi(verdicts.length, 'features'), kpi(count(VF_PASS), 'pass', 'ok'), kpi(count(VF_FAIL), 'fail', 'bad'),
      kpi(count(VF_BROKEN), 'skill_broken', VF_BROKEN), kpi(count(VF_NEVER), 'never verified', 'muted')),
    broken.length ? el('div', { class: 'vf-banner skill', role: 'status' }, el('b', {}, 'skill_broken: '),
      'the verify skill could not drive ', el('b', {}, broken.join(', ')), '. This is not a product verdict; fix the skill or the user path.') : null,
    el('div', { class: 'vf-cols vf-main' },
      el('div', {}, el('h2', {}, 'Feature map'),
        t.roots.length ? el('ul', { class: 'vf-tree' }, t.roots.map((f) => featureNode(d.project, f, t, 0))) : el('p', { class: 'muted' }, 'The feature map is empty.')),
      el('div', {}, el('h2', {}, 'Coverage gaps'), gaps(d, t)))];
}

// runsOf is the history's runs oldest first, the order of the strip.
const runsOf = (d) => [...d.runs].reverse();

function regressionCard(d) {
  const runs = runsOf(d);
  const i = runs.findIndex((x) => x.regression);
  if (!d.regression || i < 1) return null;
  const run = runs[i];
  let failing = 0;
  for (let j = runs.length - 1; j >= 0 && runs[j].verdict === VF_FAIL; j--) failing++;
  return el('div', { class: 'card bad', role: 'status' }, el('b', { class: 'bad' }, 'Regression'), ' introduced between ',
    el('span', { class: 'vf-sha' }, vfSha(runs[i - 1].head)), ' and ', el('span', { class: 'vf-sha' }, vfSha(run.head)),
    ' (' + vfDate(runs[i - 1].at) + ' → ' + vfDate(run.at) + ').',
    el('div', { class: 'meta muted' }, 'Candidate: ', el('a', { href: '#task/' + encodeURIComponent(run.task) }, run.task),
      '. Fails since: ' + failing + (failing === 1 ? ' run.' : ' runs.')));
}

function brokenCard(d) {
  let n = 0;
  while (n < d.runs.length && d.runs[n].verdict === VF_BROKEN) n++;
  if (!n) return null;
  const real = d.runs[n];
  return el('div', { class: 'card skill', role: 'status' }, el('b', { class: VF_BROKEN }, 'skill_broken'),
    ' for the last ' + n + (n === 1 ? ' run' : ' runs') + '. ',
    real ? el('span', {}, 'Product verdict unknown since ', el('span', { class: 'vf-sha' }, vfSha(real.head)), ' (' + vfDate(real.at) + '). The last real result was ', vfPill(real.verdict), '.')
      : 'No real result is recorded.');
}

function strip(d) {
  return el('div', { class: 'vf-strip', role: 'list', 'aria-label': 'Runs, oldest first' }, runsOf(d).map((x) =>
    el('div', { class: 'vf-cell ' + x.verdict + (x.regression ? ' regression' : ''), role: 'listitem', title: (x.reasons || []).join('; ') },
      el('b', {}, x.regression ? 'regression' : x.verdict === VF_BROKEN ? 'broken' : x.verdict),
      el('span', { class: 'vf-sha' }, vfSha(x.head)), x.at.slice(5, VF_DATE))));
}

function historyView(d) {
  const p = encodeURIComponent(d.project);
  const head = [back('#verify/' + p, '← Verification of ' + d.project)];
  if (!d.configured) return [...head, unconfigured(d)];
  if (!d.runs.length) return [...head, el('h2', { class: 'vf-title' }, 'History: ', el('b', {}, d.feature)),
    el('p', { class: 'muted' }, 'No run has driven ' + d.feature + ' yet.')];
  return [...head,
    el('div', { class: 'row' }, el('h2', { class: 'grow vf-title' }, 'History: ', el('b', {}, d.feature)),
      el('span', { class: 'muted meta' }, d.project + ' · last ' + d.runs.length + ' runs, oldest left')),
    el('p', { class: 'vf-legend' }, 'Each cell: result, head SHA, date. ', vfPill(VF_PASS), ' ', vfPill(VF_FAIL), ' ', vfPill(VF_BROKEN),
      ' · red outline marks the first fail after a pass (regression).'),
    strip(d), regressionCard(d), brokenCard(d),
    el('h3', {}, 'Run list'),
    el('table', { class: 'vf-table' }, el('thead', {}, el('tr', {}, ['Date', 'Head', 'Result', 'Task', 'Reason'].map((h) => el('th', {}, h)))),
      el('tbody', {}, d.runs.map((x) => el('tr', {}, el('td', {}, vfDate(x.at)), el('td', { class: 'vf-sha' }, vfSha(x.head)), el('td', {}, vfPill(x.verdict)),
        el('td', {}, el('a', { href: '#task/' + encodeURIComponent(x.task) }, x.task)), el('td', { class: 'muted' }, (x.reasons || []).join('; '))))))];
}
