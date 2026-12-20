// The Stats filter as data (docs/dev/spec/ui.md "Stats", SCENARIOS UI-R46, UI-R47): the range and project set of the
// URL, the read parameters of each range, the calendar days and the project ticks. No DOM, so it is tested in node.

// ROLLING are the ranges the daemon knows by name; they end now.
export const ROLLING = ['today', '1h', '12h', '24h', '2d', '7d', '30d', '90d'];
// CALENDAR are whole local days the browser turns into from/to.
const CALENDAR = ['month', 'lastmonth', 'all'];
export const CUSTOM = 'custom';
export const DEFAULT_RANGE = '24h';
// PRESETS are the chips of the range control, in order.
export const PRESETS = [['today', 'Today'], ['24h', '24h'], ['7d', '7d'], ['30d', '30d'], ['month', 'This month'],
  ['lastmonth', 'Last month'], ['90d', '90d'], ['all', 'All']];
// PHONE_QUICK are the presets that keep a button of their own on the phone; the rest sit behind More.
export const PHONE_QUICK = ['24h', '7d', '30d'];
// ALL_DAYS is how far All reaches back before the first answer names data_from: the task facts' retention.
const ALL_DAYS = 400;
const DAY_MS = 864e5;
const MINUTES_PER_HOUR = 60;
const UTC = 'UTC';
const YMD = /^(\d{4})-(\d{2})-(\d{2})$/;
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const MONTHS_LONG = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October',
  'November', 'December'];
const WORDS = { today: 'today', month: 'this month', lastmonth: 'last month', all: 'all recorded time' };
const LABELS = Object.fromEntries(PRESETS);

const pad = (n) => String(n).padStart(2, '0');
// ymd is the local day of d as YYYY-MM-DD.
export const ymd = (d) => d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate());
const startOfDay = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate());
const addDays = (d, n) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);

// parseYmd is the local midnight of a YYYY-MM-DD day, null for anything else (also 31 Feb).
export function parseYmd(s) {
  const m = YMD.exec(s || '');
  if (!m) return null;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  return ymd(d) === s ? d : null;
}

// isoLocal is d as an RFC 3339 instant with the browser's offset, e.g. 2026-12-01T00:00:00+01:00.
export function isoLocal(d) {
  const off = -d.getTimezoneOffset();
  const sign = off < 0 ? '-' : '+';
  const a = Math.abs(off);
  return ymd(d) + 'T' + pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds()) +
    sign + pad(Math.floor(a / MINUTES_PER_HOUR)) + ':' + pad(a % MINUTES_PER_HOUR);
}

// orderDays puts two YYYY-MM-DD days in order.
export const orderDays = (a, b) => (a <= b ? [a, b] : [b, a]);
// dayCount is the number of days from a to b, both included.
export const dayCount = (a, b) => Math.round((parseYmd(b) - parseYmd(a)) / DAY_MS) + 1;

// parseFilter is the filter of the URL query: a known range, or from/to days (custom), and the project set in config
// order; every configured project is the same as none (all). Anything unknown falls back to the default.
export function parseFilter(query, projects, now) {
  const set = projects.filter((p) => query.getAll('project').includes(p));
  const out = { range: DEFAULT_RANGE, from: null, to: null, projects: set.length === projects.length ? [] : set };
  const today = ymd(now);
  if (query.get('from')) {
    const to = query.get('to') || today;
    if (!parseYmd(query.get('from')) || !parseYmd(to)) return out;
    const [a, b] = orderDays(query.get('from'), to);
    return { ...out, range: CUSTOM, from: a, to: b > today ? today : b };
  }
  const r = query.get('range');
  if (ROLLING.includes(r) || CALENDAR.includes(r)) out.range = r;
  return out;
}

// filterQuery is the URL query of a filter: range or from/to, then each project.
export function filterQuery(f) {
  const p = new URLSearchParams(f.range === CUSTOM ? { from: f.from, to: f.to } : { range: f.range });
  for (const name of f.projects) p.append('project', name);
  return p.toString();
}

// dayWindow is the local days of a calendar range: from and the end (exclusive), null for a rolling one.
function dayWindow(f, now, dataFrom) {
  const today = startOfDay(now);
  if (f.range === 'month') return [new Date(now.getFullYear(), now.getMonth(), 1), null];
  if (f.range === 'lastmonth') return [new Date(now.getFullYear(), now.getMonth() - 1, 1), new Date(now.getFullYear(), now.getMonth(), 1)];
  if (f.range === 'all') return [dataFrom ? startOfDay(dataFrom) : addDays(today, -ALL_DAYS), null];
  if (f.range === CUSTOM) return [parseYmd(f.from), addDays(parseYmd(f.to), 1)];
  return null;
}

const ROLLING_MS = { '1h': 36e5, '12h': 12 * 36e5, '24h': DAY_MS, '2d': 2 * DAY_MS, '7d': 7 * DAY_MS, '30d': 30 * DAY_MS, '90d': 90 * DAY_MS };

// windowStart is where the filter's window starts.
export function windowStart(f, now, dataFrom) {
  const days = dayWindow(f, now, dataFrom);
  if (days) return days[0];
  if (f.range === 'today') return startOfDay(now);
  return new Date(now.getTime() - ROLLING_MS[f.range]);
}

// clipped is true when the window starts before the first recorded day, so the view says so; All starts there.
export const clipped = (f, now, dataFrom) => !!dataFrom && f.range !== 'all' && windowStart(f, now, dataFrom) < startOfDay(dataFrom);

// apiParams is the read parameters of a filter as pairs: range, or from and (unless it is in the future) to; tz unless
// the browser runs in UTC, the daemon's default; then each project.
export function apiParams(f, now, dataFrom, tz) {
  const out = [];
  const days = dayWindow(f, now, dataFrom);
  if (!days) out.push(['range', f.range]);
  else {
    out.push(['from', isoLocal(days[0])]);
    if (days[1] && days[1] < now) out.push(['to', isoLocal(days[1])]);
  }
  if (tz && tz !== UTC) out.push(['tz', tz]);
  for (const p of f.projects) out.push(['project', p]);
  return out;
}

const fmtDay = (d, year) => d.getDate() + ' ' + MONTHS[d.getMonth()] + (year ? ' ' + d.getFullYear() : '');
// dayRange is "3 Nov – 20 Nov 2026", with both years when they differ.
export function dayRange(a, b) {
  const x = parseYmd(a);
  const y = parseYmd(b);
  return fmtDay(x, x.getFullYear() !== y.getFullYear()) + ' – ' + fmtDay(y, true);
}

// rangeLabel names a filter's range on a button.
export const rangeLabel = (f) => (f.range === CUSTOM ? dayRange(f.from, f.to) : LABELS[f.range] || f.range);

// rangeWords names a filter's range in a sentence: "the last 7 days", "this month".
export function rangeWords(f) {
  if (f.range === CUSTOM) return dayRange(f.from, f.to);
  return WORDS[f.range] || 'the last ' + f.range.replace(/(\d+)h$/, '$1 hours').replace(/(\d+)d$/, '$1 days');
}

// monthGrid is one calendar month: its title, the blanks before the 1st (weeks start on Monday) and each day with
// whether it is today or out of reach (before the first recorded day, after today).
export function monthGrid(month, now, dataFrom) {
  const first = new Date(month.getFullYear(), month.getMonth(), 1);
  const count = new Date(month.getFullYear(), month.getMonth() + 1, 0).getDate();
  const today = ymd(now);
  const lo = dataFrom ? ymd(dataFrom) : null;
  const days = Array.from({ length: count }, (_, i) => {
    const d = ymd(addDays(first, i));
    return { ymd: d, day: i + 1, today: d === today, disabled: d > today || (lo != null && d < lo) };
  });
  return { title: MONTHS_LONG[first.getMonth()] + ' ' + first.getFullYear(), blanks: (first.getDay() + 6) % 7, days };
}

// monthOf is the first of the month of a YYYY-MM-DD day, moved by n months.
export const monthOf = (day, n = 0) => {
  const d = parseYmd(day);
  return new Date(d.getFullYear(), d.getMonth() + n, 1);
};

// toggleProject ticks or clears p: from All a tick picks p alone, the last ticked project stays, and every project
// ticked is All again.
export function toggleProject(set, p, projects) {
  if (!set.length) return [p];
  if (set.includes(p)) return set.length === 1 ? set : set.filter((x) => x !== p);
  const next = projects.filter((x) => set.includes(x) || x === p);
  return next.length === projects.length ? [] : next;
}

// projectsLabel names a project set on its button.
export const projectsLabel = (set) => (!set.length ? 'All projects' : set.length === 1 ? set[0] : set.length + ' projects');
