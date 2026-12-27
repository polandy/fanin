import { Pipeline, stateColor } from './pipeline.js';
import { eventPhase, gateSplit } from './gatephase.js';
import { pipeNow, pipeStages, pipeTasks, setPipeTasks } from './pipeline-drawer.js';
import { renderNeeds } from './pipeline-review.js';
import { evidencePanel, evidenceRead, verifyStageState } from './evidence.js';
import { verifyBlock, verifyRead } from './verifytask.js';
import { API, RETRY_MS, defaultView, el, needSignIn, newestQuestion, route, snap, snapIndex, streamStatus, taskLink } from './app.js';
import { captureState, restoreState } from './shell.js';
import { editHistory, editPanel } from './taskedit.js';
import { fixOrigin, prChip, prState } from './prchip.js';
import { linkButtons } from './links.js';
import { linkSegments, refHref, shortSha } from './forgelinks.js';
import { closeLive, liveButton, liveRefresh, liveTaskId } from './live.js';
import { queueHref, queuePick } from './queueview.js';
import { confirmCard, confirmationOf } from './confirmcard.js';
import { deepOf, discBar, discBody, discHead, discOpen, discSync } from './disclosure.js';
import { decisionsBody, decisionsPrune } from './decisions.js';
// The task page (docs/dev/spec/ui.md "Task page"): one task from GET /api/v1/tasks/{id}, open or done. On a phone a row
// opens it as the route #task/<id>; the desktop keeps the side panel.

const TP_TIMELINE = 5;
const TP_REPORT_TYPES = ['progress', 'token_usage'];
const TP_MINUTE_MS = 60000;
// A run's notes are quiet writes (OB-15): the page re-reads a live run's task this often to show them.
const TP_NOTE_POLL_MS = 20000;
const TP_MINUTES_PER_HOUR = 60;
const TP_HOURS_PER_DAY = 24;
const TP_SEP = ' · ';
// TP_HINT_MAX is the length of the task text a closed Task text section shows.
const TP_HINT_MAX = 80;

// tpEntry is the last read of the page's task: {id, detail}, {id, missing}, or {id, error}.
export let tpEntry = null;
let tpReads = 0;
// tpList is the list a row was opened from, {hash, y}, so back restores its scroll.
let tpList = null;
let tpPrev = null;
// tpFocusId wants the heading of a task selected beside the list focused.
let tpFocusId = null;
// The page restores list scroll itself; the browser would put it back at the wrong height before the list is drawn.
try { history.scrollRestoration = 'manual'; } catch { /* a browser without it keeps its own */ }

const tpNumber = (n) => String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ' ');

// tpMinutes is a span as '38 min' or '2 h 5 min'.
function tpMinutes(ms) {
  const min = Math.max(0, Math.floor(ms / TP_MINUTE_MS));
  return min < 2 * TP_MINUTES_PER_HOUR ? min + ' min' : Math.floor(min / TP_MINUTES_PER_HOUR) + ' h ' + (min % TP_MINUTES_PER_HOUR) + ' min';
}

function tpAgo(iso) {
  const min = Math.floor((Date.now() - Date.parse(iso)) / TP_MINUTE_MS);
  if (min < 1) return 'just now';
  if (min < TP_MINUTES_PER_HOUR) return min + ' min ago';
  if (min < TP_MINUTES_PER_HOUR * TP_HOURS_PER_DAY) return Math.floor(min / TP_MINUTES_PER_HOUR) + ' h ago';
  return Math.floor(min / (TP_MINUTES_PER_HOUR * TP_HOURS_PER_DAY)) + ' d ago';
}

// tpClock is the 24 h clock time, with the date unless the day is today.
function tpClock(iso) {
  const d = new Date(iso);
  const time = d.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false });
  if (d.toDateString() === new Date().toDateString()) return time;
  return d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short' }) + ' ' + time;
}

// tpTime is the clock time and the relative one; the tooltip holds the absolute time.
function tpTime(iso) {
  return el('time', { datetime: iso, title: new Date(iso).toLocaleString('en-GB', { dateStyle: 'medium', timeStyle: 'medium' }) },
    tpClock(iso), el('span', { class: 'muted' }, ' ' + tpAgo(iso)));
}

// tpJoin puts a separator between the parts that exist.
function tpJoin(parts) {
  return parts.filter(Boolean).flatMap((p, i) => (i ? [TP_SEP, p] : [p]));
}

// tpLink is label as a link to url in a new tab, or the plain label when the forge gives no url.
function tpLink(url, label, cls) {
  return url ? el('a', { href: url, target: '_blank', rel: 'noopener', ...(cls ? { class: cls } : {}) }, label) : label;
}

function tpPRLink(t, pr) {
  const url = t.pr_url && pr === t.pr ? t.pr_url : refHref(t.forge_links, 'pr', pr);
  return tpLink(url, 'PR #' + pr);
}

// tpBranchLink is the branch name linked to its tree page when the task read has forge links.
const tpBranchLink = (t, branch) => (branch ? tpLink(refHref(t.forge_links, 'branch', branch), branch) : null);

// tpHeadLink is the short head SHA of the task's latest gate verdict, linked to its commit page.
function tpHeadLink(t) {
  const head = t.gate_verdict && t.gate_verdict.head;
  return head ? tpLink(refHref(t.forge_links, 'commit', head), 'head ' + shortSha(head)) : null;
}

// tpText is free text with the task's own SHAs and PR reference linked.
function tpText(t, text) {
  return linkSegments(text, { links: t.forge_links, shas: t.known_shas, pr: t.pr })
    .map((seg) => (seg.href ? tpLink(seg.href, seg.text) : seg.text));
}

function tpPill(t, open) {
  const ps = open ? Pipeline.pillState(t, pipeTasks) : t.state;
  const color = stateColor(ps);
  return el('span', { class: 'pill', style: '--sc:var(--s-' + color + ');--sb:var(--s-' + color + '-bg)' }, Pipeline.pillLabel(t, ps));
}

const tpLatestRun = (runs) => runs.reduce((a, b) => (!a || b.number > a.number ? b : a), null);

// tpEventPill is the type of an event; a gate_phase event shows its phase word in the phase's colour.
function tpEventPill(e) {
  const phase = eventPhase(e);
  if (!phase) return el('span', { class: 'pill tp-type' }, e.type.replace(/_/g, ' '));
  const c = phase.style.color;
  return el('span', { class: 'pill tp-type', 'data-phase-word': phase.word, style: '--sc:var(--s-' + c + ');--sb:var(--s-' + c + '-bg)' }, phase.word);
}

const tpEventRow = (task) => (e) => el('li', { class: 'tp-ev' }, tpTime(e.at), tpEventPill(e),
  el('span', { class: 'tp-detail' }, ...tpText(task, e.detail)));

// tpFacts is the line under the state: context, tokens and the last sign of life.
function tpFacts(d, run) {
  const last = [...d.events, ...tpNotes(d)].reduce((a, e) => (!a || Date.parse(e.at) > Date.parse(a) ? e.at : a), '');
  const facts = [run && run.context_pct ? 'context ' + run.context_pct + '%' : '',
    run && run.budget && run.budget.total_tokens ? tpNumber(run.budget.total_tokens) + ' tokens' : '',
    last ? 'last sign of life ' + tpAgo(last) : ''].filter(Boolean);
  return facts.length ? el('p', { class: 'tp-facts muted' }, facts.join(TP_SEP)) : null;
}

// tpNow is the Now box: the task's state, its numbers and what waits behind it. An open question is answered in it.
function tpNow(d, open) {
  const t = open || d.task;
  const run = tpLatestRun(d.runs);
  if (!open) {
    const merged = d.events.filter((e) => e.type === 'merged').pop();
    const pr = d.task.pr ? tpPRLink(d.task, d.task.pr) : null;
    const parts = tpJoin([merged ? 'merged ' + tpClock(merged.at) : '', pr]);
    return el('section', { class: 'now why' }, el('h3', {}, 'Now'),
      el('p', {}, el('b', {}, t.state === 'done' ? 'Done' : 'Canceled'), parts.length ? TP_SEP : '', ...parts));
  }
  const ps = Pipeline.pillState(t, pipeTasks);
  const box = pipeNow(t, ps);
  if (t.state === 'running' && ps !== 'undriven' && !newestQuestion(t.id)) {
    box.querySelector('p').replaceWith(el('p', {}, el('b', {}, run ? 'Running for ' + tpMinutes(Date.now() - Date.parse(run.started_at)) : 'Starting'), run ? TP_SEP + 'run ' + run.number : ''));
  }
  const before = box.querySelector('.acts');
  const extra = [tpFacts(d, run), t.state === 'gating' ? gateSplit(d.events) : null];
  const behind = Pipeline.openDownstream(t.id, pipeTasks);
  if (behind.length) {
    extra.push(el('div', { class: 'tp-behind' }, el('h4', {}, 'Waiting behind this'),
      el('ul', { class: 'plain' }, behind.map((id) => el('li', {}, taskLink(id, (pipeTasks.get(id) || {}).title))))));
  }
  for (const x of extra.filter(Boolean)) box.insertBefore(x, before);
  if (t.state === 'running' && run && !TP_RUN_ENDED.includes(run.state)) tpLiveAct(box, t);
  return box;
}

// Run states after which no worker is left to watch.
const TP_RUN_ENDED = ['succeeded', 'failed', 'timed_out', 'rolled_over', 'canceled'];

// tpLiveAct puts the Live button first in the Now box's action row (UI-R29).
function tpLiveAct(box, t) {
  let acts = box.querySelector('.acts');
  if (!acts) {
    acts = el('div', { class: 'acts' });
    box.insertBefore(acts, box.querySelector('.dz'));
  }
  acts.prepend(liveButton(t, () => tpLiveInfo(t.id)));
}

// tpLiveInfo is what the live view shows of the page's last read: the newest run and its note, from the run's
// progress record, else from the newest progress event of a run from before the record (OB-15).
function tpLiveInfo(id) {
  const d = tpEntry && tpEntry.id === id && tpEntry.detail;
  if (!d) return {};
  const run = tpLatestRun(d.runs);
  if (run && run.progress) return { run, note: run.progress.note };
  const note = d.events.filter((e) => e.type === 'progress').reduce((a, e) => (!a || e.seq > a.seq ? e : a), null);
  return { run, note: note ? note.detail : '' };
}

// tpNotes are the kept notes of each run's progress record as progress rows, for the reports list.
const tpNotes = (d) => d.runs.flatMap((r) => ((r.progress && r.progress.recent) || []).map((n) =>
  ({ type: 'progress', at: n.at, detail: n.note, run_id: r.id })));

function tpActivity(d) {
  const reports = [...d.events.filter((e) => TP_REPORT_TYPES.includes(e.type)), ...tpNotes(d)]
    .sort((a, b) => new Date(a.at) - new Date(b.at));
  const rest = d.events.filter((e) => !TP_REPORT_TYPES.includes(e.type)).reverse();
  const run = tpLatestRun(d.runs);
  const out = [rest.length ? el('ul', { class: 'plain tp-timeline tp-recent' }, rest.slice(0, TP_TIMELINE).map(tpEventRow(d.task))) : el('p', { class: 'muted' }, 'none')];
  if (rest.length > TP_TIMELINE) {
    out.push(el('details', { class: 'tp-older' }, el('summary', {}, 'Earlier activity (' + (rest.length - TP_TIMELINE) + ')'),
      el('ul', { class: 'plain tp-timeline' }, rest.slice(TP_TIMELINE).map(tpEventRow(d.task)))));
  }
  if (d.events_pruned) {
    out.push(el('p', { class: 'muted tp-pruned' }, 'Older events pruned (' + d.events_pruned + ')'));
  }
  if (reports.length) {
    const tokens = run && run.budget && run.budget.total_tokens ? ', last ' + tpNumber(run.budget.total_tokens) + ' tokens' : '';
    out.push(el('details', { class: 'tp-reports' }, el('summary', {}, reports.length + ' reports' + tokens),
      el('ul', { class: 'plain tp-timeline' }, [...reports].reverse().map(tpEventRow(d.task)))));
  }
  return out;
}

// tpDetails is what the owner rarely reads: the task's facts and its runs.
function tpDetails(d) {
  const t = d.task;
  return [el('p', { class: 'tp-facts muted' }, tpJoin([t.id, t.revision ? 'rev ' + t.revision : '', t.shape, t.model, tpBranchLink(t, t.branch)])),
    d.decisions && d.decisions.length ? null : el('p', { class: 'tp-facts muted' }, 'Decisions: none'),
    d.runs.length ? el('ul', { class: 'plain' }, d.runs.map((x) => el('li', { class: 'row' },
      ...tpJoin(['run ' + x.number, x.state, tpBranchLink(d.task, x.branch), x.result && x.result.pr ? tpPRLink(d.task, x.result.pr) : null]))))
      : el('p', { class: 'muted' }, 'No run yet.')];
}

// TP_SECTIONS are the folded sections of the task page in order (docs/dev/spec/ui.md "Task view"); the owner card or
// Now card above them is never folded.
const TP_SECTIONS = [{ key: 'activity', label: 'Activity' }, { key: 'checks', label: 'Checks and evidence' },
  { key: 'text', label: 'Task text' }, { key: 'details', label: 'Details' }];
// tpSecs adds Decisions (n) first when the task has decisions.
const tpSecs = (d) => (d.decisions && d.decisions.length ? [{ key: 'decisions', label: 'Decisions (' + d.decisions.length + ')', chip: 'Decisions' }, ...TP_SECTIONS] : TP_SECTIONS);
const tpScope = (id) => 'task/' + id;

// tpHints are the summary lines of the closed sections.
function tpHints(d, ev) {
  const reports = d.events.filter((e) => TP_REPORT_TYPES.includes(e.type)).length;
  return {
    decisions: d.decisions_summary || '',
    activity: plural(d.events.length - reports, 'event') + (reports ? TP_SEP + plural(reports, 'report') : ''),
    checks: ev && ev.list && ev.list.runs ? plural(ev.list.runs.length, 'verify run') : 'Verify and evidence',
    text: tpFirstLine(d.task.prompt),
    details: plural(d.runs.length, 'run'),
  };
}

// tpFirstLine is the start of a text for a one-line summary.
function tpFirstLine(text) {
  const line = (text || '').split('\n')[0];
  return line.length > TP_HINT_MAX ? line.slice(0, TP_HINT_MAX).replace(/\s+\S*$/, '') + '…' : line;
}
const plural = (n, one) => n + ' ' + one + (n === 1 ? '' : 's');

// tpSections are the four sections as one anchored accordion (disclosure.js): one open at a time, all closed at first.
function tpSections(d, ev, vf) {
  const name = tpScope(d.task.id);
  const secs = tpSecs(d);
  decisionsPrune(new Set((d.decisions || []).map((x) => x.id)));
  const kids = { decisions: () => decisionsBody(d, () => tpLoad(document.getElementById('taskpage'), d.task.id)), activity: () => tpActivity(d), checks: () => [verifyBlock(vf), evidencePanel(ev)].filter(Boolean),
    text: () => [el('div', { class: 'tp-text' }, d.task.prompt), editHistory(d)].filter(Boolean), details: () => tpDetails(d) };
  discSync(name, { keys: secs.map((x) => x.key), deep: deepOf('section') });
  const hints = tpHints(d, ev);
  return el('div', { class: 'tp-secs' }, secs.map((x) => {
    const open = discOpen(name) === x.key;
    return el('section', { class: 'tp-sec' + (open ? ' open' : ''), 'data-sec': x.key },
      el('h3', { class: 'tp-sec-t' }, discHead(name, x.key, null, 'tp-sec-h',
        el('span', { class: 'msec-l' }, x.label, open ? null : el('span', { class: 'msec-hint' }, hints[x.key])),
        el('span', { class: 'chev' + (open ? ' open' : ''), 'aria-hidden': 'true' }, '›'))),
      discBody(name, x.key, null, 'tp-sec-b', open, kids[x.key]));
  }));
}

// tpBar is the context bar of an open section on phone and tablet.
function tpBar(d) {
  const info = snap.project_info.find((p) => p.name === d.task.project) || {};
  return discBar(tpScope(d.task.id), { back: 'Sections', title: d.task.id, color: 'var(--pal-' + (info.color || 'blue') + ')', level: 1, sections: tpSecs(d) });
}

// tpBack goes back to the list the task was opened from, else to the start view.
function tpBack(ev) {
  if (!tpList) return;
  ev.preventDefault();
  history.back();
}

// tpBody is the page of task read d; ev is its evidence read, {list} or {error}.
// NOTICE_CODES are intake codes that inform and are no finding (intake.IsNotice).
const NOTICE_CODES = ['default_allowed_paths', 'paths_unchecked', 'weak_rerouted'];

// tpIntakeWarnings lists the thin-task findings intake recorded for the task (IN-18) and, apart, the notices (IN-22).
function tpIntakeWarnings(t) {
  const all = t.warnings || [];
  const ws = all.filter((w) => !NOTICE_CODES.includes(w.code));
  const notes = all.filter((w) => NOTICE_CODES.includes(w.code));
  if (!all.length) return null;
  const item = (w) => el('li', { 'data-code': w.code }, w.message);
  return el('div', { class: 'tp-intake-box' },
    ws.length ? el('section', { class: 'card tp-intake warn-text', role: 'status' }, el('strong', {}, 'Intake warnings'), el('ul', {}, ws.map(item))) : null,
    notes.length ? el('section', { class: 'card tp-note', role: 'status' }, el('strong', {}, 'Note'), el('ul', {}, notes.map(item))) : null);
}

// tpPick is a queued task's pick position as a link to its project's queue, or null.
function tpPick(open) {
  const p = open && open.state === 'queued' ? queuePick(open.id) : null;
  return p ? el('a', { class: 'tp-pick', href: queueHref(p.project), title: 'fanind tries it as number ' + p.position + ' of its project' }, 'pick #' + p.position) : null;
}

// tpPlainLinks is the result and attachment links that task.links does not already hold as buttons.
function tpPlainLinks(t) {
  const have = new Set((t.links || []).map((l) => l.url));
  const plain = (url, text) => (url && !have.has(url) ? el('a', { href: url, target: '_blank', rel: 'noopener' }, text) : null);
  return [plain(t.result_url, 'Result'), ...(t.attachments || []).map((a) => plain(a.url, a.name))];
}

// tpLinkRow is the row "Links" under the page header, or null without links.
function tpLinkRow(t) {
  const row = linkButtons(t.links);
  return row ? el('div', { class: 'tp-links' }, el('span', { class: 'muted' }, 'Links'), row) : null;
}

function tpBody(d, ev, vf) {
  const open = snapIndex().taskById.get(d.task.id);
  if (open) setPipeTasks(Pipeline.layout(snap).byId);
  const t = open || d.task;
  const sections = tpSections(d, ev, vf);
  return [tpBar(d), el('a', { class: 'tp-back', href: '#' + defaultView(), onclick: tpBack }, '← Back'),
    el('section', { class: 'card tp-head' },
      el('div', { class: 'row' }, tpPill(t, !!open), el('strong', {}, t.project), el('span', { class: 'tid' }, t.id + (t.revision ? TP_SEP + 'rev ' + t.revision : '')),
        prChip(t.pr_url || !d.task.pr_url ? t : { ...t, pr_url: d.task.pr_url }), t.pr ? el('span', { class: 'pr-state muted' }, prState(t)) : null),
      el('h2', { class: 'tp-title', tabindex: '-1' }, d.task.title || t.id),
      el('p', { class: 'tp-meta muted' }, ...tpJoin([tpPick(open), t.shape, t.model, tpBranchLink(d.task, t.branch), t.pr ? tpPRLink(d.task, t.pr) : null, tpHeadLink(d.task),
      ...tpPlainLinks(d.task)])),
      tpLinkRow(d.task),
      fixOrigin(d.task)),
    open && confirmationOf(t.id) ? confirmCard(confirmationOf(t.id)) : null,
    open ? pipeStages(t, verifyStageState(ev)) : null,
    tpNow(d, open),
    tpIntakeWarnings(d.task),
    editPanel(d, () => tpLoad(document.getElementById('taskpage'), d.task.id)),
    sections].filter((n) => n != null);
}

// tpPaint fills the page from the last read; a half-typed answer lives in the draft store.
function tpPaint(root, id) {
  const e = tpEntry && tpEntry.id === id ? tpEntry : null;
  if (!e) root.replaceChildren(el('p', { class: 'muted' }, 'Loading the task…'));
  else if (e.missing) root.replaceChildren(el('p', { class: 'tp-missing' }, 'unknown task id: ' + id + '. The id is wrong, or the task never existed.'));
  else if (e.error) root.replaceChildren(el('p', { class: 'tp-missing qerr', role: 'alert' }, 'The task could not be read: ' + e.error));
  else root.replaceChildren(...tpBody(e.detail, e.evidence, e.verify));
  if (e) root.setAttribute('data-ready', '');
  renderNeeds();
  tpFocusHead();
}

// tpFocusHead moves focus to the heading of a task selected beside the list once its page is drawn.
function tpFocusHead() {
  const h = tpFocusId && tpEntry && tpEntry.id === tpFocusId && document.querySelector('.split-detail .tp-title');
  if (!h) return;
  tpFocusId = null;
  h.focus({ preventScroll: true });
}

// tpRepaint paints in place and keeps focus and scroll.
function tpRepaint(root, id) {
  const saved = captureState();
  tpPaint(root, id);
  restoreState(saved);
}

// tpLoad reads the task and repaints root when the page still shows it; the newest read wins.
async function tpLoad(root, id) {
  const mine = ++tpReads;
  let entry;
  try {
    const resp = await fetch(API + '/tasks/' + encodeURIComponent(id));
    if (resp.status === 401) { await needSignIn(); return; }
    if (resp.status === 404) entry = { id, missing: true };
    else if (!resp.ok) entry = { id, error: resp.status + ' ' + resp.statusText };
    else entry = { id, detail: await resp.json() };
    if (entry.detail) [entry.evidence, entry.verify] = await Promise.all([evidenceRead(id), verifyRead(id)]);
  } catch (e) {
    entry = { id, error: e.message };
  }
  // A repaint while the read was out made a new page root; the read goes to the one on screen.
  const live = root.isConnected ? root : document.getElementById('taskpage');
  if (mine !== tpReads || !live || (!root.isConnected && route().id !== id)) return;
  tpEntry = entry;
  tpRepaint(live, id);
  liveRefresh(id, () => tpLiveInfo(id));
  if (entry.detail) tpOpenStream(id);
  tpPollNotes(live, id);
}

// tpPollNotes schedules the next read of a task whose newest run still lives; each read replaces the last schedule.
function tpPollNotes(root, id) {
  clearTimeout(tpPollTimer);
  const run = tpEntry.detail && tpLatestRun(tpEntry.detail.runs);
  if (!run || TP_RUN_ENDED.includes(run.state) || tpStreamId !== id) return;
  tpPollTimer = setTimeout(() => {
    if (tpStreamId !== id || !root.isConnected) return;
    if (document.visibilityState === 'hidden') { tpPollNotes(root, id); return; }
    tpLoad(root, id);
  }, TP_NOTE_POLL_MS);
}

export function renderTask(r) {
  const root = el('div', { id: 'taskpage' });
  tpPaint(root, r.id);
  // A task already read is not read again per render: its stream appends events and re-reads on a run change.
  if (!tpEntry || tpEntry.id !== r.id || tpEntry.error) tpLoad(root, r.id);
  tpWant = r.id;
  if (tpEntry && tpEntry.id === r.id && tpEntry.detail) tpOpenStream(r.id);
  return [root];
}

// tpOpen opens a task as a page from the list on screen, remembering where that list was scrolled.
export function tpOpen(id) {
  tpList = { hash: location.hash, y: window.scrollY };
  location.hash = '#task/' + encodeURIComponent(id);
}

// tpScroll starts a task page at the top and gives a list the scroll it had when a row left it; a refresh in place keeps
// it (the render shell restores that).
export function tpScroll(r) {
  const key = r.view === 'task' ? 'task/' + r.id : location.hash;
  if (key === tpPrev) return;
  tpPrev = key;
  if (r.view === 'task' && document.querySelector('.split-detail')) { tpFocusId = r.id; tpFocusHead(); return; }
  if (r.view === 'task') { window.scrollTo(0, 0); return; }
  if (tpList && tpList.hash === location.hash) window.scrollTo(0, tpList.y);
  tpList = null;
}

// Events that change a run or a question: the task is read again, others are appended.
const TP_RELOAD_TYPES = ['run_started', 'run_state', 'result_reported', 'question_asked', 'question_answered', 'task_state', 'task_edited', 'worker_decided', 'decision_reviewed'];
let tpStream = null;
let tpStreamId = '';
let tpStreamFailures = 0;
let tpStreamTimer = 0;
let tpPollTimer = 0;
let tpWant = '';

// tpCursor is the highest event sequence the page shows.
function tpCursor() {
  const ev = tpEntry && tpEntry.detail ? tpEntry.detail.events : [];
  return ev.reduce((m, e) => Math.max(m, e.seq || 0), 0);
}

// tpOpenStream opens the task's event stream once per task, after its read gives the cursor; a render of the same task keeps it.
function tpOpenStream(id) {
  if (tpStream && tpStreamId === id) return;
  tpCloseStream();
  tpStreamId = id;
  tpConnect();
}

// tpSettle ends the stream when the render just done shows no task page; renderShell's caller runs it after each paint.
export function tpSettle() {
  if (tpStream && tpWant !== tpStreamId) tpCloseStream();
  if (liveTaskId() && tpWant !== liveTaskId()) closeLive();
  tpWant = '';
}

function tpCloseStream() {
  clearTimeout(tpStreamTimer);
  clearTimeout(tpPollTimer);
  if (tpStream) tpStream.close();
  tpStream = null;
  tpStreamId = '';
}

// tpConnect (re)opens the stream from the page's cursor; a closed stream is reopened on the backoff.
function tpConnect() {
  clearTimeout(tpStreamTimer);
  if (tpStream) tpStream.close();
  const id = tpStreamId;
  const es = new EventSource(API + '/events?task=' + encodeURIComponent(id) + '&after=' + tpCursor());
  tpStream = es;
  es.onopen = () => {
    if (tpStream !== es) return;
    tpStreamFailures = 0;
    streamStatus('live');
  };
  es.onerror = () => {
    if (tpStream !== es) return;
    streamStatus('reconnecting');
    if (es.readyState === EventSource.CLOSED) tpStreamTimer = setTimeout(tpConnect, RETRY_MS[Math.min(tpStreamFailures++, RETRY_MS.length - 1)]);
  };
  // The snapshot names every event type the stream sends (UI-R28).
  for (const type of snap && snap.stream ? snap.stream.event_types : []) es.addEventListener(type, (m) => tpOnEvent(id, m));
}

// tpOnEvent appends one streamed event to the page, or re-reads the task when it changes a run.
function tpOnEvent(id, m) {
  if (tpStreamId !== id || !tpEntry || tpEntry.id !== id || !tpEntry.detail) return;
  let ev;
  try { ev = JSON.parse(m.data); } catch { return; }
  const root = document.getElementById('taskpage');
  if (!root) return;
  if (TP_RELOAD_TYPES.includes(ev.type)) { tpLoad(root, id); return; }
  const events = tpEntry.detail.events;
  if (events.some((e) => e.seq === ev.seq)) return;
  events.push(ev);
  tpRepaint(root, id);
  liveRefresh(id, () => tpLiveInfo(id));
}
