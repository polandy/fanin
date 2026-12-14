package learn

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestLR11Evaluate: see SCENARIOS LR-11; the verdict from the reds per task before and after a merged fix.
func TestLR11Evaluate(t *testing.T) {
	tests := []struct {
		name          string
		before, after Rate
		want          model.LearnVerdict
	}{
		{"effective_when_the_rate_halves", Rate{6, 10}, Rate{1, 10}, model.VerdictEffective},
		{"effective_at_exactly_the_minimum_drop", Rate{6, 10}, Rate{3, 10}, model.VerdictEffective},
		{"ineffective_just_below_the_minimum_drop", Rate{6, 10}, Rate{4, 10}, model.VerdictIneffective},
		{"rates_not_counts_decide", Rate{6, 10}, Rate{6, 40}, model.VerdictEffective},
		{"ineffective_when_the_rate_rose", Rate{2, 10}, Rate{9, 10}, model.VerdictIneffective},
		{"inconclusive_below_the_task_minimum", Rate{6, 10}, Rate{0, 4}, model.VerdictInconclusive},
		{"inconclusive_without_any_task", Rate{6, 10}, Rate{}, model.VerdictInconclusive},
		{"a_span_without_tasks_before_counts_one", Rate{3, 0}, Rate{1, 6}, model.VerdictEffective},
		{"no_reds_before_and_after_is_effective", Rate{0, 5}, Rate{0, 5}, model.VerdictEffective},
		{"no_reds_before_and_some_after_is_ineffective", Rate{0, 5}, Rate{1, 5}, model.VerdictIneffective},
	}
	for _, tc := range tests {
		t.Run("LR-11_"+tc.name, func(t *testing.T) {
			if got := Evaluate(tc.before, tc.after, 5, 50); got != tc.want {
				t.Errorf("Evaluate(%+v, %+v) = %q, want %q", tc.before, tc.after, got, tc.want)
			}
		})
	}
}

// TestLR11Due: see SCENARIOS LR-11; nothing is judged before a full window has passed since the merge.
func TestLR11Due(t *testing.T) {
	merged := t0
	tests := []struct {
		name   string
		merged time.Time
		evals  int
		now    time.Time
		want   bool
	}{
		{"not_before_the_window", merged, 0, merged.Add(week - time.Second), false},
		{"at_the_window", merged, 0, merged.Add(week), true},
		{"an_inconclusive_one_waits_a_second_window", merged, 1, merged.Add(week + time.Hour), false},
		{"and_is_due_after_it", merged, 1, merged.Add(2 * week), true},
		{"never_merged_is_never_due", time.Time{}, 0, merged.Add(10 * week), false},
	}
	for _, tc := range tests {
		t.Run("LR-11_"+tc.name, func(t *testing.T) {
			if got := Due(tc.merged, week, tc.evals, tc.now); got != tc.want {
				t.Errorf("Due = %v, want %v", got, tc.want)
			}
		})
	}
}

func goldenCheck(t *testing.T, name, got string) {
	t.Helper()
	golden := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("%s (-golden +got):\n%s", name, diff)
	}
}

func followUp() FollowUp {
	return FollowUp{
		Vars: Vars{Project: projAlpha, Cause: model.RedLint, Threshold: 5, Window: week,
			AllowedPaths: []string{"AGENTS.md", "scripts/lint/"},
			Evidence:     []model.RedEvidence{{TaskID: "alpha-13", PR: 40, Text: "lint RED: errorlint found %v"}}},
		First:  model.LearnRow{LearnTask: model.LearnTask{TaskID: "alpha-7", MergeCommit: "abc1234"}, PR: 31},
		Before: Rate{Reds: 6, Tasks: 10}, After: Rate{Reds: 5, Tasks: 10}, MinDrop: 50,
	}
}

// TestLR12FollowUpGolden: see SCENARIOS LR-12; the follow-up text names the first fix and what to do with it.
func TestLR12FollowUpGolden(t *testing.T) {
	text, dropped := FollowUpText(followUp())
	if dropped != 0 {
		t.Errorf("dropped = %d, want 0", dropped)
	}
	goldenCheck(t, "followup.golden", text)
}

// TestLR13RevertGolden: see SCENARIOS LR-13; the revert text names both fixes and keeps only mechanical checks.
func TestLR13RevertGolden(t *testing.T) {
	f := followUp()
	f.Second = model.LearnRow{LearnTask: model.LearnTask{TaskID: "alpha-19", MergeCommit: "def5678"}, PR: 52}
	f.Before, f.After = Rate{Reds: 5, Tasks: 10}, Rate{Reds: 6, Tasks: 12}
	text, _ := RevertText(f)
	goldenCheck(t, "revert.golden", text)
}

// TestLR12FollowUpTextEdges: see SCENARIOS LR-12; a merge outside fanin has no commit and a secret-like excerpt is
// dropped and counted.
func TestLR12FollowUpTextEdges(t *testing.T) {
	f := followUp()
	f.First = model.LearnRow{LearnTask: model.LearnTask{TaskID: "alpha-7"}}
	f.Evidence = []model.RedEvidence{{TaskID: "a", Text: "-----BEGIN RSA PRIVATE KEY-----"}}
	f.After = Rate{Reds: 9, Tasks: 10}
	text, dropped := FollowUpText(f)
	if dropped != 1 {
		t.Errorf("dropped = %d, want 1", dropped)
	}
	for _, want := range []string{"unknown (merged outside fanin)", "a drop of none", "1 excerpt(s) were left out"} {
		if !contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	f.AllowedPaths = nil
	if text, _ := FollowUpText(f); !contains(text, "the paths learn.allowed_paths names") {
		t.Errorf("text without allowed paths lacks the fallback:\n%s", text)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
