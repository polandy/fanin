package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const repeatHead = "abc"

// promptRuntime records the prompts it is sent; the rest of runtime.WorkerRuntime is not used here.
type promptRuntime struct {
	runtime.WorkerRuntime
	got []runtime.RunHandle
}

func (p *promptRuntime) Prompt(_ context.Context, h runtime.RunHandle, _ string) error {
	p.got = append(p.got, h)
	return nil
}

type headVerifier struct{}

func (headVerifier) Run(context.Context, model.RunID, string) (faninmcp.VerifyResult, error) {
	return faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}, nil
}

func (headVerifier) Head(context.Context, model.RunID, string) (string, error) {
	return repeatHead, nil
}

type noPush struct{}

func (noPush) Push(context.Context, model.RunID, string, faninmcp.Push) (faninmcp.PushAnswer, error) {
	return faninmcp.PushAnswer{}, nil
}

// see SCENARIOS RP-60: the replay tells the worker through the worker runtime's prompt in the run's pane; without
// a scheduler there is no pane and the row still goes.
func TestRP60RepeatTellsThePane(t *testing.T) {
	for _, tc := range []struct {
		name string
		rt   *promptRuntime
	}{{name: "pane", rt: &promptRuntime{}}, {name: "no_scheduler"}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := storetest.Open(t, clock.NewManual(time.Unix(1_800_000_000, 0)))
			if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "x", Shape: model.ShapePR}); err != nil {
					return err
				}
				if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Token: "tok",
					State: model.RunWorking}); err != nil {
					return err
				}
				return tx.PutRepeat(ctx, store.Repeat{RunID: "r1", Kind: store.RepeatVerify, Head: repeatHead})
			}); err != nil {
				t.Fatal(err)
			}
			var rt runtime.WorkerRuntime
			if tc.rt != nil {
				rt = tc.rt
			}
			r, err := newRepeats(st, headVerifier{}, noPush{}, rt, slog.New(slog.DiscardHandler), deps{drain: drain.New()})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Replay(ctx); err != nil {
				t.Fatal(err)
			}
			if tc.rt != nil && (len(tc.rt.got) != 1 || tc.rt.got[0].RunID != "r1" || tc.rt.got[0].Project != project) {
				t.Errorf("prompts = %+v, want one to run r1 of alpha", tc.rt.got)
			}
			if has, err := st.HasRepeat(ctx, "r1"); err != nil || has {
				t.Errorf("HasRepeat = %v, %v; want the row gone", has, err)
			}
		})
	}
}
