import { el } from './app.js';
import { fileLink, terminal } from './evidence.js';
import { VF_BROKEN, VF_PASS, vfPill, vfProblem, vfRead, vfSha, vfTime } from './verify.js';
// The verify block of the task page (docs/dev/mockups/verify-ui.html, "Task verify"): verdict, touched and driven
// features, reasons and the run's evidence. Read-only.

const KIND = { screenshot: 'screenshot', terminal: 'terminal', sideEffect: 'side-effect' };
const MODE_BOOTSTRAP = 'bootstrap';
const MODE_DOCS_ONLY = 'docs_only';
const STATE_NEVER = 'never_verified';
const EXEMPT = 'exempt';
const SWEPT = 'swept';
const KB = 1024;

// verifyRead reads a task's verify view: {data}, {missing} or {error}.
export const verifyRead = (id) => vfRead('/tasks/' + encodeURIComponent(id) + '/verify');

const size = (n) => (n < KB ? n + ' B' : (n / KB).toFixed(1) + ' KB');
const list = (items, empty) => el('ul', { class: 'plain' }, items.length ? items.map((x) => el('li', {}, x)) : el('li', { class: 'muted' }, empty));
const banner = (cls, ...kids) => el('div', { class: 'vf-banner ' + cls, role: 'status' }, ...kids);

function headline(d) {
  if (d.mode === MODE_BOOTSTRAP) return vfPill(EXEMPT, 'bootstrap-exempt');
  if (d.mode === MODE_DOCS_ONLY) return vfPill(EXEMPT, 'docs only');
  if (d.evidence.swept && d.verdict === VF_PASS) return vfPill(SWEPT, 'pass · evidence swept');
  return vfPill(d.verdict);
}

function banners(d) {
  return [
    d.mode === MODE_BOOTSTRAP ? banner(EXEMPT, el('b', {}, 'Bootstrap-exempt. '), 'This PR creates the feature map for ', d.project,
      '. There is no map to verify against yet, so no feature is driven. The exemption is recorded once per project; the next PR is verified normally.') : null,
    d.mode === MODE_DOCS_ONLY ? banner(EXEMPT, el('b', {}, 'Docs only. '), 'The diff touches no code, so no feature was driven.') : null,
    d.verdict === VF_BROKEN ? banner('skill', el('b', {}, 'skill_broken. '),
      'The verifier could not drive the touched features. The PR is neither passed nor failed on product grounds; the owner sees it as ', el('i', {}, 'needs a look'), '.') : null,
    d.evidence.swept ? banner('', el('b', {}, 'Evidence swept. '),
      'Screenshots and captures were removed by the retention sweep. Verdict and reasons are kept.') : null,
  ];
}

function reasons(d) {
  const cls = (v) => (v === VF_PASS ? 'ok' : v === VF_BROKEN ? VF_BROKEN : 'bad');
  const rows = [...d.reasons.map((r) => el('li', {}, r)),
    ...d.driven.flatMap((f) => f.reasons.map((r) => el('li', {}, el('span', { class: cls(f.verdict) }, f.name + ': '), r)))];
  const none = d.mode === MODE_BOOTSTRAP ? 'No verification run; exempt as the bootstrap PR of the project map. The gate falls back to CI and review.' : 'No reasons were recorded.';
  return el('div', { class: 'card' }, el('ul', { class: 'plain vf-reasons' }, rows.length ? rows : el('li', { class: 'muted' }, none)));
}

function screenshot(f) {
  return el('figure', { class: 'vf-shot' }, el('a', { href: f.url, target: '_blank', rel: 'noopener' },
    el('img', { src: f.url, loading: 'lazy', alt: f.feature + ': ' + f.name })), el('figcaption', {}, f.name));
}

function evidence(d) {
  const files = d.evidence.files;
  const kind = (k) => files.filter((f) => f.kind === k);
  const shots = kind(KIND.screenshot);
  const terms = kind(KIND.terminal);
  const effects = kind(KIND.sideEffect);
  const err = d.evidence.error ? el('p', { class: 'qerr', role: 'alert' }, 'The evidence manifest could not be read: ' + d.evidence.error) : null;
  if (d.evidence.swept) return [el('h3', {}, 'Evidence'), el('div', { class: 'vf-swept' }, el('b', {}, 'Swept. '), 'The files are gone from the store; only the verdict and reasons are left.')];
  return [el('h3', {}, 'Evidence'), err,
    !files.length && !err ? el('p', { class: 'muted' }, 'This run stored no evidence files.') : null,
    shots.length ? [el('h4', {}, 'Screenshots'), el('div', { class: 'vf-gallery' }, shots.map(screenshot))] : null,
    terms.length ? [el('h4', {}, 'Terminal captures'), terms.map(terminal)] : null,
    effects.length ? [el('h4', {}, 'Side-effect checks'), el('table', { class: 'vf-table' },
      el('thead', {}, el('tr', {}, ['Feature', 'File', 'Type', 'Size'].map((h) => el('th', {}, h)))),
      el('tbody', {}, effects.map((f) => el('tr', {}, el('td', {}, f.feature), el('td', {}, fileLink(f)), el('td', { class: 'muted' }, f.content_type), el('td', {}, size(f.bytes))))))] : null];
}

// verifyBlock is the Verification section of the task page for one read.
export function verifyBlock(r) {
  if (r && r.missing) return null;
  const body = vfProblem(r, 'verification');
  if (body) return el('section', { class: 'card tp-verify', 'aria-label': 'Verification' }, el('h3', {}, 'Verification'), body);
  const d = r.data;
  if (!d.configured) return null;
  if (d.state === STATE_NEVER) return el('section', { class: 'card tp-verify', 'aria-label': 'Verification' }, el('h3', {}, 'Verification'), el('p', { class: 'muted' }, 'No verify run is recorded for this task yet.'));
  const none = d.mode === MODE_BOOTSTRAP || d.mode === MODE_DOCS_ONLY;
  return el('section', { class: 'card tp-verify', 'aria-label': 'Verification' },
    el('div', { class: 'row' }, el('h3', { class: 'grow vf-title' }, 'Verification', d.pr ? ' · PR #' + d.pr : ''), headline(d)),
    el('p', { class: 'muted meta' }, d.project + ' · head ', el('span', { class: 'vf-sha' }, vfSha(d.head)), ' · verified ' + vfTime(d.at) + ' · run ',
      el('span', { class: 'vf-sha' }, d.run)),
    ...banners(d),
    el('div', { class: 'vf-cols' },
      el('div', { class: 'card' }, el('h4', {}, 'Touched features ', el('span', { class: 'muted meta' }, '(from the diff)')), list(d.touched, 'none')),
      el('div', { class: 'card' }, el('h4', {}, 'Driven features ', el('span', { class: 'muted meta' }, '(what the verifier ran)')),
        list(d.driven.map((f) => [f.name + ' ', vfPill(f.verdict)]), 'none'))),
    el('h4', {}, 'Verdict and reasons'), reasons(d),
    ...(none ? [] : evidence(d).flat().filter((n) => n != null)));
}
