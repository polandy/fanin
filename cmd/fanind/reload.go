package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/reload"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// reloadParts are the consumers a config reload hands the new config to besides the live source: the scheduler,
// nil when fanind runs without one (CR-10), and the forge resolver of its projects.
type reloadParts struct {
	sched  *sched.Scheduler
	forges *forges
	// loopDone is closed once the scheduler loop has ended; nil without a scheduler.
	loopDone <-chan struct{}
	// screens reads a running worker's screen for the live view; nil without a scheduler.
	screens api.LiveScreens
	// workers sends text into a worker's pane; nil without a scheduler.
	workers runtime.WorkerRuntime
}

// newReloader builds the reload service of fanind over dir (SCENARIOS CR-1 to CR-10).
func newReloader(dir string, live *config.Live, st *store.Store, parts reloadParts, log *slog.Logger) *reload.Service {
	svc := &reload.Service{Dir: dir, Live: live, Store: st, Log: log,
		Applied: func(ctx context.Context, next config.Config) error { return recordCapacity(ctx, st, next, log) }}
	if parts.sched != nil {
		svc.Sched = parts.sched
		svc.Hooks = []reload.Hook{parts.forges}
	}
	return svc
}

// reloadCommand answers the owner API's reload with the one-line detail (CR-1, CR-9).
type reloadCommand struct {
	svc *reload.Service
}

var _ api.Reloader = reloadCommand{}

// Reload runs the reload and returns its detail; the error keeps the reload sentinels for the route's status.
func (r reloadCommand) Reload(ctx context.Context) (string, error) {
	res, err := r.svc.Reload(ctx)
	return res.Detail(), err
}

// startHangups reloads the config on every signal of hangups until ctx ends; the returned stop waits for a reload
// in flight (CR-9). A nil channel starts nothing.
func startHangups(ctx context.Context, hangups <-chan os.Signal, svc *reload.Service, log *slog.Logger,
	lp *loops) func() {
	if hangups == nil {
		return func() {}
	}
	done := lp.Go(ctx, loopHangups, func(c context.Context) {
		for {
			select {
			case <-c.Done():
				return
			case sig := <-hangups:
				res, err := svc.Reload(c)
				if err != nil {
					log.ErrorContext(c, "fanind: config reload on signal failed", "signal", sig.String(), "err", err)
					continue
				}
				log.InfoContext(c, "fanind: config reloaded on signal", "signal", sig.String(), "detail", res.Detail())
			}
		}
	})
	return func() { <-done }
}

// projectsOf lists the project names of the current config (CR-8).
func projectsOf(src config.Source) func() []string {
	return func() []string { return src.Current().ProjectNames() }
}

// closesPRsOf answers whether a cancel in project closes the task's PR: only loop: fanin projects (SCENARIOS PC-1).
func closesPRsOf(src config.Source) func(string) bool {
	return func(project string) bool {
		p, ok := src.Current().Project(project)
		return ok && p.Loop == config.LoopFanin
	}
}

// statsTargetsOf answers the current config's stats targets, so a live reload changes what the stats API judges.
func statsTargetsOf(src config.Source) func() model.Targets {
	return func() model.Targets { return src.Current().StatsTargets() }
}

// statsCostOf answers the current config's prices and subscription for the stats cost answer (SCENARIOS SF-56).
func statsCostOf(src config.Source) func() model.CostConfig {
	return func() model.CostConfig { return src.Current().CostConfig() }
}

// usageOf is the API's usage source: the scheduler's last readings, nil without a scheduler (SCENARIOS SF-58).
func usageOf(s *sched.Scheduler) func() []model.UsageReading {
	if s == nil {
		return nil
	}
	return s.UsageReadings
}

// prometheusOn answers whether the current config serves GET /metrics, so a live reload switches it.
func prometheusOn(src config.Source) func() bool {
	return func() bool { return src.Current().Metrics.Prometheus.Enabled }
}

// placementOf lists the placement of the current config's projects (UI-9, CR-8).
func placementOf(src config.Source) func() []api.ProjectPlacement {
	return func() []api.ProjectPlacement { return placement(src.Current()) }
}

// queuesOf is the API's queue source: the scheduler's published queues, nil without a scheduler.
func queuesOf(s *sched.Scheduler) func() []model.ProjectQueue {
	if s == nil {
		return nil
	}
	return s.Queues
}

// mainChecksOf reads the main head and checks of the current config's self-deploy project; without one it
// answers api.ErrSelfDeployOff (SCENARIOS DP-20).
func mainChecksOf(src config.Source, f *forges) api.MainChecker {
	return func(ctx context.Context) (string, forge.BranchHead, error) {
		sd := src.Current().SelfDeploy
		if sd == nil {
			return "", forge.BranchHead{}, api.ErrSelfDeployOff
		}
		p, ok := src.Current().Project(sd.Project)
		if !ok {
			return sd.Project, forge.BranchHead{}, fmt.Errorf("self_deploy.project %q is not a configured project; fix fanin.yaml", sd.Project)
		}
		head, err := f.BaseChecks(ctx, p)
		return sd.Project, head, err
	}
}
