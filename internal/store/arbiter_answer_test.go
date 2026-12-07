package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// TestArbiterAnswerAgreementOC42 covers SCENARIOS OC-42: an owner answer to a question raised from an arbiter
// ruling records whether it matched the recommended option; fanin's and the pane's answers and other questions
// record nothing.
func TestArbiterAnswerAgreementOC42(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arbiter bool
		answer  string
		by      model.AnsweredBy
		want    string
	}{
		{"owner_matches", true, nowLabel, model.AnsweredByOwner, model.AttrTrue},
		{"owner_matches_with_text", true, nowLabel + ": and tell the worker", model.AnsweredByOwner, model.AttrTrue},
		{"owner_differs", true, laterLabel, model.AnsweredByOwner, "false"},
		{"fanin_answer_ignored", true, laterLabel, model.AnsweredByFanin, ""},
		{"pane_answer_ignored", true, laterLabel, model.AnsweredByPane, ""},
		{"other_question_ignored", false, laterLabel, model.AnsweredByOwner, ""},
	} {
		t.Run("OC-42_"+tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				q := question("t1")
				q.Arbiter = tc.arbiter
				id, err := tx.AskQuestion(ctx, q)
				if err != nil {
					return err
				}
				return tx.AnswerQuestion(ctx, id, tc.answer, tc.by)
			})
			evs, err := s.EventsAfter(context.Background(), 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			var asked, agreed string
			for _, ev := range evs {
				switch ev.Type {
				case model.EventQuestionAsked:
					asked = ev.Attrs[model.AttrArbiter]
				case model.EventQuestionAnswered:
					agreed = ev.Attrs[model.AttrArbiterAgreed]
				}
			}
			wantAsked := ""
			if tc.arbiter {
				wantAsked = model.AttrTrue
			}
			if asked != wantAsked || agreed != tc.want {
				t.Errorf("arbiter attr %q, arbiter_agreed %q; want %q, %q", asked, agreed, wantAsked, tc.want)
			}
		})
	}
}

// TestStatsDataArbiterOC43 covers SCENARIOS OC-43: the stats read one row per arbiter question and one per owner
// answer to it, inside the window.
func TestStatsDataArbiterOC43(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	var ids [3]string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for i := range ids {
			q := question("t1")
			q.Arbiter = i < 2
			var err error
			if ids[i], err = tx.AskQuestion(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	clk.Advance(time.Minute)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for i, a := range []string{nowLabel, laterLabel, laterLabel} {
			if err := tx.AnswerQuestion(ctx, ids[i], a, model.AnsweredByOwner); err != nil {
				return err
			}
		}
		return nil
	})
	d, err := s.StatsData(ctx, t0.Add(-time.Hour), t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var got []stats.ArbiterOutcome
	for _, r := range d.Arbiter {
		got = append(got, r.Outcome)
	}
	want := []stats.ArbiterOutcome{stats.ArbiterRaised, stats.ArbiterRaised, stats.ArbiterAgreed, stats.ArbiterDiffered}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("arbiter rows (-want +got):\n%s", diff)
	}
}
