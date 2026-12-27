import { GATE_STYLES, GATE_UNKNOWN, GATE_UNKNOWN_WORD } from './pipeline.js';
import { el } from './app.js';
// The gate phase on the screens (docs/dev/spec/ui.md "Gate phase views"): the daemon computes phase, word, sentence and
// the four conditions (tasks[].gate); this file draws them. Nothing here decides a phase.

const MINUTE_MS = 60000;
const MS_PER_SECOND = 1000;
const MIN_PER_HOUR = 60;
const HEAD_CHARS = 7;
const EVENT_TYPE = 'gate_phase';
const DETAIL_WORD_END = ' #';
// LIVE_WAITS are the waits whose short line is made of the conditions' numbers; the others show the daemon's sentence.
const LIVE_WAITS = ['ci', 'review', 'merge_turn'];
const SEP = ' · ';

// The state of each condition as its word and look: ok (past), run (on), wait, bad (fail), you (amber).
const BASE = { up_to_date: ['yes', 'ok'], behind: ['behind', 'run'], conflict: ['conflict', 'bad'], unknown: ['unknown', 'wait'] };
const CI = { running: ['runs', 'run'], green: ['green', 'ok'], red: ['red', 'bad'], none: ['no checks', 'wait'], unknown: ['unknown', 'wait'] };
const REVIEW = { runs: ['runs', 'run'], ready: ['ready', 'ok'], adopted: ['carried over', 'ok'], not_ready: ['not ready', 'bad'], none: ['not started', 'wait'], unknown: ['unknown', 'wait'] };
const TURN = { none: ['not in line', 'wait'], queued: ['in line', 'wait'], next: ['next', 'run'], merging: ['merging', 'run'] };
const UNKNOWN_WORD = ['unknown', 'wait'];
const STAGE_CLASS = { ok: 'past', run: 'on', wait: '', bad: 'fail' };

const minutesUntil = (iso) => Math.ceil((Date.parse(iso) - Date.now()) / MINUTE_MS);

// gateBrief is the short line under a node's title: the conditions' numbers while CI, the review or the turn is
// what it waits on, else the daemon's sentence. A gate it cannot read shows the sentence too, never numbers.
export function gateBrief(g) {
  if (!g) return GATE_UNKNOWN_WORD;
  if (!LIVE_WAITS.includes(g.waits_on) || g.ci.state === 'unknown' || g.review.state === 'unknown') return g.sentence;
  const parts = [];
  if (g.ci.state === 'running') parts.push(g.ci.green + '/' + g.ci.total);
  if (g.eta && minutesUntil(g.eta) > 0) parts.push('about ' + minutesUntil(g.eta) + ' min');
  if (g.turn.state === 'queued') parts.push('in line' + (g.turn.ahead ? ' behind ' + g.turn.ahead : ''));
  else if (g.turn.state !== 'none') parts.push(g.turn.state);
  if (g.ci.state !== 'running' || g.review.state === 'ready') parts.push('review ' + (REVIEW[g.review.state] || UNKNOWN_WORD)[0]);
  return parts.join(SEP) || g.sentence;
}

// conditionRows lists the four conditions as {label, stage, word: [text, look], text, small}.
function conditionRows(g) {
  const ci = g.ci;
  const names = (xs) => (xs || []).join(', ');
  const base = BASE[g.base.state] || UNKNOWN_WORD;
  const cio = CI[ci.state] || UNKNOWN_WORD;
  const rv = REVIEW[g.review.state] || UNKNOWN_WORD;
  const tu = TURN[g.turn.state] || UNKNOWN_WORD;
  const ciText = [ci.total ? ci.green + ' of ' + ci.total + ' green' : '', ci.open && ci.open.length ? 'still: ' + names(ci.open) : '', ci.failed && ci.failed.length ? 'failed: ' + names(ci.failed) : ''];
  return [
    { label: 'Up to date', stage: 'up to date', word: base, text: g.base.state === 'behind' && g.base.behind ? g.base.behind + ' commits behind main' : '' },
    { label: 'CI', stage: 'CI', word: cio, text: ciText.filter(Boolean).join(SEP), small: ci.usual_minutes ? 'usually ' + ci.usual_minutes + ' min' : '' },
    { label: 'Review', stage: 'review', word: rv, text: '' },
    { label: 'Merge turn', stage: 'merge turn', word: tu, text: g.turn.state === 'queued' ? '#' + g.turn.position + (g.turn.ahead ? ', behind ' + g.turn.ahead : '') : '' },
  ];
}

// gateConditions is the four-step bar and the condition rows of a gate object.
export function gateConditions(g) {
  const rows = conditionRows(g);
  const bar = el('ol', { class: 'gstages', 'aria-label': 'What the merge needs' }, rows.map((r) => el('li', { class: STAGE_CLASS[r.word[1]], 'data-cond': r.stage }, r.stage)));
  const facts = el('dl', { class: 'gfacts' }, rows.flatMap((r) => [el('dt', {}, r.label),
    el('dd', {}, el('span', { class: 'gword w-' + r.word[1] }, r.word[0]), r.text ? SEP + r.text : null, r.small ? el('small', {}, r.small) : null)]));
  return [bar, facts];
}

// gateNowParts is the gate part of a Now box: the daemon's sentence (or that the gate state is unknown when the task has
// no gate object), the conditions, and the head with the phase's age.
export function gateNowParts(t) {
  const g = t.gate;
  if (!g) {
    return [el('p', { class: 'gate-unknown' }, el('b', {}, 'Check state unknown.'), ' The daemon sent no check state for this task. It refreshes with the next snapshot.')];
  }
  const facts = [];
  if (g.since) facts.push(['In this phase', el('time', { datetime: g.since, title: new Date(g.since).toLocaleString() }, spanText(Date.now() - Date.parse(g.since)))]);
  if (g.head) facts.push(['Head', el('span', { class: 'mono' }, g.head.slice(0, HEAD_CHARS))]);
  return [el('p', { class: 'gate-sentence' }, el('b', {}, g.sentence)), ...gateConditions(g),
    facts.length ? el('dl', { class: 'facts' }, facts.flatMap(([k, v]) => [el('dt', {}, k), el('dd', {}, v)])) : null];
}

// spanText is a span as '45 s', '7 min' or '2 h 5 min'.
export function spanText(ms) {
  const s = Math.max(0, Math.floor(ms / MS_PER_SECOND));
  if (s < MIN_PER_HOUR) return s + ' s';
  const m = Math.floor(s / MIN_PER_HOUR);
  return m < MIN_PER_HOUR ? m + ' min' : Math.floor(m / MIN_PER_HOUR) + ' h ' + (m % MIN_PER_HOUR) + ' min';
}

// eventPhase is {word, style} of a gate_phase event, whose detail starts with the word ("CI runs #7 at abc1234"); null for other events.
export function eventPhase(e) {
  if (e.type !== EVENT_TYPE) return null;
  const word = e.detail.split(DETAIL_WORD_END)[0];
  const phase = Object.keys(GATE_STYLES).find((p) => GATE_STYLES[p].word === word);
  return { word, style: phase ? GATE_STYLES[phase] : GATE_UNKNOWN };
}

const BUCKETS = [['fix', 'Worker fixes'], ['ci', 'CI and catching up'], ['rev', 'Review'], ['misc', 'Other waits']];

// gateSplit is "Where the time went": the span of each gate_phase event up to the next one, the last up to now, summed
// per bucket. Null with fewer than two phase changes (nothing to split yet).
export function gateSplit(events) {
  const phases = events.filter((e) => e.type === EVENT_TYPE).sort((a, b) => Date.parse(a.at) - Date.parse(b.at));
  if (phases.length < 2) return null;
  const sums = new Map(BUCKETS.map(([k]) => [k, 0]));
  phases.forEach((e, i) => {
    const end = i + 1 < phases.length ? Date.parse(phases[i + 1].at) : Date.now();
    const key = eventPhase(e).style.bucket;
    sums.set(key, sums.get(key) + Math.max(0, end - Date.parse(e.at)));
  });
  const total = [...sums.values()].reduce((a, b) => a + b, 0);
  if (!total) return null;
  const used = BUCKETS.filter(([k]) => sums.get(k) > 0);
  return el('details', { class: 'fold gate-split', open: '' }, el('summary', {}, 'Where the time went'),
    el('div', { class: 'stack' },
      el('div', { class: 'gsplit', role: 'img', 'aria-label': 'Time in checks, by step' }, used.map(([k]) => el('i', { class: 'c-' + k, style: 'width:' + (sums.get(k) / total * 100) + '%' }))),
      el('ul', { class: 'glegend' }, used.map(([k, label]) => el('li', { class: 'c-' + k }, label, el('b', {}, spanText(sums.get(k))))))));
}
