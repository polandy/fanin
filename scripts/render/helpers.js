'use strict';
// Shared by the browser tests: the stub daemon, the snapshot and the page opener, and the fixture server's switches.
const http = require('node:http');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');

const WEB = path.join(__dirname, '../../internal/api/web');
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.webmanifest': 'application/manifest+json', '.png': 'image/png', '.svg': 'image/svg+xml' };
const T0 = Date.UTC(2026, 10, 30, 12);
const NEXT_ANSWER_PATH = '/_fixture/next-answer';
const CLIENT_HEADER = 'X-Fixture-Client';
const CLIENT_PARAM = 'client';
const EVENT_TYPES_PATH = '/_fixture/event-types';

// apiError is the daemon's error body (internal/api/wire ErrorBody); every stub builds its refusals here.
const apiError = (code, message) => ({ error: { code, message } });

const at = (n = 0) => new Date(T0 + n * 1000).toISOString();

// STATS_MEASURES are the measures of a stats summary in the daemon's order (internal/model/stats_query.go).
const STATS_MEASURES = [
  ['merged', 'count'], ['cycle_time_p50', 'seconds'], ['cycle_time_p85', 'seconds'], ['lead_time_p50', 'seconds'],
  ['first_review_ready_ratio', 'ratio'], ['zero_touch_ratio', 'ratio'], ['runs_per_merge', 'count'], ['tokens_per_merge', 'tokens'],
  ['tokens', 'tokens'], ['real_questions', 'count'], ['ci_red_ratio', 'ratio'], ['slot_utilisation', 'ratio'],
  ['return_slot_wait_p50', 'seconds'], ['return_slot_wait_p85', 'seconds'], ['pr_open_time_p50', 'seconds'],
  ['pr_open_time_p85', 'seconds'], ['queued_wait', 'seconds'], ['conflict_nudges_per_merge', 'count'],
  ['slot_occupancy', 'slots'], ['peak_workers', 'count'], ['owner_interventions', 'count'],
];

// statsSummary is a /stats/summary answer (internal/api/wire StatsSummary); values maps a measure to its value or to
// an object of fields, a measure left out has no sample.
const statsSummary = (range = '24h', values = {}, project = '') => ({
  range, project, from: at(-86400), to: at(0),
  metrics: STATS_MEASURES.map(([metric, unit]) => {
    const v = values[metric];
    const fields = v !== null && typeof v === 'object' ? v : { value: v === undefined ? (unit === 'count' ? 0 : null) : v };
    return { metric, unit, value: null, previous: null, samples: fields.value ? 5 : 0, coverage: 1, usd_eq: null, lower_is_better: false,
      target_min: null, target_max: null, status: 'too_little_data', regressed: false, change: null, ...fields };
  }),
  sle: { percentile: 0.85, target_seconds: 7200, observed_seconds: null, within_target: null, samples: 0, met: null },
});

// statsBreakdown is a /stats/breakdown answer; counts maps a group key to its value or to an object of fields, as the
// daemon only sends groups with data.
const statsBreakdown = (counts = {}, range = '24h', metric = 'merged', by = 'project') => ({
  metric, unit: (STATS_MEASURES.find(([m]) => m === metric) || [])[1] || 'count', by, range, project: '', from: at(-86400), to: at(0),
  groups: Object.entries(counts).map(([key, v]) => ({ key, value: v, samples: v, coverage: 1, usd_eq: null, ...(v !== null && typeof v === 'object' ? v : {}) })),
});

// statsTasks is a /stats/tasks answer (internal/api/wire StatsTasks); rows are {task_id, project, value, samples, usd_eq}.
const statsTasks = (metric, rows = [], range = '24h') => ({
  metric, unit: (STATS_MEASURES.find(([m]) => m === metric) || [])[1] || 'count', range, project: '', from: at(-86400), to: at(0),
  tasks: rows.map((r) => ({ task_id: '', project: '', url: r.task_id ? '/#/task/' + r.task_id : '', value: null, samples: 1, usd_eq: null, ...r })),
});

// statsHealth is a /stats/health answer (internal/api/wire StatsHealth): current facts and no gap unless overridden.
const statsHealth = (over = {}) => ({
  last_seq: 100, event_seq: 100, behind: 0, facts_version: 3, want_version: 3, compacted_to: at(-86400 * 30), slot_horizon: at(0),
  from: at(-86400 * 30), to: at(0), coverage: STATS_MEASURES.map(([metric]) => ({ metric, samples: 0, coverage: null })), gaps: [], ...over,
});

const task = (id, project, state, extra = {}) => ({
  id, project, title: 'Task ' + id, prompt: 'do ' + id, shape: 'pr', state, after: [], model: 'sonnet', revision: 3, created_at: at(0), ...extra,
});

// redGateTasks is one gating task per kind of red gate, with the summaries the gate writes (internal/gate/github.go).
const redGateTasks = (project = 'p') => [
  ['g-review', 'RED: review: not ready'], ['g-conflict', 'RED: CONFLICTING'], ['g-ci', 'RED: failed: checks failure'],
].map(([id, summary], i) => task(id, project, 'gating', { pr: 40 + i, created_at: at(30 + i),
  gate_verdict: { gate: 'github', state: 'red', ready: false, pr: 40 + i, head: 'abc1234def5678', summary } }));

const emptyBoard = (project) => ({ project, done: { count: 0, newest: [] }, next: [], waiting: [], ready: [], holds: [], decisions: [] });

// withStages gives each task without a stage the stage and attention the daemon would deliver (internal/api/attention.go
// owns the rules and their tests; this stub only keeps the fixtures shaped like a real snapshot).
function withStages(snap, force = false) {
  const byId = new Map(snap.tasks.map((t) => [t.id, t]));
  const decisions = new Set(snap.board.flatMap((b) => (b.decisions || []).map((d) => d.id)));
  const stageOf = (t, attention) => {
    if (['done', 'canceled'].includes(t.state)) return 'done';
    if (['needs_owner', 'paused', 'failed'].includes(t.state) || decisions.has(t.id)) return 'owner';
    if (attention && attention.owner && attention.kind !== 'go') return 'owner';
    return { post_merge: 'merging', gating: 'gating', running: 'running' }[t.state] || 'queued';
  };
  const attentionOf = (t) => {
    const cf = (snap.confirmations || []).find((c) => c.task === t.id);
    if (cf) return { kind: 'confirm', owner: true, reason: cf.action + ' waits for your confirmation ' + cf.id };
    const qs = snap.questions.filter((q) => q.task_id === t.id);
    if (qs.length) return { kind: 'question', owner: true, reason: qs[qs.length - 1].question };
    if (t.undriven) return { kind: 'undriven', owner: true, repair: t.undriven.repair, reason: 'nothing drives it: ' + t.undriven.detail };
    const g = t.gate_verdict;
    if (t.state === 'failed') return { kind: 'failed', owner: true, reason: 'the run failed' };
    if (t.state === 'gating' && g && g.ready) return { kind: 'go', owner: true, reason: 'ready for your go: ' + (g.summary || '') };
    if (t.state === 'gating' && g && g.state === 'red') {
      if ((g.summary || '').includes('CONFLICTING')) return { kind: 'conflict', owner: false, reason: 'Merge conflict: the worker rebases' };
      if (/review: not ready|no review for head/.test(g.summary || '')) return { kind: 'review_open', owner: false, reason: 'Review not ready yet: the reviewer or the worker continues' };
      if ((g.summary || '').includes('failed: ')) return { kind: 'ci_red', owner: false, reason: 'CI red: the worker fixes it' };
      return { kind: 'gate_red', owner: false, reason: 'Gate red: the worker looks into it' };
    }
    if (t.state === 'paused') return { kind: 'paused', owner: false, reason: 'the task is paused' };
    if (t.state === 'needs_owner') return { kind: 'asks', owner: false, reason: 'asks you, but no open question is recorded' };
    if (t.state !== 'queued') return undefined;
    const dead = t.after.filter((a) => byId.has(a) && ['failed', 'canceled'].includes(byId.get(a).state));
    if (dead.length) {
      return { kind: 'dead_wait', owner: dead.some((a) => byId.get(a).state === 'canceled'), dead, reason: 'waits for ' + dead.join(', ') + ', which will not finish' };
    }
    const w = t.waiting;
    if (w && ['hold', 'project_paused', 'parked_ceiling'].includes(w.kind)) return { kind: 'held', owner: false, reason: w.short };
    return undefined;
  };
  snap.tasks = snap.tasks.map((t) => {
    if (t.stage && !force) return t;
    const attention = attentionOf(t);
    return { ...t, stage: stageOf(t, attention), attention };
  });
  const used = (p) => snap.tasks.filter((t) => t.project === p && ['running', 'gating', 'needs_owner', 'post_merge'].includes(t.state)).length;
  snap.project_info = snap.project_info.map((i) => ({ ...i, slots_used: i.slots_used === undefined || force ? used(i.name) : i.slots_used }));
  return snap;
}

// snapshotOf is a quiet daemon with the given projects; a test overrides what it needs.
function snapshotOf(over = {}) {
  const projects = over.projects || ['p'];
  return withStages({
    version: 'test', last_seq: 1, projects, tasks: [], runs: [], locks: [], hosts: [], holds: [], questions: [], confirmations: [], merged_today: [],
    project_info: projects.map((name) => ({ name, max_parallel: 1, paused: false, color: 'blue' })),
    board: projects.map(emptyBoard), stream: { ...STREAM, heartbeat_ms: 0 }, ...over,
  });
}

// STREAM is the snapshot's stream section as fanind names it (internal/api checks the file); the stub sends no
// heartbeat, so snapshotOf turns the watchdog off unless a test sets heartbeat_ms.
const STREAM = require('./stream-types.json');

// largeSnapshot is the large render fixture (internal/api/testdata/render/large.json) as a snapshot; a task with an
// after waits on its predecessor, the way the daemon words it.
function largeSnapshot() {
  const fx = JSON.parse(fs.readFileSync(path.join(__dirname, '../../internal/api/testdata/render/large.json'), 'utf8'));
  const tasks = fx.tasks.map((t) => task(t.ID, t.Project, t.State, { title: t.Title, after: t.After || [], pr: t.PR || undefined,
    created_at: t.CreatedAt, updated_at: t.UpdatedAt,
    waiting: t.State === 'queued' && (t.After || []).length ? { kind: 'predecessor', short: 'after ' + t.After.join(', '), text: '' } : undefined }));
  const board = fx.projects.map((p) => ({ ...emptyBoard(p), done: { count: fx.done.filter((t) => t.Project === p).length,
    newest: fx.done.filter((t) => t.Project === p).map((t) => ({ id: t.ID, title: t.Title, state: 'done', updated_at: t.UpdatedAt })) } }));
  return snapshotOf({ projects: fx.projects, tasks, board,
    project_info: fx.project_info.map((i) => ({ ...i, paused: false, color: 'blue' })) });
}

const question = (id, taskId, extra = {}) => ({
  id, task_id: taskId, project: 'p', kind: 'choice', allow_text: false, question: 'Ship it?', recommended: 1,
  options: [{ label: 'yes' }, { label: 'no' }], task_revision: 3, asked_at: at(1), ...extra,
});

// command(req) may answer {status, raw} for a body that is not JSON.
// startDaemon serves the web tree and a stub API: snapshot() is read on every GET, command(req) answers a POST and
// defaults to 200. posts records each command as {url, body} with the Authorization header as the hidden property auth.
// stats(route, params) answers GET /api/v1/stats/<route> with a body, {status, body} or a promise of either; it
// defaults to an empty range, and statsReads records each request as {route, params}.
// whoami is the /whoami answer (or a function giving it). While state.signedIn is false every read and command
// answers 401; /auth/login signs in (unless state.loginSignsIn is false) and redirects to its return parameter, which logins records, and /auth/logout signs out.
// emptyQueue is a GET /api/v1/queue answer with no project (internal/api/wire QueueView).
const emptyQueue = () => ({ projects: [] });

// statsCost is a /stats/cost answer (internal/api/wire StatsCost): nothing spent and no subscription unless overridden.
const statsCost = (over = {}) => ({
  range: '24h', from: at(-86400), to: at(0), project: '', projects: [], tz: 'UTC', bucket: 'hour', api_usd: 0, tokens: 0,
  unpriced_tokens: 0, rows: 0, unpriced_rows: 0, merged: 0, by_project: [], by_model: [], by_kind: [], top: [], series: [],
  prices: [], subscription: [], every_project: [], ...over,
});

const emptyStats = (route, params) => ({
  breakdown: () => statsBreakdown({}, params.range, params.metric, params.by),
  tasks: () => statsTasks(params.metric, [], params.range),
  health: () => statsHealth(),
  'token-cost': () => ({ range: params.range || '7d', project: params.project || '', overall: { prs: 0, total: 0, median: 0, p90: 0 },
    no_tokens: 0, by_project: [], by_model: [], sonnet_max_diff_lines: 100, candidates: [] }),
  markers: () => ({ markers: [] }),
  learn: () => ({ tasks: [] }),
  lessons: () => ({ project: params.project || '', projects: [] }),
  cost: () => statsCost(),
}[route] || (() => statsSummary(params.range || '7d', {}, params.project || '')))();

const PIXEL = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64');

// STATS_VIEW_BREAKDOWNS are the splits GET /api/v1/stats/view answers (internal/api statsViewBreakdowns), in order.
const STATS_VIEW_BREAKDOWNS = [['slot_utilisation', 'host'], ['tokens', 'model'], ['ci_red_ratio', 'project'],
  ['arbiter_rulings', 'project'], ['arbiter_answered', 'project'], ['arbiter_agreed', 'project'],
  ['arbiter_agreement', 'project'], ['merged', 'project'],
  ...['model', 'size'].flatMap((by) => ['first_review_ready_ratio', 'runs_per_merge', 'tokens_per_merge'].map((m) => [m, by]))];

// statsView answers a /stats/view read from the stub's own summary, health and breakdown answers; the first part
// that is not a 200 is the answer.
async function statsView(stats, params, projects) {
  const parts = await Promise.all([stats('summary', params, projects), stats('health', params, projects),
    ...STATS_VIEW_BREAKDOWNS.map(([metric, by]) => stats('breakdown', { metric, by, ...params }, projects))]);
  const failed = parts.find((a) => a && a.status !== undefined && a.body !== undefined && a.status !== 200);
  if (failed) return failed;
  const [summary, health, ...breakdowns] = parts.map((a) => (a && a.status !== undefined && a.body !== undefined ? a.body : a));
  const body = (a) => (a && a.status !== undefined && a.body !== undefined ? a.body : a);
  const tokenCost = body(await stats('token-cost', params, projects));
  const cost = body(await stats('cost', params, projects));
  return { summary, health, breakdowns, token_cost: tokenCost, cost, ...(cost && cost.data_from ? { data_from: cost.data_from } : {}) };
}

async function startDaemon({ snapshot = snapshotOf, command = null, whoami = null, stats = emptyStats, queue = emptyQueue, deployMain = null } = {}) {
  const posts = [];
  const queueReads = [];
  const statsReads = [];
  const logins = [];
  const state = { snapshot, command, whoami, stats, queue, deployMain, deployMainReads: 0, whoamiCalls: 0, decisions: [], decisionsAnswer: null, decisionReads: [], details: {}, events: {}, evidence: {}, verify: { tasks: {}, projects: {}, history: {} }, formal: { projects: {}, runs: {} }, paths: null, pathReads: [], taskReads: [], snapshotReads: [], streamReqs: [], liveStatus: 200, liveOpens: 0, liveCloses: 0, snapshotStatus: 200, eventsStatus: 200, signedIn: true, loginSignsIn: true, logouts: 0 };
  const streams = new Set();
  const liveViews = new Set();
  // liveWaits are the liveUntil conditions not met yet; each open or close of a live view checks them.
  let liveWaits = [];
  const liveChanged = () => { liveWaits = liveWaits.filter((w) => !(w.cond() && (w.resolve(), true))); };
  const sockets = new Set();
  const json = (res, status, v) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(v)); };
  const unauthorized = apiError('unauthorized', 'this endpoint needs the owner; sign in at /auth/login');
  const server = http.createServer((req, res) => {
    const isAPI = req.url.startsWith('/api/v1/') && !['/api/v1/whoami', '/api/v1/health'].includes(req.url);
    if (req.url.startsWith('/auth/login')) {
      const target = new URL(req.url, 'http://x').searchParams.get('return') || '/';
      logins.push(target);
      state.signedIn = state.loginSignsIn;
      res.writeHead(302, { Location: target });
      res.end();
    } else if (req.url === '/auth/logout' && req.method === 'POST') {
      state.signedIn = false;
      state.logouts++;
      res.writeHead(204);
      res.end();
    } else if (isAPI && !state.signedIn && req.method !== 'POST') {
      json(res, 401, unauthorized);
    } else if (req.url === '/api/v1/snapshot') {
      if (state.snapshotStatus !== 200) json(res, state.snapshotStatus, apiError('internal', 'store unreadable'));
      else {
        const body = JSON.stringify(withStages({ merged_today: [], ...state.snapshot() }, true));
        const tag = '"' + crypto.createHash('sha256').update(body).digest('hex').slice(0, 16) + '"';
        state.snapshotReads.push({ ifNoneMatch: req.headers['if-none-match'] || '' });
        if (req.headers['if-none-match'] === tag) { res.writeHead(304, { ETag: tag }); res.end(); return; }
        res.writeHead(200, { 'Content-Type': 'application/json', ETag: tag });
        res.end(body);
      }
    } else if (req.method === 'GET' && /^\/api\/v1\/(tasks\/[^/]+|projects\/[^/]+(\/features\/[^/]+)?)\/verify/.test(req.url.split('?')[0])) {
      // state.verify.{tasks,projects,history} hold the view bodies by task id, project and "project/feature"; no entry is a 404.
      const parts = req.url.split('?')[0].split('/').slice(3).map(decodeURIComponent);
      const body = parts[0] === 'tasks' ? state.verify.tasks[parts[1]]
        : parts.length === 3 ? state.verify.projects[parts[1]] : state.verify.history[parts[1] + '/' + parts[4]];
      if (body) json(res, 200, body); else json(res, 404, apiError('not_found', 'no such verify view'));
    } else if (req.method === 'GET' && /^\/api\/v1\/(projects|runs)\/[^/]+\/formal$/.test(req.url.split('?')[0])) {
      // state.formal.{projects,runs} hold the bodies by project and run id; no entry is a 404.
      const [kind, id] = req.url.split('?')[0].split('/').slice(3).map(decodeURIComponent);
      const body = (kind === 'projects' ? state.formal.projects : state.formal.runs)[id];
      if (body) json(res, 200, body); else json(res, 404, apiError('not_found', 'no such formal view'));
    } else if (req.method === 'GET' && /^\/api\/v1\/projects\/[^/]+\/paths$/.test(req.url.split('?')[0])) {
      // the repo tree: state.paths(project, prefix) answers a body or {status, body}; unset is an empty directory.
      const u = new URL(req.url, 'http://x');
      const read = { project: decodeURIComponent(u.pathname.split('/')[4]), prefix: u.searchParams.get('prefix') || '' };
      state.pathReads.push(read);
      const a = state.paths ? state.paths(read.project, read.prefix) : { entries: [], prefix: read.prefix, truncated: false };
      if (a.status !== undefined && a.body !== undefined) json(res, a.status, a.body); else json(res, 200, a);
    } else if (req.method === 'GET' && req.url.startsWith('/api/v1/verify/runs/')) {
      // a verify evidence file: a 1x1 png, or the text in state.evidence.texts[name].
      const name = decodeURIComponent(req.url.split('?')[0].split('/').pop());
      if (name.endsWith('.png')) { res.writeHead(200, { 'Content-Type': 'image/png' }); res.end(PIXEL); }
      else { res.writeHead(200, { 'Content-Type': 'text/plain' }); res.end((state.evidence.texts || {})[name] || ''); }
    } else if (req.method === 'GET' && /^\/api\/v1\/tasks\/[^/]+\/evidence/.test(req.url)) {
      // state.evidence[id] is the list; a file is a 1x1 png, or the text in state.evidence.texts[name].
      const [, id, rest] = /^\/api\/v1\/tasks\/([^/]+)\/evidence\/?(.*)$/.exec(req.url.split('?')[0]);
      const list = state.evidence[decodeURIComponent(id)];
      if (!rest) json(res, 200, list || { task_id: decodeURIComponent(id), current_head: '', runs: [] });
      else if (rest.endsWith('.png')) { res.writeHead(200, { 'Content-Type': 'image/png' }); res.end(PIXEL); }
      else { res.writeHead(200, { 'Content-Type': 'text/plain' }); res.end((state.evidence.texts || {})[decodeURIComponent(rest.split('/').slice(1).join('/'))] || ''); }
    } else if (req.method === 'GET' && /^\/api\/v1\/tasks\/[^/]+\/live$/.test(req.url.split('?')[0])) {
      // the live view: state.liveStatus 200 opens a stream that liveSend writes to; any other status is refused.
      state.liveOpens++;
      if (state.liveStatus !== 200) { liveChanged(); json(res, state.liveStatus, apiError(state.liveStatus === 503 ? 'busy' : 'conflict', 'live view refused')); return; }
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write(': open\n\n');
      liveViews.add(res);
      liveChanged();
      res.on('close', () => { if (liveViews.delete(res)) state.liveCloses++; liveChanged(); });
    } else if (req.method === 'GET' && req.url.split('?')[0] === '/api/v1/deploy/main') {
      // state.deployMain() answers {status, body}; none is the daemon without self_deploy, a 404.
      state.deployMainReads++;
      const a = state.deployMain && state.deployMain();
      if (a) json(res, a.status, a.body); else json(res, 404, apiError('not_found', 'self-deploy is off: set self_deploy in fanin.yaml and restart fanind'));
    } else if (req.method === 'GET' && req.url.split('?')[0] === '/api/v1/decisions') {
      // state.decisions are the log's rows (any order); GET filters them like the daemon and pages them newest first. A
      // state.decisionsAnswer() that returns {status, body} replaces the answer.
      const q = new URL(req.url, 'http://x').searchParams;
      state.decisionReads.push(Object.fromEntries(q));
      const custom = state.decisionsAnswer && state.decisionsAnswer(Object.fromEntries(q));
      if (custom) { json(res, custom.status, custom.body); return; }
      const text = (q.get('q') || '').toLowerCase();
      const all = [...state.decisions].sort((a, b) => Date.parse(b.decided_at) - Date.parse(a.decided_at))
        .filter((d) => (!q.get('project') || d.project === q.get('project')) && (!q.get('state') || d.state === q.get('state'))
          && (!text || [d.question, (d.options[d.chosen - 1] || {}).label, d.task_id].some((v) => (v || '').toLowerCase().includes(text))));
      const from = Number(q.get('before') || 0);
      const limit = Number(q.get('limit') || 50);
      const rows = all.slice(from, from + limit);
      json(res, 200, { decisions: rows, total: all.length, ...(from + limit < all.length ? { next_before: String(from + limit) } : {}) });
    } else if (req.method === 'GET' && req.url.startsWith('/api/v1/tasks/')) {
      const id = decodeURIComponent(req.url.slice('/api/v1/tasks/'.length).split('?')[0]);
      state.taskReads.push(id);
      const snap = state.snapshot();
      const open = snap.tasks.find((t) => t.id === id);
      const detail = state.details[id] || (open && { task: open, runs: snap.runs.filter((r) => r.task_id === id), questions: [], verdicts: [], events: state.events[id] || [] });
      if (detail) json(res, 200, { runs: [], questions: [], verdicts: [], events: [], ...detail });
      else json(res, 404, apiError('not_found', `no task "${id}"; GET /api/v1/tasks lists the open ones`));
    } else if (req.method === 'GET' && req.url.startsWith('/api/v1/stats/')) {
      const u = new URL(req.url, 'http://x');
      const entry = { route: u.pathname.slice('/api/v1/stats/'.length), params: Object.fromEntries(u.searchParams), projects: u.searchParams.getAll('project') };
      statsReads.push(entry);
      const answer = entry.route === 'view' ? statsView(state.stats, entry.params, entry.projects) : state.stats(entry.route, entry.params, entry.projects);
      Promise.resolve(answer).then((a) => {
        if (a && a.status !== undefined && a.body !== undefined) json(res, a.status, a.body);
        else json(res, 200, a);
      });
    } else if (req.method === 'GET' && req.url.split('?')[0] === '/api/v1/queue') {
      queueReads.push(req.url);
      const a = state.queue();
      if (a && a.status !== undefined && a.body !== undefined) json(res, a.status, a.body);
      else json(res, 200, a);
    } else if (req.url === '/api/v1/whoami') {
      state.whoamiCalls++;
      const user = typeof state.whoami === 'function' ? state.whoami() : state.whoami;
      json(res, 200, user || {});
    } else if (req.url.startsWith('/api/v1/events')) {
      if (state.eventsStatus !== 200) { res.writeHead(state.eventsStatus); res.end(); return; }
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write(': open\n\n');
      const q = new URL(req.url, 'http://x').searchParams;
      state.streamReqs.push({ task: q.get('task') || '', after: q.get('after') || '', lastEventId: req.headers['last-event-id'] || '' });
      streams.add(res);
      res.fanTask = q.get('task') || '';
      res.on('close', () => streams.delete(res));
    } else if (req.method === 'POST' || req.method === 'PATCH') {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        const entry = { url: req.url, body: body ? JSON.parse(body) : null };
        Object.defineProperty(entry, 'auth', { value: req.headers.authorization || '' }); // not enumerable: tests compare {url, body}
        Object.defineProperty(entry, 'method', { value: req.method });
        posts.push(entry);
        // state.command may answer a promise, so a test holds a request open until it settles.
        Promise.resolve(!state.signedIn && req.url.startsWith('/api/v1/') ? { status: 401, body: unauthorized } : state.command ? state.command(entry) : null).then((answer) => {
          if (answer && answer.raw !== undefined) { res.writeHead(answer.status, { 'Content-Type': 'text/html' }); res.end(answer.raw); return; }
          json(res, answer ? answer.status : 200, answer ? answer.body : { status: 'ok' });
        });
      });
    } else {
      const file = path.join(WEB, req.url === '/' ? 'index.html' : req.url.split('?')[0]);
      if (!file.startsWith(WEB) || !fs.existsSync(file)) { res.writeHead(404); res.end(); return; }
      res.writeHead(200, { 'Content-Type': TYPES[path.extname(file)] || 'application/octet-stream' });
      res.end(fs.readFileSync(file));
    }
  });
  server.on('connection', (s) => { sockets.add(s); s.on('close', () => sockets.delete(s)); });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const close = () => { for (const s of sockets) s.destroy(); server.close(); };
  const dropStreams = () => { for (const res of streams) res.destroy(); };
  // push sends one event to every open stream that wants it (a task stream only its own task's events).
  const push = (ev) => {
    for (const res of streams) {
      if (res.fanTask && res.fanTask !== ev.task_id) continue;
      res.write(`id: ${ev.seq}\nevent: ${ev.type}\ndata: ${JSON.stringify({ project: 'p', run_id: '', detail: '', at: new Date().toISOString(), ...ev })}\n\n`);
    }
  };
  // beat sends a heartbeat to every open stream, as fanind does on an idle one.
  const beat = () => { for (const res of streams) res.write(`event: ${STREAM.heartbeat_event}\ndata:\n\n`); };
  // liveSend writes one frame to every open live view; liveEnd closes them from the server side.
  const liveSend = (event, data) => { for (const res of liveViews) res.write(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`); };
  const liveEnd = () => { for (const res of liveViews) { liveViews.delete(res); res.end(); } };
  const liveOpen = () => liveViews.size;
  // liveUntil resolves once cond() holds, checked now and on every live view open or close.
  const liveUntil = (cond) => new Promise((resolve) => { if (cond()) resolve(); else liveWaits.push({ cond, resolve }); });
  return { base: `http://127.0.0.1:${server.address().port}`, posts, logins, statsReads, queueReads, state, close, dropStreams, push, beat, liveSend, liveEnd, liveOpen, liveUntil };
}

// openPage opens base + hash in a fresh context and waits for ready. The page's errors collect
// in errors; clock installs the fake clock before the page loads; context options (viewport, hasTouch, isMobile)
// pass through. Every request of the page names its client, so the fixture's error switch answers this page only.
async function openPage(browser, base, { hash = '', ready = '#main > *', viewport = { width: 1280, height: 700 }, clock = false, ...ctx } = {}) {
  const client = crypto.randomUUID();
  const context = await browser.newContext({ viewport, reducedMotion: 'reduce', extraHTTPHeaders: { [CLIENT_HEADER]: client }, ...ctx });
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  // timers and Date.now are the test's: page.clock.runFor(ms) moves them; a Date or number as clock also sets the time
  if (clock) await page.clock.install(clock === true ? {} : { time: clock });
  await page.goto(base + '/' + hash);
  if (ready) await page.waitForSelector(ready);
  return { context, page, errors, client };
}

// withPage opens a page, runs fn and always closes the context.
async function withPage(browser, base, opts, fn) {
  const opened = await openPage(browser, base, opts);
  try { return await fn(opened); } finally { await opened.context.close(); }
}

// openNeeds follows the header link to the Needs you page and waits for its first card or end state.
async function openNeeds(page) {
  await page.locator('#needs-btn').click();
  await page.locator('#review .rcard, #review .rend').first().waitFor();
}

// reviewTo opens the review pass on desktop and steps to the card that shows text.
async function reviewTo(page, text) {
  await openNeeds(page);
  const card = page.locator('#review .rcard');
  await card.waitFor();
  for (let i = 0; i < 40 && !(await card.innerText()).includes(text); i++) await page.locator('#review .rnext').click();
  return card;
}

// fixtureBase is the render fixture server the browser tests that need real API answers run against.
const fixtureBase = () => (process.env.FIXTURE_BASE || 'http://127.0.0.1:7421').replace(/\/$/, '');

// armNextAnswer makes the fixture answer the next owner command of client (a page of openPage) with stale, 409 or 503.
async function armNextAnswer(answer, client, base = fixtureBase()) {
  const query = new URLSearchParams({ answer, [CLIENT_PARAM]: client });
  const resp = await fetch(`${base}${NEXT_ANSWER_PATH}?${query}`, { method: 'POST' });
  if (resp.status !== 204) throw new Error(`arming ${answer} answered ${resp.status}; is the fixture server current?`);
}

// contrastOf is the WCAG contrast of the element's text colour against the first opaque background up its ancestors.
const contrastOf = (page, sel) => page.locator(sel).first().evaluate((n) => {
  const rgb = (c) => c.match(/[\d.]+/g).map(Number);
  const lum = ([r, g, b]) => [r, g, b].map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }).reduce((a, v, i) => a + v * [0.2126, 0.7152, 0.0722][i], 0);
  let bg = n;
  while (bg && (rgb(getComputedStyle(bg).backgroundColor)[3] ?? 1) === 0) bg = bg.parentElement;
  const [a, b] = [lum(rgb(getComputedStyle(n).color)), lum(rgb(bg ? getComputedStyle(bg).backgroundColor : 'rgb(255,255,255)'))];
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
});

module.exports = {
  WEB, TYPES, T0, NEXT_ANSWER_PATH, STREAM, EVENT_TYPES_PATH, CLIENT_HEADER, CLIENT_PARAM,
  apiError, at, task, redGateTasks, statsSummary, statsBreakdown, statsCost, statsTasks, statsHealth, emptyStats, question, emptyBoard, snapshotOf, largeSnapshot, startDaemon, openPage, withPage, openNeeds, reviewTo, fixtureBase, armNextAnswer, contrastOf,
};
