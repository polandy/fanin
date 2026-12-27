package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	restartFactsMigration = "0071_restart_facts.sql"
	// factRunA and factRunB are the runs of the restart fact fixture; factRunA ended before factRunB started.
	factRunA model.RunID = "fa-1"
	factRunB model.RunID = "fa-2"
	// verifyLint is a verify step; badOutcome is no verify outcome.
	verifyLint = "lint"
	badOutcome = "maybe"
)

// restartFactEvents is a task history that sets every timer, handover and restart fact more than once, in an order
// where only the newest counts.
func restartFactEvents(id model.TaskID) []model.Event {
	n := 0
	ev := func(typ model.EventType, run model.RunID, detail string, attrs model.Attrs) model.Event {
		n++
		return model.Event{Type: typ, Project: project, TaskID: id, RunID: run, Detail: detail, Attrs: attrs,
			At: t0.Add(time.Duration(n) * time.Second)}
	}
	step := func(run model.RunID, s string) model.Event {
		return ev(model.EventProgress, run, "reworded", model.Attrs{model.AttrVerifyStep: s})
	}
	outcome := func(run model.RunID, o model.VerifyOutcome) model.Event {
		return ev(model.EventProgress, run, "reworded", model.Attrs{model.AttrVerifyOutcome: string(o)})
	}
	return []model.Event{
		ev(model.EventMerged, "", "merged #7", model.Attrs{model.AttrHead: "aaa"}),
		ev(model.EventHookStarted, "", "hook", nil),
		ev(model.EventHookFailed, "", "boom", nil),
		ev(model.EventMerged, "", "merged #7", model.Attrs{model.AttrHead: shaABC}),
		ev(model.EventHookStarted, "", "hook", nil),
		ev(model.EventHookFinished, "", "ok", nil),
		ev(model.EventHookStarted, "", "hook again", nil),
		ev(model.EventResultReported, factRunA, "done_pr #7", nil),
		ev(model.EventGateRetried, "", "retry", nil),
		ev(model.EventGateVerdict, "", "green #7: first", nil),
		ev(model.EventOwnerGo, "", "go", nil),
		ev(model.EventOwnerGo, "", "go again", nil),
		ev(model.EventRunState, factRunA, "stalled: quiet", nil),
		ev(model.EventRunState, factRunA, string(model.RunWorking), nil),
		ev(model.EventRunState, factRunB, "spawn failed no pane", nil),
		ev(model.EventRunState, factRunB, "worker timeout: no heartbeat or result for 5m", nil),
		ev(model.EventRunState, factRunB, "rolled over: budget", nil),
		ev(model.EventRunState, factRunB, "nudge to pushed failed", nil),
		ev(model.EventRunState, factRunB, "stalled: again", nil),
		ev(model.EventProgress, factRunA, "verify: lint", nil),
		ev(model.EventProgress, factRunA, "verify: fail", nil),
		step(factRunB, "test"),
		outcome(factRunB, model.VerifyOutcomeBusy),
		ev(model.EventProgress, factRunA, "tests green", nil),
		step(factRunB, string(model.VerifyOutcomePass)),
		ev(model.EventResultReported, factRunB, "done_pr #7", nil),
		ev(model.EventRunState, factRunB, string(model.RunReported), nil),
		ev(model.EventAutoAnswered, "", "auto-answered t1: resume", nil),
		ev(model.EventAutoAnswered, "", "auto-answered t1: retry gate", nil),
		ev(model.EventArbiterRuled, "", "ruled", nil),
		ev(model.EventLateResult, factRunA, "done_pr", nil),
		ev(model.EventReconciled, factRunA, model.ReconcileLateKept+"fa-1 (done_pr)", nil),
		ev(model.EventLateResult, factRunA, "pushed", nil),
		ev(model.EventReconciled, factRunB, "stale question closed", nil),
	}
}

// oracleVerify is the verify note of a progress event, read the way the handover read the event log.
func oracleVerify(e model.Event) (step string, outcome model.VerifyOutcome, ok bool) {
	if e.Type != model.EventProgress {
		return "", "", false
	}
	if len(e.Attrs) > 0 {
		return e.Attrs[model.AttrVerifyStep], model.VerifyOutcome(e.Attrs[model.AttrVerifyOutcome]), true
	}
	note, ok := strings.CutPrefix(e.Detail, "verify: ")
	if !ok {
		return "", "", false
	}
	if o := model.VerifyOutcome(note); slices.Contains(model.VerifyOutcomes, o) {
		return "", o, true
	}
	return note, "", true
}

// restartFactsFromEvents derives every fact of task id from its event log, the way the scheduler read them before
// task_loop kept them: the oracle the stored facts must match.
func restartFactsFromEvents(t *testing.T, s *Store, id model.TaskID) DecisionFacts {
	t.Helper()
	f := factsFromEvents(t, s, id)
	evs, err := s.Events(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var errs []RunError
	for _, e := range evs {
		switch e.Type {
		case model.EventResultReported, model.EventGateRetried:
			f.AskedSeq = e.Seq
		case model.EventOwnerGo:
			f.GoSeq = e.Seq
		case model.EventMerged:
			f.MergedHead, f.HookStarts, f.HookStatus, f.HookDetail = e.Attrs[model.AttrHead], 0, "", ""
		case model.EventHookStarted:
			f.HookStarts++
			f.HookStatus, f.HookDetail = e.Type, e.Detail
		case model.EventHookFinished, model.EventHookFailed:
			f.HookStatus, f.HookDetail = e.Type, e.Detail
		case model.EventRunState:
			for _, p := range model.RunErrorDetails {
				if strings.HasPrefix(e.Detail, p) {
					errs = append(errs, RunError{Run: e.RunID, Detail: e.Detail})
					break
				}
			}
		}
		step, outcome, ok := oracleVerify(e)
		switch {
		case !ok:
		case outcome == model.VerifyOutcomePass:
			f.VerifyStep, f.FailedStep, f.FailedOutcome = "", "", ""
		case outcome == model.VerifyOutcomeFail || outcome == model.VerifyOutcomeTimeout:
			f.FailedStep, f.FailedOutcome, f.VerifyStep = f.VerifyStep, outcome, ""
		case outcome == model.VerifyOutcomeBusy:
			f.VerifyStep = ""
		default:
			f.VerifyStep = step
		}
	}
	if len(errs) > 0 {
		f.RunErrors = errs[max(0, len(errs)-RunErrorsKept):]
	}
	return f
}

// runFactsFromEvents derives the facts of run id of task task from the event log: the oracle of RunDecisionFacts.
func runFactsFromEvents(t *testing.T, s *Store, task model.TaskID, id model.RunID) RunDecisionFacts {
	t.Helper()
	evs, err := s.Events(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	f := RunDecisionFacts{RunID: id}
	for _, e := range evs {
		switch {
		case e.RunID != id:
		case e.Type == model.EventResultReported:
			f.ResultSeq = e.Seq
		case e.Type == model.EventRunState:
			f.StateSeq = e.Seq
		case e.Type == model.EventLateResult:
			f.LateSeq = e.Seq
		case e.Type == model.EventReconciled && slices.ContainsFunc(model.LateReconcileDetails,
			func(p string) bool { return strings.HasPrefix(e.Detail, p) }):
			f.LateDecidedSeq = e.Seq
		case e.Type == model.EventProgress:
			f.Progress = e.Detail
			if _, o, ok := oracleVerify(e); ok && o != "" {
				f.VerifyOutcome = o
			}
		}
	}
	return f
}

func runFacts(t *testing.T, s *Store, id model.RunID) RunDecisionFacts {
	t.Helper()
	got, err := s.RunDecisionFacts(context.Background(), id)
	if err != nil {
		t.Fatalf("RunDecisionFacts(%s): %v", id, err)
	}
	return got
}

// createFactRuns adds the two runs of the restart fact fixture to task id.
func createFactRuns(t *testing.T, s *Store, id model.TaskID) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: factRunA, TaskID: id, Number: 1, Slot: 1,
			State: model.RunRolledOver}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: factRunB, TaskID: id, Number: 2, Slot: 1, State: model.RunWorking})
	})
}

// restartPart keeps the facts migration 0071 added; the ones before it came from migration 0069.
func restartPart(f DecisionFacts) DecisionFacts {
	f.VerdictSeq, f.VerdictDetail, f.VerdictAt, f.ReviewRounds, f.Nudges, f.Reported = 0, "", time.Time{}, 0, nil, nil
	return f
}

// checkRestartFacts compares the stored facts of task id and its fixture runs, mapped by part, with the event log's.
func checkRestartFacts(t *testing.T, s *Store, id model.TaskID, part func(DecisionFacts) DecisionFacts) {
	t.Helper()
	if diff := cmp.Diff(part(restartFactsFromEvents(t, s, id)), part(decisionFacts(t, s, id))); diff != "" {
		t.Errorf("DecisionFacts(%s) (-want +got):\n%s", id, diff)
	}
	for _, run := range []model.RunID{factRunA, factRunB} {
		if diff := cmp.Diff(runFactsFromEvents(t, s, id, run), runFacts(t, s, run)); diff != "" {
			t.Errorf("RunDecisionFacts(%s) (-want +got):\n%s", run, diff)
		}
	}
}

func TestRestartFacts(t *testing.T) {
	ctx := context.Background()
	t.Run("RP-32_the_timer_handover_and_restart_facts_follow_their_events_and_survive_a_drop_and_a_reopen",
		func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fanin.db")
			s := openStore(t, path, clock.NewManual(t0))
			createTasks(t, s, holderA)
			createFactRuns(t, s, holderA)
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				for _, ev := range restartFactEvents(holderA) {
					if _, err := tx.AppendEvent(ctx, ev); err != nil {
						return err
					}
				}
				return tx.DropLoopState(ctx, holderA)
			})
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = openStore(t, path, clock.NewManual(t0))
			want := restartFactsFromEvents(t, s, holderA)
			if want.MergedHead != shaABC || want.HookStarts != 2 || want.HookStatus != model.EventHookStarted ||
				want.FailedStep != verifyLint || want.VerifyStep != string(model.VerifyOutcomePass) ||
				len(want.RunErrors) != RunErrorsKept || want.GoSeq <= want.VerdictSeq || want.AskedSeq <= want.VerdictSeq {
				t.Fatalf("the fixture lost its facts: %+v", want)
			}
			if got := runFactsFromEvents(t, s, holderA, factRunA); got.Progress != "tests green" || got.ResultSeq == 0 ||
				got.VerifyOutcome != model.VerifyOutcomeFail {
				t.Fatalf("the fixture lost the facts of %s: %+v", factRunA, got)
			}
			checkRestartFacts(t, s, holderA, func(f DecisionFacts) DecisionFacts { return f })
		})
	t.Run("RP-33_the_migration_backfills_the_restart_facts_from_the_events", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, restartFactsMigration))
		if err != nil {
			t.Fatalf("open before the migration: %v", err)
		}
		// CreateRun reads the current column lists; the old schema takes these later columns and drops them again.
		for _, ddl := range []string{`ALTER TABLE runs ADD COLUMN effort TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE runs ADD COLUMN hint_is_prompt INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE tasks ADD COLUMN intake_warnings TEXT NOT NULL DEFAULT '[]'`} {
			if _, err := old.db.ExecContext(ctx, ddl); err != nil {
				t.Fatal(err)
			}
		}
		addPermissionColumns(t, old)
		leanEventsOn(t, old)
		createTasks(t, old, holderA, holderB)
		createFactRuns(t, old, holderA)
		leanEventsOff(t, old)
		dropPermissionColumns(t, old)
		for _, col := range []string{"effort", "hint_is_prompt"} {
			if _, err := old.db.ExecContext(ctx, `ALTER TABLE runs DROP COLUMN `+col); err != nil {
				t.Fatal(err)
			}
		}
		for _, ev := range restartFactEvents(holderA) {
			attrs, err := ev.Attrs.Encode(ev.Type)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := old.db.ExecContext(ctx, `INSERT INTO events (type, project, task_id, run_id, at, detail,
				attrs) VALUES (?, ?, ?, ?, ?, ?, ?)`, string(ev.Type), ev.Project, string(ev.TaskID),
				string(ev.RunID), toDB(ev.At), ev.Detail, attrs); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := old.db.ExecContext(ctx, `ALTER TABLE tasks DROP COLUMN intake_warnings`); err != nil {
			t.Fatal(err)
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		// The raw events skipped the facts of migration 0069, which ran before them; 0071 backfills only its own.
		checkRestartFacts(t, s, holderA, restartPart)
		if diff := cmp.Diff(restartFactsFromEvents(t, s, holderB), decisionFacts(t, s, holderB)); diff != "" {
			t.Errorf("DecisionFacts(%s) without events (-want +got):\n%s", holderB, diff)
		}
	})
	t.Run("RP-34_failure_paths", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA, holderB)
		createFactRuns(t, s, holderB)
		if _, err := s.RunDecisionFacts(ctx, "no-such-run"); !errors.Is(err, ErrNotFound) {
			t.Errorf("RunDecisionFacts of an unknown run = %v, want ErrNotFound, never zero facts", err)
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM task_loop WHERE task_id = ?`, string(holderA)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DecisionFacts(ctx, holderA); !errors.Is(err, ErrNotFound) {
			t.Errorf("DecisionFacts without a task_loop row = %v, want ErrNotFound", err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE task_loop SET run_errors = '[' WHERE task_id = ?`,
			string(holderB)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DecisionFacts(ctx, holderB); !errors.Is(err, ErrCorrupt) {
			t.Errorf("DecisionFacts with a broken run_errors = %v, want ErrCorrupt", err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventRunState, Project: project, TaskID: holderB,
				RunID: factRunB, Detail: model.DetailStalled + "quiet"})
			return err
		})
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("a run error onto a broken run_errors column = %v, want ErrCorrupt", err)
		}
		for _, tc := range []struct {
			name  string
			attrs model.Attrs
		}{
			{"EA-11_an_unknown_outcome", model.Attrs{model.AttrVerifyOutcome: badOutcome}},
			{"EA-11_both_a_step_and_an_outcome", model.Attrs{model.AttrVerifyStep: verifyLint,
				model.AttrVerifyOutcome: string(model.VerifyOutcomePass)}},
		} {
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: holderB,
					RunID: factRunB, Detail: "verify: x", Attrs: tc.attrs})
				return err
			})
			if !errors.Is(err, model.ErrInvalidAttrs) {
				t.Errorf("%s: AppendEvent = %v, want model.ErrInvalidAttrs", tc.name, err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RunDecisionFacts(ctx, factRunB); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("RunDecisionFacts on a closed store = %v, want a read error", err)
		}
	})
}

// TestVerifyProgressAttrs: the verify fact reads the step and outcome from the attrs of a progress event, not from
// its text, and an event without attrs through the legacy parse (SCENARIOS EA-9, EA-10).
func TestVerifyProgressAttrs(t *testing.T) {
	verifyEvent := func(detail string, attrs model.Attrs) model.Event {
		return model.Event{Type: model.EventProgress, Detail: detail, Attrs: attrs}
	}
	for _, tc := range []struct {
		name string
		ev   model.Event
		want verifyUpdate
		ok   bool
	}{
		{"EA-9_a_step_comes_from_the_attr_whatever_the_detail_says",
			verifyEvent("reworded", model.Attrs{model.AttrVerifyStep: verifyLint}), verifyUpdate{step: verifyLint}, true},
		{"EA-9_an_outcome_comes_from_the_attr_whatever_the_detail_says",
			verifyEvent("reworded", model.Attrs{model.AttrVerifyOutcome: "fail"}),
			verifyUpdate{outcome: model.VerifyOutcomeFail}, true},
		{"EA-9_a_step_named_like_an_outcome_stays_a_step",
			verifyEvent("verify: pass", model.Attrs{model.AttrVerifyStep: string(model.VerifyOutcomePass)}),
			verifyUpdate{step: string(model.VerifyOutcomePass)}, true},
		{"EA-9_a_progress_event_without_the_prefix_is_no_verify_note", verifyEvent("tests green", nil),
			verifyUpdate{}, false},
		{"EA-9_a_progress_event_with_empty_attrs_is_no_verify_note", verifyEvent("tests green", model.Attrs{}),
			verifyUpdate{}, false},
		{"EA-10_an_event_without_attrs_goes_through_the_legacy_parse_for_a_step", verifyEvent("verify: lint", nil),
			verifyUpdate{step: verifyLint}, true},
		{"EA-10_an_event_without_attrs_goes_through_the_legacy_parse_for_an_outcome",
			verifyEvent("verify: timeout", nil), verifyUpdate{outcome: model.VerifyOutcomeTimeout}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := verifyProgress(tc.ev)
			if err != nil || ok != tc.ok || got != tc.want {
				t.Errorf("verifyProgress = %+v, %v, %v; want %+v, %v", got, ok, err, tc.want, tc.ok)
			}
		})
	}
	t.Run("EA-10_legacyVerifyProgress_cuts_the_prefix", func(t *testing.T) {
		if note, ok := legacyVerifyProgress("verify: test"); !ok || note != "test" {
			t.Errorf("legacyVerifyProgress = %q, %v", note, ok)
		}
		if _, ok := legacyVerifyProgress("tests green"); ok {
			t.Error("legacyVerifyProgress took a note without the prefix")
		}
	})
	t.Run("EA-11_a_malformed_verify_note_is_an_error", func(t *testing.T) {
		for _, attrs := range []model.Attrs{{model.AttrVerifyOutcome: badOutcome},
			{model.AttrVerifyStep: verifyLint, model.AttrVerifyOutcome: string(model.VerifyOutcomePass)}} {
			if _, ok, err := verifyProgress(verifyEvent("verify: x", attrs)); ok ||
				!errors.Is(err, model.ErrInvalidAttrs) {
				t.Errorf("verifyProgress(%v) ok = %v, err = %v; want model.ErrInvalidAttrs", attrs, ok, err)
			}
		}
	})
}
