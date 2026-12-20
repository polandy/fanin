'use strict';
// SCENARIOS UI-R46, UI-R47: the Stats filter without a browser: the URL, the read parameters of each range, the
// calendar days and the project set.
const test = require('node:test');
const assert = require('node:assert');
let R;
test.before(async () => {
  process.env.TZ = 'Europe/Zurich';
  R = await import('../../internal/api/web/statsrange.js');
});

const PROJECTS = ['p', 'q', 'z'];
// now is 20 Dec 2026, 22:00 in Zurich (UTC+1).
const now = () => new Date(2026, 11, 20, 22, 0);
const q = (s) => new URLSearchParams(s);
const pairs = (f, dataFrom = null, tz = 'Europe/Zurich') => R.apiParams(f, now(), dataFrom, tz);

test('UI-R46 parseFilter reads range, days and projects; anything unknown falls back', () => {
  assert.deepStrictEqual(R.parseFilter(q(''), PROJECTS, now()), { range: '24h', from: null, to: null, projects: [] });
  assert.deepStrictEqual(R.parseFilter(q('range=month'), PROJECTS, now()).range, 'month');
  assert.deepStrictEqual(R.parseFilter(q('range=2d'), PROJECTS, now()).range, '2d', 'the old ranges stay valid in the URL');
  assert.deepStrictEqual(R.parseFilter(q('range=1y'), PROJECTS, now()).range, '24h');
  assert.deepStrictEqual(R.parseFilter(q('from=2026-11-03&to=2026-11-20'), PROJECTS, now()),
    { range: 'custom', from: '2026-11-03', to: '2026-11-20', projects: [] });
  assert.deepStrictEqual(R.parseFilter(q('from=2026-11-20&to=2026-11-03'), PROJECTS, now()).from, '2026-11-03', 'swapped days are put in order');
  assert.deepStrictEqual(R.parseFilter(q('from=2026-12-01&to=2027-01-05'), PROJECTS, now()).to, '2026-12-20', 'a day after today is today');
  assert.deepStrictEqual(R.parseFilter(q('from=2026-02-31&to=2026-03-01'), PROJECTS, now()).range, '24h', 'no such day');
  assert.deepStrictEqual(R.parseFilter(q('from=2026-12-01'), PROJECTS, now()), { range: 'custom', from: '2026-12-01', to: '2026-12-20', projects: [] });
  assert.deepStrictEqual(R.parseFilter(q('project=z&project=p&project=nope&project=p'), PROJECTS, now()).projects, ['p', 'z'],
    'config order, unknown and repeated names dropped');
  assert.deepStrictEqual(R.parseFilter(q('project=p&project=q&project=z'), PROJECTS, now()).projects, [], 'every project is all');
});

test('UI-R46 filterQuery writes what parseFilter reads', () => {
  for (const s of ['range=7d', 'range=month&project=q', 'from=2026-11-03&to=2026-11-20&project=p&project=z']) {
    assert.strictEqual(R.filterQuery(R.parseFilter(q(s), PROJECTS, now())), s);
  }
});

test('UI-R46 rolling ranges send range, calendar ones whole local days as instants, tz only when not UTC', () => {
  const f = (range, extra = {}) => ({ range, from: null, to: null, projects: [], ...extra });
  assert.deepStrictEqual(pairs(f('7d')), [['range', '7d'], ['tz', 'Europe/Zurich']]);
  assert.deepStrictEqual(pairs(f('24h'), null, 'UTC'), [['range', '24h']]);
  assert.deepStrictEqual(pairs(f('month')), [['from', '2026-12-01T00:00:00+01:00'], ['tz', 'Europe/Zurich']], 'this month ends now');
  assert.deepStrictEqual(pairs(f('lastmonth')), [['from', '2026-11-01T00:00:00+01:00'], ['to', '2026-12-01T00:00:00+01:00'], ['tz', 'Europe/Zurich']]);
  assert.deepStrictEqual(pairs(f('custom', { from: '2026-10-20', to: '2026-11-03' })),
    [['from', '2026-10-20T00:00:00+02:00'], ['to', '2026-11-04T00:00:00+01:00'], ['tz', 'Europe/Zurich']], 'summer time, then winter time, to inclusive');
  assert.deepStrictEqual(pairs(f('custom', { from: '2026-12-19', to: '2026-12-20' })),
    [['from', '2026-12-19T00:00:00+01:00'], ['tz', 'Europe/Zurich']], 'a range that ends today ends now');
  assert.deepStrictEqual(pairs(f('all'), new Date('2026-11-05T10:00:00Z')), [['from', '2026-11-05T00:00:00+01:00'], ['tz', 'Europe/Zurich']]);
  assert.deepStrictEqual(pairs(f('all'))[0], ['from', '2025-11-15T00:00:00+01:00'], 'without data_from All reaches back 400 days');
  assert.deepStrictEqual(pairs(f('7d', { projects: ['p', 'z'] })), [['range', '7d'], ['tz', 'Europe/Zurich'], ['project', 'p'], ['project', 'z']]);
});

test('UI-R46 the window start, clipping and the labels', () => {
  const f = (range, extra = {}) => ({ range, from: null, to: null, projects: [], ...extra });
  assert.strictEqual(R.windowStart(f('custom', { from: '2026-11-03', to: '2026-11-20' }), now(), null).getTime(), new Date(2026, 10, 3).getTime());
  assert.strictEqual(R.windowStart(f('7d'), now(), null).getTime(), now().getTime() - 7 * 864e5);
  assert.strictEqual(R.clipped(f('30d'), now(), new Date(2026, 11, 1)), true);
  assert.strictEqual(R.clipped(f('7d'), now(), new Date(2026, 11, 1)), false);
  assert.strictEqual(R.clipped(f('all'), now(), new Date(2026, 11, 1)), false, 'All starts at the data');
  assert.strictEqual(R.clipped(f('30d'), now(), null), false, 'unknown data_from clips nothing');
  assert.strictEqual(R.rangeLabel(f('custom', { from: '2026-11-03', to: '2026-11-20' })), '3 Nov – 20 Nov 2026');
  assert.strictEqual(R.rangeLabel(f('custom', { from: '2025-12-30', to: '2026-01-02' })), '30 Dec 2025 – 2 Jan 2026');
  assert.strictEqual(R.rangeLabel(f('month')), 'This month');
  assert.strictEqual(R.rangeLabel(f('7d')), '7d');
  assert.strictEqual(R.rangeWords(f('7d')), 'the last 7 days');
  assert.strictEqual(R.rangeWords(f('today')), 'today');
  assert.strictEqual(R.rangeWords(f('lastmonth')), 'last month');
  assert.strictEqual(R.rangeWords(f('custom', { from: '2026-11-03', to: '2026-11-20' })), '3 Nov – 20 Nov 2026');
});

test('UI-R46 the calendar: Monday first, days before the data and after today disabled', () => {
  const m = R.monthGrid(new Date(2026, 11, 1), now(), new Date(2026, 11, 3));
  assert.strictEqual(m.title, 'December 2026');
  assert.strictEqual(m.blanks, 1, '1 Dec 2026 is a Tuesday');
  assert.strictEqual(m.days.length, 31);
  assert.deepStrictEqual(m.days.slice(0, 3).map((d) => [d.ymd, d.disabled]), [['2026-12-01', true], ['2026-12-02', true], ['2026-12-03', false]]);
  assert.deepStrictEqual([m.days[19].disabled, m.days[20].disabled, m.days[19].today], [false, true, true]);
  assert.strictEqual(R.monthGrid(new Date(2026, 1, 1), now(), null).days.length, 28);
  assert.deepStrictEqual(R.orderDays('2026-11-20', '2026-11-03'), ['2026-11-03', '2026-11-20']);
  assert.strictEqual(R.dayCount('2026-11-03', '2026-11-20'), 18);
  assert.strictEqual(R.dayCount('2026-10-20', '2026-11-03'), 15, 'a DST change keeps whole days');
});

test('UI-R47 toggleProject: one tick from All picks it, the last one stays, every project is All', () => {
  assert.deepStrictEqual(R.toggleProject([], 'q', PROJECTS), ['q']);
  assert.deepStrictEqual(R.toggleProject(['q'], 'p', PROJECTS), ['p', 'q']);
  assert.deepStrictEqual(R.toggleProject(['p', 'q'], 'p', PROJECTS), ['q']);
  assert.deepStrictEqual(R.toggleProject(['q'], 'q', PROJECTS), ['q'], 'the last ticked project cannot be cleared');
  assert.deepStrictEqual(R.toggleProject(['p', 'q'], 'z', PROJECTS), [], 'all three is All');
  assert.strictEqual(R.projectsLabel([]), 'All projects');
  assert.strictEqual(R.projectsLabel(['q']), 'q');
  assert.strictEqual(R.projectsLabel(['p', 'q']), '2 projects');
});
