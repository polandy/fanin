package intake

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func startsAfter(project string, on model.TaskID) TaskRequest {
	r := waits(project, on, false)
	r.AfterStarted = r.After
	return r
}

func (c *crossRig) begin(id model.TaskID) {
	c.t.Helper()
	c.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskState(ctx, id, model.TaskRunning, "") })
}

// see SCENARIOS CH-99
func TestCH_99_an_edit_to_started_is_stored_and_kept_in_the_edit_history(t *testing.T) {
	c := newCross(t)
	ctx := context.Background()
	a := c.add(TaskRequest{Project: xHarbor, Task: xChange})
	b := c.add(waits(xHarbor, a.ID, false))
	list := []model.TaskID{a.ID}
	ed, err := c.svc.Edit(ctx, b.ID, EditRequest{After: &list, AfterStarted: []model.TaskID{a.ID, "not-listed"}})
	if err != nil || !slices.Equal(ed.Fields, []string{model.EditFieldAfter}) || !slices.Equal(ed.Task.AfterStarted, list) {
		t.Fatalf("Edit to started = %+v, %v; want the after field changed and %v started", ed, err, list)
	}
	if _, err := c.svc.Edit(ctx, b.ID, EditRequest{After: &list}); err != nil {
		t.Fatalf("Edit back to plain: %v", err)
	}
	edits, err := c.st.TaskEdits(ctx, b.ID)
	if err != nil || len(edits) != 2 || len(edits[0].Before.AfterStarted) != 0 ||
		!slices.Equal(edits[1].Before.AfterStarted, list) {
		t.Errorf("edits = %+v, %v; want a plain wait before the first and a started one before the second", edits, err)
	}
}

// see SCENARIOS CH-97
func TestCH_97_a_wait_for_the_start_of_a_started_task_is_met_at_once(t *testing.T) {
	c := newCross(t)
	a := c.add(TaskRequest{Project: xHarbor, Task: xChange})
	c.begin(a.ID)
	if b := c.add(startsAfter(xHarbor, a.ID)); len(b.After) != 0 {
		t.Errorf("after = %v; want none, %s has started", b.After, a.ID)
	}
	if b := c.add(waits(xHarbor, a.ID, false)); !slices.Equal(b.After, []model.TaskID{a.ID}) {
		t.Errorf("plain after = %v; want %s", b.After, a.ID)
	}
}

// see SCENARIOS XP-50
func TestXP_50_the_started_level_reaches_every_task_of_another_project(t *testing.T) {
	c := newCross(t)
	analysis := c.add(TaskRequest{Project: xHarbor, Analyze: "look at the page"})
	c.refused(waits(xQuill, analysis.ID, true), "ends without a merge")
	waiter := c.add(startsAfter(xQuill, analysis.ID))
	free := c.add(TaskRequest{Project: xQuill, Task: "write alone"})
	if got := c.ready(waiter.ID, free.ID); !slices.Equal(got, []model.TaskID{free.ID}) {
		t.Errorf("ready = %v before the start; want only %s", got, free.ID)
	}
	c.begin(analysis.ID)
	if got := c.ready(waiter.ID, free.ID); !slices.Equal(got, []model.TaskID{waiter.ID, free.ID}) {
		t.Errorf("ready = %v after the start; want both", got)
	}
}

// see SCENARIOS CH-100
func TestCH_100_a_chain_line_names_its_own_after_entries(t *testing.T) {
	const line1, line2 = model.TaskID("harbor-b-1"), model.TaskID("harbor-b-2")
	parse := func(text string) ([]TaskRequest, error) {
		return ChainRequests(xHarbor, "b.chain", strings.NewReader(text))
	}
	reqs, err := parse("opus|write one\nopus|write two|after=harbor-b-1@started\nopus|write three\n" +
		"opus|write four|after=harbor-b-1|replaces=old-1|after=harbor-b-2@started\n")
	if err != nil {
		t.Fatalf("ChainRequests: %v", err)
	}
	for i, want := range []struct {
		task           string
		after, started []model.TaskID
	}{
		{"write one", nil, nil},
		{"write two", []model.TaskID{line1}, []model.TaskID{line1}},
		{"write three", []model.TaskID{line2}, nil},
		{"write four", []model.TaskID{line1, line2}, []model.TaskID{line2}},
	} {
		if r := reqs[i]; r.Task != want.task || !slices.Equal(r.After, want.after) || !slices.Equal(r.AfterStarted, want.started) {
			t.Errorf("line %d = %q after %v started %v; want %+v", i+1, r.Task, r.After, r.AfterStarted, want)
		}
	}
	if reqs[3].Replaces != "old-1" {
		t.Errorf("replaces of line 4 = %q; want old-1", reqs[3].Replaces)
	}
	for text, want := range map[string]string{"opus|x|after=": "empty after=", "opus|x|after=A@begun": "use started, merged or verified"} {
		if _, err := parse(text); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("ChainRequests(%q) = %v; want line 1 and %q", text, err, want)
		}
	}
	c := newCross(t)
	old := c.add(TaskRequest{ID: "old-1", Project: xHarbor, Task: xChange})
	c.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, old.ID, model.TaskCanceled, "")
	})
	if added, _, err := Import(context.Background(), c.svc, reqs); err != nil || added != len(reqs) {
		t.Fatalf("Import = %d, %v; want %d added", added, err, len(reqs))
	}
	got, err := c.st.Task(context.Background(), line2)
	if err != nil || !slices.Equal(got.AfterStarted, []model.TaskID{line1}) {
		t.Errorf("stored started waits of line 2 = %v, %v; want harbor-b-1", got.AfterStarted, err)
	}
}
