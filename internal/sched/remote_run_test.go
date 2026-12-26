package sched

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	rhRejected = "! [rejected] (non-fast-forward)"
	rhFarAddr  = "far.example"
)

var rhFed = []feedCall{{projAlpha, baseMain, []string{rhBranch}}}

// see SCENARIOS RH-39
func TestRH39DeliveryFeedsTheBranchBack(t *testing.T) {
	t.Run("after_a_push", func(t *testing.T) {
		h := newRHDelivery(t, &rhForge{})
		h.expectRemotePush(testutil.Reply{})
		h.local.Expect(rhSubjArgv, testutil.Reply{Stdout: rhTitle + "\n"})
		if _, err := h.d.Deliver(t.Context(), rhRequest(rhProject())); err != nil {
			t.Fatalf("Deliver: %v", err)
		}
		if diff := cmp.Diff(rhFed, h.feed.calls); diff != "" {
			t.Errorf("feeds (-want +got):\n%s", diff)
		}
	})
	t.Run("after_a_rejected_push_so_the_worker_can_merge_it", func(t *testing.T) {
		h := newRHDelivery(t, &rhForge{})
		h.expectRemotePush(testutil.Reply{ExitCode: 1, Stderr: rhRejected})
		_, err := h.d.Deliver(t.Context(), rhRequest(rhProject()))
		if !errors.Is(err, ErrPushRejected) || !strings.Contains(err.Error(), "merge it, then call "+PushToolName) {
			t.Errorf("err = %v, want ErrPushRejected telling the worker to merge origin/%s", err, rhBranch)
		}
		if diff := cmp.Diff(rhFed, h.feed.calls); diff != "" {
			t.Errorf("feeds (-want +got):\n%s", diff)
		}
	})
	t.Run("a_failed_feed_is_an_error", func(t *testing.T) {
		boom := errors.New("host down")
		for name, reply := range map[string]testutil.Reply{"after_the_push": {}, "after_a_rejection": {ExitCode: 1, Stderr: rhRejected}} {
			t.Run(name, func(t *testing.T) {
				h := newRHDelivery(t, &rhForge{})
				h.feed.err = boom
				h.expectRemotePush(reply)
				if reply.ExitCode == 0 {
					h.local.Expect(rhSubjArgv, testutil.Reply{Stdout: rhTitle + "\n"})
				}
				if ans, err := h.d.Deliver(t.Context(), rhRequest(rhProject())); !errors.Is(err, boom) {
					t.Errorf("Deliver = %+v, %v; want the feed's error", ans, err)
				}
			})
		}
	})
}

// see SCENARIOS RH-39
func TestRH39PushTreePushesThroughTheMirror(t *testing.T) {
	p := rhProject()
	fetch := append([]string{}, rhFetchArgv[:6]...)
	fetch = append(fetch, "+HEAD:"+rhRef)
	t.Run("push", func(t *testing.T) {
		h := newRHDelivery(t, &rhForge{})
		h.local.Expect(fetch, testutil.Reply{})
		h.local.Expect(rhPushArgv, testutil.Reply{})
		if err := h.d.PushTree(t.Context(), p, rhWorktree, "HEAD", rhBranch); err != nil {
			t.Fatalf("PushTree: %v", err)
		}
		h.local.Done()
		h.assertNothingOnHost(t)
		if diff := cmp.Diff(rhFed, h.feed.calls); diff != "" {
			t.Errorf("feeds (-want +got):\n%s", diff)
		}
	})
	t.Run("rejected_keeps_the_exit_error", func(t *testing.T) {
		h := newRHDelivery(t, &rhForge{})
		h.local.Expect(fetch, testutil.Reply{})
		h.local.Expect(rhPushArgv, testutil.Reply{ExitCode: 1, Stderr: "! [rejected] (fetch first)"})
		err := h.d.PushTree(t.Context(), p, rhWorktree, "HEAD", rhBranch)
		var exit *runtime.ExitError
		if !errors.As(err, &exit) || len(h.feed.calls) != 0 {
			t.Errorf("PushTree = %v with feeds %v, want the push's ExitError and no feed", err, h.feed.calls)
		}
	})
	t.Run("fetch_fails", func(t *testing.T) {
		h := newRHDelivery(t, &rhForge{})
		h.local.Expect(fetch, testutil.Reply{ExitCode: 128})
		if err := h.d.PushTree(t.Context(), p, rhWorktree, "HEAD", rhBranch); !errors.Is(err, ErrPushFetch) {
			t.Errorf("PushTree = %v, want ErrPushFetch", err)
		}
	})
	t.Run("no_feed_wired", func(t *testing.T) {
		h := newRHDelivery(t, &rhForge{})
		h.d.Feed = nil
		h.local.Expect(fetch, testutil.Reply{})
		h.local.Expect(rhPushArgv, testutil.Reply{})
		if err := h.d.PushTree(t.Context(), p, rhWorktree, "HEAD", rhBranch); !errors.Is(err, ErrNoBaseFeed) {
			t.Errorf("PushTree = %v, want ErrNoBaseFeed", err)
		}
	})
}

// remoteHarness runs alpha on the wired host far with runtime worker.
func remoteHarness(t *testing.T, worker string) (*harness, *fakeFeed) {
	t.Helper()
	cfg := testConfig()
	cfg.Hosts = map[string]config.Host{hostFar: {Name: hostFar, Address: rhFarAddr}}
	cfg.Projects[0].Host, cfg.Projects[0].WorkerRuntime = hostFar, worker
	feed := &fakeFeed{}
	h := newHarness(t, cfg)
	h.files = Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Remotes: map[string]RemoteHost{
		hostFar: {FS: &fakeHost{}, FaninPath: testFanin, Workdir: testWorkdir, TunnelPort: testTunnel}}}
	h.remoteHosts, h.baseFeed = map[string]bool{hostFar: true}, feed
	h.far = &fakeHosts{state: model.HostUp}
	return h, feed
}

// see SCENARIOS RH-17
func TestRH17RemoteRunStartsInHCOnly(t *testing.T) {
	parallel(t)
	for _, tc := range []struct{ name, runtime, kind string }{
		{"herdr", config.RuntimeHerdr, ""}, {"no_runtime", "", ""}, {"opencode", config.WorkerRuntimeHC, intake.KindOpencode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, feed := remoteHarness(t, tc.runtime)
			h.start()
			task := ownerTask("a1")
			task.WorkerKind = tc.kind
			h.addTask(task)
			h.until(h.taskIn("a1", model.TaskFailed))
			if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], ErrWorkerKind.Error()) {
				t.Errorf("detail = %q, want %v", got[len(got)-1], ErrWorkerKind)
			}
			if len(feed.calls) != 0 || len(h.wt.prepared()) != 0 || len(h.rt.starts()) != 0 {
				t.Errorf("feeds %v, worktrees %v, starts %v; want nothing on the host", feed.calls, h.wt.prepared(), h.rt.starts())
			}
		})
	}
}

// TestRH36RemoteRunRegistersItsPreparedBranch: a remote run has its branch from the start, the one fanin_push takes.
// see SCENARIOS RH-36
func TestRH36RemoteRunRegistersItsPreparedBranch(t *testing.T) {
	h, feed := remoteHarness(t, config.WorkerRuntimeHC)
	h.start()
	h.addTask(ownerTask("a1"))
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	spec := h.rt.starts()[0]
	if spec.Host != hostFar || spec.Branch == "" {
		t.Errorf("spec host %q branch %q, want %q and a branch", spec.Host, spec.Branch, hostFar)
	}
	if got := h.run(RunID("a1", 1)).Branch; got != spec.Branch {
		t.Errorf("registered branch = %q, want the prepared %q", got, spec.Branch)
	}
	if len(feed.calls) != 1 {
		t.Errorf("feeds = %v, want one before the worktree", feed.calls)
	}
}
