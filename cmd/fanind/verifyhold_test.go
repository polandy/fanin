package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/reload"
	"github.com/polandy/fanin/internal/storetest"
)

// TestRP59DaemonCutsTheHold covers SCENARIOS RP-59: fanind's drain reads self_deploy.verify_hold_max live when a hold
// begins, and its loop cuts the hold on the clock.
func TestRP59DaemonCutsTheHold(t *testing.T) {
	withLimit := func(d time.Duration) config.Config {
		return config.Config{VerifyHold: config.Duration(d)}
	}
	log := slog.New(slog.DiscardHandler)
	clk := clock.NewManual(t0)
	live := config.NewLive(withLimit(90 * time.Second))
	ds := newDrainState(live, log, clk)
	live.Set(withLimit(2 * time.Minute))
	if _, err := ds.BeginVerify("r1"); err != nil {
		t.Fatal(err)
	}
	cut := ds.Cut()
	ds.Start()
	if ds.CutHold(clk.Now().Add(90 * time.Second)) {
		t.Fatal("the hold was cut at the limit read before the reload")
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	d := deps{drain: ds, loops: newLoops(cancel, log)}
	done := startVerifyHold(ctx, d)
	clk.Advance(2 * time.Minute)
	<-cut
	cancel(nil)
	<-done
}

// TestRP59ReloadAppliesTheHoldLimit covers SCENARIOS RP-59, CR-4: fanin config reload applies
// self_deploy.verify_hold_max at once and keeps the rest of self_deploy; the drain's next hold uses the new limit.
func TestRP59ReloadAppliesTheHoldLimit(t *testing.T) {
	const faninFile = "fanin.yaml"
	const fanin = "listen: 127.0.0.1:7420\nstore: fanin.db\nlog:\n  format: text\nowner_token_env: FANIN_OWNER_TOKEN\n"
	dir := t.TempDir()
	writeFiles := func(files map[string]string) {
		t.Helper()
		for name, body := range files {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeFiles(map[string]string{faninFile: fanin,
		"forges.yaml":         "forges:\n  github:\n    kind: github\n    token_env: GH_TOKEN\n",
		"worker-kinds.yaml":   "kinds:\n  claude:\n    runtime: herdr\n",
		"projects/alpha.yaml": "path: /srv/src/alpha\nhost: local\nforge: github\nmax_parallel: 1\n"})
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewManual(t0)
	log := slog.New(slog.DiscardHandler)
	live := config.NewLive(cfg)
	svc := &reload.Service{Dir: dir, Live: live, Store: storetest.Open(t, clk), Log: log}
	ds := newDrainState(live, log, clk)
	for _, step := range []struct {
		extra string
		want  time.Duration
	}{
		{"  verify_hold_max: 90s\n", 90 * time.Second},
		{"  retry_after: 30m\n  verify_hold_max: 2m\n", 2 * time.Minute},
	} {
		writeFiles(map[string]string{faninFile: fanin + "self_deploy:\n  project: alpha\n  command: deploy-self\n" +
			step.extra})
		res, err := svc.Reload(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := reload.Result{Applied: []config.Change{{Key: config.KeyVerifyHoldMax, Class: config.ClassLive}},
			Kept: []config.Change{{Key: "self_deploy", Class: config.ClassRestart}}}
		if diff := cmp.Diff(want, res); diff != "" {
			t.Errorf("verify_hold_max %v (-want +got):\n%s", step.want, diff)
		}
		if now := live.Current(); now.VerifyHoldMax() != step.want || now.SelfDeploy != nil {
			t.Errorf("live verify_hold_max %v, self_deploy %+v; want %v and self_deploy kept off until a restart",
				now.VerifyHoldMax(), now.SelfDeploy, step.want)
		}
		end, err := ds.BeginVerify("r1")
		if err != nil {
			t.Fatal(err)
		}
		ds.Start()
		if ds.CutHold(clk.Now().Add(step.want-time.Second)) || !ds.CutHold(clk.Now().Add(step.want)) {
			t.Errorf("the hold was not cut at exactly the reloaded %v", step.want)
		}
		end()
		if _, err := ds.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
}
