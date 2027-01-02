package sched

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

const (
	needDocker   = "docker"
	fitCheck     = "make toolchain"
	labelDocker  = "integration"
	errCheckLine = "go: not found"
)

// label states labels for host in alpha's config; call it before start.
func (h *harness) label(host string, labels ...string) {
	c := h.cfg.Hosts[host]
	c.Labels = labels
	h.cfg.Hosts[host] = c
}

// checkTable is a HostCheck whose answers a test changes.
type checkTable struct {
	mu sync.Mutex
	of map[string]HostCheck
}

func (c *checkTable) get(_ config.Project, host string) HostCheck {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.of[host]
}

func (c *checkTable) set(host string, r HostCheck) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.of[host] = r
}

func needsDocker(p *config.Project) {
	p.NeedsRules = []config.NeedsRule{{Label: labelDocker, Needs: []string{needDocker}}}
}

func kinds(at Placement) []string {
	out := []string{}
	for _, c := range at.Candidates {
		out = append(out, c.Host+":"+string(c.Reason.Kind))
	}
	return out
}

// TestLD15OnlyAHostWithEveryNeededLabelTakesTheTask covers SCENARIOS LD-15: no priority and no fix lane passes the filter.
func TestLD15OnlyAHostWithEveryNeededLabelTakesTheTask(t *testing.T) {
	parallel(t)
	for name, change := range map[string]func(*model.Task){
		"LD-15_an_ordinary_task": func(*model.Task) {},
		"LD-15_a_high_task":      func(k *model.Task) { k.Priority = model.PriorityHigh },
		"LD-15_a_fix_lane_task":  func(k *model.Task) { k.FixLane = true },
	} {
		t.Run(name, func(t *testing.T) {
			h := spreadHarness(t, []string{hostFar, hostNext}, bothUp(), needsDocker)
			h.label(hostNext, needDocker)
			h.start()
			task := ownerTask("a1")
			task.Labels = []string{labelDocker}
			change(&task)
			h.addTask(task)
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			if got := h.task("a1").Host; got != hostNext {
				t.Errorf("a1 started on %q, want %s, the one with %s", got, hostNext, needDocker)
			}
		})
	}
	t.Run("LD-15_a_measured_os_and_arch", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext, config.HostLocal}, bothUp(), func(p *config.Project) {
			p.Needs = []string{config.LabelOS + "darwin", config.LabelArch + "arm64"}
		})
		h.platform = func(host string) (string, string) {
			return map[string]string{hostFar: "linux", config.HostLocal: "darwin"}[host],
				map[string]string{hostFar: "arm64", config.HostLocal: "arm64"}[host]
		}
		h.start()
		at, err := h.placeOf(model.Task{ID: "n1"})
		if err != nil || at.Host != config.HostLocal {
			t.Fatalf("placement = %+v, %v; want %s", at, err, config.HostLocal)
		}
		want := []Candidate{
			{Host: hostFar, Reason: PlaceReason{Kind: PlaceLabel, Missing: []string{"os:darwin"}, Text: "host far lacks os:darwin"}},
			{Host: hostNext, Reason: PlaceReason{Kind: PlaceLabel, Missing: []string{"arch:arm64", "os:darwin"},
				Text: "host next has sent no reading that shows arch:arm64, os:darwin yet"}},
			{Host: config.HostLocal}}
		if diff := cmp.Diff(want, at.Candidates); diff != "" {
			t.Errorf("candidates (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-15_the_one_host_of_a_project_is_judged_too", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar}, bothUp(), needsDocker)
		h.start()
		at, err := h.placeOf(model.Task{ID: "n1", Labels: []string{labelDocker}})
		if err != nil || at.Host != "" {
			t.Errorf("placement = %+v, %v; want no host", at, err)
		}
		if diff := cmp.Diff([]string{"far:" + string(PlaceLabel)}, kinds(at)); diff != "" {
			t.Errorf("candidates (-want +got):\n%s", diff)
		}
		if at, err = h.placeOf(model.Task{ID: "n2"}); err != nil || at.Host != hostFar {
			t.Errorf("a task without the label: %+v, %v; want %s", at, err, hostFar)
		}
	})
}

// TestLD15ATaskNoHostSuitsIsSkipped covers SCENARIOS LD-12 and LD-15: the task behind it starts in the same pass.
func TestLD15ATaskNoHostSuitsIsSkipped(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, map[string]model.HostState{hostFar: model.HostUp,
		hostNext: model.HostUnreachable}, needsDocker)
	h.label(hostNext, needDocker)
	h.start()
	stuck := ownerTask("a1")
	stuck.Labels, stuck.Priority = []string{labelDocker}, model.PriorityHigh
	h.addTask(stuck)
	h.addTask(ownerTask("a2"))
	h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	h.quiet()
	if got := h.task("a1"); got.State != model.TaskQueued || got.Host != "" || len(h.runs("a1")) != 0 {
		t.Errorf("a1 = %s on %q with %d runs, want queued without a host or a run", got.State, got.Host, len(h.runs("a1")))
	}
	if diff := cmp.Diff([]string{"host far lacks docker; host next unreachable"}, h.hostWaits("a1")); diff != "" {
		t.Errorf("waits of a1 (-want +got):\n%s", diff)
	}
	if qs := h.stallQuestions(); len(qs) != 0 {
		t.Errorf("questions = %+v, want none", qs)
	}
}

// TestLD17ProjectWhoseTasksWaitForHostsIsNotStalled covers SCENARIOS LD-17: the wait is named, no question is asked.
func TestLD17ProjectWhoseTasksWaitForHostsIsNotStalled(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp(), func(p *config.Project) { p.Needs = []string{needDocker} })
	h.start()
	h.addTask(ownerTask("a1"))
	h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) == 1 })
	h.noBackground()
	h.onLoop(func(ctx context.Context) {
		h.clk.Advance(2 * stallLimit)
		if err := h.s.watchStalls(ctx); err != nil {
			t.Errorf("watchStalls = %v", err)
		}
	})
	if qs := h.stallQuestions(); len(qs) != 0 {
		t.Errorf("questions = %+v, want none for a task that waits for a host", qs)
	}
}

// TestLD16OnlyAHostThatPassedTheCheckTakesATask covers SCENARIOS LD-16.
func TestLD16OnlyAHostThatPassedTheCheckTakesATask(t *testing.T) {
	parallel(t)
	checked := func(p *config.Project) { p.HostCheck = fitCheck }
	t.Run("LD-16_failed_and_unknown_are_not_allowed_until_one_passes", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp(), checked)
		c := &checkTable{of: map[string]HostCheck{hostFar: {State: HostCheckFailed, Detail: errCheckLine}}}
		h.hostCheck, h.hostChanged = c.get, make(chan struct{}, 1)
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) == 1 })
		want := []string{"host far fails the host_check: go: not found; host next has no host_check result: it has not run yet"}
		if diff := cmp.Diff(want, h.waitsOf("a1", model.WaitHostFull)); diff != "" {
			t.Errorf("waits of a1 (-want +got):\n%s", diff)
		}
		if len(h.runs("a1")) != 0 {
			t.Fatal("a1 has a run on a host that did not pass")
		}
		h.noBackground() // the loop parks, so that only HostChanged wakes it
		c.set(hostNext, HostCheck{State: HostCheckPassed})
		h.hostChanged <- struct{}{}
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.task("a1").Host; got != hostNext {
			t.Errorf("a1 started on %q, want %s", got, hostNext)
		}
	})
	t.Run("LD-16_without_a_checker_nothing_is_known", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar}, bothUp(), checked)
		h.start()
		at, err := h.placeOf(model.Task{ID: "n1"})
		if err != nil || at.Host != "" || !slices.Equal(kinds(at), []string{"far:" + string(PlaceCheckUnknown)}) {
			t.Errorf("placement = %+v, %v; want no host and %s", at, err, PlaceCheckUnknown)
		}
	})
	t.Run("LD-16_a_kept_host_is_judged_only_while_the_project_lists_it", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp(), checked)
		h.hostCheck = (&checkTable{of: map[string]HostCheck{hostNext: {State: HostCheckPassed}}}).get
		h.start()
		at, err := h.placeOf(model.Task{ID: "n1", Host: hostFar})
		if err != nil || at.Host != "" {
			t.Errorf("listed host: %+v, %v; want none", at, err)
		}
		at, err = h.placeOf(model.Task{ID: "n2", Host: hostLost})
		if err != nil || at.Host != hostLost {
			t.Errorf("host off the list: %+v, %v; want %s", at, err, hostLost)
		}
	})
}

// TestLD14AStartedTaskWaitsForItsHost covers SCENARIOS LD-14: nothing of it starts on an idle host.
func TestLD14AStartedTaskWaitsForItsHost(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	h.start()
	h.startOwner("a1")
	run := h.startOwner("a2")
	h.setHost(hostNext, model.HostUnreachable)
	h.requeue(run)
	h.until(func() bool { return len(h.hostWaits("a2")) == 1 })
	h.quiet()
	if n := len(h.runs("a2")); n != 1 {
		t.Errorf("a2 has %d runs, want the one on %s", n, hostNext)
	}
	var w model.HostWait
	h.onLoop(func(ctx context.Context) {
		var err error
		if w, _, err = h.s.hostWait(ctx, h.alpha(), h.task("a2")); err != nil {
			t.Error(err)
		}
	})
	want := "waits: its worktree is on host next, which is unreachable. A started task never moves"
	if w.Text != want || !w.NotUp {
		t.Errorf("wait = %+v, want %q", w, want)
	}
	h.setHost(hostNext, model.HostUp)
	h.until(h.runIn(RunID("a2", 2), model.RunWorking))
	if got := h.run(RunID("a2", 2)).Worker.Host; got != hostNext {
		t.Errorf("run 2 on %q, want %s", got, hostNext)
	}
}

// TestLD14AHostThatCannotBeStoredGetsNoWorktree covers SCENARIOS LD-14: no worktree before the host is on record.
func TestLD14AHostThatCannotBeStoredGetsNoWorktree(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	h.start()
	h.quiet()
	h.sql(`CREATE TRIGGER fault_host BEFORE UPDATE OF host ON tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
	h.addTask(ownerTask("a1"))
	h.until(func() bool { return strings.Contains(h.logs.String(), "injected fault") })
	if got := h.task("a1"); got.Host != "" || len(h.runs("a1")) != 0 || len(h.wt.prepared()) != 0 {
		t.Errorf("a1 on %q with %d runs and %d worktrees, want none", got.Host, len(h.runs("a1")), len(h.wt.prepared()))
	}
}

// TestLD17TheShortReasonOfAKeptTaskNamesOnlyRealReasons covers SCENARIOS LD-17: the hosts a kept task may not move to
// are no reason.
func TestLD17TheShortReasonOfAKeptTaskNamesOnlyRealReasons(t *testing.T) {
	parallel(t)
	checks := &checkTable{of: map[string]HostCheck{hostFar: {State: HostCheckFailed, Detail: errCheckLine},
		hostNext: {State: HostCheckPassed}}}
	for _, c := range []struct {
		name, want string
		change     func(*config.Project)
	}{
		{"LD-17_a_label", "host far lacks docker", needsDocker},
		{"LD-17_a_host_check", "host far fails the host_check: " + errCheckLine,
			func(p *config.Project) { p.HostCheck = fitCheck }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := spreadHarness(t, []string{hostFar, hostNext}, bothUp(), c.change)
			h.label(hostNext, needDocker)
			h.hostCheck = checks.get
			h.start()
			h.onLoop(func(ctx context.Context) {
				w, ok, err := h.s.hostWait(ctx, h.alpha(), model.Task{ID: "n1", Host: hostFar, Labels: []string{labelDocker}})
				if err != nil || !ok || w.NotUp || w.Short != c.want {
					t.Errorf("wait = %+v, %v, %v; want the short reason %q", w, ok, err, c.want)
				}
			})
		})
	}
}

func TestLD17HostWaitText(t *testing.T) {
	taken := func(host, words string) Candidate {
		return Candidate{Host: host, Reason: PlaceReason{Kind: PlaceNotBest, Text: "host " + host + " is taken (" + words + ")"}}
	}
	down := func(host string, s model.HostState) Candidate { return Candidate{Host: host, Reason: notUp(host, s)} }
	lacks := Candidate{Host: "A", Reason: PlaceReason{Kind: PlaceLabel, Missing: []string{needDocker}, Text: "host A lacks docker"}}
	for _, c := range []struct {
		name, kept, want string
		of               []Candidate
	}{
		{"LD-17_each_host_with_its_reason", "", "waits: host A is taken (no live place), host B is unreachable",
			[]Candidate{taken("A", "no live place"), down("B", model.HostUnreachable)}},
		{"LD-17_a_kept_host", "A", "waits: its worktree is on host A, which is taken (all slots live). A started task never moves",
			[]Candidate{taken("A", "all slots live"), {Host: "B", Reason: PlaceReason{Kind: PlaceKept, Text: "A"}}}},
		{"LD-17_the_one_host_with_the_label", "", "waits: it needs docker, only host B has it, and host B is taken (all slots live)",
			[]Candidate{lacks, taken("B", "all slots live")}},
		{"LD-17_no_host_has_the_label", "", "waits: host A lacks docker", []Candidate{lacks}},
		{"LD-17_a_down_tunnel_and_another_protocol", "",
			"waits: host A has no working tunnel, host B runs a fanin build of another protocol",
			[]Candidate{down("A", model.HostTunnelDown), down("B", model.HostVersionMismatch)}},
		{"LD-17_a_reason_without_a_text", "", "waits: host A " + string(PlaceNotBest),
			[]Candidate{{Host: "A", Reason: PlaceReason{Kind: PlaceNotBest}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := hostWaitText(Placement{Candidates: c.of}, c.kept); got != c.want {
				t.Errorf("text = %q, want %q", got, c.want)
			}
		})
	}
}

// see SCENARIOS LD-26: Unfit refuses a host for a task kept elsewhere, an opencode worker on a remote host, a missing
// label and a host_check that has not passed; it allows the rest.
func TestLD26UnfitFiltersAHost(t *testing.T) {
	const remote = "far"
	cfg := config.Config{Hosts: map[string]config.Host{remote: {Name: remote, Labels: []string{needDocker}}}}
	checked := config.Project{Name: "p", HostCheck: fitCheck, Hosts: []string{remote}}
	d := &Deps{Config: cfg, HostCheck: func(config.Project, string) HostCheck { return HostCheck{} }}
	docker := config.Project{Name: "p", NeedsRules: []config.NeedsRule{{Label: labelDocker, Needs: []string{"gpu"}}}}
	cases := []struct {
		name string
		p    config.Project
		task model.Task
		host string
		want PlaceReasonKind
	}{
		{"allowed", config.Project{Name: "p"}, model.Task{}, remote, ""},
		{"kept here", config.Project{Name: "p"}, model.Task{Host: remote}, remote, ""},
		{"kept elsewhere", config.Project{Name: "p"}, model.Task{Host: config.HostLocal}, remote, PlaceKept},
		{"opencode remote", config.Project{Name: "p", WorkerKind: kindOC}, model.Task{}, remote, PlaceWorkerKind},
		{"opencode local", config.Project{Name: "p"}, model.Task{WorkerKind: kindOC}, config.HostLocal, ""},
		{"label missing", docker, model.Task{Labels: []string{labelDocker}}, remote, PlaceLabel},
		{"no host_check", checked, model.Task{}, remote, PlaceCheckUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := d.Unfit(c.p, c.task, c.host); got.Kind != c.want {
				t.Errorf("Unfit = %+v, want kind %q", got, c.want)
			}
		})
	}
}
