package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
)

// see SCENARIOS CH-52
func TestReservedSeriesInWorkerPrompt(t *testing.T) {
	parallel(t)
	specOf := func(t *testing.T, h *harness) string {
		t.Helper()
		var out string
		var err error
		h.onLoop(func(ctx context.Context) {
			var spec runtime.RunSpec
			spec, err = h.specFor(ctx, ownerTask("a1"))
			out = spec.Prompt
		})
		if err != nil {
			t.Fatalf("spec: %v", err)
		}
		return out
	}
	t.Run("CH-52_a_reserving_project_names_its_series_in_the_prompt", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].ReserveNumbers = true
		cfg.Projects[0].ClashSeries = []string{`db/(\d{3})_`}
		h := newHarness(t, cfg)
		h.start()
		got := specOf(t, h)
		if !strings.Contains(got, prompt.SeriesHeading+"\n- `db/(\\d{3})_`\n") {
			t.Errorf("prompt lacks the reserve block:\n%s", got)
		}
	})
	t.Run("CH-52_a_project_without_reserve_numbers_gets_no_block", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		h.start()
		if got := specOf(t, h); strings.Contains(got, prompt.SeriesHeading) {
			t.Errorf("prompt has a reserve block:\n%s", got)
		}
	})
}
