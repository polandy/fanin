package owner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	companionPR  = 7
	ownedConfig  = "internal/config/"
	schemaPath   = "config/schema/forges.schema.json"
	heldAPI      = "internal/api/api.go"
	configSource = "internal/config/config.go"
	head1, head2 = "aaa111", "bbb222"
)

// companionEnv is a store at path with the running t1 owning internal/config/ and the running h1 holding held.
type companionEnv struct {
	t    *testing.T
	st   *store.Store
	path string
	clk  clock.Clock
}

func newCompanionEnv(t *testing.T, held ...string) *companionEnv {
	t.Helper()
	e := &companionEnv{t: t, path: storetest.Path(t), clk: clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))}
	e.st = storetest.OpenFile(t, e.path, e.clk, nil)
	e.tx(func(ctx context.Context, tx *store.Tx) error {
		for id, paths := range map[model.TaskID][]string{taskID: {ownedConfig}, "h1": held} {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Shape: model.ShapePR, AllowedPaths: paths}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
				return err
			}
		}
		if err := tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "h1-run-1", TaskID: "h1", Number: 1})
	})
	return e
}

func (e *companionEnv) tx(fn func(context.Context, *store.Tx) error) {
	e.t.Helper()
	if err := e.st.Transition(e.t.Context(), fn); err != nil {
		e.t.Fatal(err)
	}
}

// request is a widening of t1 by paths with the schema rule.
func request(paths ...string) AutoWiden {
	return AutoWiden{Task: taskID, RunID: runID, Paths: paths, Enabled: true, Why: "test", PR: companionPR,
		Companions: &scope.CompanionFacts{BaseFiles: []string{configSource, heldAPI, schemaPath},
			Rules: []scope.CompanionRule{{When: "internal/config/**", Allow: "config/schema/**"}}}}
}

func (e *companionEnv) widen(w AutoWiden) (scope.Refusal, error) {
	var r scope.Refusal
	err := e.st.Transition(e.t.Context(), func(ctx context.Context, tx *store.Tx) (err error) {
		r, err = AutoWidenTx(ctx, tx, w)
		return err
	})
	return r, err
}

// want widens by w and checks the refusal.
func (e *companionEnv) want(w AutoWiden, want scope.Refusal) {
	e.t.Helper()
	if got, err := e.widen(w); err != nil || got != want {
		e.t.Fatalf("widen by %v = %q, %v; want %q", w.Paths, got, err, want)
	}
}

// review stores a not-ready review of head whose ledger holds blockers.
func (e *companionEnv) review(head string, verdict model.ReviewVerdict, blockers ...model.Blocker) {
	e.t.Helper()
	e.tx(func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, taskID)
		if err != nil {
			return err
		}
		if _, err := tx.SaveBlockers(ctx, task, companionPR, blockers, nil, model.BlockerProgress{Rounds: 1}); err != nil {
			return err
		}
		return verdictEvent(ctx, tx, model.EventReviewResult, string(verdict), head)
	})
}

// gateRed stores a red gate verdict on head.
func (e *companionEnv) gateRed(head string) {
	e.t.Helper()
	e.tx(func(ctx context.Context, tx *store.Tx) error {
		return verdictEvent(ctx, tx, model.EventGateVerdict, string(model.VerdictRed), head)
	})
}

func verdictEvent(ctx context.Context, tx *store.Tx, typ model.EventType, verdict, head string) error {
	attrs := model.Attrs{model.AttrVerdict: verdict}
	if head != "" {
		attrs[model.AttrHead] = head
	}
	_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: proj, TaskID: taskID, RunID: runID, Attrs: attrs})
	return err
}

func blocker(head, evidence string, status model.BlockerStatus, class model.BlockerClass) model.Blocker {
	return model.Blocker{ID: "b-" + head, Class: class, Summary: "s", Evidence: evidence, Acceptance: "a", Status: status,
		Head: head}
}

// see SCENARIOS SC-37
func TestAutoWidenCompanionSC37(t *testing.T) {
	t.Run("SC-37_a_schema_file_a_running_task_holds_widens_and_the_decision_names_the_rule", func(t *testing.T) {
		e := newCompanionEnv(t, schemaPath)
		e.want(request(schemaPath), "")
		ds, err := e.st.TaskDecisions(t.Context(), taskID)
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind ||
			!strings.Contains(ds[0].Why, "scope_companions internal/config/** -> config/schema/**") {
			t.Errorf("decisions = %+v, want one by fanind naming the rule", ds)
		}
		task, err := e.st.Task(t.Context(), taskID)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{ownedConfig, schemaPath}, task.AllowedPaths); d != "" {
			t.Errorf("t1 allowed_paths (-want +got):\n%s", d)
		}
		h, err := e.st.Task(t.Context(), "h1")
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{schemaPath}, h.AllowedPaths); d != "" || len(h.After) != 0 {
			t.Errorf("h1 after %v, allowed_paths (-want +got):\n%s", h.After, d)
		}
	})
	t.Run("SC-37_a_store_error_rolls_the_widening_back", func(t *testing.T) {
		e := newCompanionEnv(t, schemaPath)
		boom := errors.New("disk full")
		full := false
		e.st = storetest.OpenFile(t, e.path, e.clk, func(int, string) error {
			if full {
				return boom
			}
			return nil
		})
		full = true
		if _, err := e.widen(request(schemaPath)); !errors.Is(err, boom) {
			t.Fatalf("widen = %v, want %v", err, boom)
		}
		task, err := e.st.Task(t.Context(), taskID)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{ownedConfig}, task.AllowedPaths); d != "" {
			t.Errorf("t1 allowed_paths (-want +got):\n%s", d)
		}
	})
}

// see SCENARIOS SC-37
func TestAutoWidenCoveredSC37(t *testing.T) {
	for name, question := range map[string]bool{
		"SC-37_files_the_task_already_owns_pass_without_a_write": false,
		"SC-37_a_question_on_files_the_task_owns_is_answered":    true,
	} {
		t.Run(name, func(t *testing.T) {
			e := newCompanionEnv(t, schemaPath)
			e.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskAllowedPaths(ctx, taskID, []string{ownedConfig, schemaPath})
			})
			w := request(schemaPath)
			if question {
				q := model.OwnerQuestion{ID: "q1", TaskID: taskID, RunID: runID, Project: proj, Kind: model.QuestionScope,
					Cause: model.StopOther, Question: "widen?", WidenPaths: w.Paths,
					Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}}
				e.tx(func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.AskQuestion(ctx, q)
					return err
				})
				w.Question = &q
			}
			e.want(w, "")
			ds, err := e.st.Decisions(t.Context(), false)
			if err != nil || len(ds) != 0 {
				t.Errorf("decisions = %+v, %v; want none", ds, err)
			}
			if _, err := e.st.OpenTaskQuestion(t.Context(), taskID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("open question: %v, want none", err)
			}
		})
	}
}

// see SCENARIOS SC-38
func TestAutoWidenReviewBlockerSC38(t *testing.T) {
	named := "see " + heldAPI + ":3"
	open := blocker(head2, named, model.BlockerOpen, model.BlockerMustFix)
	cases := []struct {
		name string
		seed func(e *companionEnv)
		edit func(w *AutoWiden)
		want scope.Refusal
	}{
		{"a_blocker_of_the_newest_review", func(e *companionEnv) { e.review(head2, model.ReviewNotReady, open) }, nil, ""},
		{"a_failed_review_run_after_it_changes_nothing", func(e *companionEnv) {
			e.review(head2, model.ReviewNotReady, open)
			e.review(head2, model.ReviewFailed, open)
		}, nil, ""},
		{"only_the_worker's_request_names_the_file",
			func(e *companionEnv) {
				e.review(head2, model.ReviewNotReady, blocker(head2, "x", model.BlockerOpen, model.BlockerMustFix))
			},
			func(w *AutoWiden) { w.Why = named }, scope.RefusedOtherTask},
		{"a_blocker_of_an_older_review", func(e *companionEnv) {
			e.review(head2, model.ReviewNotReady, blocker(head1, named, model.BlockerOpen, model.BlockerMustFix))
		}, nil, scope.RefusedOtherTask},
		{"a_done_blocker", func(e *companionEnv) {
			e.review(head2, model.ReviewNotReady, blocker(head2, named, model.BlockerDone, model.BlockerMustFix))
		}, nil, scope.RefusedOtherTask},
		{"a_follow_up", func(e *companionEnv) {
			e.review(head2, model.ReviewNotReady, blocker(head2, named, model.BlockerOpen, model.BlockerFollowUp))
		}, nil, scope.RefusedOtherTask},
		{"a_newer_ready_review", func(e *companionEnv) {
			e.review(head2, model.ReviewNotReady, open)
			e.review(head2, model.ReviewReady, open)
		}, nil, scope.RefusedOtherTask},
		{"no_review_yet", func(*companionEnv) {}, nil, scope.RefusedOtherTask},
		{"a_task_without_a_PR", func(e *companionEnv) { e.review(head2, model.ReviewNotReady, open) },
			func(w *AutoWiden) { w.PR = 0 }, scope.RefusedOtherTask},
	}
	for _, tc := range cases {
		t.Run("SC-38_"+tc.name, func(t *testing.T) {
			e := newCompanionEnv(t, heldAPI)
			tc.seed(e)
			w := request(heldAPI)
			if tc.edit != nil {
				tc.edit(&w)
			}
			e.want(w, tc.want)
		})
	}
	t.Run("SC-38_an_unreadable_ledger_is_an_error_and_widens_nothing", func(t *testing.T) {
		e := newCompanionEnv(t, heldAPI)
		e.review(head2, model.ReviewNotReady, open)
		db, err := sql.Open("sqlite", "file:"+e.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), `UPDATE blocker_ledgers SET ledger = '{'`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := e.widen(request(heldAPI)); !errors.Is(err, ErrReviewUnreadable) {
			t.Fatalf("widen = %v, want ErrReviewUnreadable", err)
		}
	})
}

// see SCENARIOS SC-39
func TestAutoWidenRoundSC39(t *testing.T) {
	// batch is the nth group of k files, all in one directory so allowed_paths stays under its cap.
	batch := func(n, k int) []string {
		var out []string
		for i := range k {
			out = append(out, fmt.Sprintf("pkg/a/r%d_%d.go", n, i))
		}
		return out
	}
	full := func(t *testing.T) *companionEnv {
		e := newCompanionEnv(t, heldAPI)
		e.want(request(batch(0, scope.MaxSelfWidened)...), "")
		e.want(request(batch(1, 1)...), scope.RefusedSelfCap)
		return e
	}
	t.Run("SC-39_a_red_gate_verdict_on_a_new_head_starts_the_count_at_0", func(t *testing.T) {
		e := full(t)
		e.gateRed(head1)
		e.want(request(batch(1, scope.MaxSelfWidened)...), "")
		e.want(request(batch(2, 1)...), scope.RefusedSelfCap)
		e.gateRed(head1)
		e.review(head1, model.ReviewNotReady)
		e.want(request(batch(2, 1)...), scope.RefusedSelfCap)
		e.review(head2, model.ReviewNotReady)
		e.want(request(batch(2, 1)...), "")
	})
	t.Run("SC-39_a_ready_review_and_a_verdict_without_a_head_start_no_round", func(t *testing.T) {
		e := full(t)
		e.review(head1, model.ReviewReady)
		e.gateRed("")
		e.want(request(batch(1, 1)...), scope.RefusedSelfCap)
		e.gateRed(head1)
		e.want(request(batch(1, 1)...), "")
	})
	t.Run("SC-39_the_count_survives_a_daemon_restart", func(t *testing.T) {
		e := full(t)
		e.st = storetest.OpenFile(t, e.path, e.clk, nil)
		e.want(request(batch(1, 1)...), scope.RefusedSelfCap)
	})
	t.Run("SC-39_the_total_cap_still_refuses_across_rounds", func(t *testing.T) {
		e := newCompanionEnv(t, heldAPI)
		spread := func(n int) []string {
			var out []string
			for i := range scope.MaxSelfWidened {
				out = append(out, fmt.Sprintf("d%d_%d/x.go", n, i))
			}
			return out
		}
		e.want(request(spread(0)...), "")
		e.gateRed(head1)
		e.want(request(slices.Clone(spread(1))...), scope.RefusedEntryCap)
	})
}
