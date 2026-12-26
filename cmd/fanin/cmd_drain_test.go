package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The lines fanin drain prints with nothing and with something in flight.
const (
	drainedLine  = api.DrainNotice + "\ndrained\n"
	drainingLine = api.DrainNotice + "\nwaiting for:\n"
	holdLine     = api.HoldNotice + " Waiting for:\n"
	goingOnLine  = "gates and merges continue:\n"
)

// gatingTask creates task id of alpha and moves it to gating.
func gatingTask(t *testing.T, st *store.Store, id model.TaskID) {
	t.Helper()
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, state := range []model.TaskState{model.TaskRunning, model.TaskGating} {
			if err := tx.SetTaskState(ctx, id, state, "pr"); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// leaseAll creates task a1 of alpha and takes one lease of every kind for it.
func leaseAll(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR})
	}); err != nil {
		t.Fatal(err)
	}
	for _, k := range model.AllLeaseKinds {
		if _, err := st.TakeLease(context.Background(), store.LeaseRequest{Project: projAlpha, TaskID: "a1", Kind: k,
			Subject: "head1", Term: time.Hour}); err != nil {
			t.Fatalf("TakeLease %s: %v", k, err)
		}
	}
}

// inFlightReasons is what deploy ready and drain name for leaseAll's leases.
var inFlightReasons = []string{
	"gate read of task a1 is in flight", "review of task a1 is in flight", "pre-go check of task a1 is in flight",
	"picker of task a1 is in flight", "plan of task a1 is in flight", "post-merge hook of task a1 is in flight",
}

// see SCENARIOS DP-6: deploy ready names every daemon-owned activity in flight, one reason each.
func TestDeployReadyLeases(t *testing.T) {
	st, _, url := startDaemon(t)
	env := map[string]string{envURL: url, envToken: statusToken}
	leaseAll(t, st)
	code, _, errOut := runArgs(t, defaultRegistry, env, "deploy", "ready")
	if code == cli.ExitOK {
		t.Fatalf("deploy ready with leases: exit 0, stderr %q", errOut)
	}
	for _, want := range inFlightReasons {
		if strings.Count(errOut, want) != 1 {
			t.Errorf("stderr %q does not name %q once", errOut, want)
		}
	}
}

// see SCENARIOS DP-6: deploy ready names a verify run in flight, and is ready once it ends.
func TestDeployReadyVerify(t *testing.T) {
	ds := drain.New()
	_, url := startDrainDaemon(t, ds)
	env := map[string]string{envURL: url, envToken: statusToken}
	end, err := ds.BeginVerify("r2")
	if err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runArgs(t, defaultRegistry, env, "deploy", "ready")
	if code == cli.ExitOK || !strings.Contains(errOut, "verify of run r2 is in flight") {
		t.Fatalf("verify in flight: exit %d, stderr %q", code, errOut)
	}
	end()
	if code, out, errOut := runArgs(t, defaultRegistry, env, "deploy", "ready"); code != cli.ExitOK || out != readyLine {
		t.Fatalf("after the verify: exit %d, out %q, stderr %s", code, out, errOut)
	}
}

// see SCENARIOS RP-53, RP-54, DP-7: in the verify hold deploy ready fails and drain names the verify runs; both change
// once the last verify ended.
func TestDrainVerifyHold(t *testing.T) {
	ds := drain.New()
	st, url := startDrainDaemon(t, ds)
	env := map[string]string{envURL: url, envToken: statusToken}
	gatingTask(t, st, "g1")
	lease := func(kind model.LeaseKind) {
		t.Helper()
		if _, err := st.TakeLease(context.Background(), store.LeaseRequest{Project: projAlpha, TaskID: "g1", Kind: kind,
			Subject: "head1", Term: time.Hour}); err != nil {
			t.Fatal(err)
		}
	}
	end, err := ds.BeginVerify("r2")
	if err != nil {
		t.Fatal(err)
	}
	lease(model.LeaseReview)
	want := holdLine + "  verify of run r2 is in flight\n"
	for range 2 {
		if code, out, errOut := runArgs(t, defaultRegistry, env, "drain"); code != cli.ExitOK || out != want {
			t.Fatalf("drain in the hold: exit %d, out %q, want %q, stderr %s", code, out, want, errOut)
		}
	}
	if ds.On() {
		t.Error("fanin drain began the full drain with a verify in flight")
	}
	code, _, errOut := runArgs(t, defaultRegistry, env, "deploy", "ready")
	if code == cli.ExitOK || !strings.Contains(errOut, "verify of run r2 is in flight") {
		t.Errorf("deploy ready in the hold: exit %d, stderr %q", code, errOut)
	}
	end()
	if code, out, errOut := runArgs(t, defaultRegistry, env, "drain"); code != cli.ExitOK || !strings.HasPrefix(out, drainingLine) {
		t.Errorf("drain after the verify: exit %d, out %q, stderr %s", code, out, errOut)
	}
}

// startDrainDaemon is startDaemon with the drain switch ds.
func startDrainDaemon(t *testing.T, ds *drain.State) (*store.Store, string) {
	t.Helper()
	clk := clock.NewManual(statusT0)
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	h, err := api.New(api.Config{Source: st, OwnerToken: statusToken, Clock: clk, Registry: reg,
		Projects: fixed([]string{projAlpha}), Drain: ds})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return st, srv.URL
}

// see SCENARIOS DP-7: fanin drain puts fanind into drain and reports what is still in flight, or that nothing is.
func TestDrainCommand(t *testing.T) {
	t.Run("DP-7_nothing_in_flight", func(t *testing.T) {
		ds := drain.New()
		_, url := startDrainDaemon(t, ds)
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "drain")
		if code != cli.ExitOK || out != drainedLine {
			t.Fatalf("drain: exit %d, out %q, stderr %s", code, out, errOut)
		}
		if !ds.On() {
			t.Error("fanind is not draining after fanin drain")
		}
	})
	t.Run("DP-7_names_every_activity_in_flight", func(t *testing.T) {
		ds := drain.New()
		st, url := startDrainDaemon(t, ds)
		leaseAll(t, st)
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "drain")
		if code != cli.ExitOK || !strings.HasPrefix(out, drainingLine) {
			t.Fatalf("drain: exit %d, out %q, stderr %s", code, out, errOut)
		}
		for _, want := range inFlightReasons {
			if !strings.Contains(out, want) {
				t.Errorf("out %q lacks %q", out, want)
			}
		}
		if !ds.On() {
			t.Error("fanind is not draining after fanin drain")
		}
	})
	t.Run("DP-7_gate_reads_and_merges_are_listed_apart_and_do_not_keep_the_drain", func(t *testing.T) {
		ds := drain.New()
		st, url := startDrainDaemon(t, ds)
		gatingTask(t, st, "g1")
		for _, k := range []model.LeaseKind{model.LeaseGate, model.LeaseMerge} {
			if _, err := st.TakeLease(context.Background(), store.LeaseRequest{Project: projAlpha, TaskID: "g1", Kind: k,
				Subject: "#42", Term: time.Hour}); err != nil {
				t.Fatalf("TakeLease %s: %v", k, err)
			}
		}
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "drain")
		want := drainedLine + goingOnLine + "  gate read of task g1 is in flight\n" +
			"  post-merge hook of task g1 is in flight\n" + "  task g1 is gating; its gate is read\n"
		if code != cli.ExitOK || out != want {
			t.Fatalf("drain: exit %d, out %q, want %q, stderr %s", code, out, want, errOut)
		}
	})
	t.Run("DP-7_a_review_in_flight_is_waited_for_apart_from_the_gates", func(t *testing.T) {
		ds := drain.New()
		st, url := startDrainDaemon(t, ds)
		gatingTask(t, st, "g1")
		if _, err := st.TakeLease(context.Background(), store.LeaseRequest{Project: projAlpha, TaskID: "g1",
			Kind: model.LeaseReview, Subject: "head1", Term: time.Hour}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "drain")
		want := drainingLine + "  review of task g1 is in flight\n" + goingOnLine + "  task g1 is gating; its gate is read\n"
		if code != cli.ExitOK || out != want {
			t.Fatalf("drain: exit %d, out %q, want %q, stderr %s", code, out, want, errOut)
		}
	})
	t.Run("DP-7_an_unreachable_daemon_fails", func(t *testing.T) {
		code, _, _ := runArgs(t, defaultRegistry, map[string]string{envURL: "http://127.0.0.1:9", envToken: statusToken}, "drain")
		if code == cli.ExitOK {
			t.Error("drain against no daemon exited 0")
		}
	})
}

// see SCENARIOS DP-14: fanin drain --cancel ends the drain; without a drain it is a no-op that exits 0.
func TestDrainCancelCommand(t *testing.T) {
	env := func(url string) map[string]string { return map[string]string{envURL: url, envToken: statusToken} }
	t.Run("DP-14_cancel_ends_the_drain", func(t *testing.T) {
		ds := drain.New()
		ds.Start()
		_, url := startDrainDaemon(t, ds)
		code, out, errOut := runArgs(t, defaultRegistry, env(url), "drain", "--cancel")
		if code != cli.ExitOK || !strings.Contains(out, api.DetailDrainCanceled) {
			t.Fatalf("drain --cancel: exit %d, out %q, stderr %s", code, out, errOut)
		}
		if ds.On() {
			t.Error("fanind still drains after fanin drain --cancel")
		}
	})
	t.Run("DP-14_cancel_when_not_draining_is_a_no_op", func(t *testing.T) {
		ds := drain.New()
		_, url := startDrainDaemon(t, ds)
		code, out, errOut := runArgs(t, defaultRegistry, env(url), "drain", "--cancel")
		if code != cli.ExitOK || !strings.Contains(out, "not draining") {
			t.Fatalf("drain --cancel: exit %d, out %q, stderr %s", code, out, errOut)
		}
		if ds.On() {
			t.Error("drain --cancel started a drain")
		}
	})
	t.Run("DP-14_cancel_of_a_stop_fails", func(t *testing.T) {
		ds := drain.New()
		ds.Stop()
		_, url := startDrainDaemon(t, ds)
		code, _, errOut := runArgs(t, defaultRegistry, env(url), "drain", "--cancel")
		if code == cli.ExitOK || !strings.Contains(errOut, "stop") {
			t.Errorf("drain --cancel of a stop: exit %d, stderr %q", code, errOut)
		}
	})
	t.Run("DP-14_cancel_against_no_daemon_fails", func(t *testing.T) {
		code, _, _ := runArgs(t, defaultRegistry, env("http://127.0.0.1:9"), "drain", "--cancel")
		if code == cli.ExitOK {
			t.Error("drain --cancel against no daemon exited 0")
		}
	})
	t.Run("DP-14_cancel_takes_no_arguments", func(t *testing.T) {
		code, _, _ := runArgs(t, defaultRegistry, env("http://127.0.0.1:9"), "drain", "--cancel", "x")
		if code != cli.ExitUsage {
			t.Errorf("exit %d, want usage %d", code, cli.ExitUsage)
		}
	})
}
