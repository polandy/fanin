package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/prclose"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/runtime/opencode"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/triage"
	"github.com/polandy/fanin/internal/worktree"
)

// errNoMirror is a remote project the forges have no mirror for.
var errNoMirror = errors.New("forge: no mirror for the remote project")

// startSched runs the scheduler and its owner delivery for loop: fanin projects; its error stops fanind (AW-9, OA-1).
// The returned parts are what a config reload hands the new config to; without a loop: fanin project there is
// no scheduler and parts.sched is nil (CR-10).
func startSched(ctx context.Context, live *config.Live, st *store.Store,
	notifier notify.Notifier, svc *owner.Service, ms sched.Milestones, loop *metrics.Loop, timings *metrics.Timings,
	log *slog.Logger, d deps) (reloadParts, func(), error) {
	cfg := live.Current()
	feeder, warn, err := newFeeder(log, d)
	if err != nil {
		return reloadParts{}, nil, err
	}
	if len(fanin(cfg)) == 0 {
		return reloadParts{}, tickWatchdog(ctx, feeder, warn, d.loops), nil
	}
	sd, fg, err := schedDepsForges(live, st, notifier, log, d)
	if err != nil {
		return reloadParts{}, nil, err
	}
	svc.SetDeliverer(sched.OwnerDelivery{Store: st, Runtime: sd.Runtime, Log: log})
	sd.Owner = svc
	sd.Milestones = ms
	sd.Stats = loop
	sd.Timings = timings
	sd.Beat = func() {
		if err := feeder.Feed(); err != nil {
			warn(err)
		}
	}
	s, err := sched.New(sd)
	if err != nil {
		return reloadParts{}, nil, err
	}
	// The loop outlives the stop signal: it drains and ends on its own (SCENARIOS RP-17).
	loopCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	done := d.loops.GoErr(loopCtx, loopScheduler, func(c context.Context) error {
		if err := s.Run(c); err != nil {
			return fmt.Errorf("%w: %w; fix the store, then start fanind again", errSchedStopped, err)
		}
		return nil
	})
	closer := prclose.New(st, fg, log)
	svc.SetEnded(func(ctx context.Context, project string) {
		if p, ok := live.Current().Project(project); ok && p.Loop == config.LoopFanin {
			closer.AfterEnd(ctx, p)
		}
	})
	d.loops.Go(loopCtx, loopPRClose, func(c context.Context) {
		closer.Run(c, d.clock, func() []config.Project { return faninProjects(live.Current()) })
	})
	log.Info("fanind: scheduler running", "projects", s.Projects())
	return reloadParts{sched: s, forges: fg, loopDone: done, screens: liveScreens{rt: sd.Runtime}}, func() {
		stop()
		<-done
	}, nil
}

// liveScreens reads a running worker's screen through the scheduler's worker runtime, for the live view (AC-20).
type liveScreens struct{ rt runtime.WorkerRuntime }

// Screen reads run's screen with the pane read the runtime's observe takes.
func (l liveScreens) Screen(ctx context.Context, project string, run model.Run) (string, error) {
	text, err := runtime.ScreenOf(ctx, l.rt, runtime.HandleOf(project, run))
	if err != nil {
		return "", fmt.Errorf("read the screen of run %s: %w", run.ID, err)
	}
	return text, nil
}

// schedDeps are the scheduler's collaborators; the forges of the loop: fanin projects read the PR gates and the
// base CI, and fanin's review posts fanin/review on a PR head with green CI.
func schedDeps(cfg config.Config, st *store.Store, notifier notify.Notifier, log *slog.Logger,
	d deps) (sched.Deps, error) {
	sd, _, err := schedDepsForges(cfg, st, notifier, log, d)
	return sd, err
}

// schedDepsForges is schedDeps with the forges a reload hands the new project set to.
func schedDepsForges(live config.Source, st *store.Store, notifier notify.Notifier, log *slog.Logger,
	d deps) (sched.Deps, *forges, error) {
	cfg := live.Current()
	workers := d.workers
	if workers == nil {
		workers = func(cfg config.Config, log *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
			return realWorkers(cfg, d.clock, log, d.secrets, st)
		}
	}
	runner := d.runner
	var forgeOpts []github.Option
	if runner == nil {
		runner = exec.Runner{Secrets: d.secrets}
		forgeOpts = append(forgeOpts, github.WithBudgetWatch(), github.WithLimiter(d.forgeLimiter),
			github.WithSecondaryRetries(cfg.ForgeCalls.SecondaryRetries), github.WithReadCache(cfg.ForgeCalls.PRViewTTL.Std()))
	}
	fg, err := newForges(cfg, runner, d.getenv, os.ReadFile, d.clock, log, forgeOpts...)
	if err != nil {
		return sched.Deps{}, nil, err
	}
	fg.live = live
	fg.book = d.book
	fg.reservations = st
	fg.learns = st
	state := filepath.Join(filepath.Dir(cfg.Store), StateDir)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return sched.Deps{}, nil, fmt.Errorf("make the state directory %s: %w; make it writable or move the store", state, err)
	}
	fg.texts = review.Texts(filepath.Join(state, reviewTextsDir))
	fg.mirrorDir = func(p config.Project) string { return mirror.Path(state, cfg.HostOf(p), p.Name) }
	rt, pk := workers(cfg, log)
	if d.workers == nil {
		pk = pick.NewChooser(pickReads{forges: fg, runner: runner}, pk, log)
	}
	remotes := remoteHosts(cfg, runner)
	hosts := hostRunners(live, runner)
	dirs := controlDirs{live: live, bases: newBaseTrees(fg, runner, log)}
	feed := newMirrorFeed(live, runner, fg.mirrorDir)
	fg.feed = feed
	hg := newHostGit(live, st, fg)
	fg.trees = hg
	trees := hostTrees{Maker: worktree.NewHosted(runner, hosts), forges: fg}
	files := sched.Files{Dir: filepath.Join(filepath.Dir(cfg.Store), RunsDir), DaemonURL: "http://" + cfg.Listen,
		Kinds: cfg.WorkerKinds, Remotes: remotes}
	sk := hostSkills{skillProvisioner: skillProvisioner{runner: runner}, live: live, owner: hg.owner, files: files}
	temp := runTempOf(cfg, d)
	reviewer := newReviews(fg, runner, d.clock, log, st, sched.Remover{Trees: trees, Store: st, Hosts: d.hosts})
	reviewer.temp = temp
	verifier := newVerifyRuns(fg, runner, st, filepath.Join(filepath.Dir(cfg.Store), RunsDir))
	verifier.temp = temp
	rm := sched.Remover{Trees: trees, Store: st, Hosts: d.hosts}
	own := &sched.OwnRepos{Runner: runner, Base: fg, PRs: fg, Dir: filepath.Join(state, sched.OwnReposDir)}
	sd := sched.Deps{Config: cfg, Store: st, Runtime: rt, Picker: controlPicker{Picker: pk, dirs: dirs}, Clock: d.clock, Log: log,
		Unpushed: sched.GitUnpushed{Runner: hg}, Notify: notifier, Gates: fg, Opener: fg, BaseCI: fg, CIFixes: fg, FailLog: fg, MainTests: sched.CIMainTests{CI: fg, Logs: fg}, ReviewText: fg,
		Merger: fg, Cleaner: hostCleaner{git: hg, forge: fg, rm: rm}, WipBranches: fg, Hook: hook.New(st, runner, d.clock, log), PreGo: controlPreGo{PreGoCheck: hook.NewPreGo(runner), dirs: dirs}, StateDir: state,
		Drain: d.drain, Quota: d.quota, Usage: sched.CommandUsage{Runner: runner},
		Worktrees: trees, Reap: d.reap, Hosts: d.hosts,
		Loads: loadWatch(d.loads), Skills: sk, Legacy: sk, Installer: sched.CommandInstaller{Runner: hg},
		Branches: sched.GitBranchWork{Runner: hg, Own: own}, PRs: fg,
		Reviewer:    reviewer,
		Decisions:   report.Bound(prDescriptions{cfg: live, st: st, forges: fg}, d.clock),
		Temp:        temp,
		Verifier:    verifier,
		Arbiter:     newArbiters(runner, st, dirs),
		OCDeliver:   ocDelivery{forges: fg, cfg: cfg.Forges, runner: runner},
		OCReview:    ocReviews{st: st, forges: fg, runner: runner},
		Scopes:      fg,
		Outages:     fg,
		CIRuns:      fg,
		Bots:        fg,
		Clashes:     freshClashes{fg},
		BaseSync:    fg,
		Hygiene:     fg,
		Planner:     controlPlanner{Planner: plan.New(headless.New(exec.Runner{Clock: d.clock, Secrets: d.secrets}), 0).WithRepo(plan.GitRepo{Runner: runner}), dirs: dirs},
		Triage:      controlTriager{Triager: triage.New(headless.New(exec.Runner{Clock: d.clock, Secrets: d.secrets}), cfg.Picker.Model, 0), dirs: dirs},
		Files:       files,
		HostCores:   hostCores(d.hosts.Load, goruntime.NumCPU()),
		HostMirror:  hostMirror(live, state),
		BaseFeed:    feed,
		RemoteHosts: wiredHosts(remotes)}
	if d.loads != nil {
		sd.HostPlatform, d.loads.d.Notify = d.loads.Platform, notifier
	}
	if d.checks != nil {
		sd.HostCheck, sd.HostChanged = d.checks.Result, d.checks.changed
	}
	return sd, fg, nil
}

// realWorkers switches per project between the herdr runtime behind the opencode sandbox and hc, and the headless
// picker; acks reads the beats that acknowledge fanin's messages (SCENARIOS AW-62).
func realWorkers(cfg config.Config, clk clock.Clock, log *slog.Logger, secrets []string,
	acks runtime.Acks) (runtime.WorkerRuntime, sched.Picker) {
	oc := opencode.DefaultConfig()
	oc.ShimDir = filepath.Join(filepath.Dir(cfg.Store), OCShimDir)
	hd := herdr.DefaultConfig()
	hd.Acks = acks
	hd.ShimDir = filepath.Join(filepath.Dir(cfg.Store), ClaudeShimDir)
	hcc := hc.DefaultConfig()
	hcc.Acks = acks
	hcc.LocalRunDir = runtail.RunsDir(cfg.Store)
	return runtime.Switch{
			runtime.RuntimeHerdr: opencode.New(herdr.New(exec.Runner{Secrets: secrets}, clk, log, hd), exec.Runner{Secrets: secrets}, oc),
			runtime.RuntimeHC:    hc.New(exec.Runner{Secrets: secrets}, exec.Streamer{Log: log, Secrets: secrets}, clk, log, hcc),
		},
		pick.New(headless.New(exec.Runner{Clock: clk, Secrets: secrets}), pick.Config{Model: cfg.Picker.Model})
}

// faninProjects are the loop: fanin projects of cfg.
func faninProjects(cfg config.Config) []config.Project {
	var out []config.Project
	for _, p := range cfg.Projects {
		if p.Loop == config.LoopFanin {
			out = append(out, p)
		}
	}
	return out
}
