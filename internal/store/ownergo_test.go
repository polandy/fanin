package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const ownerGoHeadMigration = "0102_owner_go_head.sql"

// TestOwnerGoHeadFact covers SCENARIOS RP-51: the head of the newest owner_go is a task fact, so the restart
// applies a go given while fanind was down without reading the event log.
func TestOwnerGoHeadFact(t *testing.T) {
	ctx := context.Background()
	goEv := func(id model.TaskID, head string) model.Event {
		ev := model.Event{Type: model.EventOwnerGo, Project: project, TaskID: id, Detail: "go"}
		if head != "" {
			ev.Attrs = model.Attrs{model.AttrHead: head}
		}
		return ev
	}

	t.Run("RP-51_the_newest_go_sets_its_head_and_a_drop_keeps_it", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		for _, c := range []struct{ head, want string }{{shaABC, shaABC}, {"", ""}, {shaMoved, shaMoved}} {
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, goEv(holderA, c.head))
				return err
			})
			if got := decisionFacts(t, s, holderA).OwnerGoHead; got != c.want {
				t.Fatalf("OwnerGoHead after a go for %q = %q, want %q", c.head, got, c.want)
			}
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropLoopState(ctx, holderA) })
		if f := decisionFacts(t, s, holderA); f.OwnerGoHead != shaMoved || f.GoSeq == 0 {
			t.Fatalf("facts after a loop drop = head %q seq %d, want the last head and the go kept", f.OwnerGoHead, f.GoSeq)
		}
	})

	t.Run("RP-51_the_migration_backfills_the_head_from_the_newest_go", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, ownerGoHeadMigration))
		if err != nil {
			t.Fatalf("open before the migration: %v", err)
		}
		leanEventsOn(t, old)
		createTasks(t, old, holderA, holderB)
		leanEventsOff(t, old)
		exec := func(q string, args ...any) {
			t.Helper()
			if _, err := old.db.ExecContext(ctx, q, args...); err != nil {
				t.Fatal(err)
			}
		}
		for _, ev := range []model.Event{goEv(holderA, "aaa"), goEv(holderA, shaABC), goEv(holderB, "")} {
			attrs, err := ev.Attrs.Encode(ev.Type)
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO events (type, project, task_id, run_id, at, detail, attrs) VALUES (?, ?, ?, '', 0, ?, ?)`,
				string(ev.Type), ev.Project, string(ev.TaskID), ev.Detail, attrs)
		}
		exec(`UPDATE task_loop SET go_seq = (SELECT MAX(seq) FROM events e WHERE e.task_id = task_loop.task_id)`)
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		for id, want := range map[model.TaskID]string{holderA: shaABC, holderB: ""} {
			if got := decisionFacts(t, s, id).OwnerGoHead; got != want {
				t.Errorf("backfilled OwnerGoHead of %s = %q, want %q", id, got, want)
			}
		}
	})
}
