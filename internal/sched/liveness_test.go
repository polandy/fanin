package sched

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func (h *harness) setHold(kind model.HoldKind, fix model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: kind, Reason: "hook failed", FixTask: fix})
		return err
	})
}

func (h *harness) liftHolds() {
	h.t.Helper()
	holds, err := h.st.Holds(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, hd := range holds {
			if err := tx.LiftHold(ctx, hd.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

const (
	fixTitle       = "fix"
	tableTimers    = "timers"
	tableQuestions = "owner_questions"
)

// see SCENARIOS WD-14
func TestLivenessInvariant(t *testing.T) {
	parallel(t)
	t.Run("WD-14_a_ready_task_behind_a_stop_hold_with_no_question_is_raised_in_the_same_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(ownerTask("a2"))
		h.setHold(model.HoldStop, "")
		h.start()
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		q := h.stallQuestions()[0]
		for _, want := range []string{"deadlocked", "a2", "owner reason", "hold", "fanin hold lift"} {
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want it to contain %q", q.Question, want)
			}
		}
		if q.Recommended < 0 || q.Recommended >= len(q.Options) || h.stats.StallAlarms() != 1 {
			t.Errorf("recommended = %d of %d options, alarms = %d, want a recommendation and one alarm", q.Recommended,
				len(q.Options), h.stats.StallAlarms())
		}
		h.advance(stallLimit)
		if n := len(h.stallQuestions()); n != 1 {
			t.Errorf("stall questions = %d, want still one", n)
		}
	})

	t.Run("WD-14_lifting_the_hold_starts_the_task_and_closes_the_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(ownerTask("a2"))
		h.setHold(model.HoldStop, "")
		h.start()
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		h.liftHolds()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.until(func() bool { return len(h.stallQuestions()) == 0 && h.stats.Stalled() == 0 })
	})

	t.Run("WD-14_an_open_owner_question_names_the_reason_so_nothing_more_is_raised", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.seedOpenPR("a3", model.TaskNeedsOwner)
		h.seedOpenPR("a4", model.TaskNeedsOwner)
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(func() bool { return len(h.openQuestions()) > 0 })
		h.quiet()
		if n := len(h.stallQuestions()); n != 0 {
			t.Errorf("stall questions = %d, want none: the parked question covers the owner reason", n)
		}
	})

	t.Run("WD-14_an_active_pr_and_a_ci_hold_with_its_timer_are_live_reasons", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskGating)
		h.addTask(ownerTask("a2"))
		h.setHold(model.HoldCI, "a9")
		h.start()
		h.quiet()
		if n := len(h.stallQuestions()); n != 0 || strings.Contains(h.logs.String(), "project deadlocked") {
			t.Errorf("stall questions = %d, log:\n%s\nwant none for live reasons", n, h.logs.String())
		}
	})

	t.Run("WD-14_without_an_owner_channel_it_logs_and_counts", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a2"))
		h.setHold(model.HoldStop, "")
		h.start()
		h.until(func() bool { return h.stats.StallAlarms() >= 1 })
		h.quiet()
		if n := h.stats.StallAlarms(); n != 1 || strings.Count(h.logs.String(), "sched: project deadlocked") != 1 {
			t.Errorf("alarms = %d, log:\n%s\nwant one alarm and one deadlock line across later steps", n, h.logs.String())
		}
	})
}

// livenessRegressions are the seeds of TestLivenessProperty that once failed, each named by what broke.
var livenessRegressions = map[string]uint64{}

// livenessSeeds is how many fixed seeds the property runs.
const livenessSeeds = 6

// livenessEvents is how many random legal events one property run applies.
const livenessEvents = 24

// see SCENARIOS WD-14
func TestLivenessProperty(t *testing.T) {
	parallel(t)
	seeds := map[string]uint64{}
	for i := uint64(1); i <= livenessSeeds; i++ {
		seeds[fmt.Sprintf("seed_%d", i)] = i
	}
	for name, seed := range livenessRegressions {
		seeds["regression_"+name] = seed
	}
	for name, seed := range seeds {
		t.Run("WD-14_"+name, func(t *testing.T) { runLivenessProperty(t, seed) })
	}
}

func runLivenessProperty(t *testing.T, seed uint64) {
	h := newHarness(t, testConfig())
	h.withOwner()
	h.unchecked.Store(true)
	h.start()
	rng := rand.New(rand.NewPCG(seed, seed))
	n := 0
	id := func(prefix string) model.TaskID {
		n++
		return model.TaskID(fmt.Sprintf("%s%d", prefix, n))
	}
	states := []model.TaskState{model.TaskGating, model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed}
	var events []string
	for range livenessEvents {
		switch rng.IntN(7) {
		case 0:
			task, state := id("p"), states[rng.IntN(len(states))]
			h.onLoop(func(context.Context) { h.seedOpenPRAt(task, state, 0) })
			events = append(events, fmt.Sprintf("seed %s %s", task, state))
		case 1:
			task := id("q")
			h.addTask(ownerTask(task))
			events = append(events, "add "+string(task))
		case 2:
			h.setHold(model.HoldStop, "")
			events = append(events, "stop hold")
		case 3:
			fix := id("f")
			h.addTask(model.Task{ID: fix, Title: fixTitle, Prompt: fixTitle, OwnerTask: true, FixLane: true})
			h.setHold(model.HoldCI, fix)
			events = append(events, "ci hold with fix "+string(fix))
		case 4:
			h.liftHolds()
			events = append(events, "lift holds")
		case 5:
			h.sqlOnLoop(`UPDATE tasks SET state = 'done' WHERE state IN ('gating', 'paused', 'needs_owner', 'failed')`)
			events = append(events, "close parked and gating PRs")
		default:
			h.sqlOnLoop(`UPDATE tasks SET state = 'done' WHERE state = 'running'`)
			h.sqlOnLoop(`UPDATE runs SET state = 'succeeded' WHERE state = 'working'`)
			events = append(events, "finish running")
		}
		h.quiet()
		if msg := h.livenessViolation(); msg != "" {
			t.Fatalf("seed %d after %s: %s", seed, strings.Join(events, "; "), msg)
		}
	}
}

// livenessViolation returns a description when a settled project has ready tasks, no worker, no live reason and no
// owner question.
func (h *harness) livenessViolation() string {
	var msg string
	h.onLoop(func(ctx context.Context) {
		in, _, err := h.s.livenessInput(ctx, h.alpha())
		if err != nil {
			msg = err.Error()
			return
		}
		if v := model.Evaluate(in); v.Deadlock && len(h.stallQuestions()) == 0 {
			msg = fmt.Sprintf("deadlock with no owner question: %+v", v.Skips)
		}
	})
	return msg
}

func TestLivenessUnreadableStore(t *testing.T) {
	parallel(t)
	for _, table := range []string{"holds", tableTimers, "owner_questions"} {
		t.Run("WD-14_an_unreadable_"+table+"_table_is_an_error_never_a_verdict", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.withOwner()
			h.unchecked.Store(true)
			h.addTask(ownerTask("a2"))
			h.setHold(model.HoldStop, "")
			h.start()
			h.until(func() bool { return len(h.stallQuestions()) == 1 })
			restore := h.renamed(table)
			var err error
			h.onLoop(func(ctx context.Context) { err = h.s.liveness(ctx, h.alpha()) })
			restore()
			if err == nil || !strings.Contains(err.Error(), "sched: read the") {
				t.Errorf("liveness = %v, want a read error for %s", err, table)
			}
		})
	}
}
