package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const leaseTerm = 10 * time.Minute

func leaseReq(id string, kind model.LeaseKind) LeaseRequest {
	return LeaseRequest{Project: project, TaskID: model.TaskID(id), Kind: kind, Subject: "head-" + id, Term: leaseTerm}
}

func takeLease(t *testing.T, s *Store, req LeaseRequest) Lease {
	t.Helper()
	l, err := s.TakeLease(context.Background(), req)
	if err != nil {
		t.Fatalf("TakeLease(%+v): %v", req, err)
	}
	return l
}

func leases(t *testing.T, s *Store) []Lease {
	t.Helper()
	got, err := s.Leases(context.Background())
	if err != nil {
		t.Fatalf("Leases: %v", err)
	}
	return got
}

func TestLease(t *testing.T) {
	// see SCENARIOS WD-9
	t.Run("WD-9_take_stores_the_lease_with_its_expiry", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		l := takeLease(t, s, leaseReq(holderA, model.LeaseReview))
		want := Lease{Project: project, TaskID: holderA, Kind: model.LeaseReview, Token: l.Token,
			Subject: "head-" + holderA, TakenAt: t0, ExpiresAt: t0.Add(leaseTerm)}
		if diff := cmp.Diff(want, l); diff != "" || l.Token == "" {
			t.Errorf("TakeLease (-want +got):\n%s token %q", diff, l.Token)
		}
		if diff := cmp.Diff([]Lease{want}, leases(t, s)); diff != "" {
			t.Errorf("Leases (-want +got):\n%s", diff)
		}
		held, err := s.HasLease(context.Background(), holderA, model.LeaseReview)
		if err != nil || !held {
			t.Errorf("HasLease = %v, %v; want true", held, err)
		}
		held, err = s.HasLease(context.Background(), holderA, model.LeaseMerge)
		if err != nil || held {
			t.Errorf("HasLease of another kind = %v, %v; want false", held, err)
		}
	})
	// see SCENARIOS RP-21
	t.Run("RP-21_a_lease_keeps_the_path_of_its_result_file", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		req := leaseReq(holderA, model.LeaseReview)
		req.Result = "/var/lib/fanin/runs/a-1/review-abc.json"
		l := takeLease(t, s, req)
		if l.Result != req.Result {
			t.Errorf("TakeLease result = %q, want %q", l.Result, req.Result)
		}
		if got := leases(t, s); len(got) != 1 || got[0].Result != req.Result {
			t.Errorf("Leases = %+v, want one with result %q", got, req.Result)
		}
	})
	t.Run("WD-9_a_second_take_of_the_same_kind_is_refused_even_after_expiry", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, holderA)
		takeLease(t, s, leaseReq(holderA, model.LeaseGate))
		if _, err := s.TakeLease(context.Background(), leaseReq(holderA, model.LeaseGate)); !errors.Is(err,
			ErrLeaseHeld) {
			t.Errorf("second TakeLease: %v, want ErrLeaseHeld", err)
		}
		clk.Advance(leaseTerm)
		if _, err := s.TakeLease(context.Background(), leaseReq(holderA, model.LeaseGate)); !errors.Is(err,
			ErrLeaseHeld) {
			t.Errorf("TakeLease over an expired lease: %v, want ErrLeaseHeld", err)
		}
		takeLease(t, s, leaseReq(holderA, model.LeaseMerge))
	})
	t.Run("WD-9_expired_is_due_at_the_expiry", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, holderA)
		l := takeLease(t, s, leaseReq(holderA, model.LeasePick))
		clk.Advance(leaseTerm - time.Second)
		if l.Expired(clk.Now()) {
			t.Error("Expired before the term ended")
		}
		clk.Advance(time.Second)
		if !l.Expired(clk.Now()) {
			t.Error("Expired = false at the end of the term")
		}
	})
	t.Run("WD-9_end_by_the_token_frees_the_kind", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		l := takeLease(t, s, leaseReq(holderA, model.LeasePreGo))
		stale := l
		stale.Token = "stale-token"
		if ok, err := s.EndLease(context.Background(), stale); err != nil || ok {
			t.Errorf("EndLease with another token = %v, %v; want false", ok, err)
		}
		if ok, err := s.EndLease(context.Background(), l); err != nil || !ok {
			t.Errorf("EndLease = %v, %v; want true", ok, err)
		}
		if ok, err := s.EndLease(context.Background(), l); err != nil || ok {
			t.Errorf("second EndLease = %v, %v; want false", ok, err)
		}
		if got := leases(t, s); len(got) != 0 {
			t.Errorf("Leases after the end = %v, want none", got)
		}
		takeLease(t, s, leaseReq(holderA, model.LeasePreGo))
	})
	t.Run("WD-9_end_in_a_transaction_commits_with_it", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		l := takeLease(t, s, leaseReq(holderA, model.LeasePlan))
		var ended bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			ended, err = tx.EndLease(ctx, l)
			return err
		})
		if !ended || len(leases(t, s)) != 0 {
			t.Errorf("Tx.EndLease = %v, leases %v; want true and none", ended, leases(t, s))
		}
	})
	t.Run("WD-9_drop_removes_one_projects_leases", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA, holderB)
		takeLease(t, s, leaseReq(holderA, model.LeaseMerge))
		takeLease(t, s, leaseReq(holderA, model.LeaseGate))
		other := takeLease(t, s, LeaseRequest{Project: projectB, TaskID: holderB, Kind: model.LeaseMerge, Term: leaseTerm})
		n, err := s.DropLeases(context.Background(), project)
		if err != nil || n != 2 {
			t.Errorf("DropLeases = %d, %v; want 2", n, err)
		}
		if diff := cmp.Diff([]Lease{other}, leases(t, s)); diff != "" {
			t.Errorf("Leases after the drop (-want +got):\n%s", diff)
		}
	})
}

func TestLeaseFailures(t *testing.T) {
	// see SCENARIOS WD-9
	s, _ := newStore(t)
	createTasks(t, s, holderA)
	ctx := context.Background()
	for _, r := range []LeaseRequest{
		{TaskID: holderA, Kind: model.LeaseGate, Term: leaseTerm},
		{Project: project, Kind: model.LeaseGate, Term: leaseTerm},
		{Project: project, TaskID: holderA, Kind: unknownValue, Term: leaseTerm},
		{Project: project, TaskID: holderA, Kind: model.LeaseGate},
	} {
		if _, err := s.TakeLease(ctx, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("TakeLease(%+v): %v, want ErrInvalid", r, err)
		}
	}
	if _, err := s.TakeLease(ctx, leaseReq("missing", model.LeaseGate)); err == nil {
		t.Error("TakeLease of a task that does not exist succeeded")
	}
	takeLease(t, s, leaseReq(holderA, model.LeaseGate))
	if _, err := s.db.ExecContext(ctx, `UPDATE leases SET kind = ?`, unknownValue); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Leases(ctx); !errors.Is(err, ErrCorrupt) {
		t.Errorf("Leases on a corrupt row: %v, want ErrCorrupt", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeLease(ctx, leaseReq(holderA, model.LeaseMerge)); err == nil {
		t.Error("TakeLease on a closed store succeeded")
	}
	if _, err := s.EndLease(ctx, Lease{TaskID: holderA, Kind: model.LeaseGate}); err == nil {
		t.Error("EndLease on a closed store succeeded")
	}
	if _, err := s.HasLease(ctx, holderA, model.LeaseGate); err == nil {
		t.Error("HasLease on a closed store succeeded")
	}
	if _, err := s.DropLeases(ctx, project); err == nil {
		t.Error("DropLeases on a closed store succeeded")
	}
	if _, err := s.Leases(ctx); err == nil {
		t.Error("Leases on a closed store succeeded")
	}
}
