package owner_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS XP-44
func TestXP_44_a_supersede_moves_the_wait_of_another_project(t *testing.T) {
	ctx := context.Background()
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xNew)
	e.add(xQuill, string(xOld)+"@verified")
	e.move(xOld, model.TaskRunning, model.TaskFailed)
	if err := e.svc.Supersede(model.WithActor(ctx, model.ActorOwner), xOld, xNew, ""); err != nil {
		t.Fatal(err)
	}
	verified := e.task(xQuill).AfterVerified
	if len(verified) != 1 {
		t.Fatalf("verified waits of %s = %v, want one", xQuill, verified)
	}
	e.tx(func(ctx context.Context, tx *store.Tx) error {
		end, err := tx.ResolveAfter(ctx, verified[0])
		if end.ID != xNew {
			t.Errorf("the verified wait of %s ends at %s, want %s", xQuill, end.ID, xNew)
		}
		return err
	})
	e.wantLast(xQuill, model.EventTaskEdited, "fanin moved the wait from fanin-1 to fanin-2: fanin-1 was replaced")
}

// refused checks that both ways to replace xOld by repl are refused with text and change nothing.
func (e *crossEnv) refused(repl model.TaskID, text string) {
	e.t.Helper()
	ctx := context.Background()
	check := func(what string, err error) {
		e.t.Helper()
		if !errors.Is(err, owner.ErrBadReplacement) || !strings.Contains(err.Error(), text) {
			e.t.Errorf("%s = %v, want ErrBadReplacement with %q", what, err, text)
		}
		if by := e.task(xOld).SupersededBy; by != "" {
			e.t.Errorf("after %s: superseded_by = %s, want none", what, by)
		}
	}
	check("cancel", e.svc.Cancel(ctx, xOld, repl, xWhy))
	e.wantState(xOld, model.TaskQueued)
	e.move(xOld, model.TaskRunning, model.TaskFailed)
	check("supersede", e.svc.Supersede(ctx, xOld, repl, ""))
	e.wantState(xOld, model.TaskFailed)
}

// see SCENARIOS XP-45
func TestXP_45_a_replacement_of_another_project_is_refused(t *testing.T) {
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xQuill, string(xOld))
	e.add("quill-5")
	e.refused("quill-5", `replacement "quill-5" belongs to project quill, not fanin`)
	e.wantAfter(xQuill, xOld)
}

// see SCENARIOS XP-46
func TestXP_46_a_replacement_that_would_close_a_circle_through_another_project_is_refused_with_the_path(t *testing.T) {
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xQuill, string(xOld))
	e.add(xHarbor, string(xQuill))
	e.add(xNew, string(xHarbor))
	e.refused(xNew, "fanin-2 -> harbor-7 -> quill-4 -> fanin-2")
	e.wantAfter(xQuill, xOld)
}

// see SCENARIOS XP-46a
func TestXP_46a_a_replacement_that_closes_a_circle_through_a_backlog_task_is_refused(t *testing.T) {
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xQuill, string(xOld))
	e.move(xQuill, model.TaskBacklog)
	e.add(xNew, string(xQuill))
	e.refused(xNew, "fanin-2 -> quill-4 -> fanin-2")
	e.wantAfter(xQuill, xOld)
}

// see SCENARIOS XP-46c
func TestXP_46c_a_circle_that_only_lies_behind_the_replacement_refuses_nothing(t *testing.T) {
	ctx := context.Background()
	for name, replace := range map[string]func(e *crossEnv) error{
		"cancel": func(e *crossEnv) error { return e.svc.Cancel(ctx, xOld, xNew, xWhy) },
		"supersede": func(e *crossEnv) error {
			e.move(xOld, model.TaskRunning, model.TaskFailed)
			return e.svc.Supersede(ctx, xOld, xNew, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCrossEnv(t)
			e.add(xOld)
			e.add(xQuill)
			e.add(xHarbor, string(xQuill))
			e.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskAfter(ctx, xQuill, []model.TaskID{xHarbor})
			})
			e.add(xNew, string(xQuill))
			if err := replace(e); err != nil {
				t.Fatalf("%s = %v, want it done: %s closes no circle", name, err, xNew)
			}
			if by := e.task(xOld).SupersededBy; by != xNew {
				t.Errorf("superseded_by of %s = %q, want %s", xOld, by, xNew)
			}
		})
	}
}

// see SCENARIOS XP-46b
func TestXP_46b_task_add_replaces_is_refused_the_same_way_and_stores_no_task(t *testing.T) {
	ctx := context.Background()
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xQuill, string(xOld))
	e.move(xQuill, model.TaskBacklog)
	e.add(xFanin, string(xQuill))
	e.move(xOld, model.TaskRunning, model.TaskFailed)
	add := intake.New(config.Config{
		Forges: map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{"claude": {Runtime: config.RuntimeHerdr, Models: []string{"opus"},
			DefaultModel: "opus"}},
		Projects: []config.Project{{Name: "fanin", Forge: "gh", WorkerKind: "claude"}},
	}, e.st)
	req := intake.TaskRequest{Project: "fanin", Task: "build the wait graph again with a test for every refusal",
		Replaces: string(xOld), After: []model.TaskID{xFanin}}
	_, err := add.Enqueue(ctx, req)
	if !errors.Is(err, intake.ErrInvalid) || !strings.Contains(err.Error(), " -> fanin-3 -> quill-4 -> ") {
		t.Errorf("add with --replaces = %v, want ErrInvalid with the path", err)
	}
	if tasks, err := e.st.ProjectTasks(ctx, "fanin"); err != nil || len(tasks) != 2 {
		t.Errorf("tasks of fanin = %v, %v; want only %s and %s", tasks, err, xOld, xFanin)
	}
	req.After = nil
	if _, err := add.Enqueue(ctx, req); err != nil {
		t.Errorf("the same add without the wait = %v, want it stored", err)
	}
}
