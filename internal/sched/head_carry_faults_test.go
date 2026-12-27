package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS GH-105, GH-104
func TestCarriedHeadUnreadableStore(t *testing.T) {
	r, run := pushedRig(t)
	task := r.task("a1")
	for _, c := range []struct {
		name string
		call func(ctx context.Context, p config.Project) error
	}{
		{"GH-105_the_start_head", func(ctx context.Context, _ config.Project) error {
			_, err := r.s.carriedHead(ctx, run, headSecond)
			return err
		}},
		{"GH-105_the_nudges", func(ctx context.Context, p config.Project) error {
			return r.s.tellCarried(ctx, p, run, prNumber, headSecond)
		}},
		{"GH-104_the_scope_answer", func(ctx context.Context, p config.Project) error {
			fresh := run
			fresh.Result = nil
			_, err := r.s.headLeftRed(ctx, p, task, fresh)
			return err
		}},
		{"GH-104_the_run_timers", func(ctx context.Context, p config.Project) error {
			return r.s.rearmWorking(ctx, p, task, run)
		}},
		{"GH-105_the_run_of_a_gate", func(ctx context.Context, _ config.Project) error {
			_, err := r.s.checkedHead(ctx, run)
			return err
		}},
		{"GH-105_the_heads_of_a_merge", func(ctx context.Context, p config.Project) error {
			return r.s.beginMerge(ctx, mergeJob{p: p, run: run, pr: prNumber})
		}},
		{"GH-105_the_new_head_of_a_gate", func(ctx context.Context, p config.Project) error {
			taken, err := r.s.gatingHead(ctx, p, run, prNumber, headed(pendingPR(), headSecond), nil)
			if !taken {
				t.Error("gatingHead = not taken on an unreadable store, want no way to the gate")
			}
			return err
		}},
		{"GH-105_the_gate_waits", func(ctx context.Context, p config.Project) error {
			return r.s.leaveGate(ctx, p, run, headSecond)
		}},
		{"GH-105_the_gate_answer", func(ctx context.Context, p config.Project) error {
			_, err := r.s.uncheckedHead(ctx, p, run, prNumber, gate.Result{Head: headSecond})
			return err
		}},
		{"GH-104_the_task_of_a_newer_head", func(ctx context.Context, p config.Project) error {
			return r.s.readTaskHead(ctx, p, "a1")
		}},
		{"GH-104_the_head_retry", func(ctx context.Context, _ config.Project) error {
			r.s.heads.moving["a1"] = headSecond
			defer delete(r.s.heads.moving, "a1")
			driven, err := r.s.headDriven(ctx, "a1", headSecond)
			if driven {
				t.Error("headDriven = true on an unreadable store, want false")
			}
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var err error
			r.onLoop(func(ctx context.Context) {
				ctx, cancel := context.WithCancel(ctx)
				cancel()
				err = c.call(ctx, r.alpha())
			})
			if err == nil {
				t.Error("error = nil on an unreadable store, want it returned")
			}
		})
	}
}

// see SCENARIOS GH-105
func TestToReportedOfAStalledRun(t *testing.T) {
	r, run := pushedRig(t)
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunStalled, ""); err != nil {
			return err
		}
		cur, err := tx.Run(ctx, run.ID)
		if err != nil {
			return err
		}
		return toReported(ctx, tx, cur, HeadDetail)
	})
	if got := r.run(run.ID).State; got != model.RunReported {
		t.Errorf("run = %s, want %s", got, model.RunReported)
	}
}

// see SCENARIOS WD-37
func TestWatchWorking(t *testing.T) {
	at := func(typ runtime.RunEventType) *watch {
		return &watch{seen: true, streaming: true, last: runtime.RunEvent{Type: typ}}
	}
	lost := at(runtime.RunEventWorking)
	lost.unknown = true
	for _, c := range []struct {
		name string
		w    *watch
		want bool
	}{
		{"WD-37_no_watch", nil, false}, {"WD-37_a_lost_status", lost, false},
		{"WD-37_an_idle_agent", at(runtime.RunEventIdle), false}, {"WD-37_a_dialog", at(runtime.RunEventDialog), false},
		{"WD-37_a_working_agent", at(runtime.RunEventWorking), true},
		{"WD-37_background_work", at(runtime.RunEventBackground), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.w.working(); got != c.want {
				t.Errorf("working = %v, want %v", got, c.want)
			}
		})
	}
}
