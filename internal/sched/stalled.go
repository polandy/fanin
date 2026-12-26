package sched

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The options of a stalled-loop question.
const (
	stalledAct      = "Act on the cause"
	stalledKeep     = "Keep waiting"
	stalledKeepHint = "no change; fanin asks again after another loop_stall_after without an event"
	// deadlockKeepHint is the keep option of a deadlock question, which stays open until a task starts.
	deadlockKeepHint = "no change; the question stays open and closes when a task starts or nothing is ready"
)

// stalledListMax is how many skipped tasks the question names.
const stalledListMax = 5

const (
	stalledNoCause   = "no cause found: it is neither capped nor held, so the next step starts it"
	stalledUnknownDo = "read fanind's log for the skip reasons"
)

// skip is why the picker leaves one ready task alone and what the owner can do about it.
type skip struct {
	task   model.TaskID
	reason string
	action string
	// holder is the task whose open PR the skipped task waits behind; empty for any other cause.
	holder model.TaskID
}

// watchStalls raises each project with ready tasks, no worker and no event for loop_stall_after: it logs why every
// ready task is skipped, asks the owner once and counts it (SCENARIOS WD-13). A recovered project may be raised again;
// one whose ready tasks all wait for their host is not raised (RH-31).
func (s *Timers) watchStalls(ctx context.Context) error {
	s.stallWake = time.Time{}
	_, limited := s.host.quotaUntil()
	for _, p := range s.host.projectList() {
		if p.LoopStallAfter.Std() <= 0 || s.host.paused(p.Name) || s.host.errHeld(p.Name) || limited {
			delete(s.stalled, p.Name)
			continue
		}
		if s.host.quotaPlanned(p.Name) || s.host.startsHeld() {
			delete(s.stalled, p.Name)
		} else if err := s.watchStall(ctx, p); err != nil {
			return err
		}
		if err := s.host.watchGated(ctx, p); err != nil {
			return err
		}
	}
	s.d.Stats.SetStalled(len(s.stalled))
	return nil
}

func (s *Timers) watchStall(ctx context.Context, p config.Project) error {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return err
	}
	load, err := s.host.loadOf(ctx, p, v)
	if err != nil {
		return err
	}
	ready, held, err := s.readyOrHeld(ctx, p, v.tasks)
	if err != nil {
		return err
	}
	if held {
		delete(s.stalled, p.Name)
		return nil
	}
	open, err := s.stallAsked(ctx, p.Name)
	if err != nil {
		return err
	}
	asked := len(open) > 0
	if load.busy > 0 || len(ready) == 0 {
		delete(s.stalled, p.Name)
		return s.closeStalls(ctx, p, open)
	}
	last, ok, err := s.d.Store.LastEventAt(ctx, p.Name)
	if err != nil {
		return err
	}
	due := last.Add(p.LoopStallAfter.Std())
	if !ok || s.d.Clock.Now().Before(due) {
		if !asked {
			delete(s.stalled, p.Name)
		}
		if ok && (s.stallWake.IsZero() || due.Before(s.stallWake)) {
			s.stallWake = due
		}
		return nil
	}
	if s.stalled[p.Name] || asked {
		s.stalled[p.Name] = true
		return nil
	}
	waits, err := s.hostWaits(ctx, p, ready)
	if err != nil {
		return err
	}
	if len(waits) == len(ready) {
		// Each waits for a host and says so; fanind asks the hosts again by itself (LD-17).
		delete(s.stalled, p.Name)
		return nil
	}
	return s.raiseStall(ctx, p, ready, s.d.Clock.Now().Sub(last))
}

// readyOrHeld returns the ready ones of tasks and whether their hosts hold every start.
func (s *Timers) readyOrHeld(ctx context.Context, p config.Project, tasks []model.Task) ([]model.Task, bool, error) {
	ready, err := s.d.Store.ReadyOf(ctx, tasks)
	if err != nil {
		return nil, false, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	held, err := s.d.hostsHold(ctx, p, ready)
	return ready, held, err
}

// stallAsked returns the project's open stalled-loop questions.
func (s *Timers) stallAsked(ctx context.Context, project string) ([]model.OwnerQuestion, error) {
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the open questions for the stalled project %s: %w", project, err)
	}
	var out []model.OwnerQuestion
	for _, q := range qs {
		if q.Project == project && q.Kind == model.QuestionStalled {
			out = append(out, q)
		}
	}
	return out, nil
}

// raiseStall logs the skip reason of every ready task and asks the owner what to do about the oldest one.
func (s *Timers) raiseStall(ctx context.Context, p config.Project, ready []model.Task, quiet time.Duration) error {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return err
	}
	open, err := s.host.openPRsOf(ctx, p, v)
	if err != nil {
		return err
	}
	fixes := fixLaneOf(v.tasks)
	skips := make([]skip, 0, len(ready))
	for _, t := range ready {
		sk, err := s.skipOf(ctx, p, t, open, fixes)
		if err != nil {
			return err
		}
		s.logFor(p.Name, t.ID, "").WarnContext(ctx, "sched: ready task skipped", "reason", sk.reason)
		skips = append(skips, sk)
	}
	cause, held, err := s.stallCauseOf(ctx, p.Name, skips)
	if err != nil {
		return err
	}
	if held != "" {
		s.logFor(p.Name, "", "").InfoContext(ctx, "sched: stall waits on an open owner question, none asked",
			"question_id", held, "ready", len(ready))
		return nil
	}
	kept, err := s.stallKept(ctx, p.Name, cause)
	if err != nil {
		return err
	}
	if kept {
		s.logFor(p.Name, "", "").InfoContext(ctx, "sched: stall cause unchanged since Keep waiting, none asked",
			"ready", len(ready))
		return nil
	}
	s.logFor(p.Name, "", "").ErrorContext(ctx, "sched: project loop stalled", "ready", len(ready),
		"quiet", quiet.Round(time.Minute))
	if s.d.Owner != nil {
		q := stalledQuestion(p.Name, ready[0].ID, stalledText(p.Name, quiet, skips), skips[0].action, stalledKeepHint)
		id, err := s.d.Owner.AskNote(ctx, q)
		if err != nil {
			return fmt.Errorf("sched: ask the owner about the stalled project %s: %w", p.Name, err)
		}
		s.stallCause[p.Name] = askedCause{question: id, cause: cause}
	}
	s.stalled[p.Name] = true
	s.d.Stats.StallAlarm()
	return nil
}

// askedCause is the cause of a project's newest asked stalled question; one entry per project, kept in memory.
type askedCause struct{ question, cause string }

// stallCauseOf keys the cause of a stall by each skip's holder and the holder's open question, and returns the id of
// that question when every skipped task waits on a holder with an open owner question (SCENARIOS WD-13).
func (s *Timers) stallCauseOf(ctx context.Context, project string, skips []skip) (cause, held string, err error) {
	var parts []string
	all := true
	for _, sk := range skips {
		qid := ""
		if sk.holder != "" {
			q, err := s.d.Store.OpenTaskQuestion(ctx, sk.holder)
			switch {
			case err == nil && q.Kind != model.QuestionStalled:
				qid, held = q.ID, q.ID
			case err == nil || errors.Is(err, store.ErrNotFound):
			default:
				return "", "", fmt.Errorf("sched: read the open question of %s for the stalled project %s: %w",
					sk.holder, project, err)
			}
		}
		if qid == "" {
			all = false
		}
		parts = append(parts, fmt.Sprintf("%s|%s|%s", sk.holder, qid, sk.reason))
	}
	if !all {
		held = ""
	}
	return strings.Join(parts, ";"), held, nil
}

// stallKept reports whether the project's newest answered stalled question was "Keep waiting" for this same cause.
func (s *Timers) stallKept(ctx context.Context, project, cause string) (bool, error) {
	qs, err := s.d.Store.ProjectQuestions(ctx, project)
	if err != nil {
		return false, fmt.Errorf("sched: read the questions of the stalled project %s: %w", project, err)
	}
	var last model.OwnerQuestion
	for _, q := range qs {
		if q.Kind == model.QuestionStalled && !q.AnsweredAt.IsZero() && q.AnsweredAt.After(last.AnsweredAt) {
			last = q
		}
	}
	c := s.stallCause[project]
	return last.ID != "" && last.Answer == stalledKeep && c.question == last.ID && c.cause == cause, nil
}

// recommendAct is the index of the act option, the first of every act-or-keep question: their text recommends it.
const recommendAct = 0

// stalledQuestion builds a stalled-loop question; its text recommends the act option, so that option is recommended.
func stalledQuestion(project string, task model.TaskID, text, action, keepHint string) model.OwnerQuestion {
	return model.OwnerQuestion{ID: rand.Text(), TaskID: task, Project: project, Kind: model.QuestionStalled,
		Cause: model.StopProject, Question: text, Options: []model.Option{{Label: stalledAct, Description: action},
			{Label: stalledKeep, Description: keepHint}}, Recommended: recommendAct}
}

// skipOf says why the dispatcher leaves ready task t alone, in the order nextTask checks.
func (s *Timers) skipOf(ctx context.Context, p config.Project, t model.Task, open []model.OpenPR,
	fixes map[model.TaskID]bool) (skip, error) {
	switch adm := model.Admit(t, open, limits(p), fixes[t.ID]); {
	case adm.Ceiling:
		return skip{task: t.ID, reason: adm.Reason(),
			action: "resolve a parked PR: fix what it waits on, or cancel its task"}, nil
	case !adm.Admit:
		o := adm.Wait
		return skip{task: t.ID, reason: adm.Reason(), holder: o.Task,
			action: fmt.Sprintf("merge or close PR %s, or cancel %s", o.Label(), o.Task)}, nil
	}
	h, held, err := s.d.Store.DispatchHold(ctx, p.Name, t.ID)
	if err != nil {
		return skip{}, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	if held {
		return skip{task: t.ID, reason: fmt.Sprintf("%s: %s", heldDetail(h), h.Reason),
			action: fmt.Sprintf("fix the cause of hold %s and run fanin hold lift", h.ID)}, nil
	}
	return skip{task: t.ID, reason: stalledNoCause, action: stalledUnknownDo}, nil
}

// stalledText is the question: the project, what stands still, for how long and the cause of each skipped task.
func stalledText(project string, quiet time.Duration, skips []skip) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Project %s: %d ready task(s), no worker and no event for %s. ", project, len(skips),
		quiet.Round(time.Minute))
	for i, sk := range skips {
		if i == stalledListMax {
			fmt.Fprintf(&b, "And %d more. ", len(skips)-i)
			break
		}
		fmt.Fprintf(&b, "%s is skipped: %s. ", sk.task, sk.reason)
	}
	fmt.Fprintf(&b, "Recommended: %s.", skips[0].action)
	return b.String()
}

// closeStalls closes the open stalled-loop questions of a project that runs again or has nothing ready; the question
// of a lane task that is still fix-blocked stays open (SCENARIOS WD-29).
func (s *Timers) closeStalls(ctx context.Context, p config.Project, open []model.OwnerQuestion) error {
	for _, q := range open {
		if _, blocked := s.fixBlocked[p.Name][q.TaskID]; blocked {
			continue
		}
		if err := s.d.Owner.CloseNote(ctx, q.TaskID); err != nil {
			return fmt.Errorf("sched: close the stalled-loop question of %s: %w", p.Name, err)
		}
		s.logFor(p.Name, q.TaskID, "").InfoContext(ctx, "sched: closed a stalled-loop question, the project moved on")
	}
	return nil
}

// earliest returns the earlier of two wake times; a zero one is unset.
func earliest(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}
