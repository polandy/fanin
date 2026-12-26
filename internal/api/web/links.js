import { el } from './app.js';
// Typed links of a question and a task as buttons (docs/dev/spec/ui.md "Typed links (D46)").

const NEW_TAB = ' (opens in a new tab)';
const opened = new Set();

// linkButtons is the row of buttons for links, or null without a drawable link. primaryMockup is the id of a mockup
// question: its first mockup link is primary until pressed once in this page session.
export function linkButtons(links, { primaryMockup } = {}) {
  const list = (links || []).filter((l) => l && l.url);
  if (!list.length) return null;
  const first = primaryMockup ? list.find((l) => l.kind === 'mockup') : null;
  const seen = () => opened.has(primaryMockup);
  const note = first ? el('span', { class: 'links-note' }) : null;
  const paint = (a) => { a.classList.toggle('primary', !seen()); note.className = 'links-note' + (seen() ? ' opened' : ' muted'); note.textContent = seen() ? 'opened' : 'Look at it first.'; };
  const buttons = list.map((l) => {
    const a = el('a', { class: 'btn', href: l.url, target: '_blank', rel: 'noopener', 'aria-label': l.label + NEW_TAB }, l.label + ' ↗');
    if (l === first) {
      a.addEventListener('click', () => { opened.add(primaryMockup); paint(a); });
      paint(a);
    }
    return a;
  });
  return el('div', { class: 'links' }, ...buttons, note);
}
