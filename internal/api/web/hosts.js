import { absTime } from './times.js';
import { el, snap, snapIndex, taskLink } from './app.js';
import { idleParts, loadView } from './hostload.js';
// The hosts view (docs/dev/spec/ui.md "Hosts"): one card per host with its load and its workers per project.

export const NO_HOSTS = 'No hosts reported. The daemon has no fleet view: add a host to the fleet config and reload it.';
const NO_PROJECT = 'No project';
const NO_WORKERS = 'No workers running on this host.';
const hhmm = (iso) => new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });

// hostLoad shows used of capacity slots; a host without slots never divides by zero, an overfull one is marked.
function hostLoad(h) {
  const cap = h.capacity || 0;
  const used = h.used || 0;
  const pct = cap > 0 ? Math.min(100, Math.round(used / cap * 100)) : 0;
  const bar = el('div', { class: 'meter' + (cap > 0 && used >= cap ? ' full' : ''), role: 'meter', 'aria-valuemin': '0',
    'aria-valuemax': String(cap), 'aria-valuenow': String(used), 'aria-label': 'slots in use' });
  bar.append(el('span', { style: 'width:' + pct + '%' }));
  return [el('div', { class: 'cap' }, el('strong', {}, String(used)),
    el('span', { class: 'muted' }, cap > 0 ? ' of ' + cap + ' slots' : ' no slots: no project runs here'),
    used > cap ? el('span', { class: 'warn-text' }, ' over capacity') : null), bar];
}

// loadBlock prints the keeper's words for the host: the sentence, each number next to its limit, the tasks it holds and
// the age of the reading. It judges nothing (SCENARIOS UI-38).
function loadBlock(v) {
  const held = v.held ? el('p', { class: 'host-held' }, v.held.text + ': ', v.held.tasks.flatMap((id, i) => [i ? ', ' : '', taskLink(id)])) : null;
  return el('div', { class: 'host-load' },
    el('p', { class: 'host-sentence' }, v.sentence),
    el('dl', { class: 'host-nums' }, v.numbers.flatMap((n) => [el('dt', {}, n.name),
      el('dd', {}, n.value, ' ', el('span', { class: 'muted' }, '(' + n.limit + ')'))])),
    held, el('p', { class: 'muted host-age' }, v.age));
}

// idleLine prints the daemon's sentence on an idle host (SCENARIOS UI-42).
function idleLine(parts) {
  const [before, id, after] = parts;
  return el('p', { class: 'host-idle warn-text' }, before, id ? taskLink(id) : null, after);
}

function workerRow(w) {
  const t = w.task_id ? snapIndex().taskById.get(w.task_id) : null;
  return el('li', { class: 'host-worker' },
    el('span', { class: 'host-worker-main' }, el('strong', {}, w.agent), el('span', { class: 'muted' }, [w.kind, t && t.model].filter(Boolean).join(' · '))),
    w.waiting_owner ? el('span', { class: 'warn-text' }, 'waiting on you') : el('span', { class: 'muted' }, w.status),
    w.task_id ? taskLink(w.task_id) : null);
}

// projectGroups lists the workers per project, projects in first-seen order.
function projectGroups(workers) {
  const by = new Map();
  for (const w of workers) by.set(w.project, [...(by.get(w.project) || []), w]);
  return [...by].map(([project, ws]) => el('div', { class: 'host-proj' },
    el('h4', { class: 'host-proj-name' }, project || NO_PROJECT), el('ul', { class: 'plain' }, ws.map(workerRow))));
}

function hostCard(h) {
  const ws = h.workers || [];
  const managed = ws.filter((w) => w.kind === 'managed');
  const owners = ws.filter((w) => w.kind !== 'managed');
  const view = loadView(h, hhmm);
  const idle = idleParts(h.idle);
  const head = el('div', { class: 'row' }, el('h2', {}, h.name),
    h.label && h.label !== h.name ? el('span', { class: 'muted host-label' }, h.label) : null,
    h['local'] ? el('span', { class: 'chip host-local' }, 'this host') : null,
    h.observe ? el('span', { class: 'chip host-observe' }, 'observe only') : null,
    view ? el('span', { class: 'chip host-chip ' + view.chip.key }, view.chip.text) : null,
    h.reachable ? null : el('span', { class: 'warn-text' }, 'stale'));
  const projects = h.projects || [];
  const body = [...hostLoad(h), idle ? idleLine(idle) : null, view ? loadBlock(view) : null, el('p', { class: 'muted' }, projects.length ? 'Projects: ' + projects.join(', ') : h.observe ? 'Observed only: no worker is placed on this host.' : 'No project is placed on this host.')];
  if (!h.reachable) {
    body.push(el('p', { class: 'warn-text' }, 'Warning: ' + (h.warning || 'not reachable')),
      el('p', { class: 'muted' }, 'Last seen: ' + (h.last_seen ? absTime(h.last_seen) : 'never')));
  } else if (ws.length === 0) {
    body.push(el('p', { class: 'muted' }, NO_WORKERS));
  } else {
    if (managed.length) body.push(el('h3', {}, 'Managed workers'), ...projectGroups(managed));
    if (owners.length) body.push(el('h3', {}, 'Owner sessions'), ...projectGroups(owners));
  }
  return el('section', { class: 'card host-card' + (h.reachable ? '' : ' warn') }, head, body);
}

export function renderHosts() {
  if (snap.hosts.length === 0) return [el('p', { class: 'muted' }, NO_HOSTS)];
  return snap.hosts.map(hostCard);
}
