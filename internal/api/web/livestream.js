// livestream wires the board's event stream to the lists the snapshot's `stream` names (SCENARIOS UI-R28): a refresh
// type reads the snapshot, a heartbeat only proves the stream alive, and two missed heartbeats mark it stale.

// HEARTBEAT_MISSES is how many heartbeat intervals may pass without a beat before the stream counts as stale.
export const HEARTBEAT_MISSES = 2;

// liveStream listens on es; after(ms, fn) is the clock and returns a cancel function. onRefresh(type) runs for each
// refresh event, onStale once when the beats stop. listen(info) takes a snapshot's stream section and may run again.
export function liveStream(es, { after, onRefresh, onStale }) {
  const listened = new Set();
  let beatMs = -1;
  let cancel = null;
  let stopped = false;
  const disarm = () => { if (cancel) cancel(); cancel = null; };
  const arm = () => {
    disarm();
    if (stopped || beatMs <= 0) return;
    cancel = after(beatMs * HEARTBEAT_MISSES, () => { cancel = null; onStale(); });
  };
  const on = (type, fn) => {
    if (listened.has(type)) return;
    listened.add(type);
    es.addEventListener(type, fn);
  };
  return {
    listen(info) {
      if (!info) return;
      const ms = info.heartbeat_ms || 0;
      if (info.heartbeat_event) on(info.heartbeat_event, arm);
      for (const type of info.refresh_types || []) on(type, () => { arm(); onRefresh(type); });
      // A snapshot read is no beat: the watchdog starts with the first list and restarts only for a new interval.
      if (ms !== beatMs) { beatMs = ms; arm(); }
    },
    stop() { stopped = true; disarm(); },
  };
}
