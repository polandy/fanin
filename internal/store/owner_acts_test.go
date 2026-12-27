package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const actsActor = "anna"

// see SCENARIOS UT-14: the store serves the owner actors' events of the asked types, newest first.
func TestUT14OwnerActReads(t *testing.T) {
	ctx := context.Background()
	st, _ := newStore(t)
	var cf string
	if err := st.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: cursorAlpha, Title: usageTask, Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, actor := range []string{actsActor, "", model.ActorQueue, model.ActorFanind, model.ActorConfirm} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskReleased, Project: cursorAlpha, TaskID: "t1",
				Actor: actor}); err != nil {
				return err
			}
		}
		c, err := tx.AddConfirmation(ctx, model.Confirmation{Action: model.ConfirmGo, Task: "t1"})
		cf = c.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	types := []model.EventType{model.EventTaskReleased}
	actors := func(before int64, limit int) (out []string, seqs []int64) {
		t.Helper()
		evs, err := st.OwnerActEvents(ctx, types, before, limit)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			out, seqs = append(out, ev.Actor), append(seqs, ev.Seq)
		}
		return out, seqs
	}
	got, seqs := actors(0, 10)
	if d := cmp.Diff([]string{model.ActorConfirm, actsActor}, got); d != "" {
		t.Fatalf("actors (-want +got):\n%s", d)
	}
	if got, _ := actors(seqs[0], 10); !cmp.Equal(got, []string{actsActor}) {
		t.Errorf("before %d = %v, want the person alone", seqs[0], got)
	}
	if got, _ := actors(0, 1); !cmp.Equal(got, []string{model.ActorConfirm}) {
		t.Errorf("limit 1 = %v, want the newest alone", got)
	}
	if _, err := st.OwnerActEvents(ctx, nil, 0, 10); !errors.Is(err, ErrInvalid) {
		t.Errorf("no types = %v, want ErrInvalid", err)
	}
	if c, err := st.ConfirmationByID(ctx, cf); err != nil || c.Action != model.ConfirmGo {
		t.Errorf("ConfirmationByID = %+v, %v; want the go", c, err)
	}
	for _, id := range []string{"cf-99", "nonsense"} {
		if _, err := st.ConfirmationByID(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("ConfirmationByID(%q) = %v, want ErrNotFound", id, err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.OwnerActEvents(ctx, types, 0, 10); err == nil {
		t.Error("OwnerActEvents on a closed store = nil error")
	}
	if _, err := st.ConfirmationByID(ctx, cf); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("ConfirmationByID on a closed store = %v, want a read error", err)
	}
}
