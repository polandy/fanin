package forge_test

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// see SCENARIOS GH-114
func TestLatestPerCheckKeepsKindsApartGH114(t *testing.T) {
	t.Run("GH-114_a_newer_check_run_does_not_replace_a_status_of_its_name", func(t *testing.T) {
		at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
		got := forge.LatestPerCheck([]forge.Check{
			{Name: "fanin/review", State: forge.CheckFailure, UpdatedAt: at},
			{Name: "fanin/review", CheckRun: true, State: forge.CheckSuccess, UpdatedAt: at.Add(time.Minute)}})
		if len(got) != 2 {
			t.Errorf("checks = %+v, want the status and the check run", got)
		}
	})
}
