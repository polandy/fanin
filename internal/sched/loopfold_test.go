package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestRP52FoldedFlagsResume: a merging or merge_locked phase that migration 0103 wrote from a dropped task_loop column
// resumes to the action the column gave before (SCENARIOS RP-52).
// see SCENARIOS RP-52
func TestRP52FoldedFlagsResume(t *testing.T) {
	parallel(t)
	for _, c := range []struct {
		name   string
		phase  model.TaskPhase
		before store.LoopState
		want   resumeAction
	}{
		{"RP-52_a_merging_phase_from_the_merging_column_merges_again", model.PhaseMerging,
			store.LoopState{Merging: true, GatedHead: headFirst}, resumeMergeAgain},
		{"RP-52_a_merge_locked_phase_from_the_held_column_keeps_the_held_merge", model.PhaseMergeLocked,
			store.LoopState{Held: true, GatedHead: headFirst}, resumeHeldMerge},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.st.SetPhaser(phaser{stats: &metrics.Loop{}})
			const id model.TaskID = "a1"
			seedPhase(t, h.st, id, phaseFixture{phase: model.PhasePROpen, state: model.TaskGating,
				loop: store.LoopState{GatedHead: headFirst}})
			// What migration 0103 writes for a row whose dropped column held the flag: the phase alone.
			rawSQL(t, h.path, `UPDATE tasks SET phase = '`+string(c.phase)+`' WHERE id = 'a1'`)
			loops, err := h.st.LoopStates(t.Context())
			if err != nil || len(loops) != 1 {
				t.Fatalf("LoopStates = %v, %v; want the one row", loops, err)
			}
			l := loops[0]
			if l.Merging != c.before.Merging || l.Held != c.before.Held || l.GatedHead != headFirst {
				t.Fatalf("loop state read back = %+v, want the flags of %+v", l, c.before)
			}
			stored, err := h.st.TaskPhases(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got := DerivePhase(model.Task{ID: id, State: model.TaskGating}, l, nil); got != stored[id].Phase {
				t.Fatalf("derived phase %s, stored %s: the read-back loop state must give the stored phase", got,
					stored[id].Phase)
			}
			for _, armed := range []bool{false, true} {
				act, err := planResume(resumeRow{phase: stored[id].Phase, loop: l, gateArmed: armed})
				if err != nil {
					t.Fatal(err)
				}
				if before := beforeResume(model.TaskGating, c.before, armed); act != before || act != c.want {
					t.Errorf("armed=%t: action = %s, want %s (before %s)", armed, act, c.want, before)
				}
			}
		})
	}
}
