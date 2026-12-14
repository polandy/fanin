package lesson_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/lesson"
	"github.com/polandy/fanin/internal/model"
)

var now = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

const (
	week     = 7 * 24 * time.Hour
	ruleMany = "a-many"
	ruleFew  = "b-few"
	ruleTieX = "x-tie-old"
	ruleTieY = "y-tie-old"
	ruleTieZ = "z-tie-new"
)

func prose(rule string, hits int, last time.Time) model.Lesson {
	return model.Lesson{Project: "p", Rule: rule, Text: "do " + rule, Layer: model.LayerReview, Hits: hits,
		First: last, LastHit: last}
}

func rules(list []model.Lesson) []string {
	out := []string{}
	for _, l := range list {
		out = append(out, l.Rule)
	}
	return out
}

// see SCENARIOS QL-26
func TestSweepDecay(t *testing.T) {
	p := lesson.Policy{Decay: 8 * week, Budget: 4096}
	tests := []struct {
		name        string
		last        time.Time
		hot, archiv []string
	}{
		{"QL-26_younger_than_decay_stays_hot", now.Add(-8*week + time.Second), []string{"a"}, []string{}},
		{"QL-26_exactly_decay_old_moves_to_archive", now.Add(-8 * week), []string{}, []string{"a"}},
		{"QL-26_older_moves_to_archive", now.Add(-20 * week), []string{}, []string{"a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hot, archive := lesson.Sweep([]model.Lesson{prose("a", 5, tc.last)}, now, p)
			if diff := cmp.Diff(tc.hot, rules(hot)); diff != "" {
				t.Errorf("hot (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.archiv, rules(archive)); diff != "" {
				t.Errorf("archive (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("QL-26_an_enforceable_lesson_decays_too", func(t *testing.T) {
		l := prose("c", 9, now.Add(-9*week))
		l.Layer = model.LayerCheck
		hot, archive := lesson.Sweep([]model.Lesson{l}, now, p)
		if len(hot) != 0 || len(archive) != 1 {
			t.Errorf("hot %v archive %v, want the lesson archived", rules(hot), rules(archive))
		}
	})
}

// see SCENARIOS QL-27
func TestSweepOrderAndBudget(t *testing.T) {
	list := []model.Lesson{
		prose(ruleFew, 1, now.Add(-time.Hour)),
		prose(ruleMany, 7, now.Add(-2*week)),
		prose(ruleTieZ, 3, now.Add(-time.Hour)),
		prose(ruleTieY, 3, now.Add(-week)),
		prose(ruleTieX, 3, now.Add(-week)),
	}
	t.Run("QL-27_order_by_hits_then_last_hit_then_rule", func(t *testing.T) {
		hot, archive := lesson.Sweep(list, now, lesson.Policy{Decay: 8 * week, Budget: 4096})
		want := []string{ruleMany, ruleTieZ, ruleTieX, ruleTieY, ruleFew}
		if diff := cmp.Diff(want, rules(hot)); diff != "" {
			t.Errorf("order (-want +got):\n%s", diff)
		}
		if len(archive) != 0 {
			t.Errorf("archive = %v, want none", rules(archive))
		}
	})
	t.Run("QL-27_the_first_lesson_over_the_budget_and_all_after_it_move_to_the_archive", func(t *testing.T) {
		full, _ := lesson.Sweep(list, now, lesson.Policy{Decay: 8 * week, Budget: 4096})
		two := len(lesson.Render(full[:2]))
		hot, archive := lesson.Sweep(list, now, lesson.Policy{Decay: 8 * week, Budget: two})
		if diff := cmp.Diff([]string{ruleMany, ruleTieZ}, rules(hot)); diff != "" {
			t.Errorf("hot (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{ruleTieX, ruleTieY, ruleFew}, rules(archive)); diff != "" {
			t.Errorf("archive (-want +got):\n%s", diff)
		}
		if got := len(lesson.Render(hot)); got > two {
			t.Errorf("rendered %d bytes, budget %d", got, two)
		}
		hot, _ = lesson.Sweep(list, now, lesson.Policy{Decay: 8 * week, Budget: two - 1})
		if diff := cmp.Diff([]string{ruleMany}, rules(hot)); diff != "" {
			t.Errorf("one byte less (-want +got):\n%s", diff)
		}
	})
	t.Run("QL-27_enforceable_lessons_take_no_budget", func(t *testing.T) {
		c := prose("check-me", 1, now)
		c.Layer = model.LayerCompiler
		hot, archive := lesson.Sweep([]model.Lesson{c, prose("a", 1, now)}, now, lesson.Policy{Decay: week, Budget: 1})
		if diff := cmp.Diff([]string{"check-me"}, rules(hot)); diff != "" {
			t.Errorf("hot (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"a"}, rules(archive)); diff != "" {
			t.Errorf("archive (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS QL-28, QL-29
func TestRender(t *testing.T) {
	t.Run("QL-28_one_line_per_prose_lesson_with_hits_and_date", func(t *testing.T) {
		c := prose("lint-it", 4, now)
		c.Layer = model.LayerCheck
		got := lesson.Render([]model.Lesson{prose("a", 3, now.Add(-week)), c, prose("b", 1, now)})
		want := lesson.Heading + "\n- do a (rule a, 3 hits, last 2026-12-06)\n- do b (rule b, 1 hit, last 2026-12-13)\n"
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("render (-want +got):\n%s", diff)
		}
	})
	t.Run("QL-29_only_enforceable_lessons_render_nothing", func(t *testing.T) {
		c := prose("lint-it", 4, now)
		c.Layer = model.LayerCheck
		if got := lesson.Render([]model.Lesson{c}); got != "" {
			t.Errorf("render = %q, want empty", got)
		}
		if got := lesson.Render(nil); got != "" {
			t.Errorf("render(nil) = %q, want empty", got)
		}
	})
	t.Run("QL-28_a_text_cannot_break_the_block", func(t *testing.T) {
		l := prose("a", 1, now)
		l.Text = "two\nlines"
		if got := lesson.Render([]model.Lesson{l}); strings.Count(got, "\n") != 2 {
			t.Errorf("render = %q, want the heading and one line", got)
		}
	})
}
