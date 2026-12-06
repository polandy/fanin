package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestDP8ProjectEvents covers SCENARIOS DP-8: the self-deploy reads its state back from the project's events.
func TestDP8ProjectEvents(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	wait := func(project string, w model.DeployWait) model.Event {
		return model.Event{Type: model.EventDeployWaiting, Project: project, Attrs: map[string]string{model.AttrReason: string(w)}}
	}
	if _, err := s.LastProjectEvent(ctx, "alpha", model.EventDeployWaiting); !errors.Is(err, ErrNotFound) {
		t.Errorf("LastProjectEvent of an empty log = %v, want ErrNotFound", err)
	}
	var first int64
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		if first, err = tx.AppendEvent(ctx, wait("alpha", model.WaitMerge)); err != nil {
			return err
		}
		for _, ev := range []model.Event{wait("beta", model.WaitBuild), wait("alpha", model.WaitPostMerge)} {
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return nil
	})
	reasons := func(evs ...model.Event) []string {
		var out []string
		for _, ev := range evs {
			out = append(out, ev.Project+"/"+ev.Attrs[model.AttrReason])
		}
		return out
	}
	last, err := s.LastProjectEvent(ctx, "alpha", model.EventDeployWaiting)
	if err != nil || last.Seq != first+2 {
		t.Errorf("LastProjectEvent = %+v, %v; want seq %d", last, err, first+2)
	}
	for _, tc := range []struct {
		name  string
		after int64
		want  []string
	}{
		{"all", 0, []string{"alpha/merge", "alpha/post_merge"}},
		{"after_the_first", first, []string{"alpha/post_merge"}},
		{"after_the_last", first + 2, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.ProjectEventsAfter(ctx, "alpha", model.EventDeployWaiting, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, reasons(got...)); diff != "" {
				t.Errorf("ProjectEventsAfter (-want +got):\n%s", diff)
			}
		})
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectEventsAfter(ctx, "alpha", model.EventDeployWaiting, 0); err == nil {
		t.Error("ProjectEventsAfter on a closed store = nil, want an error")
	}
	if _, err := s.LastProjectEvent(ctx, "alpha", model.EventDeployWaiting); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("LastProjectEvent on a closed store = %v, want an error that is not ErrNotFound", err)
	}
}
