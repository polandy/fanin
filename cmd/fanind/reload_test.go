package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/sched"
)

const projectGamma = "gamma"

// startHUP starts fanind on dir with idle workers and a hangup channel the test feeds.
func startHUP(t *testing.T, dir string) (*client.Client, chan os.Signal, func()) {
	t.Helper()
	return startHUPLogged(t, dir, &lockedBuffer{})
}

// startHUPLogged is startHUP with the daemon's log in logs.
func startHUPLogged(t *testing.T, dir string, logs *lockedBuffer) (*client.Client, chan os.Signal, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	hup := make(chan os.Signal, 1)
	ready, done := make(chan string, 1), make(chan error, 1)
	d := deps{getenv: func(k string) string { return map[string]string{tokenEnv: token}[k] }, logOut: logs,
		clock: clock.NewManual(t0), probe: freeLocks{}, ready: func(addr string) { ready <- addr }, hangups: hup,
		workers: func(config.Config, *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
			return idleWorkers{}, idleWorkers{}
		}}
	safego.Go(ctx, slog.New(slog.DiscardHandler), func(ctx context.Context) {
		done <- run(ctx, []string{flagConfig, dir}, d)
	})
	var addr string
	select {
	case addr = <-ready:
	case err := <-done:
		t.Fatalf("fanind ended before it listened: %v", err)
	}
	return client.New("http://"+addr, token, nil), hup, func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run after cancel: %v, want nil", err)
		}
	}
}

// setMaxParallel rewrites project's max_parallel in dir.
func setMaxParallel(t *testing.T, dir, project string, n string) {
	t.Helper()
	file := filepath.Join(dir, "projects", project+".yaml")
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Replace(string(body), "max_parallel: 1", "max_parallel: "+n, 1)
	if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
}

// reloaded waits for the next config_reloaded event after seq and returns it.
func reloaded(t *testing.T, c *client.Client, after int64) wire.Event {
	t.Helper()
	for {
		ev, err := c.Wait(t.Context(), false, after)
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if ev.Type == string(model.EventConfigReloaded) {
			return ev
		}
		after = ev.Seq
	}
}

func TestDaemonReload(t *testing.T) {
	t.Run("CR-9_SIGHUP_reloads_and_records_the_changed_keys", func(t *testing.T) {
		dir := faninConfig(t)
		c, hup, stop := startHUP(t, dir)
		defer stop()
		setMaxParallel(t, dir, projectBeta, "2")
		hup <- syscall.SIGHUP
		ev := reloaded(t, c, 0)
		if ev.Project != "" || !strings.Contains(ev.Detail, "projects.beta.max_parallel") {
			t.Errorf("event = %+v, want config_reloaded naming projects.beta.max_parallel", ev)
		}
	})

	t.Run("CR-8_a_project_added_through_the_API_takes_tasks", func(t *testing.T) {
		dir := faninConfig(t)
		c, _, stop := startHUP(t, dir)
		defer stop()
		ctx := t.Context()
		if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projectGamma, Task: "first"}); err == nil {
			t.Fatal("AddTask for an unknown project succeeded before the reload")
		}
		body := "path: /path/to/gamma\nhost: local\nforge: github\nmax_parallel: 1\nloop: " + config.LoopFanin + "\n"
		if err := os.WriteFile(filepath.Join(dir, "projects", projectGamma+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ack, err := c.ConfigReload(ctx)
		if err != nil || !strings.Contains(ack.Detail, "projects.gamma added") {
			t.Fatalf("ConfigReload = %+v, %v; want the added project", ack, err)
		}
		if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projectGamma, Task: "first", AcceptWarnings: true}); err != nil {
			t.Errorf("AddTask after the reload: %v", err)
		}
		snap, err := c.Snapshot(ctx)
		if err != nil || !strings.Contains(strings.Join(snap.Projects, ","), projectGamma) {
			t.Errorf("snapshot projects %v, %v; want gamma among them", snap.Projects, err)
		}
	})

	t.Run("CR-2_an_invalid_change_is_refused_and_the_old_config_stays", func(t *testing.T) {
		dir := faninConfig(t)
		c, _, stop := startHUP(t, dir)
		defer stop()
		setMaxParallel(t, dir, projectBeta, "many")
		_, err := c.ConfigReload(t.Context())
		var ce *client.Error
		if !errors.As(err, &ce) || ce.Status != http.StatusBadRequest || !strings.Contains(ce.Message, "max_parallel") {
			t.Fatalf("ConfigReload = %v, want 400 naming max_parallel", err)
		}
		if h, err := c.Health(t.Context()); err != nil || h.Status != wire.StatusOK {
			t.Errorf("Health after the refused reload = %+v, %v", h, err)
		}
	})

	t.Run("CR-10_without_a_scheduler_a_loop_fanin_project_needs_a_restart", func(t *testing.T) {
		dir := writeConfig(t, t.TempDir(), "127.0.0.1:0")
		c, _, stop := startHUP(t, dir)
		defer stop()
		body := "path: /path/to/gamma\nhost: local\nforge: github\nmax_parallel: 1\nloop: " + config.LoopFanin + "\n"
		if err := os.WriteFile(filepath.Join(dir, "projects", projectGamma+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := c.ConfigReload(t.Context())
		var ce *client.Error
		if !errors.As(err, &ce) || ce.Status != http.StatusConflict || !strings.Contains(ce.Message, "restart") {
			t.Fatalf("ConfigReload = %v, want 409 naming the restart", err)
		}
	})
}
