package model

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func val(v float64, samples int) Value { return Value{Value: &v, Samples: samples} }

func TestDefaultTargets(t *testing.T) {
	t.Run("SF-24_the_owners_initial_targets", func(t *testing.T) {
		d := DefaultTargets()
		hi := func(v float64) Bound { return Bound{Max: &v} }
		lo := func(v float64) Bound { return Bound{Min: &v} }
		band := 0.35
		top := 0.80
		want := map[Measure]Bound{
			MeasureCycleP50:        hi((45 * time.Minute).Seconds()),
			MeasureCycleP85:        hi((2 * time.Hour).Seconds()),
			MeasureFirstReview:     lo(0.60),
			MeasureZeroTouch:       lo(0.40),
			MeasureTouchFree:       lo(0.40),
			MeasureTokensPerMerge:  hi(1_500_000),
			MeasureCIRed:           hi(0.10),
			MeasureSlotUtilisation: {Min: &band, Max: &top},
		}
		if diff := cmp.Diff(want, d.Bounds); diff != "" {
			t.Errorf("bounds (-want +got):\n%s", diff)
		}
		if d.Regression.Relative != 0.20 || d.Regression.MinSample != 20 {
			t.Errorf("regression = %+v, want 20%% over 20 samples", d.Regression)
		}
	})
}

func TestAssess(t *testing.T) {
	tg := DefaultTargets()
	cases := []struct {
		name      string
		m         Measure
		cur, prev Value
		want      Status
		regressed bool
	}{
		{"SF-25_no_value_is_too_little_data", MeasureCycleP50, Value{}, val(10, 30), StatusTooLittleData, false},
		{"SF-25_below_min_sample_has_no_colour", MeasureCycleP50, val(9000, 19), val(10, 30), StatusTooLittleData, false},
		{"SF-25_at_min_sample_is_judged", MeasureCycleP50, val(9000, 20), val(9000, 30), StatusMissed, false},
		{"SF-25_on_the_target_is_ok", MeasureCycleP50, val(2700, 30), val(2700, 30), StatusOK, false},
		{"SF-25_over_the_max_is_missed", MeasureCycleP50, val(2701, 30), val(2701, 30), StatusMissed, false},
		{"SF-25_under_the_min_is_missed", MeasureZeroTouch, val(0.39, 30), val(0.39, 30), StatusMissed, false},
		{"SF-99_touch_free_under_the_default_is_missed", MeasureTouchFree, val(0.39, 30), val(0.39, 30), StatusMissed, false},
		{"SF-99_touch_free_on_the_default_is_ok", MeasureTouchFree, val(0.40, 30), val(0.40, 30), StatusOK, false},
		{"SF-99_touch_free_higher_is_better", MeasureTouchFree, val(0.5, 30), val(0.9, 30), StatusRegressed, true},
		{"SF-99_touch_free_improvement_is_ok", MeasureTouchFree, val(0.9, 30), val(0.5, 30), StatusOK, false},
		{"SF-25_slot_band_low", MeasureSlotUtilisation, val(0.30, 30), val(0.30, 30), StatusMissed, false},
		{"SF-25_slot_band_high", MeasureSlotUtilisation, val(0.85, 30), val(0.5, 30), StatusMissed, false},
		{"SF-25_slot_band_has_no_regression", MeasureSlotUtilisation, val(0.36, 30), val(0.70, 30), StatusOK, false},
		{"SF-25_exactly_20_percent_worse_is_stable", MeasureCycleP50, val(1200, 30), val(1000, 30), StatusOK, false},
		{"SF-25_over_20_percent_worse_regresses", MeasureCycleP50, val(1201, 30), val(1000, 30), StatusRegressed, true},
		{"SF-25_a_miss_that_also_regressed", MeasureCycleP50, val(4000, 30), val(1000, 30), StatusMissed, true},
		{"SF-25_improvement_is_ok", MeasureCycleP50, val(500, 30), val(1000, 30), StatusOK, false},
		{"SF-25_higher_is_better_for_ratios", MeasureFirstReview, val(0.7, 30), val(0.95, 30), StatusRegressed, true},
		{"SF-25_previous_below_min_sample_is_not_compared", MeasureFirstReview, val(0.7, 30), val(0.95, 5), StatusOK, false},
		{"SF-25_previous_zero_is_not_compared", MeasureCIRed, val(0.05, 30), val(0, 30), StatusOK, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := tg.Assess(c.m, c.cur, c.prev)
			if got.Status != c.want || got.Regressed != c.regressed {
				t.Errorf("Assess = %s regressed=%v, want %s regressed=%v", got.Status, got.Regressed, c.want, c.regressed)
			}
		})
	}

	t.Run("SF-25_change_is_relative_to_the_previous_value", func(t *testing.T) {
		got := tg.Assess(MeasureCycleP50, val(1500, 30), val(1000, 30))
		if got.Change == nil || *got.Change != 0.5 {
			t.Errorf("change = %v, want 0.5", got.Change)
		}
		if tg.Assess(MeasureCycleP50, val(1500, 30), Value{}).Change != nil {
			t.Error("change without a previous value, want nil")
		}
	})

	t.Run("SF-25_a_measure_without_a_target_carries_none", func(t *testing.T) {
		if got := tg.Assess(MeasureMerged, val(30, 30), val(30, 30)); got.Target != nil {
			t.Errorf("target = %+v, want nil", got.Target)
		}
	})
}

// TestAssessWithoutBound: see SCENARIOS SF-72.
func TestAssessWithoutBound(t *testing.T) {
	tg := DefaultTargets()

	t.Run("SF-72_no_bound_is_not_judged", func(t *testing.T) {
		judged := 0
		for _, m := range Measures {
			if _, ok := tg.Bounds[m]; ok {
				continue
			}
			judged++
			// a previous value that makes cur worse in the measure's bad direction
			prev := val(100+100*m.badSign()*-0.5, 50)
			got := tg.Assess(m, val(100, 50), prev)
			if got.Status != StatusNotJudged || got.Regressed || got.Target != nil || got.Change == nil {
				t.Errorf("%s: Assess = %+v, want not_judged, not regressed, with a change", m, got)
			}
		}
		if judged == 0 {
			t.Fatal("every measure has a default bound, the table is empty")
		}
	})

	t.Run("SF-72_merged_is_never_regressed", func(t *testing.T) {
		for _, cur := range []Value{{}, val(1, 1), val(30, 30), val(0, 30)} {
			got := tg.Assess(MeasureMerged, cur, val(60, 30))
			if got.Status != StatusNotJudged || got.Regressed {
				t.Errorf("Assess(merged, %+v) = %s regressed=%v, want not_judged", cur, got.Status, got.Regressed)
			}
		}
	})

	t.Run("SF-72_bounded_measures_unchanged", func(t *testing.T) {
		for m := range tg.Bounds {
			if got := tg.Assess(m, val(100, 50), val(100, 50)); got.Status == StatusNotJudged {
				t.Errorf("%s has a bound and is not judged", m)
			}
		}
	})
}

func TestSLE(t *testing.T) {
	merged := func(id string, cycle time.Duration) TaskFacts {
		return TaskFacts{TaskID: TaskID(id), Outcome: OutcomeMerged, FirstStartedAt: ago(cycle + time.Hour),
			FinishedAt: ago(time.Hour)}
	}
	sc := Window{From: ago(24 * time.Hour), To: queryNow}.Whole()

	t.Run("SF-26_share_within_the_target_and_met", func(t *testing.T) {
		d := Data{Tasks: []TaskFacts{merged("a", time.Hour), merged("b", 90*time.Minute), merged("c", 2*time.Hour),
			merged("d", 3*time.Hour)}}
		s := DefaultTargets().SLE(d, sc)
		if s.Percentile != 0.85 || s.Samples != 4 || f64(s.TargetSeconds) != "7200" || f64(s.Observed) != "10800" ||
			f64(s.WithinTarget) != "0.75" || s.Met == nil || *s.Met {
			t.Errorf("sle = %+v", s)
		}
	})

	t.Run("SF-26_met_when_p85_is_within_the_target", func(t *testing.T) {
		d := Data{Tasks: []TaskFacts{merged("a", time.Hour), merged("b", 2*time.Hour)}}
		if s := DefaultTargets().SLE(d, sc); s.Met == nil || !*s.Met || f64(s.WithinTarget) != "1" {
			t.Errorf("sle = %+v, want met", s)
		}
	})

	t.Run("SF-26_unknown_without_samples_or_target", func(t *testing.T) {
		if s := DefaultTargets().SLE(Data{}, sc); s.Met != nil || s.WithinTarget != nil || s.Samples != 0 {
			t.Errorf("empty sle = %+v", s)
		}
		d := Data{Tasks: []TaskFacts{merged("a", time.Hour)}}
		if s := (Targets{}).SLE(d, sc); s.Met != nil || s.TargetSeconds != nil || f64(s.Observed) != "3600" {
			t.Errorf("sle without target = %+v", s)
		}
	})
}
