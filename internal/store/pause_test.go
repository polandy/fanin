package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

func paused(t *testing.T, s *Store, p string) bool {
	t.Helper()
	ok, err := s.Paused(context.Background(), p)
	if err != nil {
		t.Fatalf("Paused(%s): %v", p, err)
	}
	return ok
}

func TestPause(t *testing.T) {
	// see SCENARIOS FP-2, CH-3
	t.Run("FP-2_CH-3_pause_stops_the_next_worker_once_and_is_consumed", func(t *testing.T) {
		s, _ := newStore(t)
		var first, again, consumed, twice, other bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			first, err = tx.RequestPause(ctx, project)
			return err
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			again, err = tx.RequestPause(ctx, project)
			return err
		})
		if !first || again || !paused(t, s, project) || paused(t, s, projectB) {
			t.Fatalf("RequestPause = %v then %v, paused %v/%v; want one flag on %s only", first, again,
				paused(t, s, project), paused(t, s, projectB), project)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			if other, err = tx.ConsumePause(ctx, projectB); err != nil {
				return err
			}
			if consumed, err = tx.ConsumePause(ctx, project); err != nil {
				return err
			}
			twice, err = tx.ConsumePause(ctx, project)
			return err
		})
		if other || !consumed || twice || paused(t, s, project) {
			t.Errorf("ConsumePause other=%v first=%v second=%v paused=%v; want only the first to stop", other,
				consumed, twice, paused(t, s, project))
		}
		evs, err := s.EventsAfter(context.Background(), 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range evs {
			got = append(got, string(e.Type)+" "+e.Project+": "+e.Detail)
		}
		want := []string{"project_paused proj-a: pause requested", "pause_consumed proj-a: " + pauseConsumedDetail}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("events (-want +got):\n%s", d)
		}
	})
	t.Run("resume_clears_an_unconsumed_pause", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, err := tx.RequestPause(ctx, project); err != nil {
				return err
			}
			return tx.Resume(ctx, project)
		})
		var consumed bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			consumed, err = tx.ConsumePause(ctx, project)
			return err
		})
		if paused(t, s, project) || consumed {
			t.Errorf("after resume: paused=%v consumed=%v, want neither", paused(t, s, project), consumed)
		}
		evs, err := s.EventsAfter(context.Background(), 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(evs); n != 2 || evs[1].Type != model.EventProjectResumed {
			t.Errorf("events %+v, want project_paused then project_resumed", evs)
		}
	})
	t.Run("FP-2_consumed_pause_is_stopped_until_resume", func(t *testing.T) {
		s, _ := newStore(t)
		stopped := func() []string {
			got, err := s.Stopped(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.RequestPause(ctx, project)
			return err
		})
		if got := stopped(); len(got) != 0 {
			t.Errorf("Stopped with a pending pause = %v, want none", got)
		}
		var again bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, err := tx.ConsumePause(ctx, project); err != nil {
				return err
			}
			var err error
			again, err = tx.RequestPause(ctx, project)
			return err
		})
		if d := cmp.Diff([]string{project}, stopped()); d != "" || again || paused(t, s, project) {
			t.Errorf("after consume: stopped diff %q, pause again %v, pending %v; want stopped, not asked again", d, again,
				paused(t, s, project))
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.Resume(ctx, project) })
		if got := stopped(); len(got) != 0 {
			t.Errorf("Stopped after resume = %v, want none", got)
		}
	})
	t.Run("no_project", func(t *testing.T) {
		s, _ := newStore(t)
		for name, fn := range map[string]func(ctx context.Context, tx *Tx) error{
			"pause": func(ctx context.Context, tx *Tx) error {
				_, err := tx.RequestPause(ctx, "")
				return err
			},
			"resume": func(ctx context.Context, tx *Tx) error { return tx.Resume(ctx, "") },
		} {
			if err := s.Transition(context.Background(), fn); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s without a project = %v, want ErrInvalid", name, err)
			}
		}
	})
	t.Run("closed_store", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Paused(context.Background(), project); err == nil {
			t.Error("Paused on a closed store = nil, want an error")
		}
		if _, err := s.PausedProjects(context.Background()); err == nil { // see SCENARIOS UI-6
			t.Error("PausedProjects on a closed store = nil, want an error")
		}
	})
	// see SCENARIOS UI-6
	t.Run("UI-6_paused_projects_lists_requested_and_consumed_pauses_until_resume", func(t *testing.T) {
		s, _ := newStore(t)
		list := func() []string {
			got, err := s.PausedProjects(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, p := range []string{projectB, project} {
				if _, err := tx.RequestPause(ctx, p); err != nil {
					return err
				}
			}
			_, err := tx.ConsumePause(ctx, project)
			return err
		})
		want := []string{project, projectB}
		slices.Sort(want)
		if d := cmp.Diff(want, list()); d != "" {
			t.Errorf("PausedProjects (-want +got):\n%s", d)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.Resume(ctx, project) })
		if d := cmp.Diff([]string{projectB}, list()); d != "" {
			t.Errorf("PausedProjects after resume (-want +got):\n%s", d)
		}
	})
}

func TestPauseExpiry(t *testing.T) {
	const deadline = 2 * time.Hour
	pauses := func(t *testing.T, s *Store) []Pause {
		t.Helper()
		got, err := s.Pauses(context.Background())
		if err != nil {
			t.Fatalf("Pauses: %v", err)
		}
		return got
	}
	due := func(t *testing.T, s *Store, at time.Time) []string {
		t.Helper()
		got, err := s.DuePauses(context.Background(), at)
		if err != nil {
			t.Fatalf("DuePauses: %v", err)
		}
		return got
	}
	t.Run("FP-13_pause_with_an_expiry_is_due_at_the_deadline_and_not_before", func(t *testing.T) {
		s, clk := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.RequestPauseUntil(ctx, project, t0.Add(deadline))
			return err
		})
		if got := due(t, s, t0.Add(deadline-time.Nanosecond)); len(got) != 0 {
			t.Errorf("due before the deadline = %v, want none", got)
		}
		if d := cmp.Diff([]string{project}, due(t, s, t0.Add(deadline))); d != "" {
			t.Errorf("due at the deadline (-want +got):\n%s", d)
		}
		clk.Advance(deadline)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AutoResume(ctx, project) })
		evs, err := s.EventsAfter(context.Background(), 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		last := evs[len(evs)-1]
		if last.Type != model.EventProjectResumed || last.Detail != "auto" {
			t.Errorf("last event = %s %q, want project_resumed auto", last.Type, last.Detail)
		}
		if paused(t, s, project) || len(pauses(t, s)) != 0 {
			t.Errorf("pause still stored after the auto-resume: %+v", pauses(t, s))
		}
	})
	t.Run("FP-14_manual_resume_clears_the_expiry", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, err := tx.RequestPauseUntil(ctx, project, t0.Add(deadline)); err != nil {
				return err
			}
			return tx.Resume(ctx, project)
		})
		if got := due(t, s, t0.Add(24*time.Hour)); len(got) != 0 {
			t.Errorf("due after a manual resume = %v, want none", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.RequestPause(ctx, project)
			return err
		})
		want := []Pause{{Project: project, RequestedAt: t0}}
		if d := cmp.Diff(want, pauses(t, s)); d != "" {
			t.Errorf("a later pause without --for (-want +got):\n%s", d)
		}
	})
	t.Run("FP-15_the_expiry_survives_a_reopen_and_a_consumed_pause", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, err := tx.RequestPauseUntil(ctx, project, t0.Add(deadline)); err != nil {
				return err
			}
			_, err := tx.ConsumePause(ctx, project)
			return err
		})
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := Open(context.Background(), path, clk)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		closeOnCleanup(t, s)
		want := []Pause{{Project: project, RequestedAt: t0, ResumeAt: t0.Add(deadline), Consumed: true}}
		if d := cmp.Diff(want, pauses(t, s)); d != "" {
			t.Errorf("pauses after reopen (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{project}, due(t, s, t0.Add(deadline))); d != "" {
			t.Errorf("due after reopen (-want +got):\n%s", d)
		}
	})
	t.Run("FP-13_an_expiry_in_the_past_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, err := tx.RequestPauseUntil(ctx, project, t0)
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("RequestPauseUntil(now) = %v, want ErrInvalid", err)
		}
	})
}

func TestPauseExpiryFailures(t *testing.T) {
	t.Run("FP-13_invalid_requests_are_refused", func(t *testing.T) {
		s, _ := newStore(t)
		for name, fn := range map[string]func(ctx context.Context, tx *Tx) error{
			"span_zero": func(ctx context.Context, tx *Tx) error { _, err := tx.RequestPauseFor(ctx, project, 0); return err },
			"span_negative": func(ctx context.Context, tx *Tx) error {
				_, err := tx.RequestPauseFor(ctx, project, -time.Hour)
				return err
			},
			"empty_project":      func(ctx context.Context, tx *Tx) error { _, err := tx.RequestPauseFor(ctx, "", time.Hour); return err },
			"auto_empty_project": func(ctx context.Context, tx *Tx) error { return tx.AutoResume(ctx, "") },
		} {
			if err := s.Transition(context.Background(), fn); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s = %v, want ErrInvalid", name, err)
			}
		}
	})
	t.Run("FP-13_FP-16_unreadable_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Pauses(context.Background()); err == nil {
			t.Error("Pauses on a closed store = nil, want an error")
		}
		if _, err := s.DuePauses(context.Background(), t0); err == nil {
			t.Error("DuePauses on a closed store = nil, want an error")
		}
	})
}
