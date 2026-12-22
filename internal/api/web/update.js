// The update banner (docs/dev/spec/ui.md "Update banner"): offers a reload when the daemon's build is not the page's.
const CHECK_MS = 60 * 1000;
// UNKNOWN_COMMIT is version.CommitUnknown: a build that cannot be told apart from another one.
const UNKNOWN_COMMIT = 'unknown';

// buildWatch returns the check the app calls freely: it reads url at most once a minute while the tab is visible.
export function buildWatch(url) {
  const banner = document.getElementById('update');
  const footer = document.getElementById('build-id');
  let loaded = '';
  let offered = '';
  let dismissed = '';
  let askedAt = -Infinity;
  let checks = 0;

  const paint = () => {
    const hide = !offered || offered === loaded || offered === dismissed;
    // Focus never stays on a hidden button (design concept, Interaction).
    if (hide && banner.contains(document.activeElement)) document.getElementById('main').focus();
    banner.hidden = hide;
  };
  document.getElementById('update-reload').addEventListener('click', () => location.reload());
  document.getElementById('update-dismiss').addEventListener('click', () => { dismissed = offered; paint(); });

  async function read() {
    try {
      const resp = await fetch(url);
      if (!resp.ok) return;
      const h = await resp.json();
      if (!footer.textContent) footer.textContent = 'build ' + h.version + ' ' + h.commit;
      if (!h.commit || h.commit === UNKNOWN_COMMIT) return;
      offered = h.version + ' ' + h.commit;
      loaded = loaded || offered;
      paint();
    } catch (e) { /* the next check reads again */ }
  }

  return async () => {
    // The read at load runs in a hidden tab too: it names the build of this page.
    if (askedAt !== -Infinity && document.visibilityState !== 'visible') return;
    if (Date.now() - askedAt < CHECK_MS) return;
    askedAt = Date.now();
    await read();
    // data-checks counts the finished reads, so a test can tell "no banner" from "not read yet".
    banner.dataset.checks = String(++checks);
  };
}
