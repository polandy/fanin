package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const ruleTestNames = "test-names"

func hitLessons(t *testing.T, s *Store, hits ...model.LessonHit) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, h := range hits {
			if err := tx.HitLesson(ctx, h); err != nil {
				return err
			}
		}
		return nil
	})
}

func readLessons(t *testing.T, s *Store, archived bool) []model.Lesson {
	t.Helper()
	list, err := s.Lessons(context.Background(), project, archived)
	if err != nil {
		t.Fatalf("Lessons: %v", err)
	}
	return list
}

// see SCENARIOS QL-25, QL-26
func TestLessons(t *testing.T) {
	first := model.LessonHit{Project: project, Rule: ruleTestNames, Text: "cite the scenario ID",
		Layer: model.LayerReview, Source: model.LessonSourceReview + "t-1"}
	t.Run("QL-25_a_new_rule_gets_its_date_source_layer_text_and_one_hit", func(t *testing.T) {
		s, _ := newStore(t)
		hitLessons(t, s, first, model.LessonHit{Project: projectB, Rule: "other-rule", Layer: model.LayerHuman, Source: "review:x"})
		want := []model.Lesson{{Project: project, Rule: ruleTestNames, Text: "cite the scenario ID",
			Layer: model.LayerReview, Source: "review:t-1", First: t0, LastHit: t0, Hits: 1}}
		if diff := cmp.Diff(want, readLessons(t, s, false)); diff != "" {
			t.Errorf("lessons (-want +got):\n%s", diff)
		}
	})
	t.Run("QL-25_without_text_the_rule_key_is_the_text", func(t *testing.T) {
		s, _ := newStore(t)
		hitLessons(t, s, model.LessonHit{Project: project, Rule: "k", Layer: model.LayerCheck, Source: "review:t"})
		if got := readLessons(t, s, false)[0].Text; got != "k" {
			t.Errorf("text = %q, want the rule key", got)
		}
	})
	t.Run("QL-25_a_known_rule_counts_a_hit_and_keeps_first_date_and_source", func(t *testing.T) {
		s, clk := newStore(t)
		hitLessons(t, s, first)
		clk.Advance(48 * time.Hour)
		hitLessons(t, s, model.LessonHit{Project: project, Rule: ruleTestNames, Layer: model.LayerCheck,
			Source: "review:t-2"})
		clk.Advance(time.Hour)
		hitLessons(t, s, model.LessonHit{Project: project, Rule: ruleTestNames, Text: "name the ID",
			Layer: model.LayerCheck, Source: "retro:m-1"})
		want := []model.Lesson{{Project: project, Rule: ruleTestNames, Text: "name the ID", Layer: model.LayerCheck,
			Source: "review:t-1", First: t0, LastHit: t0.Add(49 * time.Hour), Hits: 3}}
		if diff := cmp.Diff(want, readLessons(t, s, false)); diff != "" {
			t.Errorf("lessons (-want +got):\n%s", diff)
		}
	})
	t.Run("QL-26_archive_moves_a_lesson_and_a_new_hit_brings_it_back", func(t *testing.T) {
		s, clk := newStore(t)
		hitLessons(t, s, first, first)
		clk.Advance(time.Hour)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.ArchiveLessons(ctx, project, []string{ruleTestNames})
		})
		if got := readLessons(t, s, false); len(got) != 0 {
			t.Fatalf("hot = %v, want none", got)
		}
		arch := readLessons(t, s, true)
		if len(arch) != 1 || !arch[0].Archived.Equal(t0.Add(time.Hour)) || arch[0].Hits != 2 {
			t.Fatalf("archive = %+v, want test-names archived at t0+1h with 2 hits", arch)
		}
		clk.Advance(time.Hour)
		hitLessons(t, s, first)
		hot := readLessons(t, s, false)
		if len(hot) != 1 || hot[0].Hits != 3 || !hot[0].Archived.IsZero() || !hot[0].LastHit.Equal(t0.Add(2*time.Hour)) {
			t.Errorf("hot = %+v, want test-names back with 3 hits", hot)
		}
		if got := readLessons(t, s, true); len(got) != 0 {
			t.Errorf("archive = %v, want none", got)
		}
	})
	t.Run("QL-29_a_lesson_keeps_its_proposal_task", func(t *testing.T) {
		s, _ := newStore(t)
		hitLessons(t, s, first)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLessonProposal(ctx, project, ruleTestNames, "proj-a-9")
		})
		var got []model.Lesson
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			got, err = tx.Lessons(ctx, project, false)
			return err
		})
		if len(got) != 1 || got[0].Proposal != "proj-a-9" {
			t.Errorf("lessons = %+v, want proposal proj-a-9", got)
		}
	})
	t.Run("QL-25_an_unknown_rule_cannot_be_archived_or_proposed", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetLessonProposal(ctx, project, "no-such-rule", "proj-a-1")
		})
		if err == nil {
			t.Errorf("SetLessonProposal of an unknown rule: nil error")
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.ArchiveLessons(ctx, project, []string{"no-such-rule"})
		})
		if err == nil {
			t.Errorf("ArchiveLessons of an unknown rule: nil error")
		}
	})
}
