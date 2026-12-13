package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestRecordLateResult covers SCENARIOS SC-19: a reported run's further result is a late_result with its PR as the
// pr attr; the run's result stays as it was; an invalid result and an unknown run write nothing.
func TestRecordLateResult(t *testing.T) {
	cases := []struct {
		name    string
		run     model.RunID
		res     model.Result
		wantErr bool
		want    model.Attrs
	}{
		{name: "SC-19_a_done_pr_keeps_its_pr", run: "r1", res: model.Result{Kind: model.ResultDonePR, PR: 7},
			want: model.Attrs{model.AttrPR: "7"}},
		{name: "SC-19_a_result_without_a_pr_has_no_attr", run: "r1",
			res: model.Result{Kind: model.ResultNothing, Text: "x"}},
		{name: "SC-19_an_invalid_result_is_refused", run: "r1", res: model.Result{Kind: model.ResultDonePR},
			wantErr: true},
		{name: "SC-19_an_unknown_run_is_refused", run: "r9", res: model.Result{Kind: model.ResultDonePR, PR: 7},
			wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
			})
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				return tx.RecordLateResult(ctx, tc.run, tc.res)
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("RecordLateResult = %v, want error %t", err, tc.wantErr)
			}
			evs, rerr := s.Events(context.Background(), "t1")
			if rerr != nil {
				t.Fatal(rerr)
			}
			var late []model.Event
			for _, ev := range evs {
				if ev.Type == model.EventLateResult {
					late = append(late, ev)
				}
			}
			if tc.wantErr {
				if len(late) != 0 {
					t.Errorf("late_result events %+v, want none", late)
				}
				return
			}
			if len(late) != 1 || late[0].Detail != string(tc.res.Kind) {
				t.Fatalf("late_result events %+v, want one with detail %s", late, tc.res.Kind)
			}
			if got := late[0].Attrs; len(tc.want) != 0 || len(got) != 0 {
				if d := cmp.Diff(tc.want, got); d != "" {
					t.Errorf("attrs (-want +got):\n%s", d)
				}
			}
			run, rerr := s.Run(context.Background(), "r1")
			if rerr != nil {
				t.Fatal(rerr)
			}
			if run.Result != nil {
				t.Errorf("run result = %+v, want it untouched", run.Result)
			}
		})
	}
}
