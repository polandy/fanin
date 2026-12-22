// The one render shell (docs/dev/spec/ui.md "Render shell", SCENARIOS UI-R08): every repaint of a view goes through
// renderShell, which gives focus, scroll position and the caret of a form field back by key.

const FIELD = 'textarea[name=text][data-qid]';
const PANE = '.split-detail';
const SEARCH = 'input[type=search]';
// FORM_FIELD are the typed-in fields of the New task form, repainted by its live intake check.
const FORM_FIELD = '#newtask textarea, #newtask input[type=text]';

// stateKey names a control so it survives a repaint: a free-text field by question, a search field by id, an insight item by data-key,
// anything else with an id by that id.
function stateKey(n) {
  if (!n || !n.matches) return null;
  if (n.matches(FIELD)) return { sel: FIELD + '[data-qid="' + CSS.escape(n.dataset.qid) + '"]', field: true };
  if ((n.matches(SEARCH) || n.matches(FORM_FIELD)) && n.id) return { sel: '#' + CSS.escape(n.id), field: true };
  if (n.closest('.insight') && n.dataset.key) return { sel: '.insight .ins[data-key="' + CSS.escape(n.dataset.key) + '"]' };
  if (n.id) return { sel: '#' + CSS.escape(n.id) };
  return null;
}

// captureState is what a repaint must give back: the focused control with its caret and the scroll of the page and the
// task column.
export function captureState() {
  const f = document.activeElement;
  const key = stateKey(f);
  const pane = document.querySelector(PANE);
  return {
    focus: key && { ...key, start: key.field ? f.selectionStart : 0, end: key.field ? f.selectionEnd : 0 },
    y: window.scrollY,
    paneY: pane ? pane.scrollTop : 0,
  };
}

// restoreState gives the captured focus back; with scroll set it gives the scroll back too.
export function restoreState(saved, scroll = true) {
  if (scroll) {
    if (window.scrollY !== saved.y) window.scrollTo(0, saved.y);
    const pane = document.querySelector(PANE);
    if (pane) pane.scrollTop = saved.paneY;
  }
  const want = saved.focus;
  const n = want && document.querySelector(want.sel);
  // A typed-in field always gets focus back; other focus the paint moved on purpose (a heading, an opener) stays.
  const now = document.activeElement;
  if (!n || n === now || (!want.field && now && now !== document.body && now.isConnected)) return;
  n.focus({ preventScroll: true });
  if (want.field) n.setSelectionRange(want.start, want.end);
}

let shellKey = null;

// renderShell runs paint and restores the state of the same route; a new route key starts at its own scroll.
export function renderShell(routeKey, paint) {
  const saved = captureState();
  const same = routeKey === shellKey;
  shellKey = routeKey;
  paint();
  restoreState(saved, same);
}
