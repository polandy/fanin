package sched

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// tableTelemetryBeat is the table the beat rows live in.
const tableTelemetryBeat = "telemetry_beat"

// telemetryRun is the first run of task a1.
const telemetryRun = model.RunID("a1-run-1")

// telemetry writes one telemetry row of run through the store's non-signalling path.
func (h *harness) telemetry(run model.Run, kind model.TelemetryKind) {
	h.t.Helper()
	err := h.st.Quiet(h.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.AddTelemetry(ctx, model.Telemetry{Project: projAlpha, TaskID: run.TaskID, RunID: run.ID, Kind: kind})
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

// usage returns the token_usage telemetry of task id in write order.
func (h *harness) usage(id model.TaskID) []model.TelemetryUsage {
	h.t.Helper()
	rows, err := h.st.TaskTelemetry(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []model.TelemetryUsage
	for _, r := range rows {
		if r.Kind == model.TelemetryTokenUsage && r.Usage != nil {
			out = append(out, *r.Usage)
		}
	}
	return out
}

func (h *harness) telemetryKinds(id model.TaskID) []model.TelemetryKind {
	h.t.Helper()
	rows, err := h.st.TaskBeats(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []model.TelemetryKind
	for _, r := range rows {
		for range r.Beats {
			out = append(out, r.Kind)
		}
	}
	return out
}

func (h *harness) telemetryDaily() []model.TelemetryDaily {
	h.t.Helper()
	rows, err := h.st.TelemetryDaily(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

// loopBarrier returns the beat count read inside the loop goroutine once it ran a posted function. The loop
// may be parked handing h.waiting over, so the barrier posts off the test goroutine and takes that handshake
// until the posted function ran.
func (h *harness) loopBarrier(beats *atomic.Int64) int64 {
	h.t.Helper()
	got, posted := make(chan int64, 1), make(chan bool, 1)
	go func() { posted <- h.s.post(h.t.Context(), func(context.Context) { got <- beats.Load() }) }()
	for {
		select {
		case n := <-got:
			return n
		case ok := <-posted:
			if !ok {
				h.t.Fatal("post: the loop is gone")
			}
		default:
			h.settle()
		}
	}
}

// see SCENARIOS OB-16
func TestTelemetryLiveness(t *testing.T) {
	parallel(t)
	t.Run("OB-16_a_heartbeat_writes_no_event_and_wakes_no_step", func(t *testing.T) {
		var beats atomic.Int64
		h := newHarness(t, testConfig())
		h.beatFn = func() { beats.Add(1) }
		h.start()
		run := h.startOwner("a1")
		h.quiet()
		before := h.loopBarrier(&beats)
		h.until(func() bool { return beats.Load() > before })
		idle := beats.Load()
		seq, err := h.st.LastEventSeq(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		changed := h.st.Changed()
		for _, k := range []model.TelemetryKind{model.TelemetryHeartbeat, model.TelemetryHookProgress,
			model.TelemetryHeartbeat} {
			h.telemetry(run, k)
		}
		select {
		case <-changed:
			t.Fatal("Changed closed by a heartbeat, want no wake")
		default:
		}
		if got := h.loopBarrier(&beats); got != idle {
			t.Errorf("steps after three heartbeats = %d, want %d: a heartbeat wakes no step", got-before, idle-before)
		}
		if got, err := h.st.LastEventSeq(t.Context()); err != nil || got != seq {
			t.Errorf("last event seq = %d, %v; want %d: a heartbeat appends no event", got, err, seq)
		}
		if got := len(h.telemetryKinds("a1")); got != 3 {
			t.Errorf("telemetry rows = %d, want 3", got)
		}
	})

	t.Run("OB-16_a_telemetry_heartbeat_keeps_the_run_from_the_stall_timer", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.advance(stallAfter / 2)
		h.telemetry(run, model.TelemetryHeartbeat)
		h.advance(stallAfter/2 + stallAfter/4)
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if due, ok := h.timers("a1")[TimerStall]; !ok || !due.After(h.clk.Now()) {
			t.Errorf("stall timer = %v (armed %t), want one after %v", due, ok, h.clk.Now())
		}
	})

	t.Run("OB-16_hook_telemetry_makes_the_quiet_pane_no_stall", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.telemetry(run, model.TelemetryHookProgress)
		h.send(run.Worker.Agent, quietStall("thinking"))
		if !strings.Contains(h.logs.String(), quietIgnored) {
			t.Fatalf("logs lack %q:\n%s", quietIgnored, h.logs)
		}
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Errorf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
	})

	t.Run("OB-16_a_bare_heartbeat_is_no_hook_and_the_quiet_pane_stalls", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.telemetry(run, model.TelemetryHeartbeat)
		h.send(run.Worker.Agent, quietStall("make test\nhangs here"))
		h.until(func() bool { return h.run(run.ID).State == model.RunStalled })
		if strings.Contains(h.logs.String(), quietIgnored) {
			t.Errorf("logs carry %q for a run without hooks", quietIgnored)
		}
	})
}

// see SCENARIOS OB-17
func TestTelemetryRetention(t *testing.T) {
	parallel(t)
	retention := 14 * 24 * time.Hour
	t.Run("OB-17_the_daily_pass_rolls_old_rows_into_sums_and_deletes_only_them", func(t *testing.T) {
		cfg := testConfig()
		cfg.TelemetryRetention = config.Duration(retention)
		h := newHarness(t, cfg)
		h.start()
		run := model.Run{ID: telemetryRun, TaskID: "a1"}
		day := h.clk.Now().UTC().Format(time.DateOnly)
		h.telemetry(run, model.TelemetryHookProgress)
		h.telemetry(run, model.TelemetryHookProgress)
		h.advance(retention - time.Hour)
		if got := len(h.telemetryKinds("a1")); got != 2 {
			t.Fatalf("telemetry rows before the limit = %d, want 2", got)
		}
		h.telemetry(run, model.TelemetryHeartbeat)
		h.advance(RetentionEvery)
		h.until(func() bool { return len(h.telemetryKinds("a1")) == 1 })
		if diff := cmp.Diff([]model.TelemetryKind{model.TelemetryHeartbeat}, h.telemetryKinds("a1")); diff != "" {
			t.Errorf("telemetry left (-want +got):\n%s", diff)
		}
		want := []model.TelemetryDaily{{Day: day, Kind: model.TelemetryHookProgress, Project: projAlpha, RunID: run.ID,
			Count: 2}}
		if diff := cmp.Diff(want, h.telemetryDaily()); diff != "" {
			t.Errorf("daily sums (-want +got):\n%s", diff)
		}
		if n, err := h.st.LastEventSeq(t.Context()); err != nil || n == 0 {
			t.Errorf("last event seq = %d, %v; want the event log kept", n, err)
		}
	})

	t.Run("OB-17_a_failing_pass_logs_keeps_the_data_and_runs_again", func(t *testing.T) {
		cfg := testConfig()
		cfg.TelemetryRetention = config.Duration(retention)
		h := newHarness(t, cfg)
		h.start()
		run := model.Run{ID: telemetryRun, TaskID: "a1"}
		h.telemetry(run, model.TelemetryHookProgress)
		h.fault(tableTelemetryBeat, "DELETE")
		h.advance(retention + time.Hour)
		h.until(h.logged(telemetryRetentionFailed))
		if got := len(h.telemetryKinds("a1")); got != 1 {
			t.Errorf("telemetry rows after a failed pass = %d, want 1", got)
		}
		if got := h.telemetryDaily(); len(got) != 0 {
			t.Errorf("daily sums after a failed pass = %+v, want none", got)
		}
		if strings.Contains(h.logs.String(), stepFailed) {
			t.Errorf("logs carry %q: a failed retention pass is no step failure", stepFailed)
		}
		h.clearFault(tableTelemetryBeat, "DELETE")
		h.advance(RetentionRetry)
		h.until(func() bool { return len(h.telemetryKinds("a1")) == 0 })
		if got := len(h.telemetryDaily()); got != 1 {
			t.Errorf("daily sums after the retry = %d, want 1", got)
		}
	})
}

func TestCIRetentionPass(t *testing.T) {
	parallel(t)
	t.Run("CI-5_a_failing_CI_prune_is_logged_retried_and_fails_no_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.until(h.logged(telemetryPruned))
		h.sql(`INSERT INTO ci_checks (name) VALUES ('ci')`)
		h.sql(`INSERT INTO ci_daily (day, project, check_id, conclusion, reason, runs, flakes, duration_sum_ns)
			VALUES (0, 'alpha', 1, 1, 1, 1, 0, 0)`)
		h.fault("ci_daily", "DELETE")
		h.advance(RetentionEvery + time.Hour)
		h.until(h.logged(ciRetentionFailed))
		if strings.Contains(h.logs.String(), stepFailed) {
			t.Errorf("logs carry %q: a failed retention pass is no step failure", stepFailed)
		}
		h.clearFault("ci_daily", "DELETE")
		h.advance(RetentionRetry)
		h.until(func() bool {
			days, err := h.st.CIDaily(t.Context(), "alpha")
			return err == nil && len(days) == 0
		})
	})
}

// see SCENARIOS SQ-32
func TestStorageMaintenancePass(t *testing.T) {
	parallel(t)
	t.Run("SQ-32_a_busy_checkpoint_is_logged_and_retried_after_the_retry_interval", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.until(h.logged(storageMaintained))
		reader, err := sql.Open("sqlite", "file:"+h.path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reader.Close() })
		rtx, err := reader.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := rtx.QueryRowContext(t.Context(), "SELECT count(*) FROM events").Scan(&n); err != nil {
			t.Fatal(err)
		}
		h.sql("CREATE TABLE junk(b BLOB)")
		h.sql("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < 600) INSERT INTO junk SELECT randomblob(4000) FROM c")
		h.quiet()
		passes := strings.Count(h.logs.String(), storageMaintained)
		h.advance(RetentionEvery)
		h.until(h.logged(walCheckpointBusy))
		if got := strings.Count(h.logs.String(), storageMaintained); got != passes {
			t.Errorf("maintenance lines = %d, want %d while a reader holds the WAL", got, passes)
		}
		if err := rtx.Commit(); err != nil {
			t.Fatal(err)
		}
		h.advance(RetentionRetry)
		h.until(func() bool { return strings.Count(h.logs.String(), storageMaintained) > passes })
		for _, attr := range []string{"wal_before", "wal_after", "pages_freed"} {
			if !strings.Contains(h.logs.String(), attr) {
				t.Errorf("logs lack %q", attr)
			}
		}
	})
}
