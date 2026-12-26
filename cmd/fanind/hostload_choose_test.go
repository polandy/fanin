package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
)

const otherHost = "host-b"

// twoHosts is a rig whose project far lists host-a and host-b.
func twoHosts(t *testing.T, load config.PlacementLoad) *loadRig {
	t.Helper()
	r := newLoadRig(t, load)
	cfg := loadConfig(load)
	b := cfg.Hosts[loadHost]
	b.Name, b.TunnelPort = otherHost, 7422
	cfg.Hosts[otherHost] = b
	cfg.Projects[0].Hosts = []string{loadHost, otherHost}
	r.live.Set(cfg)
	r.restart()
	return r
}

// both gives each host a run of readings with the given load per core.
func (r *loadRig) both(a, b float64) {
	for range 4 {
		r.clk.Advance(hostload.ProbeInterval)
		for host, l := range map[string]float64{loadHost: a, otherHost: b} {
			r.k.Loaded(r.t.Context(), host, reading(l*loadCores, clonesDir, loadWorkdir), true)
		}
	}
}

func (r *loadRig) choose(picking map[string][]hostload.Class) sched.LoadChoice {
	r.t.Helper()
	c, err := r.k.Choose(r.t.Context(), []string{loadHost, otherHost}, picking, hostload.ClassOrdinary)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

// see SCENARIOS LD-13: the lowest charged load wins, a near tie goes by the workers and then by the list.
func TestLD13ChooseByLoad(t *testing.T) {
	for _, c := range []struct {
		name string
		a, b float64
		want string
	}{
		{"LD-13_equal", 0.3, 0.3, loadHost},
		{"LD-13_the_first_is_lower", 0.3, 0.6, loadHost},
		{"LD-13_the_second_is_lower", 0.6, 0.3, otherHost},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := twoHosts(t, config.PlacementObserve)
			r.both(c.a, c.b)
			got := r.choose(nil)
			if got.Host != c.want || len(got.Others) != 1 {
				t.Fatalf("choice = %+v, want %s and a reason for the other", got, c.want)
			}
			for host, why := range got.Others {
				if why.Kind != sched.PlaceNotBest || !strings.Contains(why.Text, host+" has load") {
					t.Errorf("reason of %s = %+v, want %s with its load", host, why, sched.PlaceNotBest)
				}
			}
		})
	}
	t.Run("LD-13_a_near_tie_goes_to_the_fewest_workers", func(t *testing.T) {
		r := twoHosts(t, config.PlacementObserve)
		r.run(loadRemote, loadHost, model.RunWorking)
		r.both(0.3, 0.35)
		if got := r.choose(nil); got.Host != otherHost {
			t.Errorf("choice = %+v, want %s without a worker", got, otherHost)
		}
	})
	t.Run("LD-13_a_start_in_its_pick_is_charged", func(t *testing.T) {
		r := twoHosts(t, config.PlacementObserve)
		r.both(0.3, 0.3)
		if got := r.choose(map[string][]hostload.Class{loadHost: {hostload.ClassOrdinary}}); got.Host != otherHost {
			t.Errorf("choice = %+v, want %s: a pick runs for %s", got, otherHost, loadHost)
		}
	})
}

// see SCENARIOS LD-17: with every host full the lowest load is chosen; without a reading the caller decides.
func TestLD17ChooseWithoutRoom(t *testing.T) {
	t.Run("LD-17_all_full", func(t *testing.T) {
		r := twoHosts(t, config.PlacementObserve)
		r.both(3, 2)
		got := r.choose(nil)
		if got.Host != otherHost || got.Others[loadHost].Kind != sched.PlaceFull ||
			!strings.HasPrefix(got.Others[loadHost].Text, "host host-a is full (load 3.0 per core") {
			t.Errorf("choice = %+v, want %s and host-a full by its load", got, otherHost)
		}
		p, _ := r.live.Current().Project(loadRemote)
		at, err := r.k.Watch(t.Context(), model.Task{ID: "t1", Project: loadRemote}, p, hostload.ClassOrdinary,
			sched.Placement{Host: got.Host, Candidates: []sched.Candidate{{Host: otherHost}}}, nil)
		if err != nil || at.Host != otherHost || !at.WouldHold {
			t.Errorf("watched = %+v, %v; want the start on %s marked would-hold", at, err, otherHost)
		}
	})
	t.Run("LD-17_one_with_room_beats_a_full_one", func(t *testing.T) {
		r := twoHosts(t, config.PlacementObserve)
		r.both(3, 0.5)
		if got := r.choose(nil); got.Host != otherHost {
			t.Errorf("choice = %+v, want %s", got, otherHost)
		}
	})
	t.Run("LD-17_a_host_without_a_reading_comes_last", func(t *testing.T) {
		r := twoHosts(t, config.PlacementObserve)
		r.clk.Advance(hostload.ProbeInterval)
		r.k.Loaded(t.Context(), otherHost, reading(busy, clonesDir, loadWorkdir), true)
		if got := r.choose(nil); got.Host != otherHost || got.Others[loadHost].Kind != sched.PlaceUnknown {
			t.Errorf("choice = %+v, want %s and host-a unknown", got, otherHost)
		}
	})
	t.Run("LD-17_no_reading_at_all_or_off_names_none", func(t *testing.T) {
		if d := cmp.Diff(sched.LoadChoice{}, twoHosts(t, config.PlacementObserve).choose(nil)); d != "" {
			t.Errorf("without a reading (-want +got):\n%s", d)
		}
		r := twoHosts(t, config.PlacementOff)
		r.both(0.6, 0.3)
		if d := cmp.Diff(sched.LoadChoice{}, r.choose(nil)); d != "" {
			t.Errorf("with load off (-want +got):\n%s", d)
		}
	})
	t.Run("LD-17_workers_that_cannot_be_counted_are_an_error", func(t *testing.T) {
		r := twoHosts(t, config.PlacementObserve)
		r.both(0.3, 0.3)
		if err := r.st.Close(); err != nil {
			t.Fatal(err)
		}
		if c, err := r.k.Choose(t.Context(), []string{loadHost, otherHost}, nil, hostload.ClassOrdinary); err == nil || c.Host != "" ||
			!strings.Contains(err.Error(), otherHost) || errors.Is(err, errWrite) {
			t.Errorf("choice = %+v, %v; want none and an error that names the hosts", c, err)
		}
	})
}

// see SCENARIOS LD-6: with no room for an ordinary start the choice of a priority or start now task takes a host that
// admits its class, not the least loaded one at a hard limit.
func TestLD6TheChoiceTakesAHostThatAdmitsTheClass(t *testing.T) {
	for _, c := range []struct {
		name  string
		class hostload.Class
		want  string
	}{
		{"LD-6_ordinary_takes_the_least_loaded", hostload.ClassOrdinary, loadHost},
		{"LD-6_priority_passes_the_soft_full_host", hostload.ClassPriority, otherHost},
		{"LD-6_start_now_passes_the_soft_full_host", hostload.ClassStartNow, otherHost},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := twoHosts(t, config.PlacementEnforce)
			for range 4 {
				r.clk.Advance(hostload.ProbeInterval)
				full := reading(0.1*loadCores, clonesDir, loadWorkdir)
				for i := range full.Disks {
					full.Disks[i].Free = gib
				}
				r.k.Loaded(t.Context(), loadHost, full, true)
				r.k.Loaded(t.Context(), otherHost, reading(1.2*loadCores, clonesDir, loadWorkdir), true)
			}
			got, err := r.k.Choose(t.Context(), []string{loadHost, otherHost}, nil, c.class)
			if err != nil {
				t.Fatal(err)
			}
			if got.Host != c.want {
				t.Errorf("host = %q, want %q", got.Host, c.want)
			}
		})
	}
}

// see SCENARIOS LD-6: a priority start that waits for its picker holds the pass of its host, so the next one is chosen
// elsewhere.
func TestLD6AWaitingPickHoldsItsPass(t *testing.T) {
	r := twoHosts(t, config.PlacementEnforce)
	r.both(1.1, 1.6)
	picking := map[string][]hostload.Class{loadHost: {hostload.ClassPriority}}
	got, err := r.k.Choose(t.Context(), []string{loadHost, otherHost}, picking, hostload.ClassPriority)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != otherHost {
		t.Errorf("host = %q, want %q", got.Host, otherHost)
	}
}
