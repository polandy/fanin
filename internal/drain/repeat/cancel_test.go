package repeat_test

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/drain/repeat"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// see SCENARIOS RP-63: a canceled drain runs the stored calls at once, as a restart would; the worker gets the result
// in its pane and the row goes.
func TestRP63CanceledDrainRunsTheRepeats(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ds := drain.New()
	ds.Start()
	toldc := make(chan string, 1)
	r, err := repeat.New(repeat.Deps{Store: e.st, Verify: e.verify, Push: e.push, Drain: ds,
		Tell: func(_ context.Context, _ string, _ model.Run, text string) error {
			toldc <- text
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	e.verify.res = faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	done := make(chan struct{})
	safego.Go(ctx, slog.Default(), func(ctx context.Context) {
		defer close(done)
		r.Watch(ctx)
	})
	if on, err := ds.Cancel(); !on || err != nil {
		t.Fatalf("Cancel = %v, %v; want the drain canceled", on, err)
	}
	if text := <-toldc; !strings.Contains(text, "repeated your fanin_verify") {
		t.Errorf("told %q, want the repeated verify's result", text)
	}
	cancel()
	<-done
	if e.verify.runs != 1 || len(e.repeats(t)) != 0 {
		t.Errorf("runs %d, repeats %+v; want one run and the row gone", e.verify.runs, e.repeats(t))
	}
}

// see SCENARIOS RP-60: a repeated push counts as in flight in the drain until it returns, as the push route does
// (RP-20), so a drain started during its delivery holds instead of restarting fanind.
func TestRP60RepeatedPushCountsInTheDrain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	in := faninmcp.Push{Branch: "feat/x"}
	if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatPush, &in, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	ds := drain.New()
	var during []string
	var stage drain.Stage
	e.push.during = func() {
		ds.Start()
		during, stage = ds.Verifying(), ds.Stage()
	}
	if err := e.repeater(t, ds).Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(during, []string{"r1"}) || stage != drain.StageVerifyHold {
		t.Errorf("during the push: verifying %v, stage %q; want r1 in flight and the hold", during, stage)
	}
	if got := ds.Verifying(); len(got) != 0 {
		t.Errorf("after the push: verifying %v, want none", got)
	}
}

// see SCENARIOS RP-60: a head that cannot be read at the replay is no verdict: the worker is told to call again and
// nothing runs.
func TestRP60UnreadableHeadAtReplayTellsTheWorker(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	e.verify.headEr = errHead
	if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if e.verify.runs != 0 || len(e.told) != 1 || !strings.Contains(e.told[0].text, "call fanin_verify again") ||
		!strings.Contains(e.told[0].text, errHead.Error()) {
		t.Errorf("runs %d, told %+v; want nothing run and the worker told to call again", e.verify.runs, e.told)
	}
	if got := e.repeats(t); len(got) != 0 {
		t.Errorf("repeats = %+v, want the row gone", got)
	}
}
