package sched

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// TestHandoverHostSF63 covers SCENARIOS SF-63: a handover run carries the host and counts once.
func TestHandoverHostSF63(t *testing.T) {
	t.Run("SF-63_a_handover_run_carries_the_host_and_counts_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		if _, err := h.st.RecordCapacity(context.Background(), []model.HostCapacity{
			{Host: config.HostLocal, Slots: 2, Reachable: true}}); err != nil {
			t.Fatal(err)
		}
		h.start()
		run := h.startOwner("a1")
		h.advance(time.Minute)
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.advance(time.Minute)
		var hosts []string
		for _, r := range h.runs("a1") {
			hosts = append(hosts, r.Worker.Host)
		}
		if diff := cmp.Diff([]string{config.HostLocal, config.HostLocal}, hosts); diff != "" {
			t.Errorf("run hosts (-want +got):\n%s", diff)
		}
		if _, err := h.st.UpdateStats(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows, err := h.st.SlotHourly(t.Context(), time.Time{}, epoch.Add(24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var peak int
		var busy int64
		for _, r := range rows {
			peak, busy = max(peak, r.Peak), busy+r.Busy
		}
		if peak != 1 || busy == 0 || busy > 3*60 {
			t.Errorf("peak = %d, busy = %d in %+v; want one slot held, counted once", peak, busy, rows)
		}
	})
}
