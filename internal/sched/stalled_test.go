package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const stallLimit = 30 * time.Minute

// stalledRig is a project whose only ready task waits behind a task that holds PR heldPR open.
func stalledRig(t *testing.T) *harness {
	t.Helper()
	cfg := testConfig()
	cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
	h := newHarness(t, cfg)
	h.withOwner()
	h.seedGatedPR("a1")
	h.addTask(ownerTask("a2"))
	h.start()
	return h
}

// seedGatedPR seeds a1-like gating task id with an open PR whose gate is read again in a month: an active PR with a
// driver, so the driver invariant leaves it holding the slot (SCENARIOS WD-30).
func (h *harness) seedGatedPR(id model.TaskID) {
	h.t.Helper()
	h.seedOpenPR(id, model.TaskGating)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: id, Kind: gate.TimerRetry,
			DueAt: h.clk.Now().Add(30 * 24 * time.Hour)})
		return err
	})
}

func (h *harness) stallQuestions() []model.OwnerQuestion {
	h.t.Helper()
	var out []model.OwnerQuestion
	for _, q := range h.openQuestions() {
		if q.Kind == model.QuestionStalled {
			out = append(out, q)
		}
	}
	return out
}

// see SCENARIOS WD-13
func TestStalledLoop(t *testing.T) {
	parallel(t)
	t.Run("WD-13_ready_task_no_worker_and_no_event_for_the_limit_asks_once_with_the_cause", func(t *testing.T) {
		h := stalledRig(t)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		h.quiet()
		q := h.stallQuestions()[0]
		if q.TaskID != "a2" || q.Project != projAlpha || !strings.Contains(q.Question, "a1") ||
			!strings.Contains(q.Question, "#7") || q.Recommended < 0 || q.Recommended >= len(q.Options) {
			t.Errorf("question = %+v, want one for a2 naming the open PR #7 of a1 and a recommendation", q)
		}
		if got := h.task("a2").State; got != model.TaskQueued {
			t.Errorf("a2 = %s, want queued: the question moves no task", got)
		}
		if !strings.Contains(h.logs.String(), "sched: ready task skipped") || !strings.Contains(h.logs.String(), "task_id=a2") {
			t.Errorf("log lacks the skip reason of a2:\n%s", h.logs.String())
		}
		if h.stats.Stalled() != 1 || h.stats.StallAlarms() != 1 {
			t.Errorf("stalled = %d, alarms = %d, want 1 and 1", h.stats.Stalled(), h.stats.StallAlarms())
		}
		h.advance(2 * stallLimit)
		if n := len(h.stallQuestions()); n != 1 {
			t.Errorf("stall questions after more waiting = %d, want still one", n)
		}
	})

	t.Run("WD-13_a_second_limit_without_an_event_asks_no_second_question", func(t *testing.T) {
		h := stalledRig(t)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		h.noBackground()
		// The clock moves on the loop, so no event comes between the limit and the watch.
		h.onLoop(func(ctx context.Context) {
			h.clk.Advance(2 * stallLimit)
			if err := h.s.watchStalls(ctx); err != nil {
				t.Errorf("watchStalls = %v", err)
			}
		})
		if n := len(h.stallQuestions()); n != 1 || h.stats.StallAlarms() != 1 || h.stats.Stalled() != 1 {
			t.Errorf("questions = %d, alarms = %d, stalled = %d, want 1 each", n, h.stats.StallAlarms(), h.stats.Stalled())
		}
	})

	t.Run("WD-13_an_event_inside_the_limit_restarts_the_count", func(t *testing.T) {
		h := stalledRig(t)
		h.advance(stallLimit - time.Minute)
		h.advance(stallLimit - time.Minute)
		if n := len(h.stallQuestions()); n != 0 {
			t.Fatalf("stall questions = %d, want none: an event came inside each window", n)
		}
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
	})

	t.Run("WD-13_no_ready_task_asks_nothing", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		h.withOwner()
		h.seedGatedPR("a1")
		h.start()
		h.advance(stallLimit)
		h.advance(stallLimit)
		if n := len(h.stallQuestions()); n != 0 {
			t.Errorf("stall questions = %d, want none without a ready task", n)
		}
		if h.stats.Stalled() != 0 {
			t.Errorf("stalled = %d, want 0", h.stats.Stalled())
		}
	})

	t.Run("WD-13_without_an_owner_channel_it_logs_and_counts", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		h.seedGatedPR("a1")
		h.addTask(ownerTask("a2"))
		h.start()
		h.clk.Advance(stallLimit)
		h.until(func() bool { return h.stats.StallAlarms() == 1 })
		if n := len(h.openQuestions()); n != 0 {
			t.Errorf("open questions = %d, want none without an owner channel", n)
		}
	})

	t.Run("WD-13_a_held_task_names_the_hold_and_how_to_lift_it", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		h.withOwner()
		h.addTask(ownerTask("a2"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: "main is red",
				FixTask: "a9"})
			return err
		})
		h.start()
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		q := h.stallQuestions()[0]
		if !strings.Contains(q.Question, "main is red") || !strings.Contains(q.Question, "fanin hold lift") {
			t.Errorf("question = %q, want the hold reason and the lift command", q.Question)
		}
	})

	t.Run("WD-13_the_question_closes_once_a_worker_runs_again", func(t *testing.T) {
		h := stalledRig(t)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		h.sqlOnLoop(`UPDATE tasks SET state = 'done' WHERE id = 'a1'`)
		h.advance(time.Minute)
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.until(func() bool { return len(h.stallQuestions()) == 0 && h.stats.Stalled() == 0 })
	})

	t.Run("WD-13_the_question_closes_once_nothing_is_ready", func(t *testing.T) {
		h := stalledRig(t)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		h.cancelTask("a2")
		h.until(func() bool { return len(h.stallQuestions()) == 0 && h.stats.Stalled() == 0 })
	})
}

func TestStalledLoopUnreadableStore(t *testing.T) {
	parallel(t)
	for _, table := range []string{"tasks", "owner_questions", "events"} {
		t.Run("WD-13_an_unreadable_"+table+"_table_fails_the_watch", func(t *testing.T) {
			h := stalledRig(t)
			h.clk.Advance(stallLimit)
			// The alarm is the tick's own signal: it settled, so it cannot meet the renamed table.
			h.until(func() bool { return h.stats.StallAlarms() == 1 })
			h.quiet()
			var err, aside, back error
			// One loop turn, so no step runs against the renamed table and error-holds the project first.
			h.onLoop(func(ctx context.Context) {
				aside = h.exec(ctx, fmt.Sprintf(`ALTER TABLE %s RENAME TO %s_aside`, table, table))
				err = h.s.watchStalls(ctx)
				back = h.exec(ctx, fmt.Sprintf(`ALTER TABLE %s_aside RENAME TO %s`, table, table))
			})
			if aside != nil || back != nil {
				t.Fatalf("rename of %s = %v, restore = %v", table, aside, back)
			}
			if err == nil {
				t.Fatalf("watchStalls with %s unreadable = nil, want an error: an unreadable store is no verdict", table)
			}
		})
	}
}

var errNote = errors.New("injected note failure")

// noteFault is the owner whose stalled-loop question calls fail while the flag is set.
type noteFault struct {
	Questions
	ask, closeNote atomic.Bool
}

func (n *noteFault) AskNote(ctx context.Context, q model.OwnerQuestion) (string, error) {
	if n.ask.Load() {
		return "", errNote
	}
	return n.Questions.AskNote(ctx, q)
}

func (n *noteFault) CloseNote(ctx context.Context, task model.TaskID) error {
	if n.closeNote.Load() {
		return errNote
	}
	return n.Questions.CloseNote(ctx, task)
}

func TestStalledLoopOwnerFails(t *testing.T) {
	parallel(t)
	rig := func(t *testing.T) (*harness, *noteFault) {
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		nf := &noteFault{Questions: h.withOwner()}
		h.questions = nf
		h.seedGatedPR("a1")
		h.addTask(ownerTask("a2"))
		return h, nf
	}

	t.Run("WD-13_a_failing_question_fails_the_watch_and_is_asked_again_later", func(t *testing.T) {
		h, nf := rig(t)
		nf.ask.Store(true)
		h.start()
		h.clk.Advance(stallLimit)
		h.until(func() bool { return strings.Contains(h.logs.String(), "step failed") })
		var err error
		h.onLoop(func(ctx context.Context) { err = h.s.watchStalls(ctx) })
		if !errors.Is(err, errNote) || !strings.Contains(err.Error(), projAlpha) {
			t.Errorf("watchStalls = %v, want the ask error naming %s", err, projAlpha)
		}
		if h.stats.StallAlarms() != 0 || len(h.stallQuestions()) != 0 {
			t.Errorf("alarms = %d, questions = %d, want none: the owner heard nothing", h.stats.StallAlarms(),
				len(h.stallQuestions()))
		}
		nf.ask.Store(false)
		h.clk.Advance(RetryAfter)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
	})

	t.Run("WD-13_a_failing_close_fails_the_close_and_keeps_the_question", func(t *testing.T) {
		h, nf := rig(t)
		h.start()
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		nf.closeNote.Store(true)
		var err error
		open := h.stallQuestions()
		h.onLoop(func(ctx context.Context) { err = h.s.closeStalls(ctx, h.alpha(), open) })
		if !errors.Is(err, errNote) || !strings.Contains(err.Error(), projAlpha) {
			t.Errorf("closeStalls = %v, want the close error naming %s", err, projAlpha)
		}
		if n := len(h.stallQuestions()); n != 1 {
			t.Errorf("stall questions = %d, want the open one kept", n)
		}
	})
}

const holderAskedLog = "sched: stall waits on an open owner question"

// askHolder opens an owner question on task id and returns its ID.
func (h *harness) askHolder(id model.TaskID) string {
	h.t.Helper()
	var qid string
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		var err error
		qid, err = tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: id, Project: projAlpha, Kind: model.QuestionBlocker,
			Question: "blocked?", Options: []model.Option{{Label: "retry"}, {Label: "drop"}}})
		return err
	})
	return qid
}

// see SCENARIOS WD-13
func TestStalledLoopHolderAsked(t *testing.T) {
	parallel(t)
	t.Run("WD-13_a_holder_with_an_open_owner_question_asks_no_stall_question", func(t *testing.T) {
		h := stalledRig(t)
		qid := h.askHolder("a1")
		h.clk.Advance(stallLimit)
		h.until(func() bool { return strings.Contains(h.logs.String(), holderAskedLog) })
		h.advance(2 * stallLimit)
		if n := len(h.stallQuestions()); n != 0 {
			t.Errorf("stall questions = %d, want none: a1 already waits on question %s", n, qid)
		}
		if !strings.Contains(h.logs.String(), qid) {
			t.Errorf("log lacks the link to question %s:\n%s", qid, h.logs.String())
		}
		if h.stats.StallAlarms() != 0 {
			t.Errorf("alarms = %d, want 0", h.stats.StallAlarms())
		}
	})

	t.Run("WD-13_the_cause_changing_asks_again", func(t *testing.T) {
		h := stalledRig(t)
		qid := h.askHolder("a1")
		h.clk.Advance(stallLimit)
		h.until(func() bool { return strings.Contains(h.logs.String(), holderAskedLog) })
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.AnswerQuestion(ctx, qid, "retry", model.AnsweredByOwner)
		})
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
	})

	t.Run("WD-13_a_holder_without_an_open_question_still_asks", func(t *testing.T) {
		h := stalledRig(t)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
	})

	t.Run("WD-13_keep_waiting_holds_back_the_next_question_for_the_same_cause", func(t *testing.T) {
		h := stalledRig(t)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		q := h.stallQuestions()[0]
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.AnswerQuestion(ctx, q.ID, stalledKeep, model.AnsweredByOwner)
		})
		h.advance(time.Minute)
		h.clk.Advance(2 * stallLimit)
		h.until(func() bool {
			return strings.Contains(h.logs.String(), "sched: stall cause unchanged since Keep waiting")
		})
		if n := len(h.stallQuestions()); n != 0 {
			t.Errorf("stall questions = %d, want none for the unchanged cause", n)
		}
		h.askHolder("a1")
		h.clk.Advance(stallLimit)
		h.until(func() bool { return strings.Contains(h.logs.String(), holderAskedLog) })
	})
}
