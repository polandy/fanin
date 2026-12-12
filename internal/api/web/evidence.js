import { API, el } from './app.js';
// The Evidence panel of the task page: what the verify runs drove, newest head first (SCENARIOS VF-40).

// EV_TEXT_MAX is how much of a terminal capture the panel shows; the rest is one click away on the file link.
const EV_TEXT_MAX = 64 * 1024;
const EV_SHORT_HEAD = 7;
const EV_PASS = 'pass';
const EV_KINDS = { screenshot: 'screenshot', terminal: 'terminal', sideEffect: 'side-effect' };
const EV_BADGES = { pass: ['done', 'verify passed'], fail: ['failed', 'verify failed'], skill_broken: ['owner', 'verify skill broken'] };

const texts = new Map();

// evidenceRead reads a task's evidence list; a failure is an error text, never a throw.
export async function evidenceRead(id) {
  try {
    const resp = await fetch(API + '/tasks/' + encodeURIComponent(id) + '/evidence');
    if (!resp.ok) return { error: resp.status + ' ' + resp.statusText };
    return { list: await resp.json() };
  } catch (e) {
    return { error: e.message };
  }
}

// verifyStageState is the verdict the stage bar shows for the verify stage: the newest run's, '' without evidence.
export function verifyStageState(ev) {
  const runs = ev && ev.list ? ev.list.runs : [];
  return runs.length ? runs[0].verdict : '';
}

const shortHead = (h) => (h || 'unknown').slice(0, EV_SHORT_HEAD);

function fillText(url, text) {
  for (const pre of document.querySelectorAll('pre.ev-term')) if (pre.dataset.src === url) pre.textContent = text;
}

async function loadText(url) {
  let text;
  try {
    const resp = await fetch(url);
    if (!resp.ok) throw new Error(resp.status + ' ' + resp.statusText);
    text = await resp.text();
    if (text.length > EV_TEXT_MAX) text = text.slice(0, EV_TEXT_MAX) + '\n… cut here; open the file for the rest';
  } catch (e) {
    text = 'The capture could not be read: ' + e.message;
  }
  texts.set(url, text);
  fillText(url, text);
}

export function terminal(f) {
  if (!f.url || !f.content_type.startsWith('text/')) return fileLink(f);
  if (!texts.has(f.url)) { texts.set(f.url, null); loadText(f.url); }
  const cached = texts.get(f.url);
  return el('figure', { class: 'ev-fig' }, el('figcaption', {}, fileLink(f)),
    el('pre', { class: 'ev-term', 'data-src': f.url, tabindex: '0' }, cached == null ? 'Loading…' : cached));
}

export function fileLink(f) {
  return f.url ? el('a', { href: f.url, target: '_blank', rel: 'noopener' }, f.name) : el('span', {}, f.name + ' (not served)');
}

function screenshot(f, feature) {
  if (!f.url || !f.content_type.startsWith('image/')) return fileLink(f);
  return el('figure', { class: 'ev-fig' },
    el('a', { href: f.url, target: '_blank', rel: 'noopener' }, el('img', { class: 'ev-shot', src: f.url, loading: 'lazy', alt: feature + ': ' + f.name })),
    el('figcaption', {}, f.name));
}

function feature(name, files) {
  const shots = files.filter((f) => f.kind === EV_KINDS.screenshot);
  const terms = files.filter((f) => f.kind === EV_KINDS.terminal);
  const effects = files.filter((f) => f.kind === EV_KINDS.sideEffect);
  return el('div', { class: 'ev-feature' }, el('h4', {}, name),
    shots.length ? el('div', { class: 'ev-shots' }, shots.map((f) => screenshot(f, name))) : null,
    terms.map(terminal),
    effects.length ? el('ul', { class: 'plain ev-effects', 'aria-label': 'Side effects of ' + name }, effects.map((f) => el('li', {}, 'side effect: ', fileLink(f)))) : null);
}

function run(r) {
  const [color, label] = EV_BADGES[r.verdict] || ['queued', 'verdict unknown'];
  const byFeature = new Map();
  for (const f of r.files) byFeature.set(f.feature, [...(byFeature.get(f.feature) || []), f]);
  return el('div', { class: 'ev-run', 'data-run': r.run, 'data-attempt': String(r.attempt || 0) },
    el('div', { class: 'row' },
      el('span', { class: 'pill ev-badge', 'data-verdict': r.verdict, style: '--sc:var(--s-' + color + ');--sb:var(--s-' + color + '-bg)' }, label),
      el('strong', {}, 'run ' + r.number + (r.attempt ? ', attempt ' + r.attempt : '')), el('span', { class: 'tid', title: r.head }, 'head ' + shortHead(r.head))),
    r.stale ? el('p', { class: 'muted ev-stale' }, 'This verify is older than the head: it ran on ' + shortHead(r.head) + ', the PR is now at a newer head.') : null,
    r.error ? el('p', { class: 'qerr', role: 'alert' }, r.error) : null,
    r.reasons.length ? el('ul', { class: 'plain ev-reasons' }, r.reasons.map((x) => el('li', {}, x))) : null,
    byFeature.size ? el('p', { class: 'muted' }, 'Features driven: ' + [...byFeature.keys()].join(', ')) : null,
    [...byFeature].map(([name, files]) => feature(name, files)));
}

// evidencePanel is the Evidence section for one read of the list: newest run first, a note when nothing was read.
export function evidencePanel(ev) {
  const body = !ev ? el('p', { class: 'muted' }, 'Loading the evidence…')
    : ev.error ? el('p', { class: 'qerr', role: 'alert' }, 'The evidence could not be read: ' + ev.error)
      : !ev.list.runs.length ? el('p', { class: 'muted' }, 'No verify evidence yet.')
        : ev.list.runs.map(run);
  return el('section', { class: 'card tp-evidence', 'aria-label': 'Evidence' }, el('h3', {}, 'Evidence'), body);
}
