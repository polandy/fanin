package sched

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// timedOutAsked is a harness whose run timed out while the question of ask was open, and the question that replaced it.
func timedOutAsked(t *testing.T, ask ask) (*harness, *owner.Service, model.OwnerQuestion) {
	t.Helper()
	h := newHarness(t, wallConfig())
	svc := h.withOwner()
	h.start()
	run := h.startOwner("a1")
	h.send(run.Worker.Agent, idle())
	ask(h, svc, run)
	h.advance(workerTimeout)
	h.until(h.runIn(run.ID, model.RunTimedOut))
	h.noBackground()
	return h, svc, h.stuckQuestion("a1")
}

// askScope asks the owner to widen the scope by two globs.
func askScope(h *harness, svc *owner.Service, run model.Run) {
	h.t.Helper()
	if _, err := svc.AskRun(h.t.Context(), model.OwnerQuestion{Cause: model.StopScope, TaskID: "a1", RunID: run.ID,
		Kind: model.QuestionScope, Question: askedText, WidenPaths: []string{guardedMakefile, "docs/dev/**"},
		Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}}); err != nil {
		h.t.Fatal(err)
	}
}

// see SCENARIOS WD-40
func TestTimeoutReplacesTheQuestion(t *testing.T) {
	parallel(t)
	for name, ask := range map[model.QuestionKind]ask{model.QuestionTool: askTool, model.QuestionDialog: askDialog,
		model.QuestionScope: askScope} {
		t.Run("WD-40_a_number_read_from_the_old_"+string(name)+"_question_runs_nothing", func(t *testing.T) {
			h, svc, q := timedOutAsked(t, ask)
			for _, raw := range []string{"1", "2"} {
				_, err := svc.Answer(t.Context(), "a1", raw, owner.Ref{})
				if !errors.Is(err, owner.ErrStaleAnswer) || !strings.Contains(err.Error(), q.ID) {
					t.Errorf("Answer(%s) = %v, want ErrStaleAnswer naming question %s", raw, err, q.ID)
				}
			}
			if got := h.task("a1").State; got != model.TaskNeedsOwner {
				t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
			}
			if got := h.stuckQuestion("a1"); got.ID != q.ID {
				t.Errorf("open question = %s, want still %s", got.ID, q.ID)
			}
		})
	}

	t.Run("WD-40_the_owner_gets_a_note_with_the_new_question", func(t *testing.T) {
		h, _, q := timedOutAsked(t, askTool)
		want := notify.QuestionState(q.ID)
		if !slices.ContainsFunc(h.nt.sent(), func(n notify.Note) bool {
			return n.State == want && n.TaskID == "a1" && n.Text == q.Question
		}) {
			t.Errorf("notes = %+v, want one for question %s", h.nt.sent(), q.ID)
		}
		if cmd := "fanin answer a1 --question " + q.ID; !strings.Contains(q.Question, cmd) {
			t.Errorf("question = %q, want the command %q", q.Question, cmd)
		}
	})

	t.Run("WD-40_a_failed_note_keeps_the_new_question", func(t *testing.T) {
		h := newHarness(t, wallConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		askTool(h, svc, run)
		h.nt.mu.Lock()
		h.nt.err = errNoteDown
		h.nt.mu.Unlock()
		h.advance(workerTimeout)
		h.until(h.hasEvent("a1", model.EventNotifyFailed))
		if q := h.stuckQuestion("a1"); !strings.Contains(q.Question, askedText) {
			t.Errorf("question = %q, want the old text", q.Question)
		}
		if n := h.failures(); n != 0 {
			t.Errorf("failed steps = %d, want none", n)
		}
	})

	t.Run("WD-40_a_scope_question_names_the_command_that_widens", func(t *testing.T) {
		h, svc, q := timedOutAsked(t, askScope)
		if cmd := "fanin task scope a1 --add 'Makefile' --add 'docs/dev/**'"; !strings.Contains(q.Question, cmd) {
			t.Errorf("question = %q, want the command %q", q.Question, cmd)
		}
		if strings.Contains(q.Question, model.ScopeWiden) {
			t.Errorf("question = %q, still offers %q, which no answer runs", q.Question, model.ScopeWiden)
		}
		if err := svc.WidenScope(t.Context(), "a1", []string{guardedMakefile, "docs/dev/**"}, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.AnswerText(t.Context(), "a1", "", "widened, go on", owner.Ref{QuestionID: q.ID}); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.task("a1").AllowedPaths; !slices.Contains(got, guardedMakefile) || !slices.Contains(got, "docs/dev/**") {
			t.Errorf("allowed_paths of the fresh run = %q, want both paths added", got)
		}
	})
}

// see SCENARIOS WD-8, WD-41
func TestTimerFailedExcusesOnlyItsTimer(t *testing.T) {
	line := `level=ERROR msg="` + TimerFailedLog + `" project=alpha task_id=a1 timer=stall err=x retry_in=30s`
	for _, tc := range []struct {
		name  string
		timer store.Timer
		want  bool
	}{
		{"the_failed_timer", store.Timer{TaskID: "a1", Kind: TimerStall}, true},
		{"another_kind", store.Timer{TaskID: "a1", Kind: TimerTimeout}, false},
		{"another_task", store.Timer{TaskID: "a", Kind: TimerStall}, false},
	} {
		t.Run("WD-8_"+tc.name, func(t *testing.T) {
			if got := putOffLogged(tc.timer, "level=INFO msg=other\n"+line+"\n"); got != tc.want {
				t.Errorf("putOffLogged = %v, want %v", got, tc.want)
			}
		})
	}
}
