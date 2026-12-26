package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	colourDialog = "Which colour? 1. Red / 2. Green"
	sizeDialog   = "Which size? 1. Small / 2. Large (Recommended)"
)

func colourEvent() runtime.RunEvent {
	return runtime.RunEvent{Type: runtime.RunEventDialog, Dialog: colourDialog, Options: []string{"Red", "Green"}}
}

func sizeEvent() runtime.RunEvent {
	return runtime.RunEvent{Type: runtime.RunEventDialog, Dialog: sizeDialog, Options: []string{"Small", "Large (Recommended)"}}
}

// again is ev as the observer sends it for a page that still shows at the clock's now.
func (h *harness) again(ev runtime.RunEvent) runtime.RunEvent {
	ev.Repeat, ev.At = true, h.clk.Now()
	return ev
}

// onlyQuestion is the one open question.
func (h *harness) onlyQuestion() model.OwnerQuestion {
	h.t.Helper()
	qs := h.openQuestions()
	if len(qs) != 1 {
		h.t.Fatalf("open questions = %+v, want one", qs)
	}
	return qs[0]
}

func (h *harness) answer(svc *owner.Service, raw string) {
	h.t.Helper()
	if _, err := svc.Answer(h.t.Context(), "a1", raw, owner.Ref{}); err != nil {
		h.t.Fatal(err)
	}
}

func TestDialogPagesToOwner(t *testing.T) {
	parallel(t)
	t.Run("OA-105_each_question_of_a_dialog_is_its_own_owner_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, colourEvent())
		first := h.onlyQuestion()
		h.answer(svc, "2")
		h.send(run.Worker.Agent, sizeEvent())
		q := h.onlyQuestion()
		if q.ID == first.ID || q.Question != sizeDialog || q.Recommended != 1 {
			t.Errorf("second question = %+v, want the size question with option 2 recommended", q)
		}
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
		}
		h.answer(svc, "1")
		if diff := cmp.Diff([]string{"2", "1"}, h.rt.pressed(run.Worker.Agent)); diff != "" {
			t.Errorf("keys (-want +got):\n%s", diff)
		}
	})

	t.Run("AW-70_a_page_no_number_answers_is_asked_and_presses_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventDialog, Dialog: "Toppings?", Screen: "[ ] Cheese"})
		if q := h.onlyQuestion(); !q.PaneOnly() || !strings.Contains(q.Question, "[ ] Cheese") {
			t.Errorf("question = %+v, want the screen and no option to press", q)
		}
		h.answer(svc, "1")
		if got := h.rt.pressed(run.Worker.Agent); len(got) != 0 {
			t.Errorf("keys = %v, want none", got)
		}
	})

	t.Run("AW-70_a_dialog_the_question_model_refuses_is_asked_for_the_pane", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventDialog, Dialog: "Twice?", Options: []string{"Go", "Go"}})
		if q := h.onlyQuestion(); !q.PaneOnly() || !strings.Contains(q.Question, "Twice?") {
			t.Errorf("question = %+v, want one for the pane", q)
		}
	})

	t.Run("AW-71_a_still_blocked_terminal_is_asked_again_only_without_a_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, colourEvent())
		first := h.onlyQuestion()
		h.send(run.Worker.Agent, h.again(colourEvent()))
		if q := h.onlyQuestion(); q.ID != first.ID {
			t.Errorf("question = %s, want still %s", q.ID, first.ID)
		}
		stale := h.again(colourEvent())
		h.answer(svc, "2")
		h.send(run.Worker.Agent, stale)
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %+v, want none for a look from before the answer", qs)
		}
		h.advance(time.Second)
		h.send(run.Worker.Agent, h.again(colourEvent()))
		if q := h.onlyQuestion(); q.ID == first.ID || q.Question != colourDialog {
			t.Errorf("question = %+v, want the dialog asked again", q)
		}
		if n := h.notesOf("a1"); n != 2 {
			t.Errorf("notes = %d, want 2", n)
		}
	})

	t.Run("AW-71_without_an_owner_channel_a_repeat_is_only_watched", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, h.again(colourEvent()))
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %+v, want none without an owner channel", qs)
		}
	})

	t.Run("AW-71_unreadable_questions_ask_nothing_until_the_next_look", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.sqlOnLoop(`ALTER TABLE owner_questions RENAME TO owner_questions_aside`)
		h.sendHeld(run.Worker.Agent, h.again(colourEvent()))
		h.until(h.logged("read the questions of task a1"))
		h.sqlOnLoop(`ALTER TABLE owner_questions_aside RENAME TO owner_questions`)
		h.advance(RetryAfter)
		h.send(run.Worker.Agent, h.again(colourEvent()))
		if q := h.onlyQuestion(); q.Question != colourDialog {
			t.Errorf("question = %+v, want the dialog", q)
		}
	})

	t.Run("RP-58_a_blocked_terminal_without_a_question_is_asked_once_after_a_restart", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, colourEvent())
		h.answer(svc, "2")
		h.stop()
		h.restartWith(func(*fakeRuntime) { h.withOwner() })
		h.adopted(run)
		h.advance(time.Second)
		h.send(run.Worker.Agent, sizeEvent())
		h.send(run.Worker.Agent, h.again(sizeEvent()))
		h.send(run.Worker.Agent, h.again(sizeEvent()))
		if q := h.onlyQuestion(); q.Question != sizeDialog {
			t.Errorf("question = %+v, want the page the screen shows", q)
		}
		if n := h.notesOf("a1"); n != 2 {
			t.Errorf("notes = %d, want one per question", n)
		}
	})
}
