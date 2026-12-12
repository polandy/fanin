import { el, snapIndex } from './app.js';
// The PR of a task wherever its id shows (SCENARIOS UI-30): "#<n>" linked to the forge page in a new tab, nothing
// without a PR. The link comes from the API's pr_url; the browser derives no URL itself.

const MERGED_STATES = ['post_merge', 'done'];
const CLOSED_STATES = ['canceled'];

// prChip is the "#<n>" of task t's PR as a link, a plain label when the forge gives no URL, or null without a PR.
// Inside a row link it keeps the row's click and tab order to itself.
export function prChip(t, cls) {
  if (!t || !t.pr) return null;
  const klass = 'tid prchip' + (cls ? ' ' + cls : '');
  if (!t.pr_url) return el('span', { class: klass }, '#' + t.pr);
  return el('a', { class: klass, href: t.pr_url, target: '_blank', rel: 'noopener', tabindex: '-1', title: 'PR #' + t.pr,
    onclick: (ev) => ev.stopPropagation() }, '#' + t.pr);
}

// taskPRChip is the chip of the open task id, looked up in the snapshot; null when the task is gone or has no PR.
export const taskPRChip = (id) => prChip(snapIndex().taskById.get(id));

// prState is open, merged or closed, read from the task's state.
export function prState(t) {
  if (MERGED_STATES.includes(t.state)) return 'merged';
  return CLOSED_STATES.includes(t.state) ? 'closed' : 'open';
}

// fixOrigin is the "fixes red main after #<n>" line of a fix task, the PR linked; null on any other task.
export function fixOrigin(t) {
  const o = t && t.fix_origin;
  if (!o) return null;
  const ref = o.pr ? '#' + o.pr : '';
  const at = ref ? o.detail.indexOf(ref) : -1;
  if (at < 0 || !o.pr_url) return el('p', { class: 'muted fix-origin' }, o.detail);
  return el('p', { class: 'muted fix-origin' }, o.detail.slice(0, at),
    el('a', { href: o.pr_url, target: '_blank', rel: 'noopener' }, ref), o.detail.slice(at + ref.length));
}
