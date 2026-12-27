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

// watcher runs Repeater.Watch with each pass and each pane text signalled on a channel.
type watcher struct {
	r      *repeat.Repeater
	passes chan struct{}
	told   chan string
	done   chan struct{}
	stop   context.CancelFunc
}

func (e *env) watch(t *testing.T, ds *drain.State) *watcher {
	t.Helper()
	w := &watcher{passes: make(chan struct{}), told: make(chan string, 4), done: make(chan struct{})}
	r, err := repeat.New(repeat.Deps{Store: e.st, Verify: e.verify, Push: e.push, Drain: ds,
		AfterReplay: func() { w.passes <- struct{}{} },
		Tell: func(_ context.Context, _ string, _ model.Run, text string) error {
			w.told <- text
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	w.r = r
	return w
}

func (w *watcher) start() {
	ctx, cancel := context.WithCancel(context.Background())
	w.stop = cancel
	safego.Go(ctx, slog.Default(), func(ctx context.Context) {
		defer close(w.done)
		w.r.Watch(ctx)
	})
}

// end stops Watch while it waits between passes.
func (w *watcher) end() {
	w.stop()
	<-w.done
}

// see SCENARIOS RP-63: a canceled drain runs the stored calls at once, as a restart would; the worker gets the result
// in its pane and the row goes.
func TestRP63CanceledDrainRunsTheRepeats(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ds := drain.New()
	ds.Start()
	w := e.watch(t, ds)
	if _, err := w.r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	e.verify.res = faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	w.start()
	<-w.passes // the first pass ran while draining: nothing
	if e.verify.runs != 0 || len(e.repeats(t)) != 1 {
		t.Fatalf("while draining: runs %d, repeats %+v; want nothing run and the row kept", e.verify.runs, e.repeats(t))
	}
	if on, err := ds.Cancel(); !on || err != nil {
		t.Fatalf("Cancel = %v, %v; want the drain canceled", on, err)
	}
	if text := <-w.told; !strings.Contains(text, "repeated your fanin_verify") {
		t.Errorf("told %q, want the repeated verify's result", text)
	}
	<-w.passes
	w.end()
	if e.verify.runs != 1 || len(e.repeats(t)) != 0 {
		t.Errorf("runs %d, repeats %+v; want one run and the row gone", e.verify.runs, e.repeats(t))
	}
}

// see SCENARIOS RP-63: a call whose drain is canceled while fanind stores it still runs once it is stored.
func TestRP63CancelDuringHoldRunsTheRepeat(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ds := drain.New()
	ds.Start()
	w := e.watch(t, ds)
	w.start()
	<-w.passes
	e.verify.onHead(func() {
		if on, err := ds.Cancel(); !on || err != nil {
			t.Errorf("Cancel = %v, %v; want the drain canceled", on, err)
		}
		<-w.passes // Watch woke on the cancel and found no row yet
	})
	if _, err := w.r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	if text := <-w.told; !strings.Contains(text, "repeated your fanin_verify") {
		t.Errorf("told %q, want the repeated verify's result", text)
	}
	<-w.passes
	w.end()
	if got := e.repeats(t); len(got) != 0 {
		t.Errorf("repeats = %+v, want the row gone", got)
	}
}

// see SCENARIOS RP-62: a stop of fanind while the repeated call runs still ends its row, so the next start does not
// take it for a repeat a crash cut.
func TestRP62StopDuringTheCallEndsTheRow(t *testing.T) {
	e := newEnv(t)
	if _, err := e.repeater(t, nil).Hold(context.Background(), "r1", token, store.RepeatVerify, nil,
		drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.verify.during = cancel
	if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.repeats(t); len(got) != 0 {
		t.Errorf("repeats = %+v, want the row gone", got)
	}
	if len(e.told) != 1 {
		t.Errorf("told = %+v, want the result told once", e.told)
	}
}

// see SCENARIOS RP-62: a newer call of the same kind stored while the repeat runs is kept for the next replay.
func TestRP62NewerCallDuringTheRepeatIsKept(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.repeater(t, nil)
	if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	e.verify.during = func() {
		e.verify.head = headB
		if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Error(err)
		}
	}
	if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.repeats(t); len(got) != 1 || got[0].Head != headB || got[0].Started {
		t.Errorf("repeats = %+v, want the newer call at %s kept unstarted", got, headB)
	}
}

// see SCENARIOS RP-60: a repeated push counts as in flight in the drain until it returns, as the push route does
// (RP-20), so a drain started during its delivery holds instead of restarting fanind.
func TestRP60RepeatedPushCountsInTheDrain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	in := faninmcp.Push{Branch: branch}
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

// listedRepeater returns a Repeater that runs listed between the listing of the rows and the start of one.
func (e *env) listedRepeater(t *testing.T, listed func()) *repeat.Repeater {
	t.Helper()
	r, err := repeat.New(repeat.Deps{Store: e.st, Verify: e.verify, Push: e.push, Drain: drain.New(), Listed: listed,
		Tell: func(_ context.Context, _ string, run model.Run, text string) error {
			e.told = append(e.told, told{run: run.ID, text: text})
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// see SCENARIOS RP-62: a newer call of the same kind stored between the listing and the start is the one that runs;
// a row taken over meanwhile runs nothing and tells nothing.
func TestRP62NewerCallAfterTheListingRuns(t *testing.T) {
	ctx := context.Background()
	t.Run("newer_head", func(t *testing.T) {
		e := newEnv(t)
		r := e.repeater(t, nil)
		if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		e.verify.res = faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{"lint"}}
		replay := e.listedRepeater(t, func() {
			e.verify.head = headB
			if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
				t.Error(err)
			}
		})
		if err := replay.Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if e.verify.runs != 1 || len(e.told) != 1 || !strings.Contains(e.told[0].text, headB) {
			t.Errorf("runs %d, told %+v; want the newer call at %s run and told", e.verify.runs, e.told, headB)
		}
		if got := e.repeats(t); len(got) != 0 {
			t.Errorf("repeats = %+v, want none left", got)
		}
	})
	t.Run("same_head_new_text", func(t *testing.T) {
		e := newEnv(t)
		r := e.repeater(t, nil)
		old, newer := faninmcp.Push{Branch: branch, Title: "old"}, faninmcp.Push{Branch: branch, Title: "new"}
		if _, err := r.Hold(ctx, "r1", token, store.RepeatPush, &old, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		replay := e.listedRepeater(t, func() {
			if _, err := r.Hold(ctx, "r1", token, store.RepeatPush, &newer, drain.ErrDraining); err != nil {
				t.Error(err)
			}
		})
		if err := replay.Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if len(e.push.got) != 1 || e.push.got[0].Title != newer.Title || len(e.repeats(t)) != 0 {
			t.Errorf("pushed %+v, repeats %+v; want the newer text pushed once", e.push.got, e.repeats(t))
		}
	})
	t.Run("taken_over", func(t *testing.T) {
		e := newEnv(t)
		r := e.repeater(t, nil)
		if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		replay := e.listedRepeater(t, func() {
			if err := r.Taken(ctx, "r1", store.RepeatVerify); err != nil {
				t.Error(err)
			}
		})
		if err := replay.Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if e.verify.runs != 0 || len(e.told) != 0 {
			t.Errorf("runs %d, told %+v; want nothing run and nothing told", e.verify.runs, e.told)
		}
	})
}
