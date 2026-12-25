package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	deployedSHA = "3f9a1c2d04b7aa11"
	mainSHA     = "a81c05e9d3120b77"
	selfProject = "fanin"
	headTitle   = "feat: x"
	testCheck   = "test"
)

// mainEnv is a server whose self-deploy project reads head as its main head and deployed as its deployed commit.
func mainEnv(t *testing.T, deployed string, head forge.BranchHead, readErr error) *env {
	t.Helper()
	dir := t.TempDir()
	if deployed != "" {
		if err := deploy.Mark(dir, deployed, true, t0); err != nil {
			t.Fatal(err)
		}
	}
	return newEnvConfig(t, func(cfg *Config) {
		cfg.StateDir = dir
		cfg.MainChecks = func(context.Context) (string, forge.BranchHead, error) { return selfProject, head, readErr }
	})
}

func check(name string, st forge.CheckState) forge.Check {
	return forge.Check{Name: name, State: st, UpdatedAt: t0}
}

// see SCENARIOS DP-20: the deploy view's main read names the head, its CI state and whether the deployed commit is behind it.
func TestDeployMainRoute(t *testing.T) {
	green := []forge.Check{check(testCheck, forge.CheckSuccess), check("lint", forge.CheckSkipped)}
	for _, c := range []struct {
		name     string
		deployed string
		head     forge.BranchHead
		want     wire.DeployMain
	}{
		{"DP-20_deployed_equals_main", mainSHA[:12], forge.BranchHead{SHA: mainSHA, Title: headTitle, Checks: green},
			wire.DeployMain{Project: selfProject, Head: mainSHA, Title: headTitle, CI: wire.CIGreen, Deployed: mainSHA[:12], Failing: []string{}}},
		{"DP-20_deployed_behind_main", deployedSHA, forge.BranchHead{SHA: mainSHA, Checks: green},
			wire.DeployMain{Project: selfProject, Head: mainSHA, CI: wire.CIGreen, Deployed: deployedSHA, Behind: true, Failing: []string{}}},
		{"DP-20_red_main_names_the_failing_checks", deployedSHA,
			forge.BranchHead{SHA: mainSHA, Checks: []forge.Check{check(testCheck, forge.CheckFailure), check("render", forge.CheckFailure), check("lint", forge.CheckSuccess)}},
			wire.DeployMain{Project: selfProject, Head: mainSHA, CI: wire.CIRed, Deployed: deployedSHA, Behind: true, Failing: []string{testCheck, "render"}}},
		{"DP-20_a_running_check_is_pending", deployedSHA,
			forge.BranchHead{SHA: mainSHA, Checks: []forge.Check{check(testCheck, forge.CheckPending), check("lint", forge.CheckSuccess)}},
			wire.DeployMain{Project: selfProject, Head: mainSHA, CI: wire.CIPending, Deployed: deployedSHA, Behind: true, Failing: []string{}}},
		{"DP-20_no_check_is_no_verdict", deployedSHA, forge.BranchHead{SHA: mainSHA},
			wire.DeployMain{Project: selfProject, Head: mainSHA, CI: wire.CIUnknown, Deployed: deployedSHA, Behind: true, Failing: []string{}}},
		{"DP-20_nothing_deployed_yet_is_behind", "", forge.BranchHead{SHA: mainSHA, Checks: green},
			wire.DeployMain{Project: selfProject, Head: mainSHA, CI: wire.CIGreen, Behind: true, Failing: []string{}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := mainEnv(t, c.deployed, c.head, nil)
			var got wire.DeployMain
			if r := e.get(t, "/api/v1/deploy/main", &got, nil); r.StatusCode != http.StatusOK {
				t.Fatalf("status = %d: %s", r.StatusCode, r.Body)
			}
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Fatalf("answer (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS DP-20: an unreadable forge is an error, never a green or red verdict; no self-deploy is a 404; the route is owner only.
func TestDeployMainRouteFailurePaths(t *testing.T) {
	t.Run("DP-20_an_unreadable_forge_is_a_bad_gateway", func(t *testing.T) {
		e := mainEnv(t, deployedSHA, forge.BranchHead{}, errors.New("forge down"))
		r := e.get(t, "/api/v1/deploy/main", nil, nil)
		if r.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502: %s", r.StatusCode, r.Body)
		}
		if got := decodeError(t, r); got.Code != wire.CodeDeliveryFailed || got.Message == "" {
			t.Errorf("error = %+v, want delivery_failed naming the cause", got)
		}
	})
	t.Run("DP-20_without_self_deploy_the_route_is_not_found", func(t *testing.T) {
		e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = t.TempDir() })
		if r := e.get(t, "/api/v1/deploy/main", nil, nil); r.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", r.StatusCode, r.Body)
		}
	})
	t.Run("DP-20_a_caller_without_the_owner_token_is_refused", func(t *testing.T) {
		e := mainEnv(t, deployedSHA, forge.BranchHead{SHA: mainSHA}, nil)
		if r := e.do(t, http.MethodGet, "/api/v1/deploy/main", "", nil); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", r.StatusCode)
		}
	})
}

// see SCENARIOS DP-20: the snapshot's deploy block carries the time of the last deploy.
func TestSnapshotDeployCarriesDeployedAt(t *testing.T) {
	dir := t.TempDir()
	e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = dir })
	var snap wire.Snapshot
	e.get(t, "/api/v1/snapshot", &snap, nil)
	if snap.Deploy == nil || !snap.Deploy.DeployedAt.IsZero() {
		t.Fatalf("before a deploy deploy = %+v, want no deployed_at", snap.Deploy)
	}
	at := t0.Add(-5 * time.Hour)
	if err := deploy.Mark(dir, deployedSHA, true, at); err != nil {
		t.Fatal(err)
	}
	e.get(t, "/api/v1/snapshot", &snap, nil)
	if snap.Deploy == nil || !snap.Deploy.DeployedAt.Equal(at) {
		t.Fatalf("after a deploy deploy = %+v, want deployed_at %v", snap.Deploy, at)
	}
}

// see SCENARIOS DP-32: the snapshot's deploy block carries the wait min_interval holds, until a deploy starts.
func TestDP32SnapshotDeployCarriesIntervalWait(t *testing.T) {
	dir := t.TempDir()
	e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = dir })
	if err := deploy.Mark(dir, deployedSHA, false, t0); err != nil {
		t.Fatal(err)
	}
	var snap wire.Snapshot
	e.get(t, "/api/v1/snapshot", &snap, nil)
	if snap.Deploy == nil || snap.Deploy.Wait != nil {
		t.Fatalf("without a wait deploy = %+v, want no wait", snap.Deploy)
	}
	detail := "the last deploy was at 10:00; next not before 12:00"
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDeployWaiting, Project: selfProject, Detail: detail,
			Attrs: model.Attrs{model.AttrReason: string(model.WaitInterval)}})
		return err
	})
	e.get(t, "/api/v1/snapshot", &snap, nil)
	want := &wire.DeployWait{Reason: string(model.WaitInterval), Detail: detail, At: t0}
	if snap.Deploy == nil {
		t.Fatal("no deploy block")
	}
	if diff := cmp.Diff(want, snap.Deploy.Wait); diff != "" {
		t.Fatalf("wait mismatch (-want +got):\n%s", diff)
	}
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDeployStarted, Project: selfProject})
		return err
	})
	snap = wire.Snapshot{}
	e.get(t, "/api/v1/snapshot", &snap, nil)
	if snap.Deploy == nil || snap.Deploy.Wait != nil {
		t.Fatalf("after deploy_started deploy = %+v, want no wait", snap.Deploy)
	}
}

// plainSource is a Source without the deploy wait read.
type plainSource struct{ Source }

// waitFailSource fails the deploy wait read.
type waitFailSource struct{ Source }

func (waitFailSource) CurrentDeployWait(context.Context) (model.Event, error) {
	return model.Event{}, errStore
}

// see SCENARIOS DP-32: an unreadable wait fails the snapshot; a source that keeps none shows none.
func TestDP32SnapshotDeployWaitReadFailsClosed(t *testing.T) {
	t.Run("unreadable", func(t *testing.T) {
		dir := t.TempDir()
		e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = dir; cfg.Source = waitFailSource{cfg.Source} })
		if r := e.get(t, "/api/v1/snapshot", nil, nil); r.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: %s", r.StatusCode, r.Body)
		}
	})
	t.Run("no wait read", func(t *testing.T) {
		dir := t.TempDir()
		e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = dir; cfg.Source = plainSource{cfg.Source} })
		var snap wire.Snapshot
		if r := e.get(t, "/api/v1/snapshot", &snap, nil); r.StatusCode != http.StatusOK || snap.Deploy == nil || snap.Deploy.Wait != nil {
			t.Fatalf("status = %d, deploy = %+v, want 200 and no wait", r.StatusCode, snap.Deploy)
		}
	})
}
