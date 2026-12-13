package render

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS AW-58
func TestRunLinesEffort(t *testing.T) {
	t.Run("AW-58_the_run_line_names_the_effort_only_after_the_step", func(t *testing.T) {
		run := &model.Run{ID: "a1-1", Number: 1, State: model.RunWorking}
		if got := runLines(run, "a1")[0]; strings.Contains(got, "effort") {
			t.Errorf("line = %q, want no effort before the step", got)
		}
		run.Budget.Effort = "high"
		if got := runLines(run, "a1")[0]; !strings.HasSuffix(got, ", effort high") {
			t.Errorf("line = %q, want the effort suffix", got)
		}
	})
}
