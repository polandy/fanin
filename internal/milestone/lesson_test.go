package milestone_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const ruleRecurs = "recurs"

// qualityEnv is newEnv with a quality block on the milestone project when quality is set.
func qualityEnv(t *testing.T, quality bool) env {
	t.Helper()
	clk := clock.NewManual(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	cfg := testConfig(releaseTxt)
	if quality {
		cfg.Projects[0].Quality = &config.Quality{Mirror: "make ci", PromoteAfter: 2, AutoTaskLimit: 3,
			LessonDecayWeeks: 8, LessonBudgetBytes: 2048}
	}
	own := owner.New(st, owner.NoDeliverer{}, nil)
	svc := milestone.New(cfg, st, own, clk)
	own.SetMilestones(svc)
	return env{svc: svc, st: st, own: own, in: intake.New(cfg, st), clk: clk}
}

func (e env) findings(t *testing.T, id model.TaskID, rules ...string) {
	t.Helper()
	err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for _, r := range rules {
			d, err := json.Marshal(model.Finding{Rule: r, Layer: model.LayerReview, Path: "a.go",
				Severity: model.SeverityMinor})
			if err != nil {
				return err
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFinding, Project: projMS, TaskID: id,
				Detail: string(d)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("findings: %v", err)
	}
}

// see SCENARIOS QL-30
func TestRetroLessons(t *testing.T) {
	for _, tc := range []struct {
		name    string
		quality bool
		want    map[string]int
	}{
		{"QL-30_a_rule_on_two_tasks_gets_one_retro_hit", true, map[string]int{ruleRecurs: 1}},
		{"QL-30_a_project_without_quality_records_none", false, map[string]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := qualityEnv(t, tc.quality)
			ctx := context.Background()
			m, members := e.started(t, "search", 3)
			e.findings(t, members[0].ID, ruleRecurs, "once", "once")
			e.findings(t, members[1].ID, ruleRecurs)
			if err := e.svc.Close(ctx, m.ID, ""); err != nil {
				t.Fatalf("Close: %v", err)
			}
			list, err := e.st.Lessons(ctx, projMS, false)
			if err != nil {
				t.Fatalf("Lessons: %v", err)
			}
			got := map[string]int{}
			for _, l := range list {
				got[l.Rule] = l.Hits
				if l.Source != model.LessonSourceRetro+string(m.ID) {
					t.Errorf("lesson %s source = %q, want retro:%s", l.Rule, l.Source, m.ID)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("lesson hits (-want +got):\n%s", diff)
			}
		})
	}
}
