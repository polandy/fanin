import { Pipeline } from './pipeline.js';
import { el, snap } from './app.js';
import { ageText } from './confirm.js';
// Times the owner reads: relative in the text, the absolute value as the tooltip.

// NO_PROJECTS is the empty state of a snapshot without projects.
export const NO_PROJECTS = 'No projects are configured. Add one to the daemon config and reload it.';

// absTime is the full local date and time of iso.
export const absTime = (iso) => new Date(iso).toLocaleString();

// timeEl is a <time> element: "3 h ago" with the absolute time as title; empty text when iso is unknown.
export function timeEl(iso) {
  return el('time', { datetime: iso, title: absTime(iso) }, Pipeline.agoLabel(iso, Date.now()));
}

const MIN_MS = 60000;
const MS_PER_SECOND = 1000;

// spanLabel is a duration as "45 m", "3 h 5 m" or "2 d 4 h".
function spanLabel(ms) {
  const m = Math.max(0, Math.floor(ms / MIN_MS));
  if (m < 60) return m + ' m';
  if (m < 1440) return Math.floor(m / 60) + ' h ' + (m % 60) + ' m';
  return Math.floor(m / 1440) + ' d ' + Math.floor((m % 1440) / 60) + ' h';
}

// pauseText says how long a project has been paused and when it resumes by itself; empty when unpaused.
export function pauseText(info, now = Date.now()) {
  if (!info.paused) return '';
  let text = 'paused';
  if (info.paused_since) text += ' ' + spanLabel(now - Date.parse(info.paused_since));
  if (info.resume_at) text += ', resumes ' + absTime(info.resume_at);
  return text;
}

// stateAge is how long task t has been in its state, "3h", or "over 3h" in the warn colour past the project's budget
// for that state, as a <time> with the absolute time as title; null while the task has no state_since.
export function stateAge(t) {
  if (!t.state_since) return null;
  const info = ((snap && snap.project_info) || []).find((p) => p.name === t.project);
  const budget = info && info.state_budgets && info.state_budgets[t.state];
  const over = Boolean(budget) && Date.now() - Date.parse(t.state_since) > budget * MS_PER_SECOND;
  return el('time', { class: over ? 'state-age over warn-text' : 'state-age', datetime: t.state_since, title: absTime(t.state_since) },
    (over ? 'over ' : '') + ageText(t.state_since));
}
