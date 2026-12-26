package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
)

const (
	hpClone = "/data/alpha"
	hpTrees = "/data/trees"
)

// hpConfig is one project on this host and a worker host, which has its own clone and worktree dir.
func hpConfig() config.Config {
	cfg := hgConfig()
	cfg.Projects = []config.Project{{Name: hgLocal, Path: hgLocalDir, Base: baseBranch, Host: config.HostLocal,
		Hosts: []string{config.HostLocal, hgHost}, Loop: config.LoopFanin,
		HostPaths: map[string]config.HostDirs{hgHost: {Path: hpClone, WorktreeDir: hpTrees}}}}
	return cfg
}

// see SCENARIOS LD-21, LD-14: a path below a host entry's clone or worktree dir names no host either.
func TestLD21PathsOfAHostEntryNameNoHost(t *testing.T) {
	noOwner := func(context.Context, string) (config.Project, bool, error) { return config.Project{}, false, nil }
	for _, dir := range []string{hpClone, hpClone + "/docs", hpTrees + "/alpha-9-gone", hgLocalDir} {
		if _, ok, err := hostAt(t.Context(), hpConfig(), noOwner, dir); ok || !errors.Is(err, sched.ErrTreeHost) {
			t.Errorf("host of %s = %t, %v; want ErrTreeHost", dir, ok, err)
		}
	}
}

// see SCENARIOS LD-21, LD-5: each host is asked for the disk of its own worktree dir.
func TestLD21EachHostIsAskedForItsOwnDisks(t *testing.T) {
	cfg := hpConfig()
	if diff := cmp.Diff([]string{hpTrees, cfg.Hosts[hgHost].Workdir}, hostDisks(cfg, hgHost)); diff != "" {
		t.Errorf("disks (-want +got):\n%s", diff)
	}
}

// see SCENARIOS LD-21, LD-14: what fanind reads for itself is the control host's clone, whatever host the task is on.
func TestLD21FanindReadsTheControlHostsClone(t *testing.T) {
	cfg := hpConfig()
	bound := cfg.Projects[0].OnHost(hgHost)
	fg := &forges{live: cfg}
	for name, read := range map[string]func() (config.Project, error){
		"home":    func() (config.Project, error) { return fg.home(bound), nil },
		"control": func() (config.Project, error) { return fg.control(bound) },
	} {
		got, err := read()
		if err != nil || got.Path != hgLocalDir || got.WorktreeDir != "" || got.Host != config.HostLocal {
			t.Errorf("%s = %s, %q on %s, %v; want the clone here", name, got.Path, got.WorktreeDir, got.Host, err)
		}
	}
	c := controlDirs{live: cfg, bases: newBaseTrees(&forges{}, &treeGit{}, slog.New(slog.DiscardHandler))}
	probe, errs := runHeadless(t, c, hgLocal, bound.Path)
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{hgLocalDir, hgLocalDir, hgLocalDir, hgLocalDir}, probe.dirs); diff != "" {
		t.Errorf("headless runs (-want +got):\n%s", diff)
	}
}

// see SCENARIOS LD-21, GT-11: the CI mirror of a task on another host runs in the clone here.
func TestLD21TheMirrorRunsInTheControlHostsClone(t *testing.T) {
	p := mirrorProject()
	here := p.Path
	p.HostPaths = map[string]config.HostDirs{hgHost: {Path: hpClone, WorktreeDir: hpTrees}}
	m := &mirrorFake{}
	mr := newMirrorRuns(m, slog.Default()).For(p.OnHost(hgHost))
	if _, err := mr.Run(t.Context(), mirrorRepo, 7, mirrorHead); err != nil {
		t.Fatal(err)
	}
	got, ok := mr.(mirrorRun)
	if !ok || got.p.Path != here || got.p.WorktreeDir != p.WorktreeDir {
		t.Errorf("mirror in %s, %q; want %s", got.p.Path, got.p.WorktreeDir, here)
	}
}

// see SCENARIOS LD-21, RH-38: the mirror of a project whose home is remote stays its clone here.
func TestLD21TheMirrorCloneIgnoresHostEntries(t *testing.T) {
	cfg := hpConfig()
	p := &cfg.Projects[0]
	p.Host, p.Hosts = hgHost, []string{hgHost}
	mirror := t.TempDir()
	fg := &forges{live: cfg, mirrorDir: func(config.Project) string { return mirror }}
	got, err := fg.control(*p)
	if err != nil || got.OnHost(config.HostLocal).Path != mirror {
		t.Errorf("control = %s, %v; want %s on every binding", got.OnHost(config.HostLocal).Path, err, mirror)
	}
}

// see SCENARIOS LD-21, SC-2: the scope of a task on another host reads the files of the clone here.
func TestLD21TheScopeReadsTheControlHostsClone(t *testing.T) {
	cfg := hpConfig()
	here := t.TempDir()
	cfg.Projects[0].Path = here
	if err := os.WriteFile(filepath.Join(here, "go.mod"), []byte("module alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fg := &forges{live: cfg}
	facts, err := fg.scopeFacts(t.Context(), cfg.Projects[0].OnHost(hgHost), model.Task{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := facts.Read("go.mod"); err != nil || string(got) != "module alpha\n" {
		t.Errorf("read = %q, %v; want the file of %s", got, err, here)
	}
}
