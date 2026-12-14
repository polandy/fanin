package sched

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	verifyLint = "lint"
	verifyFail = "verify: fail"
)

// TestHandoverReadsVerifyAttrs: the next prompt names the failed step from attrs even when the detail is reworded
// (SCENARIOS EA-9).
func TestHandoverReadsVerifyAttrs(t *testing.T) {
	t.Run("EA-9_the_failed_step_in_the_next_prompt_comes_from_attrs", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		for _, a := range []model.Attrs{{model.AttrVerifyStep: verifyLint}, {model.AttrVerifyStep: "test"},
			{model.AttrVerifyOutcome: string(faninmcp.OutcomeFail)}} {
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "a1",
					RunID: run.ID, Detail: "reworded", Attrs: a})
				return err
			})
		}
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got, want := h.startSpec(AgentName("a1", 2)).Prompt, fmt.Sprintf(failedStep, "test", faninmcp.OutcomeFail); !strings.Contains(got, want) {
			t.Errorf("next prompt lacks %q:\n%s", want, got)
		}
	})
}

// TestHandoverKeepsItsTail: the handover carries the last lines of the run's tail although the ended run keeps
// only those lines (SCENARIOS SQ-34).
func TestHandoverKeepsItsTail(t *testing.T) {
	t.Run("SQ-34_the_next_prompt_carries_the_tail_lines_the_ended_run_kept", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		lines := make([]string, 100)
		for i := range lines {
			lines[i] = fmt.Sprintf("pane-line-%03d", i+1)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunTail(ctx, run.ID, strings.Join(lines, "\n"))
		})
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		prompt := h.startSpec(AgentName("a1", 2)).Prompt
		if !strings.Contains(prompt, lines[99]) || !strings.Contains(prompt, lines[100-HandoverTailLines]) ||
			strings.Contains(prompt, lines[100-HandoverTailLines-1]) {
			t.Errorf("next prompt does not carry exactly the last %d tail lines:\n%s", HandoverTailLines, prompt)
		}
		got := h.run(run.ID)
		if got.State != model.RunRolledOver || strings.Count(got.Tail, "\n")+1 != HandoverTailLines {
			t.Errorf("ended run = %v with %d tail lines; want rolled_over with %d", got.State,
				strings.Count(got.Tail, "\n")+1, HandoverTailLines)
		}
	})
}

func TestVerifyPrefixMatchesTheStoreFold(t *testing.T) {
	t.Run("EA-9_the_store_folds_the_prefix_verify_writes", func(t *testing.T) {
		if model.VerifyProgressPrefix != verify.ProgressPrefix {
			t.Errorf("model.VerifyProgressPrefix = %q, verify.ProgressPrefix = %q; keep them equal",
				model.VerifyProgressPrefix, verify.ProgressPrefix)
		}
		var outcomes []faninmcp.Outcome
		for _, o := range model.VerifyOutcomes {
			outcomes = append(outcomes, faninmcp.Outcome(o))
		}
		if diff := cmp.Diff(faninmcp.Outcomes, outcomes); diff != "" {
			t.Errorf("model.VerifyOutcomes differ from faninmcp.Outcomes; keep them equal (-faninmcp +model):\n%s", diff)
		}
	})
}

// storeRuns is the verify service's run source over the harness store; Progress appends what report.Service would.
type storeRuns struct{ h *harness }

func (r storeRuns) Current(_ context.Context, id model.RunID, _ string) (model.Run, model.Task, error) {
	run := r.h.run(id)
	return run, r.h.task(run.TaskID), nil
}

func (r storeRuns) ProgressAttrs(_ context.Context, id model.RunID, _, text string, attrs model.Attrs) error {
	run := r.h.run(id)
	r.h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: run.TaskID,
			RunID: id, Detail: text, Attrs: attrs})
		return err
	})
	return nil
}

// TestHandoverShowsTheStepTheProducerWrote: a real verify run's progress events carry the attrs, and the next prompt
// names the failed step and outcome from them (SCENARIOS EA-13).
func TestHandoverShowsTheStepTheProducerWrote(t *testing.T) {
	t.Run("EA-13_the_handover_shows_the_step_and_outcome_verify_wrote", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].VerifyTimeout = config.Duration(time.Minute)
		cfg.Projects[0].Verify = []config.VerifyStep{{Name: verifyLint, Run: "make lint"}, {Name: "test", Run: "make test"}}
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		r := testutil.NewRecordingRunner(t)
		r.Expect([]string{"sh", "-c", "make lint"}, testutil.Reply{})
		r.Expect([]string{"sh", "-c", "make test"}, testutil.Reply{ExitCode: 1})
		svc, err := verify.New(verify.Deps{Config: cfg, Runs: storeRuns{h}, Runner: r, Clock: clock.NewManual(time.Time{}),
			Leases: verify.NewLeases(), Tree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
				return "/tree", true, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Run(t.Context(), run.ID, "tok"); err != nil {
			t.Fatalf("verify: %v", err)
		}
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got, want := h.startSpec(AgentName("a1", 2)).Prompt, fmt.Sprintf(failedStep, "test", faninmcp.OutcomeFail); !strings.Contains(got, want) {
			t.Errorf("next prompt lacks %q:\n%s", want, got)
		}
	})
}

// TestHandoverReadsLegacyVerifyEvents: a verify note stored before attrs, with no attrs at all, still names the
// failed step in the next prompt (SCENARIOS EA-14).
func TestHandoverReadsLegacyVerifyEvents(t *testing.T) {
	t.Run("EA-14_a_legacy_verify_event_without_attrs_is_still_read", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		for _, d := range []string{"verify: lint", verifyTest, verifyFail} {
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "a1",
					RunID: run.ID, Detail: d})
				return err
			})
		}
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got, want := h.startSpec(AgentName("a1", 2)).Prompt, fmt.Sprintf(failedStep, "test", faninmcp.OutcomeFail); !strings.Contains(got, want) {
			t.Errorf("next prompt lacks %q:\n%s", want, got)
		}
	})
}
