package repeat_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/drain/repeat"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	token   = "tok-r1"
	project = "alpha"
	headA   = "aaaa"
	headB   = "bbbb"
	branch  = "feat/x"
)

var errHead = errors.New("git: no worktree")

// fakeVerify answers Head with head and counts Run calls.
type fakeVerify struct {
	mu     sync.Mutex
	head   string
	headEr error
	runs   int
	res    faninmcp.VerifyResult
	err    error
	// during runs inside the call, e.g. to end the run meanwhile.
	during   func()
	headHook func()
}

// onHead runs hook once inside the next Head call.
func (f *fakeVerify) onHead(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headHook = hook
}

func (f *fakeVerify) Head(_ context.Context, _ model.RunID, tok string) (string, error) {
	f.mu.Lock()
	hook := f.headHook
	f.headHook = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if tok != token {
		return "", errors.New("wrong token")
	}
	return f.head, f.headEr
}

func (f *fakeVerify) Run(_ context.Context, _ model.RunID, tok string) (faninmcp.VerifyResult, error) {
	f.mu.Lock()
	f.runs++
	f.mu.Unlock()
	if tok != token {
		return faninmcp.VerifyResult{}, errors.New("wrong token")
	}
	if f.during != nil {
		f.during()
	}
	return f.res, f.err
}

type fakePush struct {
	got []faninmcp.Push
	ans faninmcp.PushAnswer
	err error
	// during runs inside the push, e.g. to start a drain meanwhile.
	during func()
}

func (f *fakePush) Push(_ context.Context, _ model.RunID, tok string, in faninmcp.Push) (faninmcp.PushAnswer, error) {
	if tok != token {
		return faninmcp.PushAnswer{}, errors.New("wrong token")
	}
	f.got = append(f.got, in)
	if f.during != nil {
		f.during()
	}
	return f.ans, f.err
}

type told struct {
	run  model.RunID
	text string
}

type env struct {
	st     *store.Store
	path   string
	clk    *clock.Manual
	verify *fakeVerify
	push   *fakePush
	told   []told
	tellEr error
}

func newEnv(t *testing.T) *env {
	t.Helper()
	clk := clock.NewManual(time.Unix(1_800_000_000, 0))
	path := storetest.Path(t)
	e := &env{st: storetest.OpenFile(t, path, clk, nil), path: path, clk: clk, verify: &fakeVerify{head: headA},
		push: &fakePush{}}
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "x", Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Token: token, State: model.RunWorking})
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) repeater(t *testing.T, ds *drain.State) *repeat.Repeater {
	t.Helper()
	r, err := repeat.New(repeat.Deps{Store: e.st, Verify: e.verify, Push: e.push, Drain: ds,
		Tell: func(_ context.Context, p string, run model.Run, text string) error {
			if p != project {
				t.Errorf("tell project %q, want %q", p, project)
			}
			e.told = append(e.told, told{run: run.ID, text: text})
			return e.tellEr
		}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) repeats(t *testing.T) []store.Repeat {
	t.Helper()
	got, err := e.st.Repeats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// see SCENARIOS RP-60: a refused verify is stored with the worktree's head and the 503 text tells the worker
// fanind repeats it; after the restart it runs once on that head, the worker gets the result in its pane, the row
// goes and a second replay runs nothing.
func TestRP60VerifyIsRepeatedOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	text, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{faninmcp.ToolVerify, headA, "after the restart", "do not report blocked"} {
		if !strings.Contains(text, want) {
			t.Errorf("503 text %q does not name %q", text, want)
		}
	}
	e.verify.res = faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{"lint"}}
	restarted := e.repeater(t, drain.New())
	if err := restarted.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if e.verify.runs != 1 || len(e.told) != 1 || !strings.Contains(e.told[0].text, "verify pass: lint") ||
		!strings.Contains(e.told[0].text, headA) {
		t.Fatalf("runs %d, told %+v; want one run and its result in the pane", e.verify.runs, e.told)
	}
	if got := e.repeats(t); len(got) != 0 {
		t.Errorf("repeats after the replay = %+v, want none", got)
	}
	if err := restarted.Replay(ctx); err != nil || e.verify.runs != 1 {
		t.Errorf("second replay: %v, runs %d; want nothing run again", err, e.verify.runs)
	}
}

// see SCENARIOS RP-59, RP-60: a verify the limit cut is told as stopped by the deploy, not failed, and repeated.
func TestRP60CutVerifyIsRepeated(t *testing.T) {
	e := newEnv(t)
	text, err := e.repeater(t, nil).Hold(context.Background(), "r1", token, store.RepeatVerify, nil, drain.ErrInterrupted)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "stopped") || !strings.Contains(text, "not a failure") {
		t.Errorf("503 text %q does not say the run was stopped and is no failure", text)
	}
	if got := e.repeats(t); len(got) != 1 || got[0].Head != headA {
		t.Errorf("repeats = %+v, want the verify at %s", got, headA)
	}
}

// see SCENARIOS RP-60: a refused push is repeated with its branch, title and body; the answer goes to the pane.
func TestRP60PushIsRepeated(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	in := faninmcp.Push{Branch: branch, Title: "T", Body: "B"}
	if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatPush, &in, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	e.push.ans = faninmcp.PushAnswer{Pushed: headA, PR: 7, URL: "https://forge/pr/7", Opened: true}
	if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]faninmcp.Push{in}, e.push.got); diff != "" {
		t.Errorf("pushes (-want +got):\n%s", diff)
	}
	if len(e.told) != 1 || !strings.Contains(e.told[0].text, "PR #7") {
		t.Errorf("told = %+v, want the push answer", e.told)
	}
}

// see SCENARIOS RP-60: a refused push, a failed verify and a call that cannot run reach the pane as their text.
func TestRP60RefusalsReachThePane(t *testing.T) {
	ctx := context.Background()
	t.Run("push_refused", func(t *testing.T) {
		e := newEnv(t)
		in := faninmcp.Push{Branch: branch}
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatPush, &in, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		e.push.err = errors.New("verify fail at step lint")
		if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if len(e.told) != 1 || !strings.Contains(e.told[0].text, "verify fail at step lint") {
			t.Errorf("told = %+v, want the refusal", e.told)
		}
	})
	t.Run("verify_cannot_run", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		e.verify.err = errors.New("no shell")
		e.tellEr = errors.New("pane gone")
		if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if len(e.told) != 1 || !strings.Contains(e.told[0].text, "no shell") || len(e.repeats(t)) != 0 {
			t.Errorf("told = %+v, repeats %+v; want the error told once and the row gone", e.told, e.repeats(t))
		}
	})
}

// see SCENARIOS RP-60: a head that moved during the restart drops the repeat: nothing runs, nothing is told.
func TestRP60HeadMovedDropsTheRepeat(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	e.verify.head = headB
	if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if e.verify.runs != 0 || len(e.told) != 0 || len(e.repeats(t)) != 0 {
		t.Errorf("runs %d, told %+v, repeats %+v; want the repeat dropped", e.verify.runs, e.told, e.repeats(t))
	}
}

// see SCENARIOS RP-60, RP-62: a run that ended before the replay, or while the repeat ran, gets nothing.
func TestRP62EndedRunGetsNothing(t *testing.T) {
	ctx := context.Background()
	end := func(t *testing.T, e *env) {
		t.Helper()
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, "r1", model.RunCanceled, "gone")
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("before", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		end(t, e)
		if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if e.verify.runs != 0 || len(e.told) != 0 {
			t.Errorf("runs %d, told %+v; want nothing", e.verify.runs, e.told)
		}
	})
	t.Run("meanwhile", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		e.verify.during = func() { end(t, e) }
		if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if e.verify.runs != 1 || len(e.told) != 0 || len(e.repeats(t)) != 0 {
			t.Errorf("runs %d, told %+v, repeats %+v; want no message and no row", e.verify.runs, e.told,
				e.repeats(t))
		}
	})
}

// see SCENARIOS RP-62: a repeat that a crash cut after its start is not run a second time; the worker is told to
// call the tool again. A restart that failed before the replay (the old build is back) replays the row once.
func TestRP62CrashDuringTheRestart(t *testing.T) {
	ctx := context.Background()
	t.Run("old_build_back_before_the_replay", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		e.st = storetest.OpenFile(t, e.path, e.clk, nil)
		if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if e.verify.runs != 1 || len(e.told) != 1 {
			t.Errorf("runs %d, told %+v; want one repeat after the reopen", e.verify.runs, e.told)
		}
	})
	t.Run("crash_after_the_start", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, _, err := tx.StartRepeat(ctx, "r1", store.RepeatVerify)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if e.verify.runs != 0 || len(e.told) != 1 || !strings.Contains(e.told[0].text, "call "+faninmcp.ToolVerify) {
			t.Errorf("runs %d, told %+v; want no second run and a call-again note", e.verify.runs, e.told)
		}
	})
	t.Run("draining_again_keeps_the_row", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		e.verify.err = drain.ErrDraining
		if err := e.repeater(t, drain.New()).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if got := e.repeats(t); len(got) != 1 || got[0].Started || len(e.told) != 0 {
			t.Errorf("repeats %+v, told %+v; want the row kept for the next restart", got, e.told)
		}
	})
	t.Run("replay_waits_out_a_drain", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.repeater(t, nil).Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
			t.Fatal(err)
		}
		ds := drain.New()
		ds.Stop()
		if err := e.repeater(t, ds).Replay(ctx); err != nil {
			t.Fatal(err)
		}
		if e.verify.runs != 0 || len(e.repeats(t)) != 1 {
			t.Errorf("runs %d in a drain, want none and the row kept", e.verify.runs)
		}
	})
}

// see SCENARIOS RP-60: a live call after the restart takes the repeat over; a head that cannot be read stores
// nothing and answers the plain drain text.
func TestRP60TakenAndUnreadableHead(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := e.repeater(t, nil)
	if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); err != nil {
		t.Fatal(err)
	}
	if err := r.Taken(ctx, "r1", store.RepeatVerify); err != nil || len(e.repeats(t)) != 0 {
		t.Errorf("Taken = %v, repeats %+v; want the row gone", err, e.repeats(t))
	}
	e.verify.headEr = errHead
	if _, err := r.Hold(ctx, "r1", token, store.RepeatVerify, nil, drain.ErrDraining); !errors.Is(err, errHead) {
		t.Errorf("Hold with an unreadable head = %v, want its error", err)
	}
	if _, err := r.Hold(ctx, "r1", token, store.RepeatPush, nil, drain.ErrDraining); err == nil {
		t.Error("Hold of a push without its input = nil, want an error")
	}
	if len(e.repeats(t)) != 0 {
		t.Errorf("repeats = %+v, want none stored", e.repeats(t))
	}
	if _, err := repeat.New(repeat.Deps{}); !errors.Is(err, repeat.ErrDeps) {
		t.Errorf("New without deps = %v, want ErrDeps", err)
	}
}
