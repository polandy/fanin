// The words of a host's load block (docs/dev/spec/ui.md "Hosts"). The keeper judges; this only prints its fields.
const GIB = 1024 ** 3;
const STATE_ROOM = 'room';
const STATE_FULL = 'full';
const MODE_OBSERVE = 'observe';
const MODE_ENFORCE = 'enforce';
const HOST_UP = 'up';
const CHIPS = {
  room: { key: 'room', text: 'Has room' }, full: { key: 'full', text: 'Full' }, settling: { key: 'settling', text: 'Settling' },
  none: { key: 'none', text: 'No reading' }, down: { key: 'down', text: 'Unreachable' },
};

// chipOf maps the keeper's state, and the host's own health, to a chip; a state it does not know is No reading.
function chipOf(h, l) {
  if (!h.reachable || (h.state && h.state !== HOST_UP)) return CHIPS.down;
  if (l.state === STATE_FULL) return CHIPS.full;
  if (l.state === STATE_ROOM) return l.settling > 0 ? CHIPS.settling : CHIPS.room;
  return CHIPS.none;
}

const gib = (v) => (v / GIB).toFixed(1) + ' GiB';
const pct = (v) => Math.round(v) + ' %';

// numbersOf lists the measures the reading has, each next to its limit; the workers are always there.
function numbersOf(l) {
  const out = [];
  if (l.load_per_core) out.push({ name: 'Load', value: l.load_per_core.value.toFixed(1) + ' per core', limit: 'limit ' + l.load_per_core.limit.toFixed(1) });
  if (l.memory_available_bytes) {
    const p = l.memory_available_percent;
    out.push({ name: 'Memory', value: gib(l.memory_available_bytes.value) + (p ? ', ' + pct(p.value) : ''),
      limit: 'limit ' + gib(l.memory_available_bytes.limit) + (p ? ', ' + pct(p.limit) : '') });
  }
  if (l.disk_free_bytes) out.push({ name: 'Disk', value: gib(l.disk_free_bytes.value) + ' free', limit: 'limit ' + gib(l.disk_free_bytes.limit) });
  out.push({ name: 'Workers', value: l.workers.value + ' of ' + l.workers.limit, limit: 'limit ' + l.workers.limit });
  return out;
}

function ageText(seconds) {
  if (seconds === undefined || seconds === null) return 'No reading yet';
  return 'Reading ' + (seconds < 60 ? Math.round(seconds) + ' s' : Math.floor(seconds / 60) + ' min') + ' old';
}

function heldOf(l, hhmm) {
  const n = (l.held_tasks || []).length;
  if (!n) return null;
  const verb = l.mode === MODE_OBSERVE ? 'Would hold' : 'Holds';
  return { tasks: l.held_tasks, text: verb + ' ' + n + (n === 1 ? ' task' : ' tasks') + (l.held_since ? ' since ' + hhmm(l.held_since) : '') };
}

// loadView is what the Hosts view prints of host h, null while it has no load block (placement.load off).
export function loadView(h, hhmm) {
  const l = h.load;
  if (!l) return null;
  const chip = chipOf(h, l);
  const known = l.state === STATE_ROOM || l.state === STATE_FULL || l.state === 'unknown';
  const sentence = known && l.sentence ? l.sentence : 'No reading: the state "' + l.state + '" is not known to this view';
  return { chip, sentence, numbers: numbersOf(l), held: heldOf(l, hhmm), age: ageText(l.reading_age_seconds) };
}

const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// idleParts splits the daemon's sentence around the first whole-word task ID, null while the host is not idle.
export function idleParts(idle) {
  if (!idle) return null;
  const { sentence, task } = idle;
  const m = task ? new RegExp('(?<![\\w-])' + escapeRe(task) + '(?![\\w-])').exec(sentence) : null;
  return m ? [sentence.slice(0, m.index), task, sentence.slice(m.index + task.length)] : [sentence, '', ''];
}

// queueChip is the chip of a waiting task held by a host, null for a task no host holds. Only enforce holds.
export function queueChip(hosts, taskId) {
  for (const h of hosts || []) {
    const l = h.load;
    if (!l || l.mode !== MODE_ENFORCE || !(l.held_tasks || []).includes(taskId)) continue;
    if (l.state === STATE_ROOM) return null;
    return 'host ' + h.name + ' ' + (l.state === STATE_FULL ? 'full' : CHIPS.none.text.toLowerCase());
  }
  return null;
}

// rankText is the project's rank for display: top, and nothing for normal.
export function rankText(info) {
  return info && info.rank === 'top' ? 'top' : '';
}
