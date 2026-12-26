package sched

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS QD-8
func TestQuotaPlanWarningFault(t *testing.T) {
	parallel(t)
	t.Run("QD-8_an_unwritable_warning_fails_the_step_and_the_retry_records_it", func(t *testing.T) {
		cfg := usageConfig()
		k := cfg.WorkerKinds[kindCC]
		k.Usage.NeedTokens = 1
		cfg.WorkerKinds[kindCC] = k
		h, u := usageHarness(t, cfg)
		now := h.clk.Now()
		u.set(kindCC, reading(85, now.Add(planReset), 10, now.Add(7*24*time.Hour)), nil)
		h.storeOpts = append(h.storeOpts,
			store.WithWriteHook(failWrites("("+string(model.EventModelQuotaWarning), 1)))
		h.reopen()
		h.start()
		h.addTask(ownerTask("a1"))

		h.until(h.logged(stepFailed))
		h.assertHeld("a1")
		h.advance(RetryAfter)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))

		if got := h.events("a1", model.EventModelQuotaWarning); len(got) != 1 {
			t.Errorf("model_quota_warning = %q, want one from the retry", got)
		}
	})
}
