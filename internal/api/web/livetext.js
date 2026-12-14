// livetext holds the live view's pure parts (SCENARIOS UI-R29): the event-stream parser over a fetch body, the line
// tint of the terminal and the elapsed time. No DOM, so `make ui-unit` imports it directly.

const LT_SECOND_MS = 1000;
const LT_MINUTE_S = 60;
const LT_HOUR_MIN = 60;

// sseFrames splits buf at blank lines into {event, data} frames; rest is the unfinished tail. Comments are dropped.
export function sseFrames(buf) {
  const parts = buf.replace(/\r\n/g, '\n').split('\n\n');
  const rest = parts.pop();
  const frames = [];
  for (const part of parts) {
    let event = 'message';
    const data = [];
    for (const line of part.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim();
      else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''));
    }
    if (part.split('\n').some((l) => l.startsWith('event:') || l.startsWith('data:'))) frames.push({ event, data: data.join('\n') });
  }
  return { frames, rest };
}

const LT_KINDS = [
  ['tool', /^\s*[⏺●]/],
  ['think', /^\s*([✻✽✶✳✢∴]|Thinking)/],
  ['add', /^(\s*\d+\s+\+|\+(?![+\s]))/],
  ['del', /^(\s*\d+\s+-|-(?![-\s]))/],
];

// lineKind is the tint of one terminal line: tool, think, add, del, or '' for plain text.
export function lineKind(line) {
  const hit = LT_KINDS.find(([, re]) => re.test(line));
  return hit ? hit[0] : '';
}

// liveElapsed is a span as '42 s', '38 min' or '2 h 5 min'.
export function liveElapsed(ms) {
  const s = Math.max(0, Math.floor(ms / LT_SECOND_MS));
  if (s < LT_MINUTE_S) return s + ' s';
  const min = Math.floor(s / LT_MINUTE_S);
  if (min < 2 * LT_HOUR_MIN) return min + ' min';
  return Math.floor(min / LT_HOUR_MIN) + ' h ' + (min % LT_HOUR_MIN) + ' min';
}
