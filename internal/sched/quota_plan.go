package sched

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/store"
)

// RuleQuotaFallback is the model rule of a run moved to a quota_fallback candidate (SCENARIOS QD-6).
const RuleQuotaFallback = "quota_fallback"

// QuotaUsageUnread is the log line of a usage command that gave no reading.
const QuotaUsageUnread = "sched: usage unknown"

// whyUnknown is the reason a fallback event gives for an unknown reading of the task's own kind.
const whyUnknown = "usage unknown"

// UsageReader reads a worker kind's usage windows; an unreadable source is an error, never a verdict (QD-2).
type UsageReader interface {
	Read(ctx context.Context, kind string, u config.Usage) (quota.Reading, error)
}

// CommandUsage reads a kind's usage by running its usage command.
type CommandUsage struct {
	Runner runtime.Runner
}

// Read runs u.Command and parses its output; any failure is quota.ErrUsageUnknown.
func (c CommandUsage) Read(ctx context.Context, kind string, u config.Usage) (quota.Reading, error) {
	res, err := c.Runner.Run(ctx, runtime.Cmd{Argv: u.Command, Timeout: quota.ReadTimeout})
	if err != nil {
		return quota.Reading{}, fmt.Errorf("%w: usage command %q of kind %s: %w", quota.ErrUsageUnknown, u.Command,
			kind, err)
	}
	r, err := quota.ParseReading(res.Stdout)
	if err != nil {
		return quota.Reading{}, fmt.Errorf("usage command %q of kind %s: %w", u.Command, kind, err)
	}
	return r, nil
}

// usageRead is the latest reading of one kind; busy while a read runs, unknown when it gave none.
type usageRead struct {
	reading quota.Reading
	unknown bool
	at      time.Time
	busy    bool
}

// plannedWait is a task held before its start on the model quota.
type plannedWait struct {
	project string
	until   time.Time
	detail  string
	// woken is set once the loop was woken for the end of the wait.
	woken bool
}

// quotaPlan is the in-memory state of quota-aware dispatch (SCENARIOS QD-4 to QD-8).
type quotaPlan struct {
	reads    map[string]*usageRead
	waits    map[model.TaskID]plannedWait
	pending  map[model.TaskID]bool
	fallback map[model.TaskID]config.QuotaCandidate
	// warned holds the reset of each window already warned about, by kind, window and model.
	warned map[string]time.Time
}

func newQuotaPlan() quotaPlan {
	return quotaPlan{reads: map[string]*usageRead{}, waits: map[model.TaskID]plannedWait{},
		pending: map[model.TaskID]bool{}, fallback: map[model.TaskID]config.QuotaCandidate{}, warned: map[string]time.Time{}}
}

// runwayVerdict is whether a kind and model may start a run now, and if not, until when and why.
type runwayVerdict struct {
	ok     bool
	until  time.Time
	detail string
	why    string
}

// quotaSkips reports whether task id waits on the quota: its usage is being read, or a planned wait lasts.
func (s *Scheduler) quotaSkips(id model.TaskID) bool {
	if s.quota.plan.pending[id] {
		return true
	}
	w, ok := s.quota.plan.waits[id]
	return ok && s.d.Clock.Now().Before(w.until)
}

// quotaWaits returns the planned quota waits that last, by task, for the queue view (SCENARIOS QD-4).
func (s *Scheduler) quotaWaits(project string) map[model.TaskID]string {
	now := s.d.Clock.Now()
	out := map[model.TaskID]string{}
	for id, w := range s.quota.plan.waits {
		if now.Before(w.until) && w.project == project {
			out[id] = w.detail
		}
	}
	return out
}

// quotaPlanned reports whether a task of project waits on the quota, so the loop-stall watch raises nothing.
func (s *Scheduler) quotaPlanned(project string) bool {
	now := s.d.Clock.Now()
	for _, w := range s.quota.plan.waits {
		if now.Before(w.until) && w.project == project {
			return true
		}
	}
	return false
}

// nextQuotaWake is the earliest end of a planned wait, or zero. A wait that ended while the step that planned it
// still ran wakes the loop once, now: no clock tick is left to do it.
func (s *Scheduler) nextQuotaWake() time.Time {
	now := s.d.Clock.Now()
	var next time.Time
	for id, w := range s.quota.plan.waits {
		switch {
		case now.Before(w.until):
			next = earliest(next, w.until)
		case !w.woken:
			w.woken = true
			s.quota.plan.waits[id] = w
			next = earliest(next, now)
		}
	}
	return next
}

// quotaGate decides whether task starts now (SCENARIOS QD-4 to QD-7). A kind without a usage block always starts;
// a short or unknown runway moves the run to the first quota_fallback candidate with runway, else holds it as a
// planned wait. False never fails the task and spends no run.
func (s *Scheduler) quotaGate(ctx context.Context, p config.Project, task model.Task) (bool, error) {
	delete(s.quota.plan.fallback, task.ID)
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	if s.d.Config.WorkerKinds[kind].Usage == nil {
		return true, nil
	}
	wp := p
	wp.WorkerKind, wp.Model = kind, cmp.Or(task.ProjectModel, p.Model)
	mdl, chosen := s.gateModel(wp, task)
	if !chosen {
		return true, nil
	}
	own, ok, err := s.runway(ctx, p, task, kind, mdl)
	if err != nil || !ok {
		return false, err
	}
	if own.ok {
		delete(s.quota.plan.waits, task.ID)
		return true, nil
	}
	c, unhosted, ok, err := s.fallbackCandidate(ctx, p, task, kind, mdl)
	if err != nil || !ok {
		return false, err
	}
	if c != nil {
		detail := quotaFallbackDetail(kind, mdl, *c, own.why)
		err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventModelQuotaFallback, Project: p.Name,
				TaskID: task.ID, Detail: detail})
			return err
		})
		if err != nil {
			return false, fmt.Errorf("sched: record the quota fallback of %s: %w", task.ID, err)
		}
		s.logFor(p.Name, task.ID, "").InfoContext(ctx, "sched: "+detail)
		delete(s.quota.plan.waits, task.ID)
		s.quota.plan.fallback[task.ID] = *c
		return true, nil
	}
	if unhosted { // the host may return long before the window resets
		if again := s.d.Clock.Now().Add(quota.ReadEvery); again.Before(own.until) {
			own.until = again
		}
	}
	return false, s.planWait(ctx, p, task, own)
}

// hostsFallback reports whether a host takes a run of c now; only a kind pinned to its endpoint's host is asked.
func (s *Scheduler) hostsFallback(ctx context.Context, p config.Project, task model.Task,
	c config.QuotaCandidate) (bool, error) {
	if s.d.endpointHost(c.Kind) == "" {
		return true, nil
	}
	s.quota.plan.fallback[task.ID] = c
	defer delete(s.quota.plan.fallback, task.ID)
	return s.placeable(ctx, p, task)
}

// fallbackCandidate is the first quota_fallback entry with runway that a host takes, nil when none does; unhosted
// reports one passed over for its host, and ok is false while a usage is being read.
func (s *Scheduler) fallbackCandidate(ctx context.Context, p config.Project, task model.Task, kind,
	mdl string) (found *config.QuotaCandidate, unhosted, ok bool, err error) {
	for _, c := range p.QuotaFallback {
		if c.Kind == kind && c.Model == mdl {
			continue
		}
		v, ok, err := s.runway(ctx, p, task, c.Kind, c.Model)
		if err != nil || !ok {
			return nil, false, false, err
		}
		if !v.ok {
			continue
		}
		hosted, err := s.hostsFallback(ctx, p, task, c)
		if err != nil {
			return nil, false, false, err
		}
		if hosted {
			return &c, unhosted, true, nil
		}
		unhosted = true
	}
	return nil, unhosted, true, nil
}

// gateModel is the model chooseModel gives task without a pick; false when it refuses, which the spawn reports.
func (s *Scheduler) gateModel(p config.Project, task model.Task) (string, bool) {
	c, err := s.chooseModel(p, task, "")
	return c.Model, err == nil
}

// quotaFallbackDetail is the event text of a run moved from kind/mdl to candidate c.
func quotaFallbackDetail(kind, mdl string, c config.QuotaCandidate, why string) string {
	return fmt.Sprintf("%s/%s → %s/%s: %s", kind, mdl, c.Kind, c.Model, why)
}

// whyShort is the reason a fallback event gives for a short window.
func whyShort(window string) string { return window + " runway too short" }

// planWait holds task until v.until; a new reason appends one model_quota_planned event (SCENARIOS QD-4, QD-5).
func (s *Scheduler) planWait(ctx context.Context, p config.Project, task model.Task, v runwayVerdict) error {
	if now := s.d.Clock.Now(); !v.until.After(now) {
		v.until = now.Add(quota.ReadEvery) // a reset already past: wait for the next reading
	}
	prev, had := s.quota.plan.waits[task.ID]
	s.quota.plan.waits[task.ID] = plannedWait{project: p.Name, until: v.until, detail: v.detail}
	if had && prev.detail == v.detail {
		return nil
	}
	s.logFor(p.Name, task.ID, "").InfoContext(ctx, "sched: "+v.detail)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventModelQuotaPlanned, Project: p.Name, TaskID: task.ID,
			Detail: v.detail})
		return err
	})
	if err != nil {
		delete(s.quota.plan.waits, task.ID)
		return fmt.Errorf("sched: record the planned quota wait of %s: %w", task.ID, err)
	}
	return nil
}

// runway is the verdict of kind and mdl for task; false while the kind's usage is being read, and the task then
// waits for it.
func (s *Scheduler) runway(ctx context.Context, p config.Project, task model.Task, kind,
	mdl string) (runwayVerdict, bool, error) {
	u := s.d.Config.WorkerKinds[kind].Usage
	if u == nil {
		return runwayVerdict{ok: true}, true, nil
	}
	r := s.usageOf(ctx, p, kind, *u)
	if r == nil {
		s.quota.plan.pending[task.ID] = true
		return runwayVerdict{}, false, nil
	}
	if r.unknown {
		until := r.at.Add(u.Recheck.Std())
		return runwayVerdict{until: until, detail: quota.DescribeUnknown(kind, until), why: whyUnknown}, true, nil
	}
	if err := s.quotaWarn(ctx, p, task, kind, *u, r.reading); err != nil {
		return runwayVerdict{}, false, err
	}
	need, known, err := s.d.Store.NeedTokens(ctx, p.Name, task.Shape, mdl, quota.MinNeedRuns)
	if err != nil {
		return runwayVerdict{}, false, fmt.Errorf("sched: estimate the need of %s: %w", task.ID, err)
	}
	if !known {
		need = u.NeedTokens
	}
	short, isShort := r.reading.Short(mdl, need, quota.Capacity{FiveHour: u.FiveHourTokens, Weekly: u.WeeklyTokens})
	if !isShort {
		return runwayVerdict{ok: true}, true, nil
	}
	return runwayVerdict{until: short.Until, detail: short.Describe(kind), why: whyShort(short.Window)}, true, nil
}

// usageOf returns kind's reading while it is younger than quota.ReadEvery, else starts a read off the loop and
// returns nil; the answer is posted back and the next step dispatches again.
func (s *Scheduler) usageOf(ctx context.Context, p config.Project, kind string, u config.Usage) *usageRead {
	now := s.d.Clock.Now()
	r := s.quota.plan.reads[kind]
	switch {
	case r != nil && r.busy:
		return nil
	case r != nil && now.Before(r.at.Add(quota.ReadEvery)):
		return r
	case s.d.Usage == nil:
		s.logFor(p.Name, "", "").WarnContext(ctx, QuotaUsageUnread, "kind", kind, "err", "fanind has no usage reader")
		r = &usageRead{unknown: true, at: now}
		s.quota.plan.reads[kind] = r
		s.publishUsage(kind, r.reading, true, now)
		return r
	}
	next := &usageRead{busy: true}
	s.quota.plan.reads[kind] = next
	log := s.logFor(p.Name, "", "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		reading, err := s.d.Usage.Read(ctx, kind, u)
		s.post(ctx, func(context.Context) {
			next.reading, next.unknown, next.at, next.busy = reading, err != nil, s.d.Clock.Now(), false
			s.publishUsage(kind, reading, next.unknown, next.at)
			clear(s.quota.plan.pending)
			if err != nil {
				log.WarnContext(ctx, QuotaUsageUnread, "kind", kind, "err", err)
			}
		})
	})
	return nil
}

// quotaWarn records each window of r past warn_pct once per window: an event, a count and one owner note
// (SCENARIOS QD-8).
func (s *Scheduler) quotaWarn(ctx context.Context, p config.Project, task model.Task, kind string, u config.Usage,
	r quota.Reading) error {
	now := s.d.Clock.Now()
	for k, reset := range s.quota.plan.warned {
		if !now.Before(reset) {
			delete(s.quota.plan.warned, k)
		}
	}
	for _, w := range r.Over(u.WarnPct) {
		key := kind + ":" + w.Name + ":" + w.Model
		if prev, ok := s.quota.plan.warned[key]; ok && prev.Equal(w.ResetsAt) {
			continue
		}
		detail := quota.DescribeWarning(kind, w)
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventModelQuotaWarning, Project: p.Name,
				TaskID: task.ID, Detail: detail})
			return err
		})
		if err != nil {
			return fmt.Errorf("sched: record the quota warning of %s: %w", kind, err)
		}
		s.quota.plan.warned[key] = w.ResetsAt
		s.d.Stats.QuotaWarned()
		log := s.logFor(p.Name, task.ID, "")
		log.WarnContext(ctx, "sched: "+detail)
		note := notify.Note{Project: p.Name, TaskID: task.ID, Text: "fanin: " + detail, Key: "quota-warn:" + key,
			State: w.ResetsAt.UTC().String()}
		s.goCounted(ctx, log, func(ctx context.Context) {
			if err := s.d.Notify.Notify(ctx, note); err != nil {
				log.WarnContext(ctx, QuotaNoteFailed, "err", err)
			}
		})
	}
	return nil
}

// fallbackOf returns the kind of task's next run, its quota_fallback candidate's or kind, and the candidate if any.
func (s *Scheduler) fallbackOf(id model.TaskID, kind string) (string, *config.QuotaCandidate) {
	if fb, ok := s.quota.plan.fallback[id]; ok {
		return fb.Kind, &fb
	}
	return kind, nil
}

// modelFor is the model choice of a run: fb's model under RuleQuotaFallback, else chooseModel's.
func (s *Scheduler) modelFor(p config.Project, task model.Task, picked string,
	fb *config.QuotaCandidate) (config.ModelChoice, error) {
	if fb != nil {
		return config.ModelChoice{Model: fb.Model, Rule: RuleQuotaFallback}, nil
	}
	return s.chooseModel(p, task, picked)
}
