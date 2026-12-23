package model

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const resumeKey = "answer:stuck:resume"

// TestCauseKeysSF89: see SCENARIOS SF-89. The keys come from the three events; infra and unlabelled answers count nowhere.
func TestCauseKeysSF89(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   Event
		want string
	}{
		{"red", Event{Type: EventGateVerdict, Attrs: Attrs{AttrVerdict: string(VerdictRed), AttrRedCause: string(RedLint)}}, "red:lint"},
		{"infra", Event{Type: EventGateVerdict, Attrs: Attrs{AttrVerdict: string(VerdictRed), AttrRedCause: string(RedInfra)}}, ""},
		{"green", Event{Type: EventGateVerdict, Attrs: Attrs{AttrVerdict: string(VerdictGreen)}}, ""},
		{"owner", Event{Type: EventOwnerIntervened, Attrs: Attrs{AttrKind: InterventionHoldLift}}, "owner:" + InterventionHoldLift},
		{"answer", Event{Type: EventQuestionAnswered, Attrs: Attrs{AttrCause: "stuck", AttrAnswer: "resume"}}, resumeKey},
		{"answer without cause", Event{Type: EventQuestionAnswered, Attrs: Attrs{AttrAnswer: "text"}}, "answer:none:text"},
		{"answer without attr", Event{Type: EventQuestionAnswered, Attrs: Attrs{AttrCause: "stuck"}}, ""},
		{"other event", Event{Type: EventMerged}, ""},
	} {
		t.Run("SF-89_"+tc.name, func(t *testing.T) {
			got, ok := CauseKeyOf(tc.ev)
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("CauseKeyOf = %q %v, want %q", got, ok, tc.want)
			}
		})
	}
}

// TestAnswerSlugEA16: see SCENARIOS EA-16.
func TestAnswerSlugEA16(t *testing.T) {
	long := "abcdefghij"
	for _, tc := range []struct{ label, want string }{
		{"Retry gate", "retry-gate"},
		{"  Widen allowed_paths! ", "widen-allowed-paths"},
		{"?!…", "text"},
		{long + long + long + long + long + long, long + long + long + long},
	} {
		t.Run("EA-16_"+tc.label, func(t *testing.T) {
			if got := AnswerSlug(tc.label); got != tc.want {
				t.Errorf("AnswerSlug(%q) = %q, want %q", tc.label, got, tc.want)
			}
		})
	}
}

// TestCauseRowsSF90: see SCENARIOS SF-90. The status follows the stats regression rule.
func TestCauseRowsSF90(t *testing.T) {
	now := time.Date(2026, 3, 30, 0, 0, 0, 0, time.UTC)
	window := Range7d.Window(now)
	old := window.Previous().From.Add(-time.Hour)
	stats := func(gated, tasks int) CauseStats {
		s := CauseStats{Gated: gated, Oldest: old, AnswersFrom: old}
		if tasks > 0 {
			s.Counts = []CauseCount{{Key: "red:lint", Tasks: tasks, Events: tasks}}
		}
		return s
	}
	for _, tc := range []struct {
		name      string
		cur, prev CauseStats
		want      Status
	}{
		{"regressed", stats(100, 30), stats(100, 20), StatusRegressed},
		{"improved", stats(100, 10), stats(100, 20), StatusImproved},
		{"gone", stats(100, 0), stats(100, 20), StatusImproved},
		{"at the limit", stats(100, 24), stats(100, 20), StatusSteady},
		{"new", stats(100, 5), stats(100, 0), StatusSteady},
		{"few gated now", stats(19, 5), stats(100, 20), StatusTooLittleData},
		{"few gated before", stats(100, 30), stats(19, 5), StatusTooLittleData},
		{"previous window before the oldest event", stats(100, 30),
			CauseStats{Gated: 100, Oldest: window.From, Counts: stats(100, 20).Counts}, StatusTooLittleData},
	} {
		t.Run("SF-90_"+tc.name, func(t *testing.T) {
			cur := tc.cur
			cur.Oldest = tc.prev.Oldest
			rows := CauseRows(cur, tc.prev, window, DefaultTargets())
			if len(rows) != 1 || rows[0].Status != tc.want {
				t.Errorf("rows = %+v, want one %s", rows, tc.want)
			}
		})
	}
	t.Run("SF-90_answers_counted_after_the_previous_window_began", func(t *testing.T) {
		cur := CauseStats{Gated: 100, Oldest: old, AnswersFrom: window.From,
			Counts: []CauseCount{{Key: resumeKey, Tasks: 30}}}
		prev := CauseStats{Gated: 100, Oldest: old, AnswersFrom: window.From,
			Counts: []CauseCount{{Key: resumeKey, Tasks: 2}}}
		if rows := CauseRows(cur, prev, window, DefaultTargets()); len(rows) != 1 || rows[0].Status != StatusTooLittleData {
			t.Errorf("rows = %+v, want too_little_data", rows)
		}
	})
	t.Run("SF-90_rows_sorted_by_tasks_then_key_at_most_30", func(t *testing.T) {
		cur := CauseStats{Gated: 50, Oldest: old}
		for i := range MaxCauseRows + 5 {
			cur.Counts = append(cur.Counts, CauseCount{Key: "owner:k" + string(rune('A'+i)), Tasks: 1})
		}
		cur.Counts = append(cur.Counts, CauseCount{Key: "red:test", Tasks: 2})
		rows := CauseRows(cur, CauseStats{Oldest: old}, window, DefaultTargets())
		var got []string
		for _, r := range rows[:3] {
			got = append(got, r.Key)
		}
		if d := cmp.Diff([]string{"red:test", "owner:kA", "owner:kB"}, got); d != "" || len(rows) != MaxCauseRows {
			t.Errorf("%d rows, keys (-want +got):\n%s", len(rows), d)
		}
		if rows[0].Rate == nil || *rows[0].Rate != 4 || rows[0].PrevRate != nil {
			t.Errorf("rates = %v %v, want 4 and none without a gated task", rows[0].Rate, rows[0].PrevRate)
		}
	})
}
