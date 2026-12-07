// The first-load splash: a state machine over #splash[data-phase] (docs/dev/spec/web-splash.md).
export const SPLASH_SHOW_MS = 120;
export const SPLASH_OUTRO_MAX_MS = 1200;
export const SPLASH_WAIT_MAX_MS = 3000;
export const SPLASH_EVENT = 'fanin:splash';
const PHASE = { wait: 'wait', settle: 'settle', done: 'done' };

// realClock is the page's clock; after returns a function that cancels the timer.
export const realClock = {
  now: () => performance.now(),
  after: (ms, fn) => { const id = setTimeout(fn, ms); return () => clearTimeout(id); },
};

// createSplash drives root; main gets aria-busy when a hanging snapshot hands over to the plain loading state.
export function createSplash({ root, main, clock, reducedMotion }) {
  let phase = '';
  let t0 = 0;
  let timers = [];
  const set = (p) => {
    phase = p;
    root.dataset.phase = p;
    root.dispatchEvent(new CustomEvent(SPLASH_EVENT, { bubbles: true, detail: { phase: p } }));
  };
  const done = () => {
    if (phase === PHASE.done) return;
    timers.forEach((cancel) => cancel());
    timers = [];
    set(PHASE.done);
  };
  return {
    start() {
      t0 = clock.now();
      set(PHASE.wait);
      timers.push(clock.after(SPLASH_WAIT_MAX_MS, () => {
        if (phase !== PHASE.wait) return;
        main.setAttribute('aria-busy', 'true');
        done();
      }));
    },
    snapshot() {
      if (phase !== PHASE.wait) return;
      if (clock.now() - t0 < SPLASH_SHOW_MS || reducedMotion.matches) { done(); return; }
      set(PHASE.settle);
      root.addEventListener('animationend', (e) => { if (e.target === root) done(); });
      timers.push(clock.after(SPLASH_OUTRO_MAX_MS, done));
    },
    error: done,
    skip: done,
  };
}
