package reload

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

const (
	fileFanin   = "fanin.yaml"
	fileAlpha   = "projects/alpha.yaml"
	fileBeta    = "projects/beta.yaml"
	faninYAML   = "listen: 127.0.0.1:7420\nstore: fanin.db\nlog:\n  format: text\nowner_token_env: FANIN_OWNER_TOKEN\n"
	alphaYAML   = "path: /path/to/alpha\nhost: local\nforge: github\nmax_parallel: 1\n"
	keyAlphaMax = "projects.alpha.max_parallel"
)

var (
	errSched = errors.New("sched says no")
	t0       = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
)

func baseTree() map[string]string {
	return map[string]string{
		fileFanin:           faninYAML,
		"forges.yaml":       "forges:\n  github:\n    kind: github\n    token_env: GH_TOKEN\n",
		"worker-kinds.yaml": "kinds:\n  claude:\n    runtime: herdr\n",
		fileAlpha:           alphaYAML,
	}
}

// write puts files into dir, removing those with an empty body.
func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(dir, rel)
		if body == "" {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeSched records the configs the scheduler was handed and refuses them with err when set.
type fakeSched struct {
	got []config.Config
	err error
}

func (f *fakeSched) Reconfigure(_ context.Context, cfg config.Config) error {
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, cfg)
	return nil
}

// fakeHook counts checks and applies and refuses the check with err when set.
type fakeHook struct {
	checked, applied int
	err              error
}

func (h *fakeHook) Check(config.Config) error { h.checked++; return h.err }
func (h *fakeHook) Apply(config.Config)       { h.applied++ }

type env struct {
	dir  string
	path string
	st   *store.Store
	live *config.Live
	sch  *fakeSched
	hook *fakeHook
	svc  *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, baseTree())
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fanin.db")
	st, err := store.Open(t.Context(), path, clock.NewManual(t0))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{dir: dir, path: path, st: st, live: config.NewLive(cfg), sch: &fakeSched{}, hook: &fakeHook{}}
	t.Cleanup(func() {
		if err := e.st.Close(); err != nil {
			t.Error(err)
		}
	})
	e.svc = &Service{Dir: dir, Live: e.live, Store: e.st, Sched: e.sch, Hooks: []Hook{e.hook},
		Log: slog.New(slog.DiscardHandler)}
	return e
}

// events returns the config_reloaded events in the store.
func (e *env) events(t *testing.T) []model.Event {
	t.Helper()
	evs, err := e.st.EventsAfter(t.Context(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == model.EventConfigReloaded {
			out = append(out, ev)
		}
	}
	return out
}

func (e *env) alphaMax(t *testing.T) int {
	t.Helper()
	p, ok := e.live.Current().Project("alpha")
	if !ok {
		t.Fatal("alpha missing")
	}
	return p.MaxParallel
}

func TestReload(t *testing.T) {
	t.Run("CR-1_a_valid_change_is_applied_and_recorded", func(t *testing.T) {
		e := newEnv(t)
		write(t, e.dir, map[string]string{fileAlpha: strings.Replace(alphaYAML, "max_parallel: 1", "max_parallel: 2", 1)})
		res, err := e.svc.Reload(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := Result{Applied: []config.Change{{Key: keyAlphaMax, Class: config.ClassLive}}}
		if diff := cmp.Diff(want, res); diff != "" {
			t.Error(diff)
		}
		if got := e.alphaMax(t); got != 2 {
			t.Errorf("live max_parallel = %d, want 2", got)
		}
		if len(e.sch.got) != 1 || e.hook.checked != 1 || e.hook.applied != 1 {
			t.Errorf("sched got %d configs, hook checked %d applied %d; want 1 each", len(e.sch.got), e.hook.checked, e.hook.applied)
		}
		evs := e.events(t)
		if len(evs) != 1 || evs[0].Project != "" || evs[0].Detail != res.Detail() || !strings.Contains(evs[0].Detail, keyAlphaMax) {
			t.Errorf("events = %+v, want one config_reloaded naming %s", evs, keyAlphaMax)
		}
	})

	t.Run("CR-1_no_change_is_a_recorded_no_op", func(t *testing.T) {
		e := newEnv(t)
		res, err := e.svc.Reload(t.Context())
		if err != nil || len(res.Applied) != 0 || len(res.Kept) != 0 || res.Detail() != detailNoChange {
			t.Fatalf("Reload = %+v, %v; want no changes", res, err)
		}
		if len(e.events(t)) != 1 {
			t.Error("no config_reloaded event for the no-op reload")
		}
	})

	// see SCENARIOS CR-2, CR-3: a config the validator refuses, a truncated file or a missing fanin.yaml is kept out.
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  error
	}{
		{"CR-2_an_invalid_config_is_kept_out", map[string]string{fileAlpha: alphaYAML + "colour: blue\n"}, config.ErrInvalid},
		{"CR-3_a_truncated_file_is_kept_out", map[string]string{fileAlpha: "path: /path/to/alpha\nhost: [\n"}, config.ErrInvalid},
		{"CR-3_a_missing_fanin_yaml_is_kept_out", map[string]string{fileFanin: ""}, config.ErrRead},
		{"MC-11_a_bad_endpoint_block_is_kept_out", map[string]string{"worker-kinds.yaml": "kinds:\n  claude:\n" +
			"    runtime: herdr\n    endpoint: {base_url: http://models.example.com}\n"}, config.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			write(t, e.dir, tc.files)
			res, err := e.svc.Reload(t.Context())
			if !errors.Is(err, ErrConfig) || !errors.Is(err, tc.want) {
				t.Fatalf("Reload = %+v, %v; want ErrConfig wrapping %v", res, err, tc.want)
			}
			if got := e.alphaMax(t); got != 1 || len(e.sch.got) != 0 || e.hook.applied != 0 || len(e.events(t)) != 0 {
				t.Errorf("max_parallel %d, sched %d, applied %d, events %d; want the old config untouched", got,
					len(e.sch.got), e.hook.applied, len(e.events(t)))
			}
		})
	}

	t.Run("CR-4_restart_only_keys_are_kept_and_named", func(t *testing.T) {
		e := newEnv(t)
		write(t, e.dir, map[string]string{
			fileFanin: strings.Replace(faninYAML, "7420", "7421", 1),
			fileAlpha: strings.Replace(alphaYAML, "max_parallel: 1", "max_parallel: 2", 1),
		})
		res, err := e.svc.Reload(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := Result{Applied: []config.Change{{Key: keyAlphaMax, Class: config.ClassLive}},
			Kept: []config.Change{{Key: "listen", Class: config.ClassRestart}}}
		if diff := cmp.Diff(want, res); diff != "" {
			t.Error(diff)
		}
		if cur := e.live.Current(); cur.Listen != "127.0.0.1:7420" || e.alphaMax(t) != 2 {
			t.Errorf("listen %s max_parallel %d; want the old listen and the new max_parallel", cur.Listen, e.alphaMax(t))
		}
		if d := res.Detail(); !strings.Contains(d, "kept until restart: listen") || !strings.Contains(d, "live: "+keyAlphaMax) {
			t.Errorf("detail %q", d)
		}
	})

	t.Run("CR-5_a_reload_the_scheduler_refuses_changes_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.sch.err = errSched
		write(t, e.dir, map[string]string{fileAlpha: ""})
		_, err := e.svc.Reload(t.Context())
		if !errors.Is(err, ErrRefused) || !errors.Is(err, errSched) {
			t.Fatalf("Reload = %v, want ErrRefused wrapping the scheduler's error", err)
		}
		if _, ok := e.live.Current().Project("alpha"); !ok || e.hook.applied != 0 || len(e.events(t)) != 0 {
			t.Error("the refused config was applied")
		}
	})

	t.Run("CR-11_a_busy_scheduler_refuses_the_reload_and_keeps_the_live_config", func(t *testing.T) {
		e := newEnv(t)
		e.sch.err = fmt.Errorf("%w: the loop took no config within 30s", sched.ErrLoopBusy)
		write(t, e.dir, map[string]string{fileAlpha: strings.Replace(alphaYAML, "max_parallel: 1", "max_parallel: 2", 1)})
		_, err := e.svc.Reload(t.Context())
		if !errors.Is(err, ErrRefused) || !errors.Is(err, sched.ErrLoopBusy) {
			t.Fatalf("Reload = %v, want ErrRefused wrapping sched.ErrLoopBusy", err)
		}
		if !strings.Contains(err.Error(), "scheduler busy, reload not applied") || e.alphaMax(t) != 1 {
			t.Errorf("Reload = %v, max_parallel %d; want the busy refusal and the old live config", err, e.alphaMax(t))
		}
	})

	t.Run("CR-4_a_hook_that_refuses_stops_before_the_scheduler", func(t *testing.T) {
		e := newEnv(t)
		e.hook.err = errSched
		write(t, e.dir, map[string]string{fileAlpha: strings.Replace(alphaYAML, "max_parallel: 1", "max_parallel: 2", 1)})
		if _, err := e.svc.Reload(t.Context()); !errors.Is(err, ErrRefused) {
			t.Fatalf("Reload = %v, want ErrRefused", err)
		}
		if len(e.sch.got) != 0 || e.alphaMax(t) != 1 {
			t.Error("the refused config reached the scheduler or the live config")
		}
	})

	t.Run("CR-10_without_a_scheduler_a_new_loop_fanin_project_needs_a_restart", func(t *testing.T) {
		e := newEnv(t)
		e.svc.Sched = nil
		write(t, e.dir, map[string]string{fileBeta: strings.Replace(alphaYAML, "alpha", "beta", 1) + "loop: fanin\n"})
		_, err := e.svc.Reload(t.Context())
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "restart") {
			t.Fatalf("Reload = %v, want ErrRefused naming the restart", err)
		}
		if _, ok := e.live.Current().Project("beta"); ok {
			t.Error("beta was applied without a scheduler")
		}
	})

	t.Run("CR-10_without_a_scheduler_a_bash_project_is_fine", func(t *testing.T) {
		e := newEnv(t)
		e.svc.Sched = nil
		write(t, e.dir, map[string]string{fileBeta: strings.Replace(alphaYAML, "alpha", "beta", 1)})
		if _, err := e.svc.Reload(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, ok := e.live.Current().Project("beta"); !ok {
			t.Error("beta was not applied")
		}
	})

	t.Run("CR-1_an_unrecorded_reload_is_applied_but_reported", func(t *testing.T) {
		e := newEnv(t)
		write(t, e.dir, map[string]string{fileAlpha: strings.Replace(alphaYAML, "max_parallel: 1", "max_parallel: 2", 1)})
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		res, err := e.svc.Reload(t.Context())
		if !errors.Is(err, ErrUnrecorded) || len(res.Applied) != 1 {
			t.Fatalf("Reload = %+v, %v; want ErrUnrecorded with the applied change", res, err)
		}
		if e.alphaMax(t) != 2 {
			t.Error("the config was not applied")
		}
		st, err := store.Open(t.Context(), e.path, clock.NewManual(t0))
		if err != nil {
			t.Fatal(err)
		}
		e.st = st
	})
}

// TestReloadAppliedSF12: the Applied callback gets the new config after a successful reload, and its error does
// not undo the reload.
func TestReloadAppliedSF12(t *testing.T) {
	e := newEnv(t)
	var got []config.Config
	var failWith error
	e.svc.Applied = func(_ context.Context, next config.Config) error {
		got = append(got, next)
		return failWith
	}
	write(t, e.dir, map[string]string{fileAlpha: strings.Replace(alphaYAML, "max_parallel: 1", "max_parallel: 3", 1)})
	if _, err := e.svc.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if len(got) != 1 || got[0].Projects[0].MaxParallel != 3 {
		t.Errorf("Applied got %+v, want one call with max_parallel 3", got)
	}
	failWith = errors.New("record failed")
	write(t, e.dir, map[string]string{fileAlpha: alphaYAML})
	if _, err := e.svc.Reload(t.Context()); err != nil {
		t.Errorf("Reload with a failing Applied = %v, want nil", err)
	}
	if e.live.Current().Projects[0].MaxParallel != 1 {
		t.Error("the reload was undone")
	}
}

// TestReloadRemoteLoopFaninCR16 covers SCENARIOS CR-16: a reload that adds loop: fanin on a remote host without its host keys is refused.
func TestReloadRemoteLoopFaninCR16(t *testing.T) {
	remote := map[string]string{
		"hosts.yaml":         "hosts:\n  host-a:\n    address: host-a.example.com\n",
		"projects/beta.yaml": "path: /path/to/beta\nhost: host-a\nforge: github\nmax_parallel: 1\nloop: fanin\n",
	}
	t.Run("CR-16_a_remote_loop_fanin_project_is_refused_and_the_running_config_stays", func(t *testing.T) {
		e := newEnv(t)
		write(t, e.dir, remote)
		res, err := e.svc.Reload(t.Context())
		if !errors.Is(err, ErrConfig) || !errors.Is(err, config.ErrInvalid) {
			t.Fatalf("Reload = %+v, %v; want ErrConfig wrapping ErrInvalid", res, err)
		}
		for _, want := range []string{"beta", "/host", "remote-host-keys"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
		if len(e.sch.got) != 0 || e.hook.applied != 0 {
			t.Errorf("sched got %d configs, hook applied %d; want none", len(e.sch.got), e.hook.applied)
		}
	})
	t.Run("CR-16_a_local_loop_fanin_project_is_accepted", func(t *testing.T) {
		e := newEnv(t)
		write(t, e.dir, map[string]string{"projects/beta.yaml": "path: /path/to/beta\nhost: local\nforge: github\nmax_parallel: 1\nloop: fanin\n"})
		if _, err := e.svc.Reload(t.Context()); err != nil {
			t.Fatalf("Reload: %v", err)
		}
	})
}

// TestReloadVerifyHoldMaxRP59 covers SCENARIOS RP-59, CR-4: a reload applies self_deploy.verify_hold_max at once, while
// the rest of self_deploy stays restart-only and is kept.
func TestReloadVerifyHoldMaxRP59(t *testing.T) {
	e := newEnv(t)
	selfDeploy := func(extra string) string {
		return faninYAML + "self_deploy:\n  project: alpha\n  command: deploy-self\n" + extra
	}
	for _, step := range []struct {
		extra string
		want  time.Duration
	}{
		{"  verify_hold_max: 90s\n", 90 * time.Second},
		{"  retry_after: 30m\n  verify_hold_max: 2m\n", 2 * time.Minute},
	} {
		write(t, e.dir, map[string]string{fileFanin: selfDeploy(step.extra)})
		res, err := e.svc.Reload(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := Result{Applied: []config.Change{{Key: config.KeyVerifyHoldMax, Class: config.ClassLive}},
			Kept: []config.Change{{Key: "self_deploy", Class: config.ClassRestart}}}
		if diff := cmp.Diff(want, res); diff != "" {
			t.Errorf("verify_hold_max %v (-want +got):\n%s", step.want, diff)
		}
		live := e.live.Current()
		if got := live.VerifyHoldMax(); got != step.want || live.SelfDeploy != nil {
			t.Errorf("live verify_hold_max %v, self_deploy %+v; want %v and self_deploy kept off until a restart", got,
				live.SelfDeploy, step.want)
		}
	}
}
