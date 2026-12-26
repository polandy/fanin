package sched

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const blockedWhy = "which database? I recommend sqlite"

// ownerService is an owner service on the harness store.
func (h *harness) ownerService() *owner.Service {
	return owner.New(h.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
}

// handNote appends an owner_note to task a1.
func (h *harness) handNote(text string) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerNote, Project: projAlpha, TaskID: "a1", Detail: text})
		return err
	})
}

// promptOf is the prompt the next run of task a1 would get.
func (h *harness) promptOf() string {
	h.t.Helper()
	var out string
	var err error
	h.onLoop(func(ctx context.Context) {
		var spec runtime.RunSpec
		spec, err = h.specFor(ctx, ownerTask("a1"))
		out = spec.Prompt
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func TestOwnerNotePrompt(t *testing.T) {
	parallel(t)
	t.Run("OA-100_the_note_reaches_exactly_the_next_runs_prompt", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a1"))
		h.start()
		if got := h.promptOf(); strings.Contains(got, prompt.OwnerNoteHeading) {
			t.Errorf("prompt without a note has the %q block:\n%s", prompt.OwnerNoteHeading, got)
		}
		h.handNote("the root cause is the screenshots hint")
		if got := h.promptOf(); !strings.Contains(got, prompt.OwnerNoteHeading+"\n") ||
			!strings.Contains(got, "the root cause is the screenshots hint") {
			t.Errorf("next prompt lacks the note:\n%s", got)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, Slot: 2,
				Worker: model.Worker{Pane: "p1"}})
		})
		if got := h.promptOf(); strings.Contains(got, "screenshots hint") {
			t.Errorf("the run after the note's run repeats it:\n%s", got)
		}
		h.handNote("a test stub is wrong")
		got := h.promptOf()
		if !strings.Contains(got, "a test stub is wrong") || strings.Contains(got, "screenshots hint") {
			t.Errorf("third prompt = %s\nwant only the newer note", got)
		}
	})
	t.Run("OA-100_a_run_whose_spawn_failed_does_not_consume_the_note", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a1"))
		h.start()
		h.handNote("the root cause is the screenshots hint")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, Slot: 2})
		})
		if got := h.promptOf(); !strings.Contains(got, "screenshots hint") {
			t.Errorf("prompt after a run that never got a worker lacks the note:\n%s", got)
		}
	})
}

// blockedTask starts owner task a1 and has its first run report blocked.
func (h *harness) blockedTask() model.Run {
	h.t.Helper()
	run := h.startOwner("a1")
	h.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: blockedWhy})
	h.until(h.taskIn("a1", model.TaskNeedsOwner))
	return run
}

// promptOfRun waits for run n of a1 to work and returns the prompt it started with.
func (h *harness) promptOfRun(n int) string {
	h.t.Helper()
	h.until(h.runIn(RunID("a1", n), model.RunWorking))
	return h.startSpec(AgentName("a1", n)).Prompt
}

func TestResumeWithoutNotePrompt(t *testing.T) {
	parallel(t)
	t.Run("OA-104_a_plain_resume_after_blocked_carries_the_recommendation_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.blockedTask()
		h.resumeTask("a1")
		got := h.promptOfRun(2)
		if n := strings.Count(got, owner.ResumeWithoutNote); n != 1 || !strings.Contains(got, blockedWhy) {
			t.Errorf("prompt has the sentence %d times, want once next to %q:\n%s", n, blockedWhy, got)
		}
		h.spend(RunID("a1", 2), model.Budget{BillableTokens: 3_000_001})
		if got := h.promptOfRun(3); strings.Contains(got, owner.ResumeWithoutNote) ||
			!strings.Contains(got, "Run 2 of this task ended") {
			t.Errorf("the run after the next one repeats the sentence or has no handover:\n%s", got)
		}
	})
	t.Run("OA-104_a_note_replaces_the_sentence", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.blockedTask()
		note := "use sqlite"
		if err := h.ownerService().ResumeTaskNote(h.t.Context(), "a1", resumeReason, &note); err != nil {
			t.Fatal(err)
		}
		if got := h.promptOfRun(2); !strings.Contains(got, note) || strings.Contains(got, owner.ResumeWithoutNote) {
			t.Errorf("prompt lacks the note or has the sentence:\n%s", got)
		}
	})
	t.Run("OA-104_an_automatic_resume_and_a_resume_of_a_failed_run_have_no_sentence", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			resume func(t *testing.T) (prompt, reason string)
		}{
			{"restart_resume_of_a_blocked_run", func(t *testing.T) (string, string) {
				r := prRig(t, mergeConfig())
				r.withOwner()
				r.start()
				run := r.startPR("a1", "")
				r.advance(time.Minute)
				r.restartDrain()
				r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken, Text: blockedWhy})
				return r.promptOfRun(2), RestartResumeDetail
			}},
			{"owner_resume_of_a_failed_run", func(t *testing.T) (string, string) {
				h := newHarness(t, testConfig())
				h.start()
				run := h.startOwner("a1")
				h.tx(func(ctx context.Context, tx *store.Tx) error {
					if err := tx.SetRunState(ctx, run.ID, model.RunFailed, "crashed"); err != nil {
						return err
					}
					return tx.SetTaskState(ctx, "a1", model.TaskFailed, "crashed")
				})
				h.resumeTask("a1")
				return h.promptOfRun(2), resumeReason
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, reason := tc.resume(t)
				if !strings.Contains(got, reason) || strings.Contains(got, owner.ResumeWithoutNote) {
					t.Errorf("prompt lacks the resume reason %q or has the sentence:\n%s", reason, got)
				}
			})
		}
	})
}
