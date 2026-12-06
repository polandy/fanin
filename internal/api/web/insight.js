import { MERGED_TODAY, nowGroups } from './now.js';
import { pipeGoTo, prsFull } from './pipeline-view.js';
import { reviewOpen } from './pipeline-review.js';
import { el, snap } from './app.js';
// The insight strip above the desktop pipeline (docs/dev/spec/ui.md "Insight strip", SCENARIOS UI-R19): the numbers of
// the Now tiles from the one nowGroups, plus one item per project at its PR limit.

const INSIGHT_PRS_MAX = 3;
const INSIGHT_MERGED_TITLES = 5;
const plural = (n, one, many) => n + ' ' + (n === 1 ? one : many);

// insItem names the button by its visible text plus the action, so the accessible name contains what is seen.
function insItem(key, tone, n, label, action, onclick, title) {
  const shown = (n === null ? '' : n + ' ') + label;
  return el('button', { type: 'button', class: 'ins t-' + tone + (n === 0 ? ' zero' : ''), 'data-key': key, 'aria-label': shown + '. ' + action, title, onclick },
    n === null ? null : el('b', {}, String(n)), n === null ? null : ' ', el('span', { class: 'lbl' }, label));
}

// insightFull lists the projects whose open PRs reached max_active_prs.
const insightFull = () => (snap.project_info || []).filter(prsFull);

// insightPrs is one item per full project, at most three by name and then "+N more"; collapsed it is one item.
function insightPrs(full, collapsed) {
  const lane = (p) => () => pipeGoTo({ project: p.name });
  if (collapsed) {
    return [insItem('prs-all', 'warn', null, 'PR limit: ' + plural(full.length, 'project', 'projects'),
      'Show the first lane', lane(full[0]))];
  }
  const items = full.slice(0, INSIGHT_PRS_MAX).map((p) => insItem('prs:' + p.name, 'warn', null, 'PR limit: ' + p.name + ' ' + p.active_prs + '/' + p.max_active_prs,
    p.active_prs + ' of ' + p.max_active_prs + ' open PRs. Show the lane', lane(p)));
  const more = full.slice(INSIGHT_PRS_MAX);
  if (more.length) {
    items.push(insItem('prs-more', 'warn', null, '+' + more.length + ' more', 'PR limit also in ' +
      more.map((p) => p.name).join(', ') + '. Show the first lane', lane(more[0])));
  }
  return items;
}

// renderInsight draws the strip; collapsed folds the PR limit items into one.
export function renderInsight(collapsed = false) {
  const g = nowGroups(snap);
  const show = (t) => () => { if (t) pipeGoTo({ task: t }); };
  const last = [...g.merged].sort((a, b) => (a.merged_at < b.merged_at ? 1 : -1)).slice(0, INSIGHT_MERGED_TITLES);
  const full = insightFull();
  return el('section', { class: 'insight', 'aria-label': 'Summary' },
    insItem('needs', 'owner', g.needs.length, 'need you', 'Open the review', () => reviewOpen()),
    insItem('watch', 'warn', g.watch.length, 'being fixed', 'Show the first', show(g.watch[0])),
    insItem('running', 'running', g.running.length, 'running', 'Show the first',
      show(g.running.find((t) => t.stage === 'running') || g.running[0])),
    insItem('merged', 'done', g.merged.length, MERGED_TODAY, 'The last titles are in the tooltip', null,
      last.map((m) => m.title || m.id).join('\n') || null),
    full.length ? insightPrs(full, collapsed) : null);
}

const overflows = (strip) => strip.scrollWidth > strip.clientWidth;

// insightFit keeps the strip on one row: first the labels of zero items go, then the PR limit items collapse.
export function insightFit(strip) {
  if (!strip || !overflows(strip)) return;
  strip.classList.add('tight');
  if (!overflows(strip) || !strip.querySelector('[data-key^="prs"]')) return;
  const fresh = renderInsight(true);
  fresh.classList.add('tight');
  const focused = insightFocus();
  strip.replaceWith(fresh);
  insightRefocus(focused);
}

// insightFocus is the data-key of the focused strip button, so a re-render can focus it again.
export function insightFocus() {
  const f = document.activeElement;
  return f && f.closest && f.closest('.insight') ? f.dataset.key : null;
}

export function insightRefocus(key) {
  const b = key && document.querySelector('.insight .ins[data-key="' + CSS.escape(key) + '"]');
  if (b) b.focus({ preventScroll: true });
}
