package report

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// stepLint is the verify step of the progress record tests.
const stepLint = "lint"

// record returns the progress record of run r2; ok is false when it has none.
func (e *env) record(t *testing.T) (store.RunProgress, bool) {
	t.Helper()
	p, ok, err := e.st.RunProgress(context.Background(), "r2")
	if err != nil {
		t.Fatalf("RunProgress: %v", err)
	}
	return p, ok
}

// stall moves run r2 to stalled.
func (e *env) stall(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, "r2", model.RunStalled, "stalled: quiet")
	}); err != nil {
		t.Fatal(err)
	}
}

// unstalls returns the run_state events that moved r2 from stalled to working.
func (e *env) unstalls(t *testing.T) []model.Event {
	t.Helper()
	var out []model.Event
	for _, ev := range e.events(t, model.EventRunState) {
		if ev.Attrs[model.AttrRunFrom] == string(model.RunStalled) && ev.Attrs[model.AttrRunState] == string(model.RunWorking) {
			out = append(out, ev)
		}
	}
	return out
}

// fault makes every write to the progress record fail.
func (e *env) fault(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+e.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"INSERT", "UPDATE"} {
		if _, err := db.Exec(`CREATE TRIGGER fault_` + op + ` BEFORE ` + op +
			` ON run_progress BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS OB-15, EA-13
func TestProgressRecord(t *testing.T) {
	ctx := context.Background()
	t.Run("OB-15_seven_notes_append_no_event_wake_nothing_and_leave_one_record", func(t *testing.T) {
		e := newEnv(t)
		changed := e.st.Changed()
		for _, n := range []struct {
			text  string
			attrs model.Attrs
		}{
			{"verify: lint", model.Attrs{model.AttrVerifyStep: stepLint}},
			{"verify: test", model.Attrs{model.AttrVerifyStep: "test"}},
			{"verify: fail", model.Attrs{model.AttrVerifyOutcome: string(model.VerifyOutcomeFail)}},
			{"reading the failure", nil},
			{"fixing", nil},
			{"still fixing", nil},
			{"almost", nil},
		} {
			e.clk.Advance(time.Minute)
			if err := e.svc.ProgressAttrs(ctx, "r2", curToken, n.text, n.attrs); err != nil {
				t.Fatalf("ProgressAttrs(%q): %v", n.text, err)
			}
		}
		select {
		case <-changed:
			t.Error("a note of a working run signalled a store change")
		default:
		}
		if got := e.events(t, model.EventProgress); len(got) != 0 {
			t.Errorf("progress events = %+v, want none", got)
		}
		p, ok := e.record(t)
		if !ok || p.Note != "almost" || p.FailedStep != "test" || p.Notes != 7 || !p.At.Equal(e.clk.Now()) {
			t.Errorf("record = %+v (%t), want the last note, the failed test and 7 notes at %v", p, ok, e.clk.Now())
		}
	})

	t.Run("OB-15_a_note_moves_a_stalled_run_back_with_one_run_state_event", func(t *testing.T) {
		e := newEnv(t)
		e.stall(t)
		if err := e.svc.Progress(ctx, "r2", curToken, "back at it"); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Progress(ctx, "r2", curToken, "still here"); err != nil {
			t.Fatal(err)
		}
		run, err := e.st.Run(ctx, "r2")
		if err != nil || run.State != model.RunWorking {
			t.Fatalf("run = %s, %v; want working", run.State, err)
		}
		if got := e.unstalls(t); len(got) != 1 || got[0].Detail != model.DetailUnstalled {
			t.Errorf("un-stall events = %+v, want one with detail %q", got, model.DetailUnstalled)
		}
		if got := e.events(t, model.EventProgress); len(got) != 0 {
			t.Errorf("progress events = %+v, want none", got)
		}
		if p, ok := e.record(t); !ok || p.Note != "still here" || p.Notes != 2 {
			t.Errorf("record = %+v (%t), want both notes", p, ok)
		}
	})

	t.Run("OB-15_a_wrong_token_changes_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.stall(t)
		for _, tok := range []string{oldToken, ""} {
			if err := e.svc.Progress(ctx, "r2", tok, "sneaky"); !errors.Is(err, ErrToken) {
				t.Errorf("Progress with token %q = %v, want ErrToken", tok, err)
			}
		}
		if _, ok := e.record(t); ok {
			t.Error("a refused note wrote a record")
		}
		if run, err := e.st.Run(ctx, "r2"); err != nil || run.State != model.RunStalled {
			t.Errorf("run = %s, %v; want still stalled", run.State, err)
		}
	})

	t.Run("OB-15_a_failed_upsert_fails_the_report", func(t *testing.T) {
		for _, stalled := range []bool{false, true} {
			e := newEnv(t)
			if stalled {
				e.stall(t)
			}
			e.fault(t)
			if err := e.svc.Progress(ctx, "r2", curToken, "note"); err == nil {
				t.Errorf("Progress (stalled %t) over a failing store = nil, want the error", stalled)
			}
			want := model.RunWorking
			if stalled {
				want = model.RunStalled
			}
			if run, err := e.st.Run(ctx, "r2"); err != nil || run.State != want {
				t.Errorf("run = %s, %v; want %s: the failed note rolls back", run.State, err, want)
			}
		}
	})

	t.Run("EA-11_a_malformed_verify_note_fails_the_report", func(t *testing.T) {
		e := newEnv(t)
		err := e.svc.ProgressAttrs(ctx, "r2", curToken, "verify: x", model.Attrs{
			model.AttrVerifyStep: stepLint, model.AttrVerifyOutcome: string(model.VerifyOutcomePass)})
		if !errors.Is(err, model.ErrInvalidAttrs) {
			t.Errorf("ProgressAttrs = %v, want ErrInvalidAttrs", err)
		}
	})

	t.Run("OB-15_a_heartbeat_moves_a_stalled_run_back_and_writes_telemetry", func(t *testing.T) {
		e := newEnv(t)
		e.stall(t)
		if err := e.svc.Progress(ctx, "r2", curToken, ""); err != nil {
			t.Fatal(err)
		}
		if got := e.unstalls(t); len(got) != 1 {
			t.Errorf("un-stall events = %+v, want one", got)
		}
		if _, ok := e.record(t); ok {
			t.Error("a heartbeat wrote a progress record; it is no note")
		}
		rows, err := e.st.TaskTelemetry(ctx, "t1")
		if err != nil || len(rows) != 1 || rows[0].Kind != model.TelemetryHeartbeat {
			t.Errorf("telemetry = %+v, %v; want one heartbeat", rows, err)
		}
	})

	t.Run("AW-21_a_refused_stop_is_a_note_and_a_hook_beat", func(t *testing.T) {
		e := newEnv(t)
		e.stall(t)
		if ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStop}); !ans.Block {
			t.Fatalf("stop = %+v, want it refused", ans)
		}
		if p, ok := e.record(t); !ok || p.Note != model.ProgressStopRefused {
			t.Errorf("record = %+v (%t), want the refused stop", p, ok)
		}
		if got := e.kinds(t); len(got) != 1 || got[0] != model.TelemetryHookProgress {
			t.Errorf("telemetry = %v, want one hook beat", got)
		}
		if got := e.unstalls(t); len(got) != 1 {
			t.Errorf("un-stall events = %+v, want one", got)
		}
	})
}
