package stats

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func legacyNudge(min int, detail string) model.Event {
	return ev(min, model.EventWorkerNudged, func(e *model.Event) { e.Detail = detail })
}

// TestLegacyParser covers SCENARIOS SF-4.
func TestLegacyParser(t *testing.T) {
	t.Run("SF-4_nudge_detail_to_kind", func(t *testing.T) {
		tests := map[string]string{
			"nudge-fix": kindFix, "nudge-review": kindReview, "nudge-stall": "stall", "nudge-continue": "continue",
			"nudge-verify-red": "verify_red", "nudge-conflict": "conflict", "nudge-secure": kindSecure,
			"nudge-secure-pr": kindSecure, "nudge-secured": kindSecure, "nudge-regate": "regate",
			"nudge-ci-fixed": "ci_fixed", "nudge-pushed": "pushed", "nudge-late": "late", "compact": "compact",
			"diagnosis": "diagnosis", "something else": KindUnknown,
		}
		for detail, kind := range tests {
			got, _ := Derive(Input{Task: tid, Events: []model.Event{legacyNudge(1, detail)}})
			if diff := cmp.Diff(map[string]int{kind: 1}, got.Nudges); diff != "" {
				t.Errorf("detail %q (-want +got):\n%s", detail, diff)
			}
			if !got.Legacy {
				t.Errorf("detail %q: Legacy = false, want true", detail)
			}
		}
	})
	t.Run("SF-4_attrs_win_over_detail", func(t *testing.T) {
		e := legacyNudge(1, "nudge-fix")
		e.Attrs = model.Attrs{model.AttrKind: string(model.NudgeKindReview)}
		got, _ := Derive(Input{Task: tid, Events: []model.Event{e}})
		if diff := cmp.Diff(map[string]int{kindReview: 1}, got.Nudges); diff != "" || got.Legacy {
			t.Errorf("nudges %v, legacy %v; want review only, not legacy", got.Nudges, got.Legacy)
		}
	})
	t.Run("SF-4_questions", func(t *testing.T) {
		got, _ := Derive(Input{Task: tid, Events: []model.Event{
			ev(1, model.EventQuestionAsked, func(e *model.Event) {
				e.Detail = "Project alpha is deadlocked: 2 ready task(s), nothing runs"
			}),
			ev(2, model.EventQuestionAnswered, func(e *model.Event) { e.Detail = "owner answer for t1: go" }),
			ev(3, model.EventQuestionAsked, func(e *model.Event) { e.Detail = "which database?" }),
			ev(8, model.EventQuestionAnswered, func(e *model.Event) { e.Detail = "owner answer for t1-1: sqlite" }),
		}})
		if got.RealQuestions != 1 || got.ArtefactQuestions != 1 || got.OwnerWaitSeconds != 5*60 || !got.Legacy {
			t.Errorf("real %d, artefact %d, wait %ds, legacy %v; want 1, 1, 300, true", got.RealQuestions,
				got.ArtefactQuestions, got.OwnerWaitSeconds, got.Legacy)
		}
	})
	t.Run("SF-4_review_events_without_result", func(t *testing.T) {
		posted := func(min int, d string) model.Event {
			return ev(min, model.EventReviewPosted, func(e *model.Event) { e.Detail = d })
		}
		got, _ := Derive(Input{Task: tid, Events: []model.Event{
			posted(1, "#4 head abc: not ready"),
			ev(2, model.EventReviewFailed, nil),
			posted(3, "#4 head def: ready"),
		}})
		if got.Reviews != 2 || got.FirstReview != model.ReviewNotReady || !got.Legacy {
			t.Errorf("reviews %d, first %q, legacy %v; want 2, not_ready, true", got.Reviews, got.FirstReview, got.Legacy)
		}
	})
	t.Run("SF-4_review_result_present_ignores_posted", func(t *testing.T) {
		got, _ := Derive(Input{Task: tid, Events: []model.Event{
			ev(1, model.EventReviewPosted, func(e *model.Event) { e.Detail = "#4 head abc: not ready" }),
			review(1, model.ReviewReady),
		}})
		if got.Reviews != 1 || got.FirstReview != model.ReviewReady || got.Legacy {
			t.Errorf("reviews %d, first %q, legacy %v; want 1, ready, false", got.Reviews, got.FirstReview, got.Legacy)
		}
	})
}
