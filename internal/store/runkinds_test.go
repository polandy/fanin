package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS LD-34: every run that has not ended is live, with the kind it started with.
func TestLD34LiveRuns(t *testing.T) {
	const kindRun, kindTask = "local", "claude"
	s, _ := newStore(t)
	var want []LiveRun
	add := func(id string, state model.RunState, runKind, taskKind string) {
		k := task(id)
		k.WorkerKind = taskKind
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, k); err != nil {
				return err
			}
			return tx.CreateRun(ctx, model.Run{ID: model.RunID(id + "-run-1"), TaskID: k.ID, Number: 1, State: state,
				Kind: runKind})
		})
	}
	for _, state := range model.AllRunStates {
		id := "s-" + string(state)
		add(id, state, kindRun, kindTask)
		if !state.Terminal() {
			want = append(want, LiveRun{Run: model.RunID(id + "-run-1"), Task: model.TaskID(id), Project: project, Kind: kindRun})
		}
	}
	add("t-old", model.RunWorking, "", kindTask)
	add("t-older", model.RunWorking, "", "")
	want = append(want, LiveRun{Run: "t-old-run-1", Task: "t-old", Project: project, Kind: kindTask},
		LiveRun{Run: "t-older-run-1", Task: "t-older", Project: project})
	got, err := s.LiveRuns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(want, func(a, b LiveRun) int { return strings.Compare(string(a.Run), string(b.Run)) })
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("live runs (-want +got):\n%s", d)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LiveRuns(t.Context()); err == nil {
		t.Errorf("LiveRuns of a closed store = %v, want an error", got)
	}
}
