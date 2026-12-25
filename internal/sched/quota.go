package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/store"
)

// TimerQuotaResume nudges a run the model quota held once the backoff has passed (SCENARIOS GH-67).
const TimerQuotaResume = "quota_resume"

// QuotaHeldLog is logged when a run is held on the model quota instead of taking a ladder step.
const QuotaHeldLog = "sched: run held on the model quota"

// QuotaNudgeDeferred is logged when a nudge waits for the reset of the model quota (SCENARIOS GH-66).
const QuotaNudgeDeferred = "sched: nudge deferred to the quota reset"

// QuotaNoteFailed is logged when the owner note of a new backoff could not be sent.
const QuotaNoteFailed = "sched: quota note not sent"

// QuotaTimerHeld is logged when a timer of a held run waits for the reset instead of taking its step.
const QuotaTimerHeld = "sched: timer held on the model quota"

// QuotaRecoveredDetail is the detail of a no-status task moved back to running on a usage-limit tail (GH-70).
const QuotaRecoveredDetail = "usage limit, held until the reset"

// quotaHolds is the in-memory state of the model quota: since when each run is held, the nudge each run owes at
// the reset, the held time each run's worker_max_wall leaves out, and the reset of the last notified backoff.
type quotaHolds struct {
	since    map[model.RunID]time.Time
	owed     map[model.RunID]func(context.Context) error
	wall     map[model.RunID][]span
	notified time.Time
	plan     quotaPlan // the usage readings and planned waits of quota-aware dispatch (SCENARIOS QD-4 to QD-8)
}

func newQuotaHolds() quotaHolds {
	return quotaHolds{since: map[model.RunID]time.Time{}, owed: map[model.RunID]func(context.Context) error{},
		wall: map[model.RunID][]span{}, plan: newQuotaPlan()}
}

// orBackoff is b, or a fresh backoff when b is nil.
func orBackoff(b *quota.Backoff) *quota.Backoff {
	if b == nil {
		return &quota.Backoff{}
	}
	return b
}

// quotaUntil returns the reset of the Claude quota backoff and whether it lasts (SCENARIOS GH-66).
func (s *Scheduler) quotaUntil() (time.Time, bool) {
	return s.d.Quota.Until(quota.KindClaude, s.d.Clock.Now())
}

// quotaLimited opens or extends the backoff to the reset of notice, records model_quota_limited on the task and
// notifies the owner once per backoff (SCENARIOS GH-65, GH-69). It returns the reset.
func (s *Scheduler) quotaLimited(ctx context.Context, project string, id model.TaskID, runID model.RunID,
	notice string) (time.Time, error) {
	now := s.d.Clock.Now()
	prev, active := s.quotaUntil()
	until, _ := quota.Until(notice, now)
	if active && prev.After(until) {
		until = prev
	}
	s.d.Quota.Extend(quota.KindClaude, until)
	detail := quota.Describe(quota.KindClaude, until)
	fresh := !active && (s.quota.notified.IsZero() || now.Sub(s.quota.notified) > quota.EpisodeGap)
	s.logFor(project, id, runID).WarnContext(ctx, "sched: "+detail, "notice", notice, "new", fresh)
	if fresh {
		s.d.Stats.QuotaLimited()
		note := notify.Note{Project: project, TaskID: id, Text: fmt.Sprintf("fanin: %s; workers wait and resume by "+
			"themselves, no new runs until then", detail), Key: "quota:" + quota.KindClaude, State: until.UTC().String()}
		log := s.logFor(project, id, runID)
		s.goCounted(ctx, log, func(ctx context.Context) {
			if err := s.d.Notify.Notify(ctx, note); err != nil {
				log.WarnContext(ctx, QuotaNoteFailed, "err", err)
			}
		})
	}
	if until.After(s.quota.notified) {
		s.quota.notified = until
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventModelQuotaLimited, Project: project, TaskID: id,
			RunID: runID, Detail: detail})
		return err
	})
	if err != nil {
		return until, fmt.Errorf("sched: record the quota limit of %s: %w", id, err)
	}
	return until, nil
}

// holdsOnQuota reports whether a stop or stall of w is held on the quota rather than judged: the event shows the
// notice, or the backoff lasts (SCENARIOS GH-65, GH-66).
func (s *Scheduler) holdsOnQuota(w *watch, ev runtime.RunEvent) bool {
	_, active := s.quotaUntil()
	return ev.Quota != "" || active
}

// holdOnQuota keeps the run live through the backoff once holdsOnQuota said so: the tail is stored, no ladder step
// is taken, and the run is resumed at the reset by its quota_resume timer (SCENARIOS GH-65).
func (s *Scheduler) holdOnQuota(ctx context.Context, p config.Project, w *watch, ev runtime.RunEvent) error {
	until, _ := s.quotaUntil()
	if ev.Quota != "" {
		var err error
		if until, err = s.quotaLimited(ctx, p.Name, w.run.TaskID, w.run.ID, ev.Quota); err != nil {
			return err
		}
	}
	return s.holdRun(ctx, p, w.run, ev.Tail, until)
}

// holdRun marks run held from now and arms its quota_resume timer at until; the tail, when set, is stored.
func (s *Scheduler) holdRun(ctx context.Context, p config.Project, run model.Run, tail string, until time.Time) error {
	if _, held := s.quota.since[run.ID]; !held {
		s.quota.since[run.ID] = s.d.Clock.Now()
	}
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, QuotaHeldLog, "agent", run.Worker.Agent, "until", until)
	s.keepTail(ctx, s.logFor(p.Name, run.TaskID, run.ID), run.ID, tail)
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, t := range timers {
			if t.Kind == TimerQuotaResume {
				if !t.DueAt.Before(until) {
					return nil
				}
				if err := tx.DisarmTimer(ctx, t.ID); err != nil {
					return err
				}
			}
		}
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerQuotaResume, DueAt: until})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: hold run %s on the quota: %w", run.ID, err)
	}
	return nil
}

// quotaHeldTimer moves a stall, timeout or await timer of a held run past the reset; it reports whether it did,
// so the timer takes no step while the run waits (SCENARIOS GH-65).
func (s *Scheduler) quotaHeldTimer(ctx context.Context, p config.Project, t store.Timer, run model.Run) (bool, error) {
	if _, held := s.quota.since[run.ID]; !held {
		return false, nil
	}
	until, active := s.quotaUntil()
	if !active {
		until = s.d.Clock.Now()
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, QuotaTimerHeld, "timer", t.Kind, "until", until)
	limit := p.WorkerTimeout.Std()
	switch t.Kind {
	case TimerStall:
		limit = p.StallAfter.Std()
	case TimerAwait:
		return true, s.rearm(ctx, t, time.Time{}, nil)
	}
	return true, s.rearm(ctx, t, until.Add(limit), nil)
}

// fireQuotaResume resumes a held run once the backoff has passed: its stall window starts afresh and it gets its
// owed nudge or nudge-quota-resumed; while an extended backoff lasts the timer waits for its reset (GH-67).
func (s *Scheduler) fireQuotaResume(ctx context.Context, p config.Project, t store.Timer) error {
	if until, active := s.quotaUntil(); active {
		s.logFor(p.Name, t.TaskID, "").InfoContext(ctx, QuotaTimerHeld, "timer", t.Kind, "until", until)
		return s.rearm(ctx, t, until, nil)
	}
	runs, err := s.d.Store.Runs(ctx, t.TaskID)
	if err != nil {
		return err
	}
	task, err := s.d.Store.Task(ctx, t.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", t.TaskID, err)
	}
	if len(runs) == 0 {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	run := runs[len(runs)-1]
	live := task.State == model.TaskRunning && (run.State == model.RunWorking || run.State == model.RunStalled)
	now := s.d.Clock.Now()
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	err = s.rearm(ctx, t, time.Time{}, func(ctx context.Context, tx *store.Tx) error {
		if !live {
			return nil
		}
		var old []store.Timer
		for _, tm := range timers {
			if tm.Kind == TimerStall || tm.Kind == TimerTimeout || tm.Kind == TimerAwait {
				old = append(old, tm)
			}
		}
		if err := disarm(ctx, tx, old); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: resume run %s after the quota: %w", run.ID, err)
	}
	owed := s.quota.owed[run.ID]
	if since, held := s.quota.since[run.ID]; held {
		s.quota.wall[run.ID] = append(s.quota.wall[run.ID], span{since, now})
	}
	delete(s.quota.since, run.ID)
	delete(s.quota.owed, run.ID)
	if !live {
		if owed != nil && !task.State.Terminal() && !run.State.Terminal() {
			return owed(ctx)
		}
		return nil
	}
	if w := s.watched[run.ID]; w != nil {
		w.activity = now
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: model quota lifted, resuming the run",
		"agent", run.Worker.Agent)
	if owed != nil {
		return owed(ctx)
	}
	return s.nudge(ctx, p, run, prompt.NudgeQuotaResumed, nil)
}

// deferNudge keeps a nudge due while the backoff lasts for the reset, where it is sent and counted in place of
// the resume nudge; a host that is not up holds the nudge first (RH-31). It reports whether it did (SCENARIOS GH-66).
func (s *Scheduler) deferNudge(ctx context.Context, p config.Project, run model.Run, name prompt.Name,
	send func(context.Context) error) (bool, error) {
	held, err := s.holdForHost(ctx, p, run, "nudge "+string(name), func(ctx context.Context, _ config.Project) error {
		return send(ctx)
	})
	if err != nil || held {
		return held, err
	}
	until, active := s.quotaUntil()
	if !active || name == prompt.NudgeQuotaResumed {
		return false, nil
	}
	s.quota.owed[run.ID] = send
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, QuotaNudgeDeferred,
		"nudge", string(name), "until", until)
	return true, s.holdRun(ctx, p, run, "", until)
}

// quotaWall is when the model quota held run, which its worker_max_wall leaves out (SCENARIOS GH-65).
func (s *Scheduler) quotaWall(id model.RunID) []span {
	spans := slices.Clone(s.quota.wall[id])
	if since, held := s.quota.since[id]; held {
		spans = append(spans, span{since, s.d.Clock.Now()})
	}
	return spans
}

// quotaAgent handles a review, verify or arbiter run that failed on the usage limit: the backoff opens or extends,
// and the gate is read again at the reset; it reports whether cause was the limit (SCENARIOS GH-68).
func (s *Scheduler) quotaAgent(ctx context.Context, p config.Project, run model.Run, cause error) (bool, error) {
	notice, ok := quota.NoticeOf(cause)
	if !ok {
		return false, nil
	}
	until, err := s.quotaLimited(ctx, p.Name, run.TaskID, run.ID, notice)
	if err != nil {
		return true, err
	}
	return true, s.armRegate(ctx, p, run.TaskID, until)
}

// quotaDefersAgent arms a re-gate at the reset instead of starting a review, verify or arbiter run while the
// backoff lasts; it reports whether it did (SCENARIOS GH-66).
func (s *Scheduler) quotaDefersAgent(ctx context.Context, p config.Project, id model.TaskID) (bool, error) {
	until, active := s.quotaUntil()
	if !active {
		return false, nil
	}
	return true, s.armRegate(ctx, p, id, until)
}

// resumeQuotaBlocked moves a needs_owner task blocked as "no status" whose live latest run's tail shows the usage
// limit back to running and holds the run until the reset; it reports whether it did (SCENARIOS GH-70).
func (s *Scheduler) resumeQuotaBlocked(ctx context.Context, p config.Project, t model.Task, run model.Run,
	detail string) (bool, error) {
	notice, ok := quota.Find(s.readTail(ctx, run))
	if !ok || (run.State != model.RunWorking && run.State != model.RunStalled) ||
		!strings.HasPrefix(detail, BlockedDetail) || !strings.Contains(detail, ": "+NoStatus+";") {
		return false, nil
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, t.ID, model.TaskRunning, QuotaRecoveredDetail)
	})
	if err != nil {
		return true, fmt.Errorf("move the task to running: %w", err)
	}
	if s.d.Owner != nil {
		s.closeStale(ctx, t)
	}
	until, err := s.quotaLimited(ctx, p.Name, t.ID, run.ID, notice)
	if err != nil {
		return true, err
	}
	return true, s.holdRun(ctx, p, run, "", until)
}

// quotaStop holds a worker that stopped on the usage limit, or while the backoff lasts, instead of climbing the
// silent-stop ladder; a reported run or one with a stored result is left to the gate (SCENARIOS GH-65, AW-57).
func (s *Scheduler) quotaStop(ctx context.Context, p config.Project, w *watch, ev runtime.RunEvent) error {
	run, ok, err := s.liveRun(ctx, w.run.TaskID, w.run.ID)
	if err != nil || !ok || run.State == model.RunReported {
		return err
	}
	if taken, err := s.takeStored(ctx, p, run); err != nil || taken {
		return err
	}
	return s.holdOnQuota(ctx, p, w, ev)
}
