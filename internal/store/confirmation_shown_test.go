package store

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const confirmationOriginMigration = "0125_confirmation_origin.sql"

func addRequest(t *testing.T, s *Store, c model.Confirmation) model.Confirmation {
	t.Helper()
	var out model.Confirmation
	mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
		out, err = tx.AddConfirmation(ctx, c)
		return err
	})
	return out
}

func readConfirmation(t *testing.T, s *Store, id string) model.Confirmation {
	t.Helper()
	var out model.Confirmation
	mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
		out, err = tx.Confirmation(ctx, id)
		return err
	})
	return out
}

func closeConfirmation(t *testing.T, s *Store, id string, status model.ConfirmStatus) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CloseConfirmation(ctx, id, status, "test") })
}

func dismiss(s *Store, id string, now time.Time) error {
	return s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		return tx.DismissConfirmation(ctx, id, now)
	})
}

type shown struct {
	ID     string
	Status model.ConfirmStatus
}

func shownAt(t *testing.T, s *Store, now time.Time) []shown {
	t.Helper()
	list, err := s.ShownConfirmations(context.Background(), now)
	if err != nil {
		t.Fatalf("ShownConfirmations: %v", err)
	}
	var out []shown
	for _, c := range list {
		out = append(out, shown{c.ID, c.Status})
	}
	return out
}

func dueAt(t *testing.T, s *Store, now time.Time) []string {
	t.Helper()
	list, err := s.DueConfirmationReminders(context.Background(), now)
	if err != nil {
		t.Fatalf("DueConfirmationReminders: %v", err)
	}
	var out []string
	for _, c := range list {
		out = append(out, c.ID)
	}
	return out
}

func TestConfirmationOrigin(t *testing.T) {
	ctx := context.Background()
	t.Run("UT-1 the origin, approves_now, reminded_at and dismissed_at round-trip", func(t *testing.T) {
		for _, origin := range model.ConfirmOrigins {
			t.Run(string(origin), func(t *testing.T) {
				s, _ := newStore(t)
				createTasks(t, s, holderA)
				c := addRequest(t, s, model.Confirmation{Action: model.ConfirmGo, Task: holderA, RequestedBy: origin, ApprovesNow: true})
				reminded, dismissed := t0.Add(time.Minute), c.ExpiresAt.Add(time.Minute)
				mustTx(t, s, func(ctx context.Context, tx *Tx) error {
					if err := tx.MarkConfirmationReminded(ctx, c.ID, reminded); err != nil {
						return err
					}
					return tx.DismissConfirmation(ctx, c.ID, dismissed)
				})
				want := c
				want.Created, want.RemindedAt, want.DismissedAt = false, reminded, dismissed
				if diff := cmp.Diff(want, readConfirmation(t, s, c.ID)); diff != "" {
					t.Errorf("read back (-want +got):\n%s", diff)
				}
				if !origin.Valid() || c.RequestedBy != origin || !c.ApprovesNow {
					t.Errorf("origin %q: added %+v", origin, c)
				}
			})
		}
		if model.ConfirmOrigin("nap").Valid() || model.ConfirmOrigin("").Valid() {
			t.Error("an unknown origin is valid")
		}
	})
	t.Run("UT-1 an empty origin is stored as api", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		c := addRequest(t, s, model.Confirmation{Action: model.ConfirmGo, Task: holderA})
		got := readConfirmation(t, s, c.ID)
		if c.RequestedBy != model.ConfirmOriginAPI || got.RequestedBy != model.ConfirmOriginAPI || got.ApprovesNow ||
			!got.RemindedAt.IsZero() || !got.DismissedAt.IsZero() {
			t.Errorf("added %+v, read %+v", c, got)
		}
	})
	t.Run("UT-1 an identical request while one is pending returns the first row unchanged with Created false, a new one Created true", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		first := addRequest(t, s, model.Confirmation{Action: model.ConfirmGo, Task: holderA, RequestedBy: model.ConfirmOriginCLI})
		again := addRequest(t, s, model.Confirmation{Action: model.ConfirmGo, Task: holderA, RequestedBy: model.ConfirmOriginWeb, ApprovesNow: true})
		want := first
		want.Created = false
		if diff := cmp.Diff(want, again); diff != "" || !first.Created {
			t.Errorf("first Created = %v; again (-want +got):\n%s", first.Created, diff)
		}
		other := addRequest(t, s, model.Confirmation{Action: model.ConfirmCancel, Task: holderA})
		if !other.Created || other.ID == first.ID {
			t.Errorf("another request = %+v, want a new row", other)
		}
	})
	t.Run("UT-1 dismissing a pending row is ErrConfirmationNotExpired and changes nothing", func(t *testing.T) {
		for _, status := range []model.ConfirmStatus{model.ConfirmPending, model.ConfirmApproved, model.ConfirmDenied} {
			t.Run(string(status), func(t *testing.T) {
				s, _ := newStore(t)
				createTasks(t, s, holderA)
				c := addConfirmation(t, s, holderA)
				now := c.ExpiresAt.Add(-time.Nanosecond)
				if status != model.ConfirmPending {
					closeConfirmation(t, s, c.ID, status)
					now = c.ExpiresAt
				}
				before := readConfirmation(t, s, c.ID)
				if err := dismiss(s, c.ID, now); !errors.Is(err, model.ErrConfirmationNotExpired) {
					t.Fatalf("dismiss = %v, want ErrConfirmationNotExpired", err)
				}
				if diff := cmp.Diff(before, readConfirmation(t, s, c.ID)); diff != "" || before.Status != status {
					t.Errorf("row changed (-before +after):\n%s", diff)
				}
			})
		}
	})
	t.Run("UT-1 dismissing an unknown id is not found", func(t *testing.T) {
		s, _ := newStore(t)
		for _, id := range []string{"cf-9", "nap"} {
			if err := dismiss(s, id, t0); !errors.Is(err, ErrNotFound) {
				t.Errorf("dismiss %q = %v, want ErrNotFound", id, err)
			}
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.MarkConfirmationReminded(ctx, id, t0) })
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("mark %q reminded = %v, want ErrNotFound", id, err)
			}
		}
	})
	t.Run("UT-1 a second dismiss keeps the first time", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		c := addConfirmation(t, s, holderA)
		for _, at := range []time.Time{c.ExpiresAt, c.ExpiresAt.Add(time.Hour)} {
			if err := dismiss(s, c.ID, at); err != nil {
				t.Fatalf("dismiss at %s: %v", at, err)
			}
		}
		if got := readConfirmation(t, s, c.ID); !got.DismissedAt.Equal(c.ExpiresAt) || got.Status != model.ConfirmPending {
			t.Errorf("got %+v, want dismissed at %s, status unchanged", got, c.ExpiresAt)
		}
	})
}

func TestShownConfirmations(t *testing.T) {
	t.Run("UT-2 shown: pending, expired within 24 h, not after 24 h, not when dismissed, not when a newer row of the same action and task exists", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		c := addConfirmation(t, s, holderA)
		pending, expired := []shown{{c.ID, model.ConfirmPending}}, []shown{{c.ID, model.ConfirmExpired}}
		for _, tc := range []struct {
			name string
			now  time.Time
			want []shown
		}{
			{"before expiry", c.ExpiresAt.Add(-time.Nanosecond), pending},
			{"at expiry", c.ExpiresAt, expired},
			{"just inside 24 h", c.ExpiresAt.Add(model.ConfirmationShown - time.Nanosecond), expired},
			{"at 24 h", c.ExpiresAt.Add(model.ConfirmationShown), nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if diff := cmp.Diff(tc.want, shownAt(t, s, tc.now)); diff != "" {
					t.Errorf("shown (-want +got):\n%s", diff)
				}
			})
		}
	})
	t.Run("UT-2 shown: a dismissed row and an answered one are gone", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA, holderB, "task-c", "task-d")
		gone := addConfirmation(t, s, holderA)
		approved := addConfirmation(t, s, holderB)
		denied := addConfirmation(t, s, "task-c")
		kept := addConfirmation(t, s, "task-d")
		closeConfirmation(t, s, approved.ID, model.ConfirmApproved)
		closeConfirmation(t, s, denied.ID, model.ConfirmDenied)
		if err := dismiss(s, gone.ID, gone.ExpiresAt); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]shown{{kept.ID, model.ConfirmExpired}}, shownAt(t, s, kept.ExpiresAt)); diff != "" {
			t.Errorf("shown (-want +got):\n%s", diff)
		}
	})
	t.Run("UT-2 shown: only a newer row of the same action and task hides an expired one, unexpired first", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, holderA, holderB)
		replaced := addConfirmation(t, s, holderA)
		cancel := addRequest(t, s, model.Confirmation{Action: model.ConfirmCancel, Task: holderA})
		clk.Advance(time.Minute)
		otherTask := addConfirmation(t, s, holderB)
		clk.Advance(model.ConfirmationTTL)
		newer := addConfirmation(t, s, holderA)
		if newer.ID == replaced.ID {
			t.Fatal("the expired request was reused")
		}
		clk.Advance(time.Minute)
		later := addRequest(t, s, model.Confirmation{Action: model.ConfirmCancel, Task: holderB})
		want := []shown{
			{newer.ID, model.ConfirmPending}, {later.ID, model.ConfirmPending},
			{otherTask.ID, model.ConfirmExpired}, {cancel.ID, model.ConfirmExpired},
		}
		if diff := cmp.Diff(want, shownAt(t, s, clk.Now())); diff != "" {
			t.Errorf("shown (-want +got):\n%s", diff)
		}
	})
	t.Run("UT-2 a row stored as expired is shown and can be dismissed like a pending one past its expiry", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, holderA)
		c := addConfirmation(t, s, holderA)
		clk.Advance(model.ConfirmationTTL)
		closeConfirmation(t, s, c.ID, model.ConfirmExpired)
		if diff := cmp.Diff([]shown{{c.ID, model.ConfirmExpired}}, shownAt(t, s, clk.Now())); diff != "" {
			t.Fatalf("shown (-want +got):\n%s", diff)
		}
		if got := shownAt(t, s, c.ExpiresAt.Add(model.ConfirmationShown)); got != nil {
			t.Errorf("shown after 24 h = %v", got)
		}
		if err := dismiss(s, c.ID, clk.Now()); err != nil {
			t.Fatalf("dismiss: %v", err)
		}
		if got := shownAt(t, s, clk.Now()); got != nil {
			t.Errorf("shown after dismiss = %v", got)
		}
	})
	t.Run("UT-2 due reminders: at the lead, before it, already reminded, answered, expired, requested with five minutes or less", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			setup func(t *testing.T, s *Store, c model.Confirmation)
			left  time.Duration // until expiry
			due   bool
		}{
			{name: "at the lead", left: model.ConfirmReminderLead, due: true},
			{name: "inside the lead", left: time.Nanosecond, due: true},
			{name: "before the lead", left: model.ConfirmReminderLead + time.Nanosecond},
			{name: "expired", left: 0},
			{name: "already reminded", left: time.Minute, setup: func(t *testing.T, s *Store, c model.Confirmation) {
				mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.MarkConfirmationReminded(ctx, c.ID, t0) })
			}},
			{name: "answered", left: time.Minute, setup: func(t *testing.T, s *Store, c model.Confirmation) {
				closeConfirmation(t, s, c.ID, model.ConfirmDenied)
			}},
			{name: "requested with five minutes", left: time.Minute, setup: func(t *testing.T, s *Store, c model.Confirmation) {
				setRequestedAt(t, s, c.ExpiresAt.Add(-model.ConfirmReminderLead))
			}},
			{name: "requested with more than five minutes", left: time.Minute, due: true, setup: func(t *testing.T, s *Store, c model.Confirmation) {
				setRequestedAt(t, s, c.ExpiresAt.Add(-model.ConfirmReminderLead-time.Nanosecond))
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, _ := newStore(t)
				createTasks(t, s, holderA)
				c := addConfirmation(t, s, holderA)
				if tc.setup != nil {
					tc.setup(t, s, c)
				}
				var want []string
				if tc.due {
					want = []string{c.ID}
				}
				if diff := cmp.Diff(want, dueAt(t, s, c.ExpiresAt.Add(-tc.left))); diff != "" {
					t.Errorf("due (-want +got):\n%s", diff)
				}
			})
		}
	})
	t.Run("UT-2 a closed store is an error, never an empty list", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if list, err := s.ShownConfirmations(ctx, t0); err == nil {
			t.Errorf("shown = %v, want an error", list)
		}
		if list, err := s.DueConfirmationReminders(ctx, t0); err == nil {
			t.Errorf("due = %v, want an error", list)
		}
	})
}

func setRequestedAt(t *testing.T, s *Store, at time.Time) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `UPDATE confirmations SET requested_at = ?`, toDB(at)); err != nil {
		t.Fatal(err)
	}
}

// TestConfirmationOriginMigration covers SCENARIOS UT-1 for a store with confirmations from before the columns.
func TestConfirmationOriginMigration(t *testing.T) {
	t.Run("UT-1 the migration keeps a row written before it, with origin api", func(t *testing.T) {
		ctx := context.Background()
		path := filepath.Join(t.TempDir(), "fanin.db")
		before := fstest.MapFS{}
		entries, err := fs.ReadDir(migrationFS, migrationDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() >= confirmationOriginMigration {
				continue
			}
			data, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
			if err != nil {
				t.Fatal(err)
			}
			before[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: data}
		}
		old, err := open(ctx, path, clock.NewManual(t0), before)
		if err != nil {
			t.Fatalf("open before the migration: %v", err)
		}
		if _, err := old.db.ExecContext(ctx, `INSERT INTO confirmations (action, task_id, requested_at, expires_at, status)
			VALUES ('cancel', 't1', ?, ?, 'pending')`, toDB(t0), toDB(t0.Add(model.ConfirmationTTL))); err != nil {
			t.Fatal(err)
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		want := model.Confirmation{ID: "cf-1", Action: model.ConfirmCancel, Task: "t1", RequestedAt: t0,
			ExpiresAt: t0.Add(model.ConfirmationTTL), Status: model.ConfirmPending, RequestedBy: model.ConfirmOriginAPI}
		if diff := cmp.Diff(want, readConfirmation(t, s, "cf-1")); diff != "" {
			t.Errorf("migrated row (-want +got):\n%s", diff)
		}
	})
}
