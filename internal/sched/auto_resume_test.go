package sched

import (
	"fmt"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

func TestAutoResume(t *testing.T) {
	parallel(t)
	unreachable := fmt.Errorf("%w: herdr did not answer", runtime.ErrUnreachable)
	refused := fmt.Errorf("%w: the pane took no input", runtime.ErrPromptRefused)
	cases := []struct {
		name string
		err  error
	}{
		{"unreachable", unreachable},
		{"prompt_refused", refused},
	}
	for _, c := range cases {
		t.Run("AW-50_"+c.name+"_resumes_once_after_30m_then_asks_the_owner", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.withOwner()
			h.rt.promptErr = c.err
			h.start()
			run := h.startOwner("a1")
			h.send(run.Worker.Agent, quietStall(""))
			h.until(h.taskIn("a1", model.TaskFailed))
			if _, ok := h.timers("a1")[TimerAutoResume]; !ok {
				t.Fatalf("timers = %v, want %s armed", h.timers("a1"), TimerAutoResume)
			}
			h.advance(AutoResumeAfter - time.Second)
			if got := h.task("a1").State; got != model.TaskFailed {
				t.Fatalf("task before T+30m = %s, want failed", got)
			}
			if got := len(h.events("a1", model.EventAutoResumed)); got != 0 {
				t.Fatalf("auto_resumed before T+30m = %d, want none", got)
			}
			h.advance(time.Second)
			next := RunID("a1", 2)
			h.until(h.runIn(next, model.RunWorking))
			if got := len(h.events("a1", model.EventAutoResumed)); got != 1 {
				t.Fatalf("auto_resumed = %d, want 1", got)
			}

			// The second failure of the task asks the owner and arms nothing.
			h.send(h.run(next).Worker.Agent, quietStall(""))
			h.until(h.taskIn("a1", model.TaskFailed))
			h.until(func() bool { return h.questionsOf("a1") == 1 })
			if got := h.timers("a1"); len(got) != 0 {
				t.Errorf("timers after the second failure = %v, want none", got)
			}
			h.advance(2 * AutoResumeAfter)
			if got := len(h.events("a1", model.EventAutoResumed)); got != 1 {
				t.Errorf("auto_resumed after the second failure = %d, want still 1", got)
			}
			if got := len(h.runs("a1")); got != 2 {
				t.Errorf("runs = %d, want 2", got)
			}
		})
	}

	t.Run("AW-50_a_spent_budget_is_never_auto_resumed", func(t *testing.T) {
		h := autoHarness(t, false)
		h.pausedWithQuestion(ownerTask("a1"))
		if got := h.timers("a1"); len(got) != 0 {
			t.Errorf("timers = %v, want none", got)
		}
		h.advance(2 * AutoResumeAfter)
		if got := len(h.events("a1", model.EventAutoResumed)); got != 0 {
			t.Errorf("auto_resumed = %d, want none", got)
		}
		if got := h.task("a1").State; got != model.TaskPaused {
			t.Errorf("task = %s, want paused", got)
		}
	})

	t.Run("AW-50_another_nudge_failure_is_not_auto_resumed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.promptErr = fmt.Errorf("herdr: pane gone")
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, quietStall(""))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.timers("a1"); len(got) != 0 {
			t.Errorf("timers = %v, want none", got)
		}
	})

	t.Run("AW-50_a_restart_keeps_the_timer", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.promptErr = unreachable
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, quietStall(""))
		h.until(h.taskIn("a1", model.TaskFailed))
		due := h.timers("a1")[TimerAutoResume]
		h.restart()
		if got := h.timers("a1")[TimerAutoResume]; !got.Equal(due) {
			t.Fatalf("timer after the restart due %v, want %v", got, due)
		}
		h.advance(AutoResumeAfter)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := len(h.events("a1", model.EventAutoResumed)); got != 1 {
			t.Errorf("auto_resumed = %d, want 1", got)
		}
	})

	t.Run("AW-50_a_task_that_moved_on_only_loses_the_timer", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.promptErr = unreachable
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, quietStall(""))
		h.until(h.taskIn("a1", model.TaskFailed))
		h.cancelTask("a1")
		h.advance(AutoResumeAfter)
		h.until(func() bool { return len(h.timers("a1")) == 0 })
		if got := len(h.events("a1", model.EventAutoResumed)); got != 0 {
			t.Errorf("auto_resumed = %d, want none", got)
		}
		if got := h.task("a1").State; got != model.TaskCanceled {
			t.Errorf("task = %s, want canceled", got)
		}
	})
}
