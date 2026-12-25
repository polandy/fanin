package sched

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	hpClone = "/data/alpha"
	hpTrees = "/data/trees"
)

// see SCENARIOS LD-21: binding a project to a host takes that host's clone and worktree dir.
func TestLD21TheBoundProjectHasItsHostsPaths(t *testing.T) {
	p := config.Project{Name: projAlpha, Path: pathAlpha, Host: hostFar, Hosts: []string{hostFar, hostNext},
		HostPaths: map[string]config.HostDirs{hostNext: {Path: hpClone, WorktreeDir: hpTrees}}}
	next := OnTaskHost(p, model.Task{Host: hostNext})
	if next.Path != hpClone || next.WorktreeDir != hpTrees || next.Host != hostNext {
		t.Errorf("on %s: %s, %s, %s", hostNext, next.Host, next.Path, next.WorktreeDir)
	}
	back := OnTaskHost(next, model.Task{Host: hostFar})
	if back.Path != pathAlpha || back.WorktreeDir != "" || back.Host != hostFar {
		t.Errorf("back on %s: %s, %s, %q", hostFar, back.Host, back.Path, back.WorktreeDir)
	}
}

// see SCENARIOS LD-21: two tasks of one project on two hosts each work below their host's clone.
func TestLD21EachTaskWorksBelowItsHostsClone(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp(), func(p *config.Project) {
		p.HostPaths = map[string]config.HostDirs{hostNext: {Path: hpClone, WorktreeDir: hpTrees}}
	})
	h.start()
	h.startOwner("a1")
	h.startOwner("a2")
	for id, want := range map[model.TaskID]struct{ host, tree string }{
		"a1": {hostFar, filepath.Dir(pathAlpha) + "/alpha-a1-"},
		"a2": {hostNext, hpTrees + "/alpha-a2-"},
	} {
		spec := h.startSpec(AgentName(id, 1))
		if spec.Host != want.host || !strings.HasPrefix(spec.Worktree, want.tree) {
			t.Errorf("run of %s on %s in %q, want on %s in %s...", id, spec.Host, spec.Worktree, want.host, want.tree)
		}
		step := "prepare " + spec.Worktree + " on " + want.host
		if got := h.wt.touched(); !slices.Contains(got, step) {
			t.Errorf("worktree steps %q, want %q", got, step)
		}
		if !strings.Contains(spec.Prompt, map[string]string{hostFar: pathAlpha, hostNext: hpClone}[want.host]) {
			t.Errorf("prompt of %s does not name the clone of %s:\n%s", id, want.host, spec.Prompt)
		}
	}
}

// see SCENARIOS LD-21, WI-3: fanind reads instructions_file in its own clone, also for a task on a host whose clone is
// somewhere else.
func TestLD21TheInstructionsFileIsReadInTheControlHostsClone(t *testing.T) {
	const file, rules = "RULES.md", "never skip the linter"
	clone := t.TempDir()
	if err := os.WriteFile(filepath.Join(clone, file), []byte(rules+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp(), func(p *config.Project) {
		p.Path, p.InstructionsFile = clone, file
		p.HostPaths = map[string]config.HostDirs{hostNext: {Path: hpClone, WorktreeDir: hpTrees}}
	})
	h.start()
	h.startOwner("a1")
	h.startOwner("a2")
	for id, host := range map[model.TaskID]string{"a1": hostFar, "a2": hostNext} {
		spec := h.startSpec(AgentName(id, 1))
		if spec.Host != host || !strings.Contains(spec.Prompt, rules) {
			t.Errorf("LD-21: run of %s on %s, want on %s with the rules of %s in its prompt:\n%s", id, spec.Host, host, file,
				spec.Prompt)
		}
	}
}

// see SCENARIOS LD-21, SW-18: the sweep of this host reads the worktree dir of the entry of local.
func TestLD21TheSweepReadsTheControlHostsWorktreeDir(t *testing.T) {
	dir := t.TempDir()
	done := filepath.Join(dir, "alpha-a5-done")
	if err := os.Mkdir(done, 0o750); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, testConfig())
	h.addTask(model.Task{ID: "a5", State: model.TaskDone})
	p := h.cfg.Projects[0]
	p.Host, p.Hosts = hostFar, []string{hostFar, config.HostLocal}
	p.HostPaths = map[string]config.HostDirs{config.HostLocal: {Path: hpClone, WorktreeDir: dir},
		hostFar: {WorktreeDir: hpTrees}}
	h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.PlaceTask(ctx, "a5", config.HostLocal) })
	s := &Scheduler{d: Deps{Worktrees: h.wt, Store: h.st, Log: slog.New(slog.DiscardHandler)},
		projects: []config.Project{p}}
	s.sweepTrees(t.Context())
	if diff := cmp.Diff([]string{done}, h.wt.removedAll()); diff != "" {
		t.Errorf("removed (-want +got):\n%s", diff)
	}
}
