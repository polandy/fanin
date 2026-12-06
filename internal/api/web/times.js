import { Pipeline } from './pipeline.js';
import { el } from './app.js';
// Times the owner reads: relative in the text, the absolute value as the tooltip.

// NO_PROJECTS is the empty state of a snapshot without projects.
export const NO_PROJECTS = 'No projects are configured. Add one to the daemon config and reload it.';

// absTime is the full local date and time of iso.
export const absTime = (iso) => new Date(iso).toLocaleString();

// timeEl is a <time> element: "3 h ago" with the absolute time as title; empty text when iso is unknown.
export function timeEl(iso) {
  return el('time', { datetime: iso, title: absTime(iso) }, Pipeline.agoLabel(iso, Date.now()));
}
