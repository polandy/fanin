package permission

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// answerAs answers question id with option n as the owner.
func (e *env) answerAs(t *testing.T, id, n string) error {
	t.Helper()
	_, err := e.owner.Answer(t.Context(), taskID, n, owner.Ref{QuestionID: id})
	return err
}

// abandon asks cmd and cancels the hook's call, as a fanind restart does; it returns the question's ID.
func (e *env) abandon(t *testing.T, cmd string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.Decide(ctx, runID, testToken, bash(cmd))
		done <- err
	}()
	id := <-e.asked
	cancel()
	if err := <-done; err == nil {
		t.Fatal("the canceled Decide returned no error")
	}
	return id
}

// restart opens a second service on the same database file, as fanind's start-up does.
func (e *env) restart(t *testing.T) *env {
	t.Helper()
	re := openEnv(t, storetest.OpenFile(t, e.path, e.clk, nil), e.clk, e.path)
	if err := re.svc.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	return re
}

// wantState fails t unless the task is in state want, as after an owner's answer.
func (e *env) wantState(t *testing.T, want model.TaskState) {
	t.Helper()
	if task, err := e.st.Task(t.Context(), taskID); err != nil || task.State != want {
		t.Errorf("task = %s, %v; want %s", task.State, err, want)
	}
}

func TestDecideDeadline(t *testing.T) {
	t.Run("PM-10_unanswered_prompt_is_denied_by_rule_after_the_deadline", func(t *testing.T) {
		e := newEnv(t)
		ch := e.decideAsync(t, faninmcp.Hook{Event: faninmcp.HookPermission, Tool: "WebFetch", Input: "https://x.example"})
		id := <-e.asked
		e.clk.Advance(PromptTimeout)
		r := <-ch
		if r.err != nil || !r.a.Deny || r.a.Allow {
			t.Fatalf("Decide after the deadline = %+v, %v; want Deny", r.a, r.err)
		}
		for _, want := range []string{"rule", "nobody", formNone} {
			if !strings.Contains(r.a.Reason, want) {
				t.Errorf("reason %q lacks %q", r.a.Reason, want)
			}
		}
		q, err := e.st.Question(t.Context(), id)
		if err != nil || q.AnsweredBy != model.AnsweredByFanin || !strings.HasPrefix(q.Answer, TimeoutAnswer) ||
			!strings.Contains(q.Answer, "WebFetch") || strings.Contains(q.Answer, "x.example") {
			t.Errorf("question = %+v, %v; want closed by fanin with the tool and no input", q, err)
		}
		e.wantState(t, model.TaskRunning)
	})
	t.Run("PM-10_task_with_another_open_question_stays_with_the_owner", func(t *testing.T) {
		e := newEnv(t)
		ch := e.decideAsync(t, bash("make deploy"))
		<-e.asked
		err := e.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, Question: "ship?",
				Options: []model.Option{{Label: "ship"}, {Label: "wait"}}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(PromptTimeout)
		if r := <-ch; !r.a.Deny {
			t.Fatalf("Decide = %+v, %v; want Deny", r.a, r.err)
		}
		e.wantState(t, model.TaskNeedsOwner)
	})
	t.Run("PM-10_denial_by_rule_runs_the_task_on", func(t *testing.T) {
		e := newEnv(t)
		ch := e.decideAsync(t, bash("make deploy"))
		<-e.asked
		e.wantState(t, model.TaskNeedsOwner)
		e.clk.Advance(PromptTimeout)
		if r := <-ch; !r.a.Deny {
			t.Fatalf("Decide = %+v, %v; want Deny", r.a, r.err)
		}
		e.wantState(t, model.TaskRunning)
	})
	t.Run("PM-10_reason_names_the_form_by_tool_and_command", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			h    faninmcp.Hook
			want string
		}{
			{"rm", bash("rm -r /srv/build"), "rm -r[f] <path>"},
			{"mv", bash("mv /srv/a /srv/b"), "mv [-n|-f] <path> <path>"},
			{"redirect", bash("echo x > notes.txt"), "Write or Edit"},
			{"sed_in_place", bash("sed -i s/a/b/ main.go"), "Write or Edit"},
			{"other", bash("make deploy"), formNone},
			{"write_tool", faninmcp.Hook{Event: faninmcp.HookPermission, Tool: "Write", Input: "/etc/hosts"}, formNone},
		} {
			t.Run(tc.name, func(t *testing.T) {
				e := newEnv(t)
				ch := e.decideAsync(t, tc.h)
				<-e.asked
				e.clk.Advance(PromptTimeout)
				if r := <-ch; !r.a.Deny || !strings.Contains(r.a.Reason, tc.want) {
					t.Errorf("Decide = %+v, %v; want a deny naming %q", r.a, r.err, tc.want)
				}
			})
		}
	})
	t.Run("PM-10_secret_in_the_command_stays_out_of_the_answer", func(t *testing.T) {
		e := newEnv(t)
		ch := e.decideAsync(t, bash("token=ghp_abcdefghijklmnopqrstuvwxyz0123 deploy"))
		id := <-e.asked
		e.clk.Advance(PromptTimeout)
		<-ch
		q, err := e.st.Question(t.Context(), id)
		if err != nil || strings.Contains(q.Answer, "ghp_") || !strings.Contains(q.Answer, "Bash") {
			t.Errorf("answer = %q, %v; want the redacted command kind", q.Answer, err)
		}
	})
	t.Run("PM-10_owner_answer_one_tick_before_the_deadline_wins", func(t *testing.T) {
		e := newEnv(t)
		ch := e.decideAsync(t, bash("make deploy"))
		id := <-e.asked
		e.clk.Advance(PromptTimeout - time.Nanosecond)
		if err := e.answerAs(t, id, "1"); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		if r := <-ch; r.err != nil || !r.a.Allow {
			t.Errorf("Decide = %+v, %v; want the owner's Allow", r.a, r.err)
		}
	})
	t.Run("PM-10_owner_answer_at_the_deadline_is_too_late", func(t *testing.T) {
		e := newEnv(t)
		ch := e.decideAsync(t, bash("make deploy"))
		id := <-e.asked
		e.clk.Advance(PromptTimeout)
		if r := <-ch; !r.a.Deny || r.a.Allow {
			t.Fatalf("Decide = %+v, %v; want Deny", r.a, r.err)
		}
		if err := e.answerAs(t, id, "1"); err == nil {
			t.Error("the owner's Allow after the deadline was taken")
		}
	})
	t.Run("PM-10_owner_deny_keeps_its_reason", func(t *testing.T) {
		e := newEnv(t)
		ch := e.decideAsync(t, bash("make deploy"))
		id := <-e.asked
		if err := e.answerAs(t, id, "2"); err != nil {
			t.Fatal(err)
		}
		if r := <-ch; !r.a.Deny || r.a.Reason != DeniedReason {
			t.Errorf("Decide = %+v, %v; want the owner's deny", r.a, r.err)
		}
	})
	t.Run("PM-10_new_without_a_clock_is_refused", func(t *testing.T) {
		d := newEnv(t).svc.d
		d.Clock = nil
		if _, err := New(d); !errors.Is(err, ErrDeps) {
			t.Errorf("New without a clock = %v, want ErrDeps", err)
		}
	})
}

func TestDeadlineRestart(t *testing.T) {
	t.Run("PM-11_restart_keeps_the_stored_deadline", func(t *testing.T) {
		e := newEnv(t)
		id := e.abandon(t, "make deploy")
		e.clk.Advance(PromptTimeout / 2)
		re := e.restart(t)
		ch := re.decideAsync(t, bash("make deploy"))
		if again := <-re.asked; again != id {
			t.Fatalf("the hook's retry asked %s, want the stored question %s", again, id)
		}
		e.clk.Advance(PromptTimeout/2 - time.Nanosecond)
		if q, err := re.st.Question(t.Context(), id); err != nil || !q.AnsweredAt.IsZero() {
			t.Fatalf("question before the stored deadline = %+v, %v; want open", q, err)
		}
		e.clk.Advance(time.Nanosecond)
		if r := <-ch; !r.a.Deny {
			t.Errorf("Decide after the stored deadline = %+v, %v; want Deny", r.a, r.err)
		}
	})
	t.Run("PM-11_prompt_past_its_deadline_is_denied_on_start_up", func(t *testing.T) {
		e := newEnv(t)
		id := e.abandon(t, "make deploy")
		e.clk.Advance(PromptTimeout)
		re := e.restart(t)
		q, err := re.st.Question(t.Context(), id)
		if err != nil || q.AnsweredBy != model.AnsweredByFanin || !strings.HasPrefix(q.Answer, TimeoutAnswer) {
			t.Errorf("question after start-up = %+v, %v; want denied by rule", q, err)
		}
		re.wantState(t, model.TaskRunning)
		ch := re.decideAsync(t, bash("make deploy"))
		if r := <-ch; r.err != nil || !r.a.Deny || !strings.Contains(r.a.Reason, formNone) {
			t.Fatalf("the hook's retry = %+v, %v; want the denial by rule at once", r.a, r.err)
		}
		if qs, err := re.st.TaskQuestions(t.Context(), taskID); err != nil || len(qs) != 1 {
			t.Errorf("questions after the retry = %d, %v; want only the stored one", len(qs), err)
		}
	})
	t.Run("PM-11_open_prompt_before_its_deadline_is_denied_once_it_passes", func(t *testing.T) {
		e := newEnv(t)
		id := e.abandon(t, "make deploy")
		re := e.restart(t)
		if q, err := re.st.Question(t.Context(), id); err != nil || !q.AnsweredAt.IsZero() {
			t.Fatalf("question at start-up = %+v, %v; want still open", q, err)
		}
		e.clk.Advance(PromptTimeout)
		q, err := re.owner.WaitAnswer(t.Context(), id)
		if err != nil || q.AnsweredBy != model.AnsweredByFanin || !strings.HasPrefix(q.Answer, TimeoutAnswer) {
			t.Errorf("question after the deadline = %+v, %v; want denied by rule", q, err)
		}
		re.wantState(t, model.TaskRunning)
	})
}

// placesEnv gives the service a worktree and scratch directory with a symlink out of the worktree.
func placesEnv(t *testing.T) (*env, string) {
	t.Helper()
	root := t.TempDir()
	wt := filepath.Join(root, "wt")
	for _, d := range []string{wt, root + "/run", root + "/out"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(root+"/out", wt+"/link"); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	e.svc.d.Places = func(_ context.Context, run model.Run, task model.Task, cwd string) (allowrule.Places, allowrule.Host, error) {
		if run.ID != runID || task.ID != taskID {
			t.Errorf("Places got run %s task %s", run.ID, task.ID)
		}
		return allowrule.Places{Cwd: cwd, Worktree: wt, Scratch: root + "/run"}, allowrule.Local, nil
	}
	return e, wt
}

// inTree is a Bash prompt from the worktree.
func inTree(cmd, wt string) faninmcp.Hook {
	h := bash(cmd)
	h.Cwd = wt
	return h
}

func TestDecideForms(t *testing.T) {
	t.Run("PM-12_rm_and_mv_inside_the_worktree_are_allowed_at_once", func(t *testing.T) {
		e, wt := placesEnv(t)
		for _, cmd := range []string{"rm a.txt", "mv a.txt b.txt", "rm -f " + wt + "/b.txt"} {
			if a, err := e.svc.Decide(t.Context(), runID, testToken, inTree(cmd, wt)); err != nil || !a.Allow {
				t.Errorf("Decide(%q) = %+v, %v; want Allow", cmd, a, err)
			}
		}
		if evs := e.events(t, model.EventPermissionApproved); len(evs) != 3 {
			t.Errorf("permission_approved events = %d, want 3", len(evs))
		}
	})
	t.Run("PM-14_rm_through_a_symlink_out_is_asked", func(t *testing.T) {
		e, wt := placesEnv(t)
		ch := e.decideAsync(t, inTree("rm link/x", wt))
		<-e.asked
		if evs := e.events(t, model.EventPermissionApproved); len(evs) != 0 {
			t.Errorf("permission_approved events = %+v, want none", evs)
		}
		e.clk.Advance(PromptTimeout)
		if r := <-ch; !r.a.Deny {
			t.Errorf("Decide = %+v, %v; want Deny", r.a, r.err)
		}
	})
	t.Run("PM-14_places_error_is_asked", func(t *testing.T) {
		e, wt := placesEnv(t)
		e.svc.d.Places = func(context.Context, model.Run, model.Task, string) (allowrule.Places, allowrule.Host, error) {
			return allowrule.Places{}, allowrule.Host{}, errors.New("host down")
		}
		ch := e.decideAsync(t, inTree("rm a.txt", wt))
		<-e.asked
		e.clk.Advance(PromptTimeout)
		if r := <-ch; !r.a.Deny {
			t.Errorf("Decide = %+v, %v; want Deny", r.a, r.err)
		}
	})
}
