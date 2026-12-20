package store

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// seedFilterEvents appends four progress/nudge events over two tasks and two projects and returns their seqs.
func seedFilterEvents(t *testing.T, s *Store) []int64 {
	t.Helper()
	createTasks(t, s, holderA, holderB)
	var seqs []int64
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, ev := range []model.Event{
			{Type: model.EventProgress, Project: project, TaskID: holderA},
			{Type: model.EventWorkerNudged, Project: project, TaskID: holderA},
			{Type: model.EventProgress, Project: projectB, TaskID: holderB},
			{Type: model.EventProgress, Project: project, TaskID: holderB},
		} {
			seq, err := tx.AppendEvent(ctx, ev)
			if err != nil {
				return err
			}
			seqs = append(seqs, seq)
		}
		return nil
	})
	return seqs
}

// see SCENARIOS AC-34: the filtered event read narrows by type, task and project, pages after a seq and caps the limit.
func TestAC34EventsFiltered(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	seqs := seedFilterEvents(t, s)
	for _, tc := range []struct {
		name string
		q    EventsQuery
		want []int64
	}{
		{"AC-34_type", EventsQuery{Type: model.EventWorkerNudged, Limit: 100}, []int64{seqs[1]}},
		{"AC-34_task_and_type", EventsQuery{Task: holderB, Type: model.EventProgress, Limit: 100}, []int64{seqs[2], seqs[3]}},
		{"AC-34_project", EventsQuery{Project: projectB, Limit: 100}, []int64{seqs[2]}},
		{"AC-34_type_and_project", EventsQuery{Type: model.EventProgress, Project: project, Limit: 100},
			[]int64{seqs[0], seqs[3]}},
		{"AC-34_after_is_exclusive", EventsQuery{After: seqs[0], Type: model.EventProgress, Limit: 100},
			[]int64{seqs[2], seqs[3]}},
		{"AC-34_limit_cuts_the_page", EventsQuery{Type: model.EventProgress, Limit: 1}, []int64{seqs[0]}},
		{"AC-34_no_match_is_empty", EventsQuery{Task: "ghost", Limit: 100}, []int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evs, err := s.EventsFiltered(ctx, tc.q)
			if err != nil {
				t.Fatalf("EventsFiltered: %v", err)
			}
			got := []int64{}
			for _, e := range evs {
				got = append(got, e.Seq)
			}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("seqs (-want +got):\n%s", d)
			}
		})
	}
}

// see SCENARIOS AC-34, SQ-45: the type and task filters read through their index; the project filter walks the seq
// key in order, since events keep no project index; none sorts in a temp B-tree.
func TestAC34EventsFilteredUsesIndexes(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	seedFilterEvents(t, s)
	for _, tc := range []struct {
		q    EventsQuery
		want string
	}{
		{EventsQuery{Type: model.EventProgress, Limit: 1}, "INDEX events_type"},
		{EventsQuery{Task: holderA, Limit: 1}, "INDEX events_task"},
		{EventsQuery{Project: project, Limit: 1}, "SEARCH e USING INTEGER PRIMARY KEY (rowid>?)"},
	} {
		sqlText, _ := eventsFilteredSQL(tc.q)
		plan := strings.Join(queryPlan(ctx, t, s, sqlText), "; ")
		if !strings.Contains(plan, tc.want) || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("query %q plans as %q; want %q and no temp B-tree", sqlText, plan, tc.want)
		}
	}
}
