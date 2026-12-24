package owner_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// see SCENARIOS XP-40
func TestXP_40_a_cancel_without_a_replacement_drops_the_wait_of_a_task_of_another_project(t *testing.T) {
	ctx := context.Background()
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xNew)
	e.add(xQuill, string(xOld), string(xNew)+"@verified")
	if err := e.svc.Cancel(model.WithActor(ctx, model.ActorOwner), xOld, "", xWhy); err != nil {
		t.Fatal(err)
	}
	e.wantState(xQuill, model.TaskQueued)
	e.wantAfter(xQuill, xNew)
	if d := cmp.Diff([]model.TaskID{xNew}, e.task(xQuill).AfterVerified); d != "" {
		t.Errorf("verified waits of %s (-want +got):\n%s", xQuill, d)
	}
	e.wantLast(xQuill, model.EventTaskReleased,
		"fanin dropped the wait for fanin-1: it was cancelled without a replacement")
	ds, err := e.st.TaskDecisions(ctx, xQuill)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind || ds[0].Options[ds[0].Chosen].Label != owner.StuckRelease {
		t.Errorf("decisions of %s = %+v, want one release by fanind", xQuill, ds)
	}
	if e.isAsked(xQuill) {
		t.Errorf("%s has an open question, want none", xQuill)
	}
}

// see SCENARIOS XP-40
func TestXP_40_two_waits_dropped_at_once_are_named_together(t *testing.T) {
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xNew)
	e.add(xQuill, string(xOld), string(xNew))
	e.move(xNew, model.TaskCanceled)
	if err := e.svc.Cancel(context.Background(), xOld, "", xWhy); err != nil {
		t.Fatal(err)
	}
	e.wantAfter(xQuill)
	e.wantLast(xQuill, model.EventTaskReleased,
		"fanin dropped the waits for fanin-1, fanin-2: they were cancelled without a replacement")
}

// see SCENARIOS XP-41
func TestXP_41_a_cascade_cancels_the_waiter_of_another_project(t *testing.T) {
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xQuill, string(xOld))
	e.add(xHarbor, string(xQuill))
	e.add("quill-5")
	if err := e.svc.CancelCascade(context.Background(), xOld, xWhy); err != nil {
		t.Fatal(err)
	}
	for _, id := range []model.TaskID{xOld, xQuill, xHarbor} {
		e.wantState(id, model.TaskCanceled)
	}
	e.wantState("quill-5", model.TaskQueued)
}

// see SCENARIOS XP-42
func TestXP_42_a_replacement_takes_over_the_wait_of_another_project_with_its_level(t *testing.T) {
	ctx := context.Background()
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xNew)
	e.add(xQuill, string(xOld)+"@verified")
	e.add(xHarbor, string(xOld))
	if err := e.svc.Cancel(model.WithActor(ctx, model.ActorOwner), xOld, xNew, xWhy); err != nil {
		t.Fatal(err)
	}
	for id, verified := range map[model.TaskID]int{xQuill: 1, xHarbor: 0} {
		e.wantAfter(id, xNew)
		if got := e.task(id).AfterVerified; len(got) != verified {
			t.Errorf("verified waits of %s = %v, want %d", id, got, verified)
		}
		e.wantLast(id, model.EventTaskEdited, "fanin moved the wait from fanin-1 to fanin-2: fanin-1 was replaced")
	}
}

// see SCENARIOS XP-43
func TestXP_43_the_effect_lines_name_the_other_project(t *testing.T) {
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xNew)
	e.add(xOther)
	e.add(xFanin, string(xOld))
	e.add(xQuill, string(xOld))
	e.add(xHarbor, string(xQuill), string(xFanin))
	e.add("quill-9", string(xOther))
	for _, tc := range []struct {
		name     string
		id, repl model.TaskID
		cascade  bool
		want     []string
	}{
		{"dropped", xOld, "", false, []string{"2 tasks no longer wait for it and can start: fanin-3, quill-4 (quill)"}},
		{"dropped_one", xOther, "", false, []string{"1 task no longer waits for it and can start: quill-9 (quill)"}},
		{"cascade", xOld, "", true,
			[]string{"Cancelled together with the 3 tasks that wait for it: fanin-3, quill-4 (quill), harbor-7 (harbor)"}},
		{"cascade_one", xOther, "", true, []string{"Cancelled together with the task that waits for it: quill-9 (quill)"}},
		{"replaced", xOld, xNew, false, []string{"2 tasks wait for fanin-2 instead: fanin-3, quill-4 (quill)"}},
		{"replaced_one", xOther, xNew, false, []string{"1 task waits for fanin-2 instead: quill-9 (quill)"}},
		{"nobody_waits", xNew, "", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.svc.CancelEffects(context.Background(), tc.id, tc.repl, tc.cascade)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("effects (-want +got):\n%s", d)
			}
		})
	}
	e.wantState(xOld, model.TaskQueued)
	e.wantAfter(xQuill, xOld)
}
