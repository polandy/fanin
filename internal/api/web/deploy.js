import { API, el, needSignIn, readError, render, snap, taskLink } from './app.js';
import { absTime, timeEl } from './times.js';
// The deploy status view (docs/dev/spec/ui.md "Deploy status", SCENARIOS UI-R59): the deployed commit against the main head,
// the CI state of that head, the last deploy, the drain state of the self-deploy and the merges no deploy has built. Read only.

// MAIN_TTL_MS is how long a read of the main head is shown before the next render reads it again.
const MAIN_TTL_MS = 30 * 1000;
const SHORT = 12;
const NOT_FOUND = 404;
const UNAUTHORIZED = 401;
export const SELF_DEPLOY_OFF = 'Self-deploy is off: set self_deploy in fanin.yaml and restart fanind. This view shows nothing until then.';
const CI_WORDS = { green: 'green', red: 'red', pending: 'running', unknown: 'unknown' };

let main = { data: null, error: '', off: false, at: 0, busy: false };

// deployLeave forgets the read, so the next visit reads the main head again.
export function deployLeave() { main = { data: null, error: '', off: false, at: 0, busy: false }; }

async function mainLoad() {
  main.busy = true;
  let next = { data: null, error: '', off: false };
  try {
    const resp = await fetch(API + '/deploy/main');
    if (resp.status === UNAUTHORIZED) { main.busy = false; await needSignIn(); return; }
    if (resp.ok) next.data = await resp.json();
    else if (resp.status === NOT_FOUND) next.off = true;
    else next.error = (await readError(resp)).msg;
  } catch (e) { next.error = e.message; }
  main = { ...next, at: Date.now(), busy: false };
  render();
}

const short = (c) => (c || '').slice(0, SHORT);
const row = (name, label, ...value) => el('div', { class: 'deploy-row', 'data-row': name }, el('dt', {}, label), el('dd', {}, ...value));
const mark = (state, text) => el('span', { class: 'chip deploy-chip ' + state, 'data-state': state }, text);
const plural = (n, one, many) => n + ' ' + (n === 1 ? one : many);

function mainRow(d, pending) {
  if (!d) return row('main', 'Main head', el('span', { class: 'muted' }, main.error ? 'not read' : 'reading…'));
  const state = d.behind ? 'behind' : 'current';
  return row('main', 'Main head', el('code', {}, short(d.head)), d.title ? el('span', { class: 'muted' }, ' ' + d.title) : null, ' ',
    mark(state, d.behind ? (pending.length ? plural(pending.length, 'merge', 'merges') + ' behind' : 'behind') : 'up to date'));
}

function ciRow(d) {
  if (!d) return row('ci', 'CI of main', mark('unknown', 'unknown'), main.error ? el('span', { class: 'warn-text' }, ' ' + main.error) : null);
  const names = d.failing || [];
  return row('ci', 'CI of main', mark(d.ci, CI_WORDS[d.ci] || d.ci), names.length ? el('span', { class: 'deploy-failing' }, ' ' + names.join(', ')) : null);
}

// drainRow says whether fanind drains for a deploy and whether nothing is left in flight, so the restart may go.
function drainRow(s) {
  const drain = s.drain || {};
  const inflight = (drain.verifying || []).length + (s.leases || []).length;
  if (!drain.draining && !drain.deploy) return row('drain', 'Self-deploy', mark('idle', 'Not draining'), el('span', { class: 'muted' }, ' new runs start as usual'));
  const until = drain.deploy ? el('span', { class: 'muted' }, ' until ', el('time', { datetime: drain.deploy.until }, absTime(drain.deploy.until))) : null;
  if (inflight === 0) return row('drain', 'Self-deploy', mark('ready', 'Ready'), ' nothing in flight; the restart may go', until);
  return row('drain', 'Self-deploy', mark('draining', 'Draining'), ' waiting on ' + inflight + ' in flight', until);
}

function pendingItem(p) {
  return el('li', {}, taskLink(p.task), p.title ? el('span', { class: 'deploy-title' }, p.title) : null, el('code', {}, short(p.commit)),
    p.live_runs && p.live_runs.length ? el('span', { class: 'muted' }, plural(p.live_runs.length, 'live run', 'live runs')) : null);
}

export function renderDeploy() {
  if (!main.busy && (!main.at || Date.now() - main.at > MAIN_TTL_MS)) mainLoad();
  const d = snap.deploy;
  if (main.off || !d) return [el('section', { class: 'card deploy-view' }, el('h2', {}, 'Deploy status'), el('p', { class: 'muted' }, SELF_DEPLOY_OFF))];
  const pending = d.pending || [];
  const head = el('dl', { class: 'deploy-facts' },
    row('running', 'Running fanind', el('code', {}, short(d.running))),
    row('deployed', 'Deployed', d.deployed ? el('code', {}, short(d.deployed)) : el('span', { class: 'muted' }, 'no deploy recorded')),
    mainRow(main.data, pending), ciRow(main.data),
    row('deployed-at', 'Last deploy', d.deployed_at ? [absTime(d.deployed_at) + ' ', el('span', { class: 'muted' }, '(', timeEl(d.deployed_at), ')')] : el('span', { class: 'muted' }, 'not recorded')),
    drainRow(snap));
  return [el('section', { class: 'card deploy-view' }, el('h2', {}, 'Deploy status'),
    el('p', { class: 'muted deploy-note' }, 'Read only. A deploy is the owner’s or the self-deploy command’s.'),
    main.error ? el('p', { class: 'qerr', role: 'alert' }, 'The main head could not be read: ' + main.error) : null, head),
  el('section', { class: 'card deploy-pending' }, el('h3', {}, 'Merged, not deployed' + (pending.length ? ' (' + pending.length + ')' : '')),
    pending.length ? el('ul', { class: 'plain' }, pending.map(pendingItem)) : el('p', { class: 'muted' }, 'Nothing waits for a deploy.'))];
}
