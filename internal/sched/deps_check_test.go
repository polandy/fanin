package sched

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
)

// requiredDeps is the smallest Deps a loop: fanin config of Claude workers needs.
func requiredDeps(t *testing.T, cfg config.Config) Deps {
	t.Helper()
	clk := clock.NewManual(epoch)
	return Deps{Config: cfg, Store: openStore(t), Runtime: newFakeRuntime(), Picker: &fakePicker{},
		Files: Files{Dir: t.TempDir()}, Clock: clk}
}

func TestNewRequiredDeps(t *testing.T) {
	t.Run("FP-21_the_required_deps_alone_are_accepted", func(t *testing.T) {
		if _, err := New(requiredDeps(t, testConfig())); err != nil {
			t.Errorf("New = %v, want the required deps accepted", err)
		}
	})

	cases := []struct {
		name  string
		field string
		clear func(*Deps)
	}{
		{"Store", "Deps.Store", func(d *Deps) { d.Store = nil }},
		{"Runtime", "Deps.Runtime", func(d *Deps) { d.Runtime = nil }},
		{"Picker", "Deps.Picker", func(d *Deps) { d.Picker = nil }},
		{"Files", "Deps.Files", func(d *Deps) { d.Files = nil }},
		{"Clock", "Deps.Clock", func(d *Deps) { d.Clock = nil }},
	}
	for _, c := range cases {
		t.Run("FP-21_missing_"+c.name+"_is_ErrMissingDep", func(t *testing.T) {
			d := requiredDeps(t, testConfig())
			c.clear(&d)
			_, err := New(d)
			if !errors.Is(err, ErrMissingDep) {
				t.Fatalf("New = %v, want ErrMissingDep", err)
			}
			if !strings.Contains(err.Error(), c.field) {
				t.Errorf("error %q does not name %s", err, c.field)
			}
		})
	}

	t.Run("FP-21_every_missing_field_is_named", func(t *testing.T) {
		d := requiredDeps(t, testConfig())
		d.Store, d.Runtime = nil, nil
		_, err := New(d)
		if !errors.Is(err, ErrMissingDep) || !strings.Contains(err.Error(), "Deps.Store") || !strings.Contains(err.Error(), "Deps.Runtime") {
			t.Errorf("New = %v, want ErrMissingDep naming Deps.Store and Deps.Runtime", err)
		}
	})

	t.Run("FP-21_a_config_without_fanin_projects_needs_none", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects = cfg.Projects[1:]
		if _, err := New(Deps{Config: cfg}); err != nil {
			t.Errorf("New = %v, want nil: no project runs loop: fanin", err)
		}
	})
}

func TestNewOpencodeDeps(t *testing.T) {
	opencodeConfig := func() config.Config {
		cfg := testConfig()
		cfg.Projects[0].WorkerKind = config.WorkerKindOpencode
		return cfg
	}
	t.Run("FP-22_an_opencode_project_needs_deliver_and_review", func(t *testing.T) {
		for _, c := range []struct {
			field string
			set   func(*Deps)
		}{
			{"Deps.OCDeliver", func(d *Deps) { d.OCReview = &fakeOC{} }},
			{"Deps.OCReview", func(d *Deps) { d.OCDeliver = &fakeOC{} }},
		} {
			d := requiredDeps(t, opencodeConfig())
			c.set(&d)
			_, err := New(d)
			if !errors.Is(err, ErrMissingDep) || !strings.Contains(err.Error(), c.field) {
				t.Errorf("New without %s = %v, want ErrMissingDep naming it", c.field, err)
			}
		}
	})
	t.Run("FP-22_an_opencode_fallback_counts_as_an_opencode_project", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Fallback = config.WorkerKindOpencode
		if _, err := New(requiredDeps(t, cfg)); !errors.Is(err, ErrMissingDep) {
			t.Errorf("New = %v, want ErrMissingDep", err)
		}
	})
	t.Run("FP-22_both_deps_are_accepted", func(t *testing.T) {
		d := requiredDeps(t, opencodeConfig())
		d.OCDeliver, d.OCReview = &fakeOC{}, &fakeOC{}
		if _, err := New(d); err != nil {
			t.Errorf("New = %v, want nil", err)
		}
	})
	t.Run("FP-22_a_claude_only_config_needs_neither", func(t *testing.T) {
		if _, err := New(requiredDeps(t, testConfig())); err != nil {
			t.Errorf("New = %v, want nil", err)
		}
	})
}

func TestNewOptionalDefaults(t *testing.T) {
	t.Run("FP-23_a_nil_optional_gets_a_no_op", func(t *testing.T) {
		s, err := New(requiredDeps(t, testConfig()))
		if err != nil {
			t.Fatal(err)
		}
		if s.d.Log == nil || s.d.Beat == nil || s.d.Waiting == nil || s.d.BeforeSpawn == nil || s.d.Notify == nil || s.d.Placer == nil {
			t.Errorf("Log, Beat, Waiting, BeforeSpawn, Notify or Placer is nil after New, want a no-op each")
		}
		s.d.Beat()
		s.d.Waiting()
		s.d.BeforeSpawn("t1")
		s.d.Log.Info("discarded")
	})
	t.Run("FP-23_a_set_optional_is_kept", func(t *testing.T) {
		d := requiredDeps(t, testConfig())
		log := slog.New(slog.DiscardHandler)
		called := false
		d.Log, d.Beat = log, func() { called = true }
		s, err := New(d)
		if err != nil {
			t.Fatal(err)
		}
		s.d.Beat()
		if s.d.Log != log || !called {
			t.Error("New replaced a set Log or Beat, want it kept")
		}
	})
}

// withRequired fills each required Deps field a test left nil with a fake.
func withRequired(t *testing.T, d Deps) Deps {
	t.Helper()
	if d.Store == nil {
		d.Store = openStore(t)
	}
	if d.Runtime == nil {
		d.Runtime = newFakeRuntime()
	}
	if d.Picker == nil {
		d.Picker = &fakePicker{}
	}
	if d.Files == nil {
		d.Files = Files{Dir: t.TempDir()}
	}
	if d.Clock == nil {
		d.Clock = clock.NewManual(epoch)
	}
	return d
}
