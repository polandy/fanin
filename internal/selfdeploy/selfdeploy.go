// Package selfdeploy triggers the deploy of fanind's own project once a merge of it has passed its merge and
// post-merge step, and records what the deploy waits on (SCENARIOS DP-8 to DP-12). Its state is the event log.
package selfdeploy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	// Interval is how often the loop looks again without a store change.
	Interval = 30 * time.Second
	// CommandTimeout bounds the deploy command; it must detach the deploy and return.
	CommandTimeout = 2 * time.Minute
	// StartGrace is how long a triggered deploy may take to put fanind into drain before it counts as ended.
	StartGrace = 2 * time.Minute
	// DrainLimit is how long a triggered deploy may keep fanind in drain without a restart.
	DrainLimit = time.Hour
	// StateDirEnv names the state directory in the deploy command's environment.
	StateDirEnv = "FANIN_STATE_DIR"
	// stateDirMode is the permission of a state directory the deployer creates.
	stateDirMode = 0o755
)

// ErrConfig is a deployer without a project, a command, a positive retry or a known running commit.
var ErrConfig = errors.New("selfdeploy: bad config")

// Deps are what a Deployer needs.
type Deps struct {
	// Project is fanind's own project; Command triggers its deploy and must detach it.
	Project, Command string
	// RetryAfter is how long fanind waits after a failed deploy before it triggers again.
	RetryAfter time.Duration
	// MinInterval is the least time between the last deploy and the next trigger; zero is off.
	MinInterval time.Duration
	Store       *store.Store
	Runner      runtime.Runner
	Clock       clock.Clock
	// Running is the commit fanind runs.
	Running string
	// StateDir holds the deploy record; the command runs in it.
	StateDir string
	// Drain is fanind's drain switch; nil never drains.
	Drain *drain.State
	Log   *slog.Logger
}

// Deployer triggers the self-deploy.
type Deployer struct{ d Deps }

// New checks d and returns its Deployer.
func New(d Deps) (*Deployer, error) {
	switch {
	case d.Project == "":
		return nil, fmt.Errorf("%w: no project; set self_deploy.project", ErrConfig)
	case d.Command == "":
		return nil, fmt.Errorf("%w: no command; set self_deploy.command", ErrConfig)
	case d.MinInterval < 0:
		return nil, fmt.Errorf("%w: min_interval %s; set self_deploy.min_interval to zero or more", ErrConfig, d.MinInterval)
	case d.RetryAfter <= 0:
		return nil, fmt.Errorf("%w: retry_after %s; set self_deploy.retry_after above zero", ErrConfig, d.RetryAfter)
	}
	if err := deploy.CheckCommit(d.Running); err != nil {
		return nil, fmt.Errorf("%w: running commit: %w; build fanind with its commit stamped", ErrConfig, err)
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Deployer{d: d}, nil
}

// Run ticks on every store change and every Interval until ctx ends; a failed tick is logged.
func (d *Deployer) Run(ctx context.Context) {
	for {
		changed := d.d.Store.Changed()
		if err := d.Tick(ctx); err != nil && ctx.Err() == nil {
			d.d.Log.Error("self-deploy: tick failed", "project", d.d.Project, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-d.d.Clock.After(Interval):
		}
	}
}

// history is the newest self-deploy event of each type; a zero Seq is none.
type history struct {
	merged, started, failed, waiting, deployed model.Event
}

func (d *Deployer) history(ctx context.Context) (history, error) {
	var h history
	for typ, ev := range map[model.EventType]*model.Event{model.EventMerged: &h.merged,
		model.EventDeployStarted: &h.started, model.EventDeployFailed: &h.failed,
		model.EventDeployWaiting: &h.waiting, model.EventDeployed: &h.deployed} {
		got, err := d.d.Store.LastProjectEvent(ctx, d.d.Project, typ)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return history{}, fmt.Errorf("selfdeploy: %w", err)
		}
		*ev = got
	}
	return h, nil
}

// Tick records a deploy that restarted fanind, watches one in flight, and triggers one when a merge or a retry is
// due and no merge or post-merge step holds it back. An unreadable store is an error, never a trigger.
func (d *Deployer) Tick(ctx context.Context) error {
	h, err := d.history(ctx)
	if err != nil {
		return err
	}
	now := d.d.Clock.Now()
	s := h.started
	switch {
	case s.Seq == 0:
	case !deploy.Same(d.d.Running, s.Attrs[model.AttrFrom]):
		if h.deployed.Seq < s.Seq {
			return d.deployed(ctx, h, now)
		}
	case h.failed.Seq < s.Seq:
		if ended, err := d.watch(ctx, h, now); err != nil || !ended {
			return err
		}
	}
	retry := h.failed.Seq > s.Seq && h.failed.Seq > h.deployed.Seq
	if !retry && h.merged.Seq <= s.Seq {
		return nil
	}
	if !retry && d.d.Drain.Draining() {
		return nil
	}
	since := max(s.Seq, h.failed.Seq, h.deployed.Seq)
	if at := h.failed.At.Add(d.d.RetryAfter); retry && now.Before(at) {
		return d.wait(ctx, h, since, model.WaitRetry, "the last deploy failed; retry at "+at.Format(time.RFC3339))
	}
	p, err := d.phases(ctx, now)
	if err != nil {
		return err
	}
	var holds []deploy.Blocker
	for _, b := range deploy.Blockers(p) {
		if b.HoldsTrigger() {
			holds = append(holds, b)
		}
	}
	if len(holds) > 0 {
		return d.wait(ctx, h, since, holds[0].Wait, strings.Join(deploy.Texts(holds), "; "))
	}
	if detail, held := d.intervalHold(h, retry, now); held {
		return d.wait(ctx, h, since, model.WaitInterval, detail)
	}
	return d.trigger(ctx, h, since, retry, now)
}

// intervalHold says whether min_interval since the last deploy still holds the trigger, and why; a retry never waits.
func (d *Deployer) intervalHold(h history, retry bool, now time.Time) (detail string, held bool) {
	at := h.deployed.At.Add(d.d.MinInterval)
	if retry || h.deployed.Seq == 0 || !now.Before(at) {
		return "", false
	}
	return "the last deploy was at " + h.deployed.At.Format(time.RFC3339) + "; next not before " +
		at.Format(time.RFC3339), true
}

// watch follows a triggered deploy: it records what the drain waits on, and a deploy that keeps fanind in drain
// past DrainLimit or ended without a restart while fanind is behind. ended is true once the deploy is over.
func (d *Deployer) watch(ctx context.Context, h history, now time.Time) (ended bool, err error) {
	age := now.Sub(h.started.At)
	if d.d.Drain.Draining() {
		p, err := d.phases(ctx, now)
		if err != nil {
			return false, err
		}
		bs := deploy.Blockers(p)
		wait, detail := model.WaitBuild, "nothing in flight; the deploy builds and restarts fanind"
		if len(bs) > 0 {
			wait, detail = bs[0].Wait, strings.Join(deploy.Texts(bs), "; ")
		}
		if age >= DrainLimit {
			return false, d.fail(ctx, model.FailNotRestarted, "fanind is still in drain "+age.String()+
				" after the trigger: "+detail+"; see the deploy command's log")
		}
		return false, d.wait(ctx, h, h.started.Seq, wait, detail)
	}
	if age < StartGrace {
		return false, nil
	}
	rec, err := deploy.Read(d.d.StateDir)
	if err != nil {
		return false, fmt.Errorf("selfdeploy: %w", err)
	}
	if deploy.Behind(d.d.Running, rec) {
		return false, d.fail(ctx, model.FailNotRestarted, "the deploy ended without a restart: running "+d.d.Running+
			", merged "+rec.Merged+"; see the deploy command's log")
	}
	return true, nil
}

// trigger records deploy_started and runs the command; a failed command is deploy_failed.
func (d *Deployer) trigger(ctx context.Context, h history, since int64, retry bool, now time.Time) error {
	merges, err := d.d.Store.ProjectEventsAfter(ctx, d.d.Project, model.EventMerged, h.started.Seq)
	if err != nil {
		return fmt.Errorf("selfdeploy: %w", err)
	}
	reason := model.WaitNone
	switch {
	case retry:
		reason = model.WaitRetry
	case h.waiting.Seq > since:
		reason = model.DeployWait(h.waiting.Attrs[model.AttrReason])
	}
	var waited time.Duration
	if len(merges) > 0 {
		waited = now.Sub(merges[0].At)
	}
	attrs := model.Attrs{model.AttrReason: string(reason), model.AttrWaitedS: seconds(waited),
		model.AttrMerges: strconv.Itoa(len(merges)), model.AttrFrom: d.d.Running}
	detail := fmt.Sprintf("deploy of %s triggered: %d merges, waited %s", d.d.Project, len(merges), waited)
	if err := d.append(ctx, model.EventDeployStarted, attrs, detail); err != nil {
		return err
	}
	d.d.Log.Info("self-deploy: triggered", "project", d.d.Project, "merges", len(merges), "reason", reason)
	if err := os.MkdirAll(d.d.StateDir, stateDirMode); err != nil {
		return d.fail(ctx, model.FailCommand, "cannot create the state directory: "+err.Error())
	}
	_, err = d.d.Runner.Run(ctx, runtime.Cmd{Argv: []string{"sh", "-c", d.d.Command}, Timeout: CommandTimeout,
		Dir: d.d.StateDir, Env: []string{StateDirEnv + "=" + d.d.StateDir}})
	if err != nil {
		d.d.Log.Warn("self-deploy: the command failed", "project", d.d.Project, "err", err)
		return d.fail(ctx, model.FailCommand, "the deploy command failed: "+err.Error()+
			"; fix self_deploy.command, fanind retries after retry_after")
	}
	return nil
}

// deployed records the first start on the commit a triggered deploy built.
func (d *Deployer) deployed(ctx context.Context, h history, now time.Time) error {
	s := h.started
	reason := model.WaitNone
	if h.waiting.Seq > s.Seq {
		reason = model.DeployWait(h.waiting.Attrs[model.AttrReason])
	}
	waited := now.Sub(s.At)
	before, err := strconv.Atoi(s.Attrs[model.AttrWaitedS])
	if err != nil {
		return fmt.Errorf("selfdeploy: deploy_started %d waited_s %q: %w", s.Seq, s.Attrs[model.AttrWaitedS], err)
	}
	attrs := model.Attrs{model.AttrReason: string(reason), model.AttrFrom: s.Attrs[model.AttrFrom],
		model.AttrHead: d.d.Running, model.AttrWaitedS: seconds(waited),
		model.AttrSinceMergeS: seconds(waited + time.Duration(before)*time.Second)}
	return d.append(ctx, model.EventDeployed, attrs, "fanind runs "+d.d.Running+", "+waited.String()+" after the trigger")
}

// wait records why the deploy waits, unless the newest wait after since says the same.
func (d *Deployer) wait(ctx context.Context, h history, since int64, wait model.DeployWait, detail string) error {
	w := h.waiting
	if w.Seq > since && w.Attrs[model.AttrReason] == string(wait) && w.Detail == detail {
		return nil
	}
	return d.append(ctx, model.EventDeployWaiting, model.Attrs{model.AttrReason: string(wait)}, detail)
}

func (d *Deployer) fail(ctx context.Context, why model.DeployFailure, detail string) error {
	d.d.Log.Warn("self-deploy: failed", "project", d.d.Project, "reason", why, "detail", detail)
	return d.append(ctx, model.EventDeployFailed, model.Attrs{model.AttrReason: string(why),
		model.AttrFrom: d.d.Running}, detail)
}

func (d *Deployer) append(ctx context.Context, typ model.EventType, attrs model.Attrs, detail string) error {
	err := d.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: d.d.Project, Detail: detail, Attrs: attrs})
		return err
	})
	if err != nil {
		return fmt.Errorf("selfdeploy: record %s: %w", typ, err)
	}
	return nil
}

// phases reads what is in flight from the store and the pending merged tasks from the record: a lock counts while it has not expired and its holder is an open
// task or one of their unfinished runs.
func (d *Deployer) phases(ctx context.Context, now time.Time) (deploy.Phases, error) {
	p := deploy.Phases{Verifying: d.d.Drain.Verifying()}
	tasks, err := d.d.Store.OpenTasks(ctx)
	if err != nil {
		return p, fmt.Errorf("selfdeploy: %w", err)
	}
	live := map[string]bool{}
	for _, t := range tasks {
		live[string(t.ID)] = true
		if t.State == model.TaskPostMerge {
			p.PostMerge = append(p.PostMerge, string(t.ID))
		}
		runs, err := d.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return p, fmt.Errorf("selfdeploy: %w", err)
		}
		for _, r := range runs {
			if !r.State.Terminal() {
				live[string(r.ID)] = true
			}
			if r.State == model.RunStarting {
				p.Starting = append(p.Starting, deploy.Run{ID: string(r.ID), TaskID: string(t.ID)})
			}
		}
	}
	rec, err := deploy.Read(d.d.StateDir)
	if err != nil {
		return p, fmt.Errorf("selfdeploy: %w", err)
	}
	for _, pt := range rec.Pending {
		runs, err := d.d.Store.Runs(ctx, model.TaskID(pt.Task))
		if err != nil {
			return p, fmt.Errorf("selfdeploy: %w", err)
		}
		for _, r := range runs {
			if !r.State.Terminal() {
				p.Undeployed = append(p.Undeployed, deploy.Run{ID: string(r.ID), TaskID: pt.Task})
			}
		}
	}
	locks, err := d.d.Store.Locks(ctx)
	if err != nil {
		return p, fmt.Errorf("selfdeploy: %w", err)
	}
	for _, l := range locks {
		if !l.Expired(now) && live[l.Holder] {
			p.Locks = append(p.Locks, deploy.Lock{Project: l.Project, Holder: l.Holder})
		}
	}
	leases, err := d.d.Store.Leases(ctx)
	if err != nil {
		return p, fmt.Errorf("selfdeploy: %w", err)
	}
	for _, l := range leases {
		p.Leases = append(p.Leases, deploy.Lease{Kind: l.Kind, TaskID: string(l.TaskID)})
	}
	return p, nil
}

func seconds(d time.Duration) string { return strconv.Itoa(int(max(d, 0) / time.Second)) }
