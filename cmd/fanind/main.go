// Command fanind is the fanin daemon: it loads the config, opens the store and serves the HTTP API until it is
// stopped (spec in docs/dev/spec/daemon.md).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/dbsize"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/eventrate"
	"github.com/polandy/fanin/internal/fleet"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/shadow"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/version"
	"github.com/polandy/fanin/internal/watchdog"
)

// envConfig is the fallback of --config.
const envConfig = "FANIN_CONFIG"

// envShadow is the fallback of --shadow.
const envShadow = "FANIN_SHADOW"

// ShutdownGrace is how long open requests get to finish once fanind is stopped.
const ShutdownGrace = 10 * time.Second

// IdleTimeout is how long a keep-alive connection may wait for its next request; event streams are never idle.
const IdleTimeout = 2 * time.Minute

// newHTTPServer is the API server: header and idle timeouts, and requests that end with reqCtx.
func newHTTPServer(h http.Handler, baseContext func(net.Listener) context.Context) *http.Server {
	return &http.Server{Handler: h, BaseContext: baseContext, ReadHeaderTimeout: ShutdownGrace, IdleTimeout: IdleTimeout}
}

// The start-up errors.
var (
	errUsage        = errors.New("fanind: usage")
	errNoConfig     = errors.New("fanind: no config")
	errNoOwnerToken = errors.New("fanind: no owner token")
	errListen       = errors.New("fanind: cannot listen")
	errSchedStopped = errors.New("fanind: scheduler stopped")
)

// deps are the seams of run; main passes the real ones.
type deps struct {
	getenv func(string) string
	logOut io.Writer
	clock  clock.Clock
	// ready is called with the bound address once the API accepts connections.
	ready func(addr string)
	// probe replaces the shadow importer's flock check when set.
	probe shadow.Probe
	// workers replaces the scheduler's worker runtime and picker when set.
	workers func(config.Config, *slog.Logger) (runtime.WorkerRuntime, sched.Picker)
	// runner replaces the runner of gh and git for the forges, and of the hooks, when set.
	runner runtime.Runner
	// notifySend replaces the datagram to the service manager's notify socket when set.
	notifySend watchdog.Send
	// hangups delivers the SIGHUPs that reload the config; nil means none (CR-9).
	hangups <-chan os.Signal
	// secrets are the variable names no child process gets; serveDaemon sets them from the config (SP-25).
	secrets []string
	// drain is the drain switch the scheduler and the API share; serveDaemon sets it (SCENARIOS RP-16 to RP-20).
	drain *drain.State
	// quota is the model quota backoff the loop keeps and status reads (SCENARIOS GH-69).
	quota *quota.Backoff
	reap  *sched.ReapTrigger // asks the scheduler for a reaper pass; serveDaemon sets it (SCENARIOS SW-16)
	// hosts is the health of the remote worker hosts; serveDaemon sets it (SCENARIOS RH-28).
	hosts *hosthealth.Monitor
	// loops starts the long-lived loops whose panic stops fanind; serveDaemon sets it (SCENARIOS FP-17 to FP-19).
	loops        *loops
	checks       *hostChecks    // the host_check results; serveDaemon sets it (LD-16)
	loads        *hostLoads     // the load of every worker host; serveDaemon sets it (LD-9)
	book         *verify.Book   // verify outcomes the forges post per head; serveDaemon sets it (GT-14)
	verifyStop   chan struct{}  // closed after the drain: kills the verify steps still running (AW-69)
	tempBase     string         // the temp directory of the runs' root; main sets it, empty keeps no run directories (SP-39)
	forgeLimiter *forge.Limiter // the one limiter of every gh call of the process; serveDaemon sets it (GH-98)
}

// RunsDir is the directory next to the store that holds the per-run files (MCP config, pane tail).
const RunsDir = runtail.RunsDirName

// StateDir is the directory next to the store where the post-merge hooks run and the pre-go checks keep their
// worktrees.
const StateDir = config.StateDirName

// OCShimDir is the directory next to the store that holds the opencode launcher shim.
const OCShimDir = "oc-bin"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	err := run(ctx, os.Args[1:], deps{getenv: os.Getenv, logOut: os.Stderr, clock: clock.Real{}, ready: func(string) {}, hangups: hup, tempBase: os.TempDir()})
	signal.Stop(hup)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run serves until ctx ends or the scheduler stops on an error; a stop by ctx is a clean exit, never a task
// failure.
func run(ctx context.Context, args []string, d deps) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	err := serveDaemon(ctx, cancel, args, d)
	if cause := context.Cause(ctx); errors.Is(cause, errSchedStopped) || errors.Is(cause, errLoopPanic) {
		return cause
	}
	return err
}

// serveDaemon is run with the cancel that a stopped scheduler or a panicking loop calls with its error.
func serveDaemon(ctx context.Context, cancel context.CancelCauseFunc, args []string, d deps) error {
	fs := flag.NewFlagSet("fanind", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgPath := fs.String("config", d.getenv(envConfig), "path to the config directory ($"+envConfig+")")
	shadowDir := fs.String("shadow", d.getenv(envShadow), "bash state directory to import ($"+envShadow+")")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w; usage: fanind [--config DIR] [--shadow DIR]", errUsage, err)
	}
	if *cfgPath == "" {
		return fmt.Errorf("%w: set --config or $%s to the config directory", errNoConfig, envConfig)
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	live := config.NewLive(cfg)
	log := cfg.Logger(d.logOut)
	d.secrets, d.drain, d.quota = childSecrets(cfg), drain.New().WithLog(log), &quota.Backoff{}
	d.reap, d.book, d.forgeLimiter = sched.NewReapTrigger(), verify.NewBook(), newForgeLimiter(cfg, d.clock)
	d.verifyStop = make(chan struct{})
	d.loops, d.checks = newLoops(cancel, log), hostChecksOf(live, log, &d)
	token := d.getenv(cfg.OwnerTokenEnv)
	if token == "" {
		return fmt.Errorf("%w: $%s is empty; export the owner token there (owner_token_env in fanin.yaml of %s)",
			errNoOwnerToken, cfg.OwnerTokenEnv, *cfgPath)
	}
	queueToken := ""
	if cfg.QueueTokenEnv != "" {
		queueToken = d.getenv(cfg.QueueTokenEnv)
	}
	confirmToken := envValue(d.getenv, cfg.OwnerConfirmTokenEnv)
	st, err := store.Open(ctx, cfg.Store, d.clock, store.WithTailKeeper(runtail.Keeper(runtail.RunsDir(cfg.Store))), store.WithCost(func() model.CostTable { return live.Current().CostTable() }))
	if err != nil {
		return fmt.Errorf("fanind: open the store %s: %w", cfg.Store, err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			log.Error("fanind: close the store", "err", err)
		}
	}()
	d.loads, err = newHostLoads(ctx, hostLoadDeps{Config: live, Store: st, Clock: d.clock, Reader: hostload.Host(), Log: log})
	if err != nil {
		return err
	}
	d.hosts = newHostHealth(cfg, st, log, d)
	if err := backfillCost(ctx, st, log); err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	if err := recordCapacity(ctx, st, cfg, log); err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	if err := recordRelease(ctx, st, version.Version, version.CommitID(), log); err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	if err := startStats(ctx, st, d.clock, log, d.loops, nil); err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	host, err := os.Hostname()
	if err != nil {
		log.Warn("fanind: hostname unreadable; notes are prefixed with local", "err", err)
		host = config.HostLocal
	}
	notifier, err := notify.New(cfg.Notify, exec.Runner{Secrets: d.secrets}, host, log, notify.WithGetenv(d.getenv), notify.WithClock(d.clock))
	if err != nil {
		return fmt.Errorf("fanind: %w; fix the notify keys in fanin.yaml of %s", err, *cfgPath)
	}
	if err := startNtfy(ctx, notifier, st, log, d); err != nil {
		return err
	}
	d.loops.Go(ctx, loopEventRate, eventrate.New(st, notifier, d.clock, cfg.EventRate, log).Run)
	sizeWatch := dbsize.New(st, notifier, d.clock, cfg.StoreBudget, log)
	d.loops.Go(ctx, loopDBSize, sizeWatch.Run)
	svc := owner.New(st, owner.NoDeliverer{}, log)
	svc.SetNotifier(notify.Questions{N: notifier})
	svc.SetLaneCheck(laneCheck(live))
	svc.SetGuardPaths(func(project string) []string {
		if p, ok := live.Current().Project(project); ok && p.Quality != nil {
			return p.Quality.GuardPaths
		}
		return nil
	})
	if err := takeOverAutoAnswer(ctx, svc, cfg, log); err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	ms := milestone.New(live, st, svc, d.clock)
	svc.SetMilestones(ms)
	loop, timings := &metrics.Loop{}, metrics.NewTimings()
	st.SetObserver(timings)
	parts, stopSched, err := startSched(ctx, live, st, notifier, svc, ms, loop, timings, log, d)
	if err != nil {
		return fmt.Errorf("fanind: %w; fix the project files or forges.yaml of %s", err, *cfgPath)
	}
	defer stopSched()
	reloader := newReloader(cfg.Dir, live, st, parts, log)
	reloader.Hooks = append(reloader.Hooks, movedKeyNotes{log})
	defer startHangups(ctx, d.hangups, reloader, log, d.loops)()
	if *shadowDir != "" {
		stop, err := startShadow(ctx, *shadowDir, cfg, st, log, d)
		if err != nil {
			return err
		}
		defer stop()
	}
	in := intake.New(live, st).WithTracked(trackedFiles(parts.forges, intake.GitProbe{Runner: exec.Runner{Secrets: d.secrets}}.TrackedFiles))
	svc.SetFollowUps(followUps{in: in})
	hooks, stopIntake, err := startIntake(ctx, cfg, st, in, log, d)
	if err != nil {
		return err
	}
	defer stopIntake()
	if parts.sched != nil {
		hooks.UseHeads(parts.sched)
	}
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	vinit, err := newVerifyInit(live, st, d, in)
	if err != nil {
		return err
	}
	if err := startVerifyMaintain(ctx, live, st, d, in, parts.forges, log); err != nil {
		return err
	}
	vviews, err := newVerifyViews(live, st, d)
	if err != nil {
		return err
	}
	reports := report.New(st, d.clock, log)
	reports.RefuseCommits(commitKinds(live))
	reports.CheckDescriptions(prDescriptions{cfg: live, st: st, forges: parts.forges})
	defer startResultWatch(ctx, cfg.Store, st, reports, log, d)()
	defer startSelfDeploy(ctx, cfg, st, log, d)()
	verifier, err := newVerifier(live, reports, st, log, d)
	if err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	gd := d
	if parts.forges != nil {
		gd.runner = parts.forges.treeRunner()
	}
	if err := errors.Join(useGuard(live, reports, verifier, st, parts.forges, log, gd), usePermissions(live, reports, st, svc, log)); err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	workers, err := workerServices(live, reports, svc, st, parts.forges, runnerOf(d), verifier, log)
	if err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	proxy, err := trustedProxy(cfg, d.getenv)
	if err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	oidc, err := oidcOf(cfg)
	if err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	streams := &metrics.Streams{}
	h, err := api.New(api.Config{Source: st.Reader(), OwnerToken: token, QueueToken: queueToken, ConfirmToken: confirmToken, Clock: d.clock, Logger: log, Registry: reg,
		Projects: projectsOf(live), ConfigGeneration: live.Generation, Kinds: runKinds(live), ProjectInfo: projectInfo(live), Placement: placementOf(live), HostLoads: hostLoadsOf(d.loads), Fleet: fleet.New(fleet.Deps{Config: live, Runner: runnerOf(d), Clock: d.clock, Managed: managedAgents(st), Health: d.hosts.Health, Log: log}), Owner: svc, Intake: in, Milestones: ms,
		VerifyInit: vinit, VerifyViews: vviews, Webhooks: hooks, Reports: reports, Reload: reloadCommand{svc: reloader},
		Verify: verifier, Ask: workers.ask, Decide: workers.decide, Reserve: workers.reserve, PRImages: workers.prImages, Push: workers.push, Decisions: svc, Stats: statsRebuilder{st: st},
		StatsRead: st, CacheLoss: newCacheLossReader(st, live), AfterWindows: st, Learn: st, Causes: st, Lessons: st, Formal: st, FormalCoverage: formalCoverage{cfg: live, runner: runnerOf(d)}, StatsMarkers: st, StatsTargets: statsTargetsOf(live), StatsCost: statsCostOf(live), UsageReadings: usageOf(parts.sched), Metrics: metrics.Gate(prometheusOn(live), metrics.Handler(st, log, metrics.WithLoop(loop, d.clock), metrics.WithFacts(st), metrics.WithSuppressed(st.SuppressedCounts), metrics.WithDBSize(sizeWatch.Last), metrics.WithStreams(streams), metrics.WithHosts(d.loads.Metrics), metrics.WithTimings(timings))), ForgeTokens: forgeTokens(cfg, d.getenv), StoreProblems: sizeWatch.Problems, LoopProblems: d.loops.Problems,
		MaxStreams: cfg.API.MaxStreams, StreamWriteTimeout: cfg.API.StreamWriteTimeout.Std(), Streams: streams,
		Screens: parts.screens, MaxLiveViewers: cfg.API.LiveViewers,
		PRLinks: prLinks(live), ForgeLinks: forgeLinks(live, parts.forges.repo), MainChecks: mainChecksOf(live, parts.forges), TrustedProxy: proxy, OIDC: oidc, Queue: queuesOf(parts.sched), Drain: d.drain, Reap: d.reap, ForgeLimits: parts.forges.rateLimits, ModelLimits: d.modelLimits, Archive: archiveOpener(st, cfg.Store),
		RunsDir: filepath.Join(filepath.Dir(cfg.Store), RunsDir), StateDir: filepath.Join(filepath.Dir(cfg.Store), StateDir)})
	if err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("%w: listen %q: %w; set listen in fanin.yaml of %s to a free host:port", errListen, cfg.Listen, err, *cfgPath)
	}
	tunnels := startTunnels(ctx, cfg, ln.Addr().String(), log, d)
	defer tunnels.Stop()
	d.hosts.Start(ctx, tunnels)
	defer d.hosts.Stop()
	defer startHostLoops(ctx, d)()
	return serve(ctx, ln, h, log, d, func() { drainDaemon(live, parts.loopDone, log, d); close(d.verifyStop); d.hosts.Stop(); tunnels.Stop() })
}

// takeOverAutoAnswer logs the moved keys of cfg and hands the auto_answer entries to the owner service, which takes
// them over once. An invalid value is logged and the start goes on (AU-22).
func takeOverAutoAnswer(ctx context.Context, svc *owner.Service, cfg config.Config, log *slog.Logger) error {
	movedKeyNotes{log}.Apply(cfg)
	var entries []owner.AutoAnswerEntry
	for _, p := range cfg.Projects {
		if p.AutoAnswer != nil {
			entries = append(entries, owner.AutoAnswerEntry{Project: p.Name, Value: p.AutoAnswer.Value})
		}
	}
	err := svc.TakeOverAutoAnswer(ctx, entries)
	if errors.Is(err, owner.ErrInvalidSetting) {
		log.ErrorContext(ctx, "fanind: auto_answer not taken over", "err", err)
		return nil
	}
	return err
}

// movedKeyNotes says which written keys have no effect, at the start and at each reload.
type movedKeyNotes struct{ log *slog.Logger }

// Check accepts every config: a moved key refuses nothing.
func (movedKeyNotes) Check(config.Config) error { return nil }

// Apply logs one warning per moved key.
func (n movedKeyNotes) Apply(c config.Config) {
	for _, w := range c.MovedKeys() {
		n.log.Warn("fanind: " + w)
	}
}

// newVerifier runs the verify steps of fanin_verify through d's runner, one heavy step per host (AW-17, AW-19).
func newVerifier(cfg config.Source, reports *report.Service, st *store.Store, log *slog.Logger, d deps) (*verify.Service, error) {
	return verify.New(verify.Deps{Config: cfg, Runs: reports, Runner: runnerOf(d), Hosts: hostRunners(cfg, runnerOf(d)), Clock: d.clock,
		Leases: verify.NewLeases(), Tree: sched.WorktreeOf(st), OnHost: sched.OnTaskHost, Log: log, Book: d.book,
		Temp: verifyTemp(runTempOf(cfg, d)), InFlight: d.drain, Passed: verify.NewPassed(), Stop: d.verifyStop})
}

// fanin names the projects with loop: fanin.
func fanin(cfg config.Config) map[string]bool {
	out := map[string]bool{}
	for _, p := range cfg.Projects {
		if p.Loop == config.LoopFanin {
			out[p.Name] = true
		}
	}
	return out
}

// startShadow imports dir once, then keeps importing it until the returned stop, which waits for the loop; the
// projects with loop: fanin are skipped.
func startShadow(ctx context.Context, dir string, cfg config.Config, st *store.Store, log *slog.Logger,
	d deps) (func(), error) {
	im := shadow.New(dir, st, d.clock, log)
	im.Skip = fanin(cfg)
	if d.probe != nil {
		im.Probe = d.probe
	}
	if err := im.Import(ctx); err != nil {
		return nil, fmt.Errorf("fanind: first shadow import: %w; fix the state directory or drop --shadow", err)
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := d.loops.Go(loopCtx, loopShadow, im.Run)
	log.Info("fanind: shadow import running", "dir", dir, "interval", shadow.Interval)
	return func() {
		cancel()
		<-done
	}, nil
}

// serve runs the API on ln until ctx ends, keeps serving it through drain, then cancels open requests (event
// streams) and waits for them.
func serve(ctx context.Context, ln net.Listener, h http.Handler, log *slog.Logger, d deps, drainFirst func()) error {
	reqCtx, cancelReqs := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelReqs()
	srv := newHTTPServer(h, func(net.Listener) context.Context { return reqCtx })
	served := make(chan error, 1)
	safego.Go(ctx, log, func(context.Context) { served <- srv.Serve(ln) })
	log.Info("fanind: serving", "version", version.String("fanind"), "addr", ln.Addr().String())
	d.ready(ln.Addr().String())

	select {
	case err := <-served:
		return fmt.Errorf("fanind: serve: %w", err)
	case <-ctx.Done():
	}
	log.Info("fanind: stopping")
	drainFirst()
	cancelReqs()
	shutCtx, cancelShut := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelShut()
	safego.Go(shutCtx, log, func(c context.Context) {
		select {
		case <-d.clock.After(ShutdownGrace):
			cancelShut()
		case <-c.Done():
		}
	})
	if err := srv.Shutdown(shutCtx); err != nil {
		if cerr := srv.Close(); cerr != nil {
			log.Error("fanind: close the listener", "err", cerr)
		}
		return fmt.Errorf("fanind: shut down: %w", err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("fanind: serve: %w", err)
	}
	return nil
}
