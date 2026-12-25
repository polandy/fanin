package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/version"
)

const (
	buildLinePrefix = "fanind "
	statusToken     = "owner-secret"
	projAlpha       = "alpha"
	projGamma       = "gamma"
)

var statusT0 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// startDaemon serves the API over a real store with the projects beta, alpha and gamma in config order.
func startDaemon(t *testing.T) (*store.Store, *clock.Manual, string) {
	t.Helper()
	return startDaemonIn(t, "")
}

// startDaemonIn is startDaemon with the self-deploy record read from stateDir.
func startDaemonIn(t *testing.T, stateDir string) (*store.Store, *clock.Manual, string) {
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
		Projects: fixed([]string{"beta", projAlpha, projGamma}), StateDir: stateDir})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return st, clk, srv.URL
}

func fillStatus(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, task := range []model.Task{
			{ID: "a1", Project: projAlpha, Title: "build it", Shape: model.ShapePR},
			{ID: "a2", Project: projAlpha, Title: "after it", Shape: model.ShapePR, After: []model.TaskID{"a1"}},
			{ID: "a3", Project: projAlpha, Title: "next", Shape: model.ShapePR},
			{ID: "g1", Project: projGamma, Title: "ask", Shape: model.ShapePR},
		} {
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
		}
		if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "dispatched"); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "a1", Number: 1, Branch: "feat/x",
			State: model.RunStarting}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "g1", model.TaskRunning, ""); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "g1", model.TaskNeedsOwner, ""); err != nil {
			return err
		}
		if _, err := tx.SetHold(ctx, model.Hold{ID: "h1", Project: projGamma, Kind: model.HoldCI,
			Reason: "main is red", FixTask: "g9"}); err != nil {
			return err
		}
		_, err := tx.SetHold(ctx, model.Hold{ID: "h2", Project: projGamma, Kind: model.HoldMerge, Reason: "hook failed"})
		return err
	})
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}
	for _, l := range []store.LockRequest{
		{Project: projAlpha, Holder: "r1", Lease: time.Hour},
		// r0's loop died: no open task or live run is called r0.
		{Project: projGamma, Holder: "r0", Lease: time.Hour},
	} {
		if err := st.AcquireLock(ctx, l); err != nil {
			t.Fatalf("AcquireLock: %v", err)
		}
	}
}

func statusRun(t *testing.T, url string, args ...string) (int, []string, string) {
	t.Helper()
	code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, append([]string{"status"}, args...)...)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) > 0 && strings.HasPrefix(lines[0], buildLinePrefix) {
		lines = lines[1:]
	}
	return code, lines, errOut
}

// see SCENARIOS BV-2: status leads with the daemon's version and commit.
func TestStatusBuild(t *testing.T) {
	_, _, url := startDaemon(t)
	code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "status")
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	want := "fanind " + version.Version + " (" + version.CommitID() + ")\n"
	if !strings.HasPrefix(out, want) {
		t.Errorf("status = %q, want it to start with %q", out, want)
	}
}

func TestStatus(t *testing.T) {
	t.Run("ST-1_empty_store_lists_every_project_in_config_order", func(t *testing.T) {
		_, _, url := startDaemon(t)
		code, lines, errOut := statusRun(t, url)
		if code != cli.ExitOK {
			t.Fatalf("exit %d, stderr %s", code, errOut)
		}
		want := []string{
			"beta  loop=idle  worker=0  merge=free  last: -  open: -",
			"alpha  loop=idle  worker=0  merge=free  last: -  open: -",
			"gamma  loop=idle  worker=0  merge=free  last: -  open: -",
		}
		if diff := cmp.Diff(want, lines); diff != "" {
			t.Errorf("status (-want +got):\n%s", diff)
		}
	})

	t.Run("ST-1_loop_worker_merge_last_open_and_a_stale_lock", func(t *testing.T) {
		st, _, url := startDaemon(t)
		fillStatus(t, st)
		code, lines, errOut := statusRun(t, url)
		if code != cli.ExitOK {
			t.Fatalf("exit %d, stderr %s", code, errOut)
		}
		want := []string{
			"beta  loop=idle  worker=0  merge=free  last: -  open: -",
			"alpha  loop=active  worker=1  merge=held by r1  last: 2026-03-04T05:06:07Z run_started a1: run 1" +
				"  open: ready 1, blocked 1",
			"gamma  loop=idle  worker=0  merge=stale (r0)  last: 2026-03-04T05:06:07Z hold_set: merge hold h2: hook failed" +
				"  open: needs-owner 1, ci hold (fix g9), merge hold (hook failed)",
		}
		if diff := cmp.Diff(want, lines); diff != "" {
			t.Errorf("status (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-31_a_release_hold_names_the_PR_it_waits_for", func(t *testing.T) {
		st, _, url := startDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{ID: "h3", Project: projAlpha, Kind: model.HoldRelease,
				Reason: "release v1.2.0", PR: 7})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		code, lines, errOut := statusRun(t, url)
		want := "open: release hold (waits for #7) (release v1.2.0)"
		if code != cli.ExitOK || !slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, want) }) {
			t.Errorf("status = %d %q %s, want a line ending %q", code, lines, errOut, want)
		}
	})

	t.Run("ST-5_a_failed_task_and_its_stranded_dependent_are_counted", func(t *testing.T) {
		st, _, url := startDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for _, task := range []model.Task{
				{ID: "a1", Project: projAlpha, Title: "build it", Shape: model.ShapePR},
				{ID: "a2", Project: projAlpha, Title: "after it", Shape: model.ShapePR, After: []model.TaskID{"a1"}},
				{ID: "a3", Project: projAlpha, Title: "next", Shape: model.ShapePR},
			} {
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskFailed, "spawn failed")
		}); err != nil {
			t.Fatal(err)
		}
		code, lines, errOut := statusRun(t, url, projAlpha)
		if code != cli.ExitOK {
			t.Fatalf("exit %d, stderr %s", code, errOut)
		}
		if want := "open: ready 1, failed 1, stranded 1"; len(lines) != 1 || !strings.HasSuffix(lines[0], want) {
			t.Errorf("status = %q, want it to end in %q", lines, want)
		}
	})

	t.Run("CH-8_a_project_capped_by_an_open_pr_says_why_it_is_idle", func(t *testing.T) {
		st, _, url := startDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for _, task := range []model.Task{
				{ID: "a1", Project: projAlpha, Title: "failed on red main", Shape: model.ShapePR},
				{ID: "a2", Project: projAlpha, Title: "fix main", Shape: model.ShapePR},
				{ID: "a3", Project: projAlpha, Title: "more", Shape: model.ShapePR},
			} {
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, ""); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "a1", Number: 1, Branch: "feat/a1",
				State: model.RunFailed}); err != nil {
				return err
			}
			if err := tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 7, Branch: "feat/a1"}); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskGating, "")
		}); err != nil {
			t.Fatal(err)
		}
		code, lines, errOut := statusRun(t, url, projAlpha)
		if code != cli.ExitOK {
			t.Fatalf("exit %d, stderr %s", code, errOut)
		}
		want := "open: waits 2 (active PR #7 of a1)"
		if len(lines) != 3 || !strings.HasSuffix(lines[0], want) || lines[1] != "  gating" {
			t.Errorf("status = %q, want the project line to end in %q, then the gating task", lines, want)
		}
	})

	t.Run("AW-61_a_run_over_its_measured_token_budget_shows_its_level", func(t *testing.T) {
		st, _, url := startDaemon(t)
		fillStatus(t, st)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTokenOverBudget, Project: projAlpha, TaskID: "a1",
				RunID: "r1", Attrs: model.Attrs{model.AttrBudgetLevel: "6x", model.AttrBudgetMedian: "100",
					model.AttrBudgetTokens: "700"}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, lines, _ := statusRun(t, url, projAlpha)
		if len(lines) != 1 || !strings.Contains(lines[0], "token budget 6x (a1)") {
			t.Errorf("status alpha = %q, want one line with token budget 6x (a1)", lines)
		}
	})

	t.Run("ST-1_lock_after_its_lease_ran_out_is_stale", func(t *testing.T) {
		st, clk, url := startDaemon(t)
		fillStatus(t, st)
		clk.Advance(time.Hour)
		_, lines, _ := statusRun(t, url, projAlpha)
		if len(lines) != 1 || !strings.Contains(lines[0], "merge=stale (r1)") {
			t.Errorf("status alpha = %q, want one line with merge=stale (r1)", lines)
		}
	})

	t.Run("ST-1_named_projects_only_in_the_given_order", func(t *testing.T) {
		_, _, url := startDaemon(t)
		_, lines, _ := statusRun(t, url, projGamma, "beta")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "gamma ") || !strings.HasPrefix(lines[1], "beta ") {
			t.Errorf("status gamma beta = %q, want gamma then beta", lines)
		}
	})

	t.Run("unknown_project_is_an_error", func(t *testing.T) {
		_, _, url := startDaemon(t)
		code, _, errOut := statusRun(t, url, "nope")
		if code != cli.ExitError || !strings.Contains(errOut, `"nope"`) {
			t.Errorf("exit %d, stderr %q; want a failure naming the project", code, errOut)
		}
	})

	t.Run("no_daemon_url_is_a_usage_error", func(t *testing.T) {
		code, _, errOut := runArgs(t, defaultRegistry, nil, "status")
		if code != cli.ExitUsage || !strings.Contains(errOut, envURL) {
			t.Errorf("exit %d, stderr %q; want a usage error naming %s", code, errOut, envURL)
		}
	})

	t.Run("unreachable_daemon_is_an_error_not_an_empty_status", func(t *testing.T) {
		srv := httptest.NewServer(nil)
		url := srv.URL
		srv.Close()
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "status")
		if code != cli.ExitError || out != "" {
			t.Errorf("exit %d, stdout %q, stderr %q; want a failure and no status", code, out, errOut)
		}
	})
}

func TestLimitLines(t *testing.T) {
	t.Run("GH-36_status_names_the_forge_and_the_reset", func(t *testing.T) {
		got := limitLines([]wire.ForgeLimit{{Forge: "github", Until: time.Date(2026, 12, 6, 14, 5, 0, 0, time.UTC)}})
		want := []string{"forge github rate limited until 14:05 UTC"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("limitLines mismatch (-want +got):\n%s", diff)
		}
		if got := limitLines(nil); len(got) != 0 {
			t.Errorf("limitLines(nil) = %q, want none", got)
		}
	})
	t.Run("GH-69_status_names_the_model_quota_and_its_reset", func(t *testing.T) {
		got := quotaLines([]wire.ModelLimit{{Kind: kindClaude, Until: time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)}})
		want := []string{"claude quota exhausted until 15:00 UTC"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("quotaLines mismatch (-want +got):\n%s", diff)
		}
		if got := quotaLines(nil); len(got) != 0 {
			t.Errorf("quotaLines(nil) = %q, want none", got)
		}
	})
}

// see SCENARIOS ST-8
func TestStatusGatePhaseST8(t *testing.T) {
	fixGateClock(t)
	ci := gating("a1", 606, model.GatePhaseCI, "CI runs", "ci", 7*time.Minute)
	eta := gateT0.Add(6 * time.Minute)
	ci.Gate.CI = wire.GateCI{State: string(model.GateCIRunning), Green: 9, Total: 12}
	ci.Gate.Review.State = string(model.GateReviewReady)
	ci.Gate.ETA = &eta
	owner := gating("a2", 0, model.GatePhaseGo, "Ready for your go", "owner", 95*time.Minute)
	url := serveSnapshot(t, gateSnapshot(ci, owner))
	status := func(t *testing.T, env map[string]string) string {
		t.Helper()
		env[envURL] = url
		code, out, errOut := runArgs(t, defaultRegistry, env, "status", projAlpha)
		if code != cli.ExitOK {
			t.Fatalf("status = %d, stderr %q", code, errOut)
		}
		_, after, _ := strings.Cut(out, "open: ")
		_, groups, _ := strings.Cut(after, "\n")
		return groups
	}
	t.Run("ST-8_gate_groups_follow_the_project_line", func(t *testing.T) {
		want := "  needs you\n" +
			"    a2  Ready for your go  1 h 35 min  Ready for your go sentence.\n" +
			"  gating\n" +
			"    a1  CI runs  7 min  #606  9/12, about 6 min; review ready\n"
		if diff := cmp.Diff(want, status(t, map[string]string{})); diff != "" {
			t.Errorf("status (-want +got):\n%s", diff)
		}
	})
	t.Run("ST-8_a_narrow_terminal_drops_the_detail", func(t *testing.T) {
		want := "  needs you\n" +
			"    a2  Ready for your go  1 h 35 min\n" +
			"  gating\n" +
			"    a1  CI runs  7 min  #606\n"
		if diff := cmp.Diff(want, status(t, map[string]string{envColumns: "40"})); diff != "" {
			t.Errorf("status (-want +got):\n%s", diff)
		}
	})
	t.Run("ST-8_an_unreadable_width_means_no_limit", func(t *testing.T) {
		if got := status(t, map[string]string{envColumns: "wide"}); !strings.Contains(got, "review ready") {
			t.Errorf("status = %q, want the detail", got)
		}
	})
}

// see SCENARIOS RH-30, RH-31: status names each probed host with its state, the cause and the runs it hides.
func TestRH30StatusHostLines(t *testing.T) {
	since := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	hosts := []wire.Host{
		{Name: "local", Local: true},
		{Name: "w1", State: string(model.HostUp), StateSince: &since},
		{Name: "w2", State: string(model.HostTunnelDown), StateSince: &since, StateCause: "refused\nby peer",
			Workers: []wire.Worker{{Agent: "a-1-r1", TaskID: "a-1", Status: wire.WorkerUnknown}}},
		{Name: "observed", Observe: true},
	}
	want := []string{
		"host w1" + fieldSpacer + "up since 2026-12-23T09:00:00Z",
		"host w2" + fieldSpacer + "tunnel_down since 2026-12-23T09:00:00Z: refused by peer" + fieldSpacer +
			"status unknown: a-1-r1 (a-1)",
	}
	if d := cmp.Diff(want, hostLines(hosts)); d != "" {
		t.Errorf("host lines (-want +got):\n%s", d)
	}
}

// see SCENARIOS RH-42: status names the other build of an up host after its state.
func TestRH42StatusHostLines(t *testing.T) {
	since := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	hosts := []wire.Host{
		{Name: "w1", State: string(model.HostUp), StateSince: &since, StateNote: "other build 1.3.0\nx"},
		{Name: "w2", State: string(model.HostUp), StateSince: &since},
		{Name: "w3", State: string(model.HostVersionMismatch), StateSince: &since, StateCause: "protocol 2"},
	}
	want := []string{
		"host w1" + fieldSpacer + "up since 2026-12-23T09:00:00Z (other build 1.3.0 x)",
		"host w2" + fieldSpacer + "up since 2026-12-23T09:00:00Z",
		"host w3" + fieldSpacer + "version_mismatch since 2026-12-23T09:00:00Z: protocol 2",
	}
	if d := cmp.Diff(want, hostLines(hosts)); d != "" {
		t.Errorf("host lines (-want +got):\n%s", d)
	}
}

const (
	loadEnforce = "enforce"
	loadObserve = "observe"
)

func num(v, limit float64) *wire.LoadNumber { return &wire.LoadNumber{Value: v, Limit: limit} }

// see SCENARIOS ST-11: a full host's line has the numbers and the tasks it holds; in observe mode it would hold them.
func TestST11StatusLoadLines(t *testing.T) {
	held := time.Date(2026, 12, 24, 14, 2, 30, 0, time.UTC)
	age := 12.0
	full := wire.HostLoad{State: string(model.HostLoadFull), Mode: loadEnforce, Measure: "load", Sentence: "Full: load 3.1 per core, limit 1.0",
		LoadPerCore: num(3.14, 1), MemoryAvailablePct: num(12.4, 10), DiskFreeBytes: num(40<<30, 10<<30),
		Workers: *num(6, 6), HeldTasks: []string{"t1", "t2", "t3", "t4"}, HeldSince: &held, ReadingAgeSeconds: &age}
	observe := full
	observe.Mode = loadObserve
	one := full
	one.HeldTasks = []string{"t1"}
	room := wire.HostLoad{State: string(model.HostLoadRoom), Mode: loadEnforce, Sentence: "Has room", Workers: *num(2, 6), HeldTasks: []string{}}
	nothing := wire.HostLoad{State: string(model.HostLoadUnknown), Mode: loadEnforce, Sentence: "No reading: the host has given no reading yet",
		Workers: *num(0, 6), HeldTasks: []string{}}
	newer := wire.HostLoad{State: "overheated", Mode: loadEnforce, Workers: *num(1, 6), HeldTasks: []string{}}
	hosts := []wire.Host{
		{Name: "A", Load: &full}, {Name: "B", Load: &observe}, {Name: "C", Load: &one},
		{Name: "D", Load: &room}, {Name: "E", Load: &nothing}, {Name: "F", Load: &newer},
		{Name: "G"},
	}
	sp := fieldSpacer
	want := []string{
		"host A" + sp + "full" + sp + "load 3.1 per core" + sp + "memory 12 %" + sp + "disk 40 GiB" + sp + "workers 6 of 6" + sp + "holds 4 tasks since 14:02",
		"host B" + sp + "full" + sp + "load 3.1 per core" + sp + "memory 12 %" + sp + "disk 40 GiB" + sp + "workers 6 of 6" + sp + "would hold 4 tasks since 14:02",
		"host C" + sp + "full" + sp + "load 3.1 per core" + sp + "memory 12 %" + sp + "disk 40 GiB" + sp + "workers 6 of 6" + sp + "holds 1 task since 14:02",
		"host D" + sp + "has room" + sp + "workers 2 of 6",
		"host E" + sp + "no reading" + sp + "workers 0 of 6",
		"host F" + sp + "no reading" + sp + "workers 1 of 6",
	}
	if d := cmp.Diff(want, loadLines(hosts)); d != "" {
		t.Errorf("load lines (-want +got):\n%s", d)
	}
}

// see SCENARIOS ST-12: a top-ranked project's line says top; a normal one's does not.
func TestST12StatusLineShowsTopRank(t *testing.T) {
	snap := wire.Snapshot{Projects: []string{projAlpha, "beta"},
		ProjectInfo: []wire.ProjectInfo{{Name: projAlpha, Rank: "top"}, {Name: "beta"}}}
	top, err := statusLine(snap, projAlpha)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(top, projAlpha+fieldSpacer+"top"+fieldSpacer+"loop=") {
		t.Errorf("line = %q, want top after the name", top)
	}
	normal, err := statusLine(snap, "beta")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(normal, "top") || strings.Contains(normal, "normal") {
		t.Errorf("line = %q, want no rank", normal)
	}
}

// fleetOf answers fixed hosts.
type fleetOf []wire.Host

func (f fleetOf) Hosts(context.Context) ([]wire.Host, error) { return f, nil }

// see SCENARIOS ST-11: the status command prints the load line of the snapshot it reads from a daemon.
func TestST11StatusPrintsTheLoadLineFromTheDaemon(t *testing.T) {
	clk := clock.NewManual(statusT0)
	st := storetest.Open(t, clk)
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	block := wire.HostLoad{State: string(model.HostLoadFull), Mode: loadObserve, Sentence: "Full: load 3.1 per core, limit 1.0",
		Workers: wire.LoadNumber{Value: 6, Limit: 6}, HeldTasks: []string{"t1"}}
	h, err := api.New(api.Config{Source: st, OwnerToken: statusToken, Clock: clk, Registry: reg,
		Projects: fixed([]string{projAlpha}), Fleet: fleetOf{{Name: "A"}},
		HostLoads: func(host string) (wire.HostLoad, bool) { return block, host == "A" }})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	code, lines, errOut := statusRun(t, srv.URL)
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	want := "host A" + fieldSpacer + "full" + fieldSpacer + "workers 6 of 6" + fieldSpacer + "would hold 1 task"
	if !slices.Contains(lines, want) {
		t.Errorf("status lines = %q, want one equal to %q", lines, want)
	}
}

// see SCENARIOS LD-22: status prints the idle sentence of each idle host under the host lines, and nothing for a host
// that is not idle.
func TestLD22StatusPrintsTheIdleSentence(t *testing.T) {
	clk := clock.NewManual(statusT0)
	st := storetest.Open(t, clk)
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	sentence := "Host A: 3 of 4 places free for 15 min while 5 tasks wait. 4 stand behind t-1, which is running."
	h, err := api.New(api.Config{Source: st, OwnerToken: statusToken, Clock: clk, Registry: reg,
		Projects: fixed([]string{projAlpha}), Fleet: fleetOf{{Name: "A"}, {Name: "B"}},
		HostIdle: func(host string) (wire.HostIdle, bool) {
			return wire.HostIdle{Since: statusT0, Free: 3, Waiting: 5, Kind: "predecessor", Sentence: sentence}, host == "A"
		}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	code, lines, errOut := statusRun(t, srv.URL)
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "Host ") {
			n++
		}
	}
	if !slices.Contains(lines, sentence) || n != 1 {
		t.Errorf("status lines = %q, want the one sentence %q", lines, sentence)
	}
	if got := idleLines([]wire.Host{{Name: "B"}}); len(got) != 0 {
		t.Errorf("idle lines without an idle host = %q", got)
	}
}
