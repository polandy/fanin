import { API, el, needSignIn, readError } from './app.js';
import { liveElapsed, lineKind, sseFrames } from './livetext.js';
// The live view of a running task's worker (docs/dev/spec/ui.md "Live view", SCENARIOS UI-R29): a read-only screen
// streamed from GET /api/v1/tasks/{id}/live while the view is open and the tab visible. A bottom sheet on a phone, a
// side panel on the desktop; nothing of it is stored.

const LIVE_LABELS = { connecting: 'Connecting', live: 'Live', paused: 'Paused', ended: 'Ended', full: 'Full', error: 'Error' };
const LIVE_TICK_MS = 1000;
// LIVE_BOTTOM_PX is how close to the bottom the terminal counts as following it.
const LIVE_BOTTOM_PX = 4;

// lv is the open view: {id, info, node, ctl, state, text, wrap, tall, full, follow, unseen, timer}, or null.
let lv = null;

// liveButton is the task page's Live button; info() answers {run, note} from the page's last read.
export function liveButton(t, info) {
  return el('button', { type: 'button', class: 'primary tp-live', 'aria-haspopup': 'dialog', onclick: () => openLive(t.id, info) },
    el('span', { class: 'live-dot', 'aria-hidden': 'true' }), 'Live');
}

// liveTaskId is the task of the open view, '' when none is open.
export const liveTaskId = () => (lv ? lv.id : '');

// openLive opens the view of task id, or brings back the one open for it.
export function openLive(id, info) {
  if (lv && lv.id === id) { lv.info = info; lvPaint(); lv.node.querySelector('.live-close').focus(); return; }
  closeLive();
  lv = { id, info, state: 'connecting', text: '', msg: '', viewers: 0, wrap: true, tall: false, full: false, follow: true, unseen: 0, ctl: null };
  lv.node = lvBuild();
  document.body.append(lv.node);
  document.body.classList.add('live-open');
  lv.timer = setInterval(lvMeta, LIVE_TICK_MS);
  lvPaint();
  lv.node.querySelector('.live-close').focus();
  if (document.visibilityState === 'hidden') lvSet('paused');
  else lvConnect();
}

// closeLive stops the stream and removes the view.
export function closeLive() {
  if (!lv) return;
  const v = lv;
  lv = null;
  if (v.ctl) v.ctl.abort();
  clearInterval(v.timer);
  v.node.remove();
  document.body.classList.remove('live-open');
}

// liveRefresh hands the open view of task id the page's newest read.
export function liveRefresh(id, info) {
  if (!lv || lv.id !== id) return;
  lv.info = info;
  lvMeta();
}

function lvBtn(cls, label, glyph, onclick, extra = {}) {
  return el('button', { type: 'button', class: 'live-btn ' + cls, 'aria-label': label, title: label, onclick, ...extra },
    el('span', { 'aria-hidden': 'true' }, glyph));
}

function lvBuild() {
  const term = el('pre', { class: 'live-term', tabindex: '0', 'aria-label': 'Worker screen, read-only' });
  term.addEventListener('scroll', lvScrolled);
  return el('aside', { id: 'live-view', class: 'live-view', role: 'dialog', 'aria-modal': 'false', 'aria-labelledby': 'live-title' },
    el('button', { type: 'button', class: 'live-grab', 'aria-label': 'Taller', 'aria-expanded': 'false', onclick: lvTall }, el('span', { 'aria-hidden': 'true' })),
    el('div', { class: 'live-head' },
      el('h2', { id: 'live-title' }, 'Live'), el('span', { class: 'tid' }, lv.id), el('span', { class: 'live-ro muted' }, 'read-only'),
      el('span', { class: 'live-pill', role: 'status' }),
      el('span', { class: 'live-tools' },
        lvBtn('live-wrap', 'Wrap lines', '↩', lvWrap, { 'aria-pressed': 'true' }),
        lvBtn('live-full', 'Full screen', '⤢', lvFull, { 'aria-pressed': 'false' }),
        lvBtn('live-close', 'Close the live view', '✕', closeLive))),
    el('p', { class: 'live-meta muted' }),
    el('p', { class: 'live-note' }),
    el('div', { class: 'live-banner', role: 'alert', hidden: true }),
    el('div', { class: 'live-screen' }, term,
      el('button', { type: 'button', class: 'live-jump', hidden: true, onclick: lvJump })),
    el('p', { class: 'live-foot muted' }, 'Read-only · nothing stored · refreshes at most once a second, only on change'));
}

function lvTall() {
  lv.tall = !lv.tall;
  lvPaint();
}

function lvWrap() {
  lv.wrap = !lv.wrap;
  lvPaint();
}

function lvFull() {
  lv.full = !lv.full;
  lvPaint();
}

// lvSet moves the view to state with an optional message and repaints.
function lvSet(state, msg = '') {
  lv.state = state;
  lv.msg = msg;
  lvPaint();
}

// lvPaint draws everything but the screen text from lv.
function lvPaint() {
  const n = lv.node;
  n.dataset.state = lv.state;
  n.classList.toggle('tall', lv.tall);
  n.classList.toggle('full', lv.full);
  n.classList.toggle('nowrap', !lv.wrap);
  n.querySelector('.live-grab').setAttribute('aria-expanded', String(lv.tall));
  n.querySelector('.live-grab').setAttribute('aria-label', lv.tall ? 'Lower' : 'Taller');
  n.querySelector('.live-wrap').setAttribute('aria-pressed', String(lv.wrap));
  n.querySelector('.live-full').setAttribute('aria-pressed', String(lv.full));
  n.querySelector('.live-pill').textContent = LIVE_LABELS[lv.state];
  lvBanner();
  lvMeta();
}

function lvBanner() {
  const b = lv.node.querySelector('.live-banner');
  const retry = (label) => el('button', { type: 'button', onclick: lvConnect }, label);
  const content = {
    paused: ['Paused while the tab is hidden; it resumes when you return.'],
    ended: [lv.msg || 'Run ended. The last screen stays below.'],
    full: ['Full: ' + (lv.msg || 'every live view is taken.') + ' ', retry('Try again')],
    error: ['Error: ' + (lv.msg || 'the stream stopped.') + ' ', retry('Retry now')],
  }[lv.state];
  b.hidden = !content;
  b.replaceChildren(...(content || []));
}

// lvMeta is the line under the head: run state, elapsed time, viewers; and the newest progress note.
function lvMeta() {
  if (!lv) return;
  const { run, note } = lv.info() || {};
  const parts = [run ? run.state : '', run && run.started_at ? liveElapsed(Date.now() - Date.parse(run.started_at)) : '',
    lv.viewers ? lv.viewers + (lv.viewers === 1 ? ' viewer' : ' viewers') : ''].filter(Boolean);
  lv.node.querySelector('.live-meta').textContent = parts.join(' · ');
  const n = lv.node.querySelector('.live-note');
  n.hidden = !note;
  n.replaceChildren(el('b', {}, 'NOTE'), ' ' + (note || ''));
}

// lvScreen draws a new screen; it stays at the bottom when it followed it, else counts the frame as unseen.
function lvScreen(text) {
  const term = lv.node.querySelector('.live-term');
  if (text === lv.text) return;
  lv.text = text;
  term.replaceChildren(...text.split('\n').flatMap((line, i) => [i ? '\n' : '', el('span', { class: lineKind(line) }, line)]).filter((x) => x !== ''));
  if (lv.follow) term.scrollTop = term.scrollHeight;
  else lv.unseen++;
  lvJumpPill();
}

function lvJumpPill() {
  const j = lv.node.querySelector('.live-jump');
  j.hidden = lv.follow || !lv.unseen;
  j.textContent = 'Jump to latest (' + lv.unseen + ' new)';
}

function lvScrolled() {
  if (!lv) return;
  const t = lv.node.querySelector('.live-term');
  lv.follow = t.scrollTop + t.clientHeight >= t.scrollHeight - LIVE_BOTTOM_PX;
  if (lv.follow) lv.unseen = 0;
  lvJumpPill();
}

function lvJump() {
  const t = lv.node.querySelector('.live-term');
  lv.follow = true;
  lv.unseen = 0;
  t.scrollTop = t.scrollHeight;
  lvJumpPill();
  t.focus();
}

// lvConnect (re)opens the stream; the newest call owns the view, an older one stops on its first await.
async function lvConnect() {
  if (!lv) return;
  const me = lv;
  if (me.ctl) me.ctl.abort();
  const ctl = new AbortController();
  me.ctl = ctl;
  const mine = () => lv === me && me.ctl === ctl && !ctl.signal.aborted;
  lvSet('connecting');
  let resp;
  try {
    resp = await fetch(API + '/tasks/' + encodeURIComponent(me.id) + '/live', { signal: ctl.signal, headers: { Accept: 'text/event-stream' } });
  } catch (e) {
    if (mine()) lvSet('error', e.message);
    return;
  }
  if (!mine()) return;
  if (resp.status === 401) { lvSet('error', 'not signed in'); await needSignIn(); return; }
  if (!resp.ok) {
    const { msg } = await readError(resp);
    if (!mine()) return;
    if (resp.status === 503) lvSet('full', msg);
    else if (resp.status === 409) lvSet('ended', 'The run is not working now: ' + msg);
    else lvSet('error', msg);
    return;
  }
  await lvRead(resp, mine);
}

// lvRead feeds the stream's frames to the view until it ends; an end without an ended frame is an error.
async function lvRead(resp, mine) {
  const reader = resp.body.pipeThrough(new TextDecoderStream()).getReader();
  let buf = '';
  for (;;) {
    let chunk;
    try {
      chunk = await reader.read();
    } catch (e) {
      if (mine()) lvSet('error', e.message);
      return;
    }
    if (!mine()) { reader.cancel().catch(() => {}); return; }
    if (chunk.done) {
      if (lv.state === 'live' || lv.state === 'connecting') lvSet('error', 'the stream closed');
      return;
    }
    const { frames, rest } = sseFrames(buf + chunk.value);
    buf = rest;
    for (const f of frames) if (lvFrame(f)) { reader.cancel().catch(() => {}); return; }
  }
}

// lvFrame applies one frame; true ends the stream.
function lvFrame(f) {
  let data;
  try { data = f.data ? JSON.parse(f.data) : {}; } catch { return false; }
  if (f.event === 'screen') {
    lv.viewers = data.viewers || 0;
    if (lv.state !== 'live') lvSet('live');
    lvScreen(data.text || '');
    lvMeta();
    return false;
  }
  if (f.event === 'ended') { lvSet('ended'); return true; }
  if (f.event === 'error') { lvSet('error', data.message || ''); return true; }
  return false;
}

// A hidden tab stops the stream; the view resumes when the tab returns.
document.addEventListener('visibilitychange', () => {
  if (!lv) return;
  if (document.visibilityState === 'hidden') {
    if (lv.state !== 'live' && lv.state !== 'connecting') return;
    if (lv.ctl) lv.ctl.abort();
    lvSet('paused');
  } else if (lv.state === 'paused') lvConnect();
});

document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && lv && lv.full) { lv.full = false; lvPaint(); }
});
